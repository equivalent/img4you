# syntax=docker/dockerfile:1
# check=error=true

# Production image, deployed with Kamal (config/deploy.yml). Build'n'run by hand:
# docker build -t img4you .
# docker run -d -p 80:80 -v img4you_data:/data --name img4you img4you

FROM docker.io/library/golang:1.27-trixie AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /img4you .

# Final stage for app image
FROM docker.io/library/debian:trixie-slim

RUN apt-get update -qq && \
    apt-get install --no-install-recommends -y ca-certificates && \
    rm -rf /var/lib/apt/lists /var/cache/apt/archives

# Run as a non-root user; /data holds the SQLite db and uploaded images
RUN groupadd --system --gid 1000 app && \
    useradd app --uid 1000 --gid 1000 --create-home --shell /bin/bash && \
    mkdir -p /data/db /data/storage && \
    chown -R app:app /data
USER 1000:1000

COPY --from=build /img4you /usr/local/bin/img4you

ENV PORT=80 \
    DB_PATH=/data/db/production.sqlite3 \
    STORAGE_DIR=/data/storage

EXPOSE 80
CMD ["img4you"]
