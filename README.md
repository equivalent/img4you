# img4you

Anonymous expiring image sharing, the code behind [img4.you](https://img4.you/).
Single Go process, server-side rendered HTML, SQLite, no build step, minimal
memory footprint.

Upload a JPEG/PNG/WebP, pick how long to keep it (5 min, 15 min, 1 hour or 5 hours), get a
public link `/i/<uuid>`. A background sweeper deletes the record and files
once the link expires.

## Screenshots

| Upload | Share page | API docs |
|--------|------------|----------|
| ![Upload page](docs/screenshots/upload.png) | ![Share page](docs/screenshots/share.png) | ![API docs](docs/screenshots/api-docs.png) |

## History

img4.you ran for free for about a year. I built it to paste images into TUI
sessions during agentic development: upload a screenshot, paste the link into
the coding agent's terminal, and the agent could read the image.

Tools such as Herdr, Rex, Orca, bb, T3 Code and Ghostty
now handle images in agent sessions on their own, so the service is no longer
needed. I decided to shut it down on 31 December 2026 and open source the code.

## Run

```bash
bin/server           # builds the binary if missing/stale, then runs it
# or manually:
export PATH=$PATH:/usr/local/go/bin
CGO_ENABLED=0 go build -o img4you .
./img4you
```

Listens on port **3001** by default. Health check: `curl localhost:3001/up`.

### Environment variables

| Variable                 | Default                 | Meaning                          |
|--------------------------|-------------------------|----------------------------------|
| `PORT`                   | `3001`                  | HTTP listen port                 |
| `DB_PATH`                | `db/production.sqlite3` | SQLite database file (WAL mode)  |
| `STORAGE_DIR`            | `storage`               | Where image files are written    |
| `SWEEP_INTERVAL_SECONDS` | `60`                    | Background sweeper interval      |
| `UPLOADS_PER_HOUR_PER_IP`| `30`                    | Upload attempts per client IP per hour (429 above it; `0` = no limit) |
| `MIN_FREE_DISK_MB`       | `5120`                  | Refuse uploads (503) when free disk minus 21 MB per upload in progress drops below this (`0` = off) |

## Deploy with Kamal

The repo includes a [Kamal 2](https://kamal-deploy.org) setup in
`config/deploy.yml`. It runs one container behind kamal-proxy, with
Let's Encrypt SSL and a Docker volume for the database and images.

1. Get a server with Docker and SSH access as root (or a user in the
   `docker` group). Point your domain's DNS at it.
2. Edit `config/deploy.yml`:
   - `servers.web.hosts`: your server, for example `203.0.113.10`.
   - `proxy.hosts`: your domain(s).
   - `registry`: the default `localhost:5555` is Kamal's local registry.
     Kamal pushes the image over SSH, so you need no Docker Hub account.
     To use a real registry, set `server` and `username`, and put
     `KAMAL_REGISTRY_PASSWORD` in `.kamal/secrets`.
3. Install Kamal (`gem install kamal`), then run once:

   ```bash
   kamal setup
   ```

4. Deploy every later change with:

   ```bash
   kamal deploy
   ```

Data lives in the `img4you_data` volume (`/data/db` and `/data/storage`),
so it survives deploys. `kamal logs` follows the app's output and
`kamal shell` opens a shell in the container.

## How it works

- **Stack**: Go stdlib `net/http` (1.22+ pattern routing) + `html/template`,
  `modernc.org/sqlite` (pure Go, no CGO), `github.com/google/uuid`. No web
  framework. Templates and static assets are embedded in the binary
  (`embed.FS`), so the built binary is fully self-contained.
- **Upload** (`POST /images`): multipart body is capped with
  `http.MaxBytesReader` (10 MB + form overhead) and parsed with a 1 MB memory
  threshold so large files spill to temp files instead of RAM. The content
  type is detected from the file's magic bytes (`http.DetectContentType`) —
  the client-supplied type is ignored. Allowed: JPEG, PNG, WebP.
- **Upload time limit**: the whole body must arrive within 2 minutes (about
  90 KB/s for 10 MB), else `408`. A stalled upload would otherwise keep its
  disk reservation and could pause uploads for everyone.
- **No resizing**: the file is stored exactly as uploaded and never decoded,
  so no image parser runs on untrusted input. The share page shows the
  original and the browser scales it.
- **Files**: `storage/<public_id>.<ext>`. Older versions also wrote
  `storage/<public_id>.display.<ext>`; deletes still remove it.
- **Expiry**: `expires_at` stored in UTC. Requests for an expired-but-unswept
  image return HTTP 410; unknown ids return 404. A goroutine with a
  `time.Ticker` sweeps expired rows + files every `SWEEP_INTERVAL_SECONDS`
  and logs each deleted `public_id` to stdout. Panics inside a sweep pass are
  recovered and logged; the loop never dies.
- **Flash messages**: tiny one-shot cookie (`notice`/`alert`), read and
  cleared on the next page render.

## Routes

| Method | Path                    | Behavior                                        |
|--------|-------------------------|-------------------------------------------------|
| GET    | `/`                     | Upload form                                     |
| GET    | `/docs`                 | API documentation (human + agent readable)      |
| POST   | `/images`               | Upload; 303 to `/i/:id`, or JSON `201`           |
| POST   | `/images.json`          | Upload, always JSON                             |
| GET    | `/i/:id`                | Share page, or JSON metadata (see API below)    |
| GET    | `/i/:id.json`           | JSON metadata                                   |
| GET    | `/i/:id/raw`            | Original file inline                            |
| GET    | `/i/:id/display`        | original inline (kept for old links)            |
| POST   | `/i/:id/delete`         | Delete now, redirect to `/`                     |
| GET    | `/up`                   | Health check (200 "OK")                         |

## HTTP JSON API

For AI agents and automation. Content negotiation mirrors the original Rails
app: a request is treated as JSON when it sends `Accept: application/json`
**or** the URL ends in `.json`. Browser requests keep the HTML behaviour.

- **`POST /images`** — multipart `form-data`. File field is `file` (or the
  browser's `image[file]`). Expiry via `expiration`: `5m`, `15m`, `1h` or `5h`,
  default `5m`. Any other value, or one of
  the old fields `expires_in_minutes`, `minutes`, `expires_in_hours`, `hours`,
  returns `422` with a message that says what to send instead. Success → `201`
  `{public_id, show_url, download, expires_at}`; validation failure → `422`
  `{errors: [...]}`; over the per-IP hourly limit → `429` with `Retry-After`;
  server low on disk → `503`.
- **`GET /i/:id.json`** — `200` `{public_id, download, expires_at}`;
  `404` `{error: "Image not found"}`; `410` `{error: "Image has expired"}`.
- **`download`** is the direct image URL (`/i/:id/raw`); `expires_at` is
  UTC ISO-8601.

```bash
curl -X POST "http://localhost:3001/images" \
  -H "Accept: application/json" \
  -F "file=@image.png" -F "expiration=15m"
```

See `/docs` for the full, styled documentation.

## Memory notes

- Pure-Go SQLite driver with a single connection (`SetMaxOpenConns(1)`), WAL
  mode; the DB never holds image bytes, only metadata.
- Uploads stream disk-to-disk; the only image bytes held in memory are the
  512-byte sniff buffer and `io.Copy`'s 32 KB buffer.
- Static assets are small and embedded; served straight from the binary.

## Tests

```bash
export PATH=$PATH:/usr/local/go/bin
CGO_ENABLED=0 go test ./...
```

Tests use `httptest` against the real handler wired to a temp directory and
temp database; PNG fixtures are generated in-process with `image/png`.
Covered: form render, valid upload (record + both files on disk), magic-byte
rejection of disguised text files, missing file, oversized file, duration
fallback, share page, 404/410 rules, raw bytes + content type, delete,
sweeper pass, display serves the original unchanged, flash cookie,
static assets, `time_ago_in_words` helper.

