package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUploadLimiterSlidingWindow(t *testing.T) {
	l := NewUploadLimiter(2, time.Hour)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("1.2.3.4"); !ok {
			t.Fatalf("attempt %d: expected allowed", i+1)
		}
	}
	ok, retry := l.Allow("1.2.3.4")
	if ok {
		t.Fatal("third attempt: expected refused")
	}
	if retry != time.Hour {
		t.Fatalf("retry after: expected 1h, got %v", retry)
	}
	if ok, _ := l.Allow("5.6.7.8"); !ok {
		t.Fatal("other IP: expected allowed")
	}

	now = now.Add(time.Hour + time.Second)
	if ok, _ := l.Allow("1.2.3.4"); !ok {
		t.Fatal("after the window: expected allowed again")
	}
}

func TestNilUploadLimiterAllowsAll(t *testing.T) {
	if ok, _ := NewUploadLimiter(0, time.Hour).Allow("1.2.3.4"); !ok {
		t.Fatal("expected a disabled limiter to allow")
	}
}

func TestUploadRateLimited(t *testing.T) {
	app, handler := newTestApp(t)
	app.limiter = NewUploadLimiter(1, time.Hour)
	png := pngBytes(t, 4, 4)

	uploadOK(t, handler, png, "5")
	rec := upload(t, handler, png, "test.png", "5")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected a Retry-After header")
	}
	if !strings.Contains(rec.Body.String(), "Too many uploads") {
		t.Fatalf("expected the rate limit message, got: %s", rec.Body.String())
	}
}

func TestUploadRefusedWhenDiskLow(t *testing.T) {
	app, handler := newTestApp(t)
	app.minFreeBytes = 2 << 30
	orig := diskFreeBytes
	t.Cleanup(func() { diskFreeBytes = orig })
	diskFreeBytes = func(string) (uint64, error) { return 1 << 30, nil }

	rec := upload(t, handler, pngBytes(t, 4, 4), "test.png", "5")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}

	diskFreeBytes = func(string) (uint64, error) { return 3 << 30, nil }
	uploadOK(t, handler, pngBytes(t, 4, 4), "5")
}

func TestDiskFreeBytesReadsRealDisk(t *testing.T) {
	free, err := diskFreeBytes(t.TempDir())
	if err != nil || free == 0 {
		t.Fatalf("expected free space, got %d (err %v)", free, err)
	}
}

func TestDiskFloorCountsUploadsInProgress(t *testing.T) {
	app, _ := newTestApp(t)
	app.minFreeBytes = 100 << 20
	orig := diskFreeBytes
	t.Cleanup(func() { diskFreeBytes = orig })
	// Room for the floor plus exactly 2 uploads in progress.
	diskFreeBytes = func(string) (uint64, error) { return app.minFreeBytes + 2*inFlightUploadBytes, nil }

	try := func() bool {
		rec := httptest.NewRecorder()
		return app.checkUploadAllowed(rec, httptest.NewRequest(http.MethodPost, "/images", nil), true)
	}
	if !try() || !try() {
		t.Fatal("first 2 uploads should be admitted")
	}
	if try() {
		t.Fatal("third upload in progress should be refused")
	}
	app.finishUpload()
	if !try() {
		t.Fatal("after one finished, a new upload should be admitted")
	}
}
