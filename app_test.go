package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var publicIDRe = regexp.MustCompile(`^/i/([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12})$`)

func newTestApp(t *testing.T) (*App, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "db", "test.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	app, err := NewApp(store, filepath.Join(dir, "storage"), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	return app, app.Handler()
}

// pngBytes encodes a w x h PNG entirely in memory.
func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// uploadRequest builds a multipart POST /images request. A nil file means
// "no file field at all".
func uploadRequest(t *testing.T, file []byte, filename, duration string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if file != nil {
		fw, err := mw.CreateFormFile("image[file]", filename)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := fw.Write(file); err != nil {
			t.Fatalf("write form file: %v", err)
		}
	}
	if duration != "" {
		if err := mw.WriteField("image[duration]", duration); err != nil {
			t.Fatalf("write duration: %v", err)
		}
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/images", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// upload posts a file and returns the recorded response.
func upload(t *testing.T, handler http.Handler, file []byte, filename, duration string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, uploadRequest(t, file, filename, duration))
	return rec
}

// uploadOK uploads a file and returns the new image's public id.
func uploadOK(t *testing.T, handler http.Handler, file []byte, duration string) string {
	t.Helper()
	rec := upload(t, handler, file, "test.png", duration)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("upload: expected 303, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	m := publicIDRe.FindStringSubmatch(rec.Header().Get("Location"))
	if m == nil {
		t.Fatalf("upload: bad redirect location %q", rec.Header().Get("Location"))
	}
	return m[1]
}

func get(handler http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestRootRendersUploadForm(t *testing.T) {
	_, handler := newTestApp(t)
	rec := get(handler, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Choose an image", `action="/images"`, "Upload an image, get an expiring link for AI agents"} {
		if !strings.Contains(body, want) {
			t.Errorf("form page missing %q", want)
		}
	}
}

func TestHealthCheck(t *testing.T) {
	_, handler := newTestApp(t)
	rec := get(handler, "/up")
	if rec.Code != http.StatusOK || rec.Body.String() != "OK" {
		t.Fatalf("expected 200 OK, got %d %q", rec.Code, rec.Body.String())
	}
}

func TestUploadValidPNG(t *testing.T) {
	app, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 10, 10), "15")

	img, err := app.store.Get(id)
	if err != nil {
		t.Fatalf("record not found after upload: %v", err)
	}
	if img.ContentType != "image/png" {
		t.Errorf("expected image/png, got %s", img.ContentType)
	}
	wantExpiry := time.Now().UTC().Add(15 * time.Minute)
	if diff := img.ExpiresAt.Sub(wantExpiry); diff < -time.Minute || diff > time.Minute {
		t.Errorf("expires_at %v not ~15 minutes from now", img.ExpiresAt)
	}
	if _, err := os.Stat(app.originalPath(img)); err != nil {
		t.Errorf("expected file on disk: %v", err)
	}
	if _, err := os.Stat(app.displayPath(img)); !os.IsNotExist(err) {
		t.Errorf("expected no display copy, got err=%v", err)
	}
}

func TestUploadRejectsDisguisedTextFile(t *testing.T) {
	_, handler := newTestApp(t)
	rec := upload(t, handler, []byte("hello, definitely not an image"), "sneaky.png", "5")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "File must be a JPEG, PNG, or WebP image") {
		t.Error("expected content-type error message in body")
	}
}

func TestUploadRejectsMissingFile(t *testing.T) {
	_, handler := newTestApp(t)
	rec := upload(t, handler, nil, "", "5")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "File must be attached") {
		t.Error("expected missing-file error message in body")
	}
}

func TestUploadRejectsOversizedFile(t *testing.T) {
	_, handler := newTestApp(t)
	// Valid PNG magic bytes followed by >10MB of padding.
	big := append(pngBytes(t, 1, 1), make([]byte, maxUploadBytes+1)...)
	rec := upload(t, handler, big, "big.png", "5")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "File is too large (max 10MB)") {
		t.Error("expected size error message in body")
	}
}

func TestDisallowedDurationFallsBackToFiveMinutes(t *testing.T) {
	app, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 4, 4), "999")

	img, err := app.store.Get(id)
	if err != nil {
		t.Fatalf("record not found: %v", err)
	}
	wantExpiry := time.Now().UTC().Add(5 * time.Minute)
	if diff := img.ExpiresAt.Sub(wantExpiry); diff < -time.Minute || diff > time.Minute {
		t.Errorf("expires_at %v: expected fallback to 5 minutes", img.ExpiresAt)
	}
}

func TestShowLiveImage(t *testing.T) {
	_, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 4, 4), "15")

	rec := get(handler, "/i/"+id)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{id, "/i/" + id + "/display", "/i/" + id + "/raw", "Expires in <strong>15 minutes</strong>"} {
		if !strings.Contains(body, want) {
			t.Errorf("share page missing %q", want)
		}
	}
}

func TestShowExpiredReturns410(t *testing.T) {
	app, handler := newTestApp(t)
	id := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	if err := app.store.Insert(id, "image/png", time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if rec := get(handler, "/i/"+id); rec.Code != http.StatusGone {
		t.Errorf("show: expected 410, got %d", rec.Code)
	} else if !strings.Contains(rec.Body.String(), "Image Expired") {
		t.Error("expected expired page body")
	}
	if rec := get(handler, "/i/"+id+"/raw"); rec.Code != http.StatusGone {
		t.Errorf("raw: expected 410, got %d", rec.Code)
	}
	if rec := get(handler, "/i/"+id+"/display"); rec.Code != http.StatusGone {
		t.Errorf("display: expected 410, got %d", rec.Code)
	}
}

func TestUnknownImageReturns404(t *testing.T) {
	_, handler := newTestApp(t)
	if rec := get(handler, "/i/00000000-0000-4000-8000-000000000000"); rec.Code != http.StatusNotFound {
		t.Errorf("show: expected 404, got %d", rec.Code)
	} else if !strings.Contains(rec.Body.String(), "Image Not Found") {
		t.Error("expected not-found page body")
	}
	if rec := get(handler, "/i/00000000-0000-4000-8000-000000000000/raw"); rec.Code != http.StatusNotFound {
		t.Errorf("raw: expected 404, got %d", rec.Code)
	}
}

func TestRawServesOriginalBytes(t *testing.T) {
	_, handler := newTestApp(t)
	original := pngBytes(t, 8, 8)
	id := uploadOK(t, handler, original, "5")

	rec := get(handler, "/i/"+id+"/raw")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("expected Content-Type image/png, got %q", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), original) {
		t.Error("raw bytes do not match uploaded original")
	}
}

func TestDeleteRemovesRowAndFiles(t *testing.T) {
	app, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 4, 4), "5")
	img, err := app.store.Get(id)
	if err != nil {
		t.Fatalf("record not found: %v", err)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/i/"+id+"/delete", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("expected 303 redirect to /, got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, err := app.store.Get(id); err != ErrNotFound {
		t.Errorf("expected row gone, got err=%v", err)
	}
	for _, path := range []string{app.originalPath(img), app.displayPath(img)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("expected file removed: %s", path)
		}
	}
}

func TestSweeperRemovesExpiredImages(t *testing.T) {
	app, handler := newTestApp(t)

	expiredID := uploadOK(t, handler, pngBytes(t, 4, 4), "5")
	liveID := uploadOK(t, handler, pngBytes(t, 4, 4), "60")

	// Force the first image into the past directly in the DB.
	if _, err := app.store.db.Exec(`UPDATE images SET expires_at = ? WHERE public_id = ?`,
		time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano), expiredID); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	expired, _ := app.store.Get(expiredID)

	NewSweeper(app, log.New(io.Discard, "", 0)).RunOnce(time.Now().UTC())

	if _, err := app.store.Get(expiredID); err != ErrNotFound {
		t.Errorf("expected expired row swept, got err=%v", err)
	}
	for _, path := range []string{app.originalPath(expired), app.displayPath(expired)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("expected swept file removed: %s", path)
		}
	}
	if _, err := app.store.Get(liveID); err != nil {
		t.Errorf("live image should survive the sweep: %v", err)
	}
}

func TestReconcilerReclaimsOrphanFilesOnly(t *testing.T) {
	app, handler := newTestApp(t)

	// A live image with a real row: its files must survive.
	liveID := uploadOK(t, handler, pngBytes(t, 4, 4), "60")
	live, _ := app.store.Get(liveID)

	// An old orphan: file on disk, no row, older than the max lifetime.
	oldOrphan := filepath.Join(app.storageDir, "11111111-1111-4111-8111-111111111111.png")
	if err := os.WriteFile(oldOrphan, pngBytes(t, 2, 2), 0o644); err != nil {
		t.Fatalf("write old orphan: %v", err)
	}
	stale := time.Now().Add(-maxImageLifetime - time.Hour)
	if err := os.Chtimes(oldOrphan, stale, stale); err != nil {
		t.Fatalf("backdate old orphan: %v", err)
	}

	// A fresh orphan: no row, but young enough to be an in-flight upload.
	freshOrphan := filepath.Join(app.storageDir, "22222222-2222-4222-8222-222222222222.png")
	if err := os.WriteFile(freshOrphan, pngBytes(t, 2, 2), 0o644); err != nil {
		t.Fatalf("write fresh orphan: %v", err)
	}

	NewReconciler(app, log.New(io.Discard, "", 0)).RunOnce(time.Now().UTC())

	if _, err := os.Stat(oldOrphan); !os.IsNotExist(err) {
		t.Errorf("expected old orphan reclaimed, got err=%v", err)
	}
	if _, err := os.Stat(freshOrphan); err != nil {
		t.Errorf("fresh orphan should be left alone: %v", err)
	}
	if _, err := os.Stat(app.originalPath(live)); err != nil {
		t.Errorf("live image file should survive reconcile: %v", err)
	}
}

func TestDisplayServesOriginalUnchanged(t *testing.T) {
	_, handler := newTestApp(t)
	original := pngBytes(t, 2000, 50)
	id := uploadOK(t, handler, original, "5")

	rec := get(handler, "/i/"+id+"/display")
	if rec.Code != http.StatusOK {
		t.Fatalf("display: expected 200, got %d", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), original) {
		t.Errorf("display should serve the uploaded bytes unchanged")
	}
}

func TestUploadSetsFlashAndShowDisplaysIt(t *testing.T) {
	_, handler := newTestApp(t)
	rec := upload(t, handler, pngBytes(t, 4, 4), "test.png", "5")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", rec.Code)
	}
	var flash *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == flashCookie {
			flash = c
		}
	}
	if flash == nil {
		t.Fatal("expected flash cookie on upload redirect")
	}

	req := httptest.NewRequest(http.MethodGet, rec.Header().Get("Location"), nil)
	req.AddCookie(flash)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if !strings.Contains(rec2.Body.String(), "Image uploaded successfully!") {
		t.Error("expected flash notice on share page")
	}
}

func TestStaticAssetsServed(t *testing.T) {
	_, handler := newTestApp(t)
	for _, path := range []string{"/css/app.css", "/js/application.js", "/favicon.ico", "/robots.txt"} {
		rec := get(handler, path)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: expected 200, got %d", path, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age") {
			t.Errorf("GET %s: expected cache headers, got %q", path, cc)
		}
	}
}

func TestTimeInWords(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{20 * time.Second, "less than a minute"},
		{time.Minute, "1 minute"},
		{5 * time.Minute, "5 minutes"},
		{15 * time.Minute, "15 minutes"},
		{60 * time.Minute, "about 1 hour"},
		{300 * time.Minute, "about 5 hours"},
		{25 * time.Hour, "1 day"},
		{72 * time.Hour, "3 days"},
	}
	for _, c := range cases {
		if got := timeInWords(c.d); got != c.want {
			t.Errorf("timeInWords(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestShowEscapesNothingUnexpected(t *testing.T) {
	// Sanity check that a request for a hostile id renders the 404 page
	// without reflecting the raw input.
	_, handler := newTestApp(t)
	rec := get(handler, "/i/"+"%3Cscript%3Ealert(1)%3C%2Fscript%3E")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<script>alert(1)</script>") {
		t.Error("hostile id reflected unescaped")
	}
}

func TestExpiresAtStoredUTC(t *testing.T) {
	app, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 4, 4), "5")
	img, err := app.store.Get(id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if img.ExpiresAt.Location() != time.UTC {
		t.Errorf("expires_at not UTC: %v", img.ExpiresAt)
	}
}

func TestFiveHourDuration(t *testing.T) {
	app, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 4, 4), "300")

	img, err := app.store.Get(id)
	if err != nil {
		t.Fatalf("record not found: %v", err)
	}
	if d := time.Until(img.ExpiresAt); d < 299*time.Minute || d > 300*time.Minute {
		t.Errorf("expires_at %v: want about 5 hours from now", img.ExpiresAt)
	}
}

func TestFormPreselectsFiveMinutes(t *testing.T) {
	_, handler := newTestApp(t)
	rec := serve(handler, httptest.NewRequest(http.MethodGet, "/", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `value="5" class="sr-only" checked`) {
		t.Error("expected 5 minutes to be preselected")
	}
	if strings.Count(body, " checked") != 1 {
		t.Errorf("expected exactly one preselected duration, got %d", strings.Count(body, " checked"))
	}
}

func TestFormOffersFiveHours(t *testing.T) {
	_, handler := newTestApp(t)
	rec := serve(handler, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), `value="300" class="sr-only">`) {
		t.Error("expected an enabled 5 hour option")
	}
}
