package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// jsonUploadRequest builds a multipart POST to path using fileField for the
// file part and extra form fields. When accept is true it sets the JSON Accept
// header. A nil file omits the file part entirely.
func jsonUploadRequest(t *testing.T, path, fileField string, file []byte, fields map[string]string, accept bool) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if file != nil {
		fw, err := mw.CreateFormFile(fileField, "test.png")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := fw.Write(file); err != nil {
			t.Fatalf("write form file: %v", err)
		}
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if accept {
		req.Header.Set("Accept", "application/json")
	}
	return req
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("expected JSON content type, got %q (body: %s)", ct, rec.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode JSON: %v (body: %s)", err, rec.Body.String())
	}
	return m
}

func serve(handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// approxMinutesFromNow checks that an ISO-8601 timestamp is roughly `minutes`
// from now, within 30 seconds, so 5 and 15 minutes are told apart.
func approxMinutesFromNow(t *testing.T, iso string, minutes int) {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		t.Fatalf("bad expires_at %q: %v", iso, err)
	}
	want := time.Now().UTC().Add(time.Duration(minutes) * time.Minute)
	if diff := ts.Sub(want); diff < -30*time.Second || diff > 30*time.Second {
		t.Errorf("expires_at %v not ~%d minutes from now", ts, minutes)
	}
}

// approxHoursFromNow checks that an ISO-8601 timestamp is roughly `hours` from now.
func approxHoursFromNow(t *testing.T, iso string, hours float64) {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", iso, err)
	}
	want := time.Now().UTC().Add(time.Duration(hours * float64(time.Hour)))
	if diff := ts.Sub(want); diff < -2*time.Minute || diff > 2*time.Minute {
		t.Errorf("expires_at %v not ~%.2fh from now", ts, hours)
	}
}

func TestUploadJSONViaAcceptHeader(t *testing.T) {
	_, handler := newTestApp(t)
	req := jsonUploadRequest(t, "/images", "file", pngBytes(t, 8, 8), nil, true)
	rec := serve(handler, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	m := decodeJSON(t, rec)
	for _, key := range []string{"public_id", "show_url", "download", "expires_at"} {
		if _, ok := m[key]; !ok {
			t.Errorf("JSON response missing %q (got %v)", key, m)
		}
	}
	pid, _ := m["public_id"].(string)
	if dl, _ := m["download"].(string); !strings.Contains(dl, "/i/"+pid+"/raw") {
		t.Errorf("download %q should point at raw endpoint for %s", m["download"], pid)
	}
	// Default expiry for the API is 5 minutes.
	approxMinutesFromNow(t, m["expires_at"].(string), 5)
}

func TestUploadJSONViaPathSuffix(t *testing.T) {
	_, handler := newTestApp(t)
	// No Accept header — the .json suffix alone must trigger JSON.
	req := jsonUploadRequest(t, "/images.json", "file", pngBytes(t, 8, 8), nil, false)
	rec := serve(handler, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	decodeJSON(t, rec)
}

func TestUploadJSONAcceptsNamespacedFileField(t *testing.T) {
	_, handler := newTestApp(t)
	req := jsonUploadRequest(t, "/images", "image[file]", pngBytes(t, 8, 8), nil, true)
	rec := serve(handler, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestUploadJSONExpirationValues(t *testing.T) {
	_, handler := newTestApp(t)
	for v, minutes := range map[string]int{"5m": 5, "15m": 15, "1h": 60} {
		req := jsonUploadRequest(t, "/images", "file", pngBytes(t, 8, 8), map[string]string{"expiration": v}, true)
		rec := serve(handler, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expiration=%s: expected 201, got %d (body: %s)", v, rec.Code, rec.Body.String())
		}
		m := decodeJSON(t, rec)
		approxMinutesFromNow(t, m["expires_at"].(string), minutes)
	}
}

func TestUploadJSONInvalidExpirationIsRejected(t *testing.T) {
	app, handler := newTestApp(t)
	for _, v := range []string{"5", "60", "2h", "6h", "0", "abc", "1H"} {
		req := jsonUploadRequest(t, "/images", "file", pngBytes(t, 8, 8), map[string]string{"expiration": v}, true)
		rec := serve(handler, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expiration=%s: expected 422, got %d (body: %s)", v, rec.Code, rec.Body.String())
		}
		errs, _ := decodeJSON(t, rec)["errors"].([]any)
		if len(errs) != 1 || !strings.Contains(errs[0].(string), "5m, 15m, 1h, 5h") {
			t.Errorf("expiration=%s: error should list the allowed values, got %v", v, errs)
		}
	}
	assertNoImagesStored(t, app)
}

func TestUploadJSONOldExpiryFieldsAreRejected(t *testing.T) {
	app, handler := newTestApp(t)
	for _, field := range []string{"expires_in_minutes", "minutes", "expires_in_hours", "hours"} {
		req := jsonUploadRequest(t, "/images", "file", pngBytes(t, 8, 8), map[string]string{field: "1"}, true)
		rec := serve(handler, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: expected 422, got %d (body: %s)", field, rec.Code, rec.Body.String())
		}
		errs, _ := decodeJSON(t, rec)["errors"].([]any)
		if len(errs) != 1 || !strings.Contains(errs[0].(string), `"`+field+`" field is no longer supported`) ||
			!strings.Contains(errs[0].(string), `Use "expiration"`) {
			t.Errorf("%s: unexpected error %v", field, errs)
		}
	}
	assertNoImagesStored(t, app)
}

func TestUploadJSONMissingFileReturnsJSONError(t *testing.T) {
	_, handler := newTestApp(t)
	req := jsonUploadRequest(t, "/images", "file", nil, nil, true)
	rec := serve(handler, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	m := decodeJSON(t, rec)
	if _, ok := m["errors"]; !ok {
		t.Errorf("expected errors key, got %v", m)
	}
}

func TestShowJSONViaSuffix(t *testing.T) {
	_, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 8, 8), "15")
	rec := serve(handler, httptest.NewRequest(http.MethodGet, "/i/"+id+".json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	m := decodeJSON(t, rec)
	if m["public_id"] != id {
		t.Errorf("expected public_id %s, got %v", id, m["public_id"])
	}
	for _, key := range []string{"download", "expires_at"} {
		if _, ok := m[key]; !ok {
			t.Errorf("metadata missing %q", key)
		}
	}
}

func TestShowJSONViaAcceptHeader(t *testing.T) {
	_, handler := newTestApp(t)
	id := uploadOK(t, handler, pngBytes(t, 8, 8), "15")
	req := httptest.NewRequest(http.MethodGet, "/i/"+id, nil)
	req.Header.Set("Accept", "application/json")
	rec := serve(handler, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if m := decodeJSON(t, rec); m["public_id"] != id {
		t.Errorf("expected public_id %s, got %v", id, m["public_id"])
	}
}

func TestShowJSONNotFound(t *testing.T) {
	_, handler := newTestApp(t)
	rec := serve(handler, httptest.NewRequest(http.MethodGet, "/i/00000000-0000-4000-8000-000000000000.json", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	if m := decodeJSON(t, rec); m["error"] == nil {
		t.Errorf("expected error key, got %v", m)
	}
}

func TestShowJSONExpired(t *testing.T) {
	app, handler := newTestApp(t)
	id := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	if err := app.store.Insert(id, "image/png", time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	rec := serve(handler, httptest.NewRequest(http.MethodGet, "/i/"+id+".json", nil))
	if rec.Code != http.StatusGone {
		t.Fatalf("expected 410, got %d", rec.Code)
	}
	if m := decodeJSON(t, rec); m["error"] == nil {
		t.Errorf("expected error key, got %v", m)
	}
}

func TestBrowserUploadStillRedirects(t *testing.T) {
	// A normal browser upload (no Accept: application/json) must keep the
	// existing HTML redirect behaviour.
	_, handler := newTestApp(t)
	rec := upload(t, handler, pngBytes(t, 8, 8), "test.png", "15")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 for browser upload, got %d", rec.Code)
	}
}

func TestDocsPageRenders(t *testing.T) {
	_, handler := newTestApp(t)
	rec := get(handler, "/docs")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"API", "POST", "/images", "expiration", "5m", "15m", "1h", "curl", "public_id"} {
		if !strings.Contains(body, want) {
			t.Errorf("docs page missing %q", want)
		}
	}
}

func TestFrontPageMentionsAPI(t *testing.T) {
	_, handler := newTestApp(t)
	body := get(handler, "/").Body.String()
	if !strings.Contains(body, "/docs") {
		t.Error("front page should link to /docs")
	}
	if !strings.Contains(strings.ToLower(body), "api") {
		t.Error("front page should mention the API")
	}
}

// assertNoImagesStored fails when an image file was written to storage.
func assertNoImagesStored(t *testing.T, app *App) {
	t.Helper()
	entries, err := os.ReadDir(app.storageDir)
	if err != nil {
		t.Fatalf("read storage dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no stored files, found %d", len(entries))
	}
}
