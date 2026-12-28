package main

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

//go:embed public
var publicFS embed.FS

const (
	maxUploadBytes = 10 << 20 // 10 MB
	// Extra headroom for multipart boundaries and the duration field.
	maxRequestBytes      = maxUploadBytes + 512*1024
	uploadTimeoutMessage = "Upload took too long, please try again"
)

// uploadReadTimeout is how long the whole upload body may take to arrive:
// 10 MB in 2 minutes needs about 90 KB/s. A variable so tests can shorten it.
var uploadReadTimeout = 2 * time.Minute

var allowedTypes = map[string]string{
	"image/jpeg": "jpg",
	"image/png":  "png",
	"image/webp": "webp",
}

var allowedDurations = map[string]time.Duration{
	"5":   5 * time.Minute,
	"15":  15 * time.Minute,
	"60":  60 * time.Minute,
	"300": 300 * time.Minute,
}

const defaultDuration = 5 * time.Minute

// maxImageLifetime is the longest an image can legitimately live. The reconciler treats any file younger than this as
// possibly-live and leaves it alone, so an in-flight upload is never reclaimed.
const maxImageLifetime = 300 * time.Minute

// App holds everything a request handler needs.
type App struct {
	store        *Store
	storageDir   string
	templates    map[string]*template.Template
	logger       *log.Logger
	assetVersion string
	limiter      *UploadLimiter // per-IP upload cap; nil disables it
	minFreeBytes uint64         // refuse uploads below this much free disk; 0 disables

	uploadsMu       sync.Mutex
	uploadsInFlight int // admitted uploads still being written, see checkUploadAllowed
}

// NewApp wires the store, storage directory and parsed templates together.
// The storage dir is made absolute so stored paths do not depend on the cwd.
func NewApp(store *Store, storageDir string, logger *log.Logger) (*App, error) {
	storageDir, err := filepath.Abs(storageDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(storageDir, 0o755); err != nil {
		return nil, err
	}
	templates := make(map[string]*template.Template)
	for _, page := range []string{"new", "show", "not_found", "expired", "docs"} {
		t, err := template.ParseFS(templateFS,
			"templates/layout.tmpl", "templates/_header.tmpl", "templates/"+page+".tmpl")
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", page, err)
		}
		templates[page] = t
	}
	// assetVersion busts the CDN/browser cache for /css/app.css on every
	// deploy: Kamal sets KAMAL_VERSION to the git sha. Falls back to the
	// process start time so local runs pick up edits too.
	assetVersion := os.Getenv("KAMAL_VERSION")
	if assetVersion == "" {
		assetVersion = fmt.Sprintf("%d", time.Now().Unix())
	}
	return &App{
		store:        store,
		storageDir:   storageDir,
		templates:    templates,
		logger:       logger,
		assetVersion: assetVersion,
	}, nil
}

// Handler returns the fully routed http.Handler for the app.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.handleNew)
	mux.HandleFunc("GET /docs", a.handleDocs)
	mux.HandleFunc("POST /images", a.handleCreate)
	mux.HandleFunc("POST /images.json", a.handleCreate)
	mux.HandleFunc("GET /i/{id}", a.handleShow)
	mux.HandleFunc("GET /i/{id}/raw", a.handleRaw)
	mux.HandleFunc("GET /i/{id}/display", a.handleDisplay)
	mux.HandleFunc("POST /i/{id}/delete", a.handleDelete)
	mux.HandleFunc("GET /up", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "OK")
	})
	mux.HandleFunc("GET /", a.handleStatic)
	return mux
}

// handleStatic serves the embedded public/ assets with cache headers, and
// renders the styled 404 page for anything else.
func (a *App) handleStatic(w http.ResponseWriter, r *http.Request) {
	sub, _ := fs.Sub(publicFS, "public")
	name := r.URL.Path[1:] // strip leading slash
	if f, err := sub.Open(name); err == nil {
		f.Close()
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.FileServerFS(sub).ServeHTTP(w, r)
		return
	}
	a.renderNotFound(w, r)
}

// originalPath returns the on-disk path of the original upload.
func (a *App) originalPath(img Image) string {
	return filepath.Join(a.storageDir, img.PublicID+"."+extFor(img.ContentType))
}

// displayPath returns where older versions kept a resized display copy.
// Uploads no longer make one; removeFiles still deletes it so images stored
// before that change leave nothing behind.
func (a *App) displayPath(img Image) string {
	return filepath.Join(a.storageDir, img.PublicID+".display."+extFor(img.ContentType))
}

func extFor(contentType string) string {
	if ext, ok := allowedTypes[contentType]; ok {
		return ext
	}
	return "bin"
}

// removeFiles deletes both stored files for an image, logging unexpected errors.
func (a *App) removeFiles(img Image) {
	for _, path := range []string{a.originalPath(img), a.displayPath(img)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			a.logger.Printf("failed to remove %s: %v", path, err)
		}
	}
}
