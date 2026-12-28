package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

type pageData struct {
	Title          string
	Tagline        string
	FlashNotice    string
	FlashAlert     string
	Error          string
	PublicID       string
	RawURL         string
	DisplayURL     string
	ExpiresInWords string
	BaseURL        string
	AssetVersion   string

	// SEO / social sharing metadata; render() fills in site-wide defaults
	// for any field left empty.
	MetaDescription string
	OGTitle         string
	OGType          string
	OGImageAlt      string
	CanonicalURL    string
	JSONLD          template.JS
}

const (
	siteName           = "Img4.you"
	defaultDescription = "Upload images for AI agents, LLM tools, and automation workflows. " +
		"No login required. Expiring links and JSON metadata included."
	defaultOGImageAlt = "Img4.you - AI-friendly image upload with expiring links"
)

// errorMode selects how lookup renders not-found / expired responses.
type errorMode int

const (
	errHTML  errorMode = iota // styled HTML pages (share page)
	errPlain                  // plain-text errors (raw/display binary endpoints)
	errJSON                   // JSON error bodies (API)
)

func (a *App) render(w http.ResponseWriter, r *http.Request, status int, page string, data pageData) {
	data.AssetVersion = a.assetVersion
	if data.BaseURL == "" {
		data.BaseURL = absURL(r, "")
	}
	if data.CanonicalURL == "" {
		data.CanonicalURL = absURL(r, r.URL.Path)
	}
	if data.MetaDescription == "" {
		data.MetaDescription = defaultDescription
	}
	if data.OGTitle == "" {
		data.OGTitle = siteName
	}
	if data.OGType == "" {
		data.OGType = "website"
	}
	if data.OGImageAlt == "" {
		data.OGImageAlt = defaultOGImageAlt
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := a.templates[page].ExecuteTemplate(w, "layout", data); err != nil {
		a.logger.Printf("render %s: %v", page, err)
	}
}

func (a *App) renderNotFound(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusNotFound, "not_found", pageData{Title: "Image Not Found - Img4.you"})
}

func (a *App) renderExpired(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusGone, "expired", pageData{Title: "Image Expired - Img4.you"})
}

// jsonLD marshals schema.org structured data for a <script type="application/ld+json"> block.
func jsonLD(v any) template.JS {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return template.JS(b)
}

func websiteJSONLD(baseURL string) template.JS {
	return jsonLD(map[string]any{
		"@context":            "https://schema.org",
		"@type":               "WebApplication",
		"name":                siteName,
		"description":         defaultDescription,
		"url":                 baseURL + "/",
		"applicationCategory": "MultimediaApplication",
		"operatingSystem":     "Any",
		"offers": map[string]any{
			"@type":         "Offer",
			"price":         "0",
			"priceCurrency": "USD",
		},
		"featureList": []string{
			"Temporary image hosting",
			"No account required",
			"No tracking",
			"Automatic deletion",
			"Agent-friendly JSON metadata",
		},
	})
}

// imageShareJSONLD deliberately references only the share page URL, never the
// direct image URL, so structured data can't leak the uploaded content.
func imageShareJSONLD(shareURL string) template.JS {
	return jsonLD(map[string]any{
		"@context":    "https://schema.org",
		"@type":       "WebPage",
		"name":        "Shared Image on " + siteName,
		"description": "View this temporarily shared image on Img4.you - fast, private image sharing.",
		"url":         shareURL,
		"isPartOf": map[string]any{
			"@type": "WebApplication",
			"name":  siteName,
		},
	})
}

const uploadTagline = "Upload an image, get an expiring link for AI agents"

// handleNew renders the upload form.
func (a *App) handleNew(w http.ResponseWriter, r *http.Request) {
	notice, alert := takeFlash(w, r)
	a.render(w, r, http.StatusOK, "new", pageData{
		Title:       "Upload Images for AI Agents (No Login) - Img4.you",
		Tagline:     uploadTagline,
		FlashNotice: notice,
		FlashAlert:  alert,
		JSONLD:      websiteJSONLD(absURL(r, "")),
	})
}

func (a *App) renderUploadError(w http.ResponseWriter, r *http.Request, status int, message string) {
	a.render(w, r, status, "new", pageData{
		Title:   "Upload Images for AI Agents (No Login) - Img4.you",
		Tagline: uploadTagline,
		Error:   message,
	})
}

// uploadError reports a failed upload as JSON (422 with an errors array) for
// API clients, or the styled HTML form for browsers.
func (a *App) uploadError(w http.ResponseWriter, r *http.Request, jsonMode bool, message string) {
	a.uploadErrorStatus(w, r, jsonMode, http.StatusUnprocessableEntity, message)
}

// uploadErrorStatus is uploadError with a chosen HTTP status, for refusals
// that are not the client's file's fault (rate limit, low disk).
func (a *App) uploadErrorStatus(w http.ResponseWriter, r *http.Request, jsonMode bool, status int, message string) {
	if jsonMode {
		writeJSON(w, status, map[string]any{"errors": []string{message}})
		return
	}
	a.renderUploadError(w, r, status, message)
}

// inFlightUploadBytes is how much disk one admitted upload may still use:
// the multipart temp file plus the stored copy, each up to the request cap.
const inFlightUploadBytes = 2 * maxRequestBytes

// checkUploadAllowed applies the per-IP rate limit and the free disk floor
// before the request body is read, so a refused upload never touches the
// disk. It writes the refusal and returns false when the upload must stop.
// When it returns true the caller must call a.finishUpload when done.
//
// The floor counts uploads that were admitted but are still being written as
// already using their full size, so a burst of parallel uploads cannot all
// pass the check at once and go below the floor together.
func (a *App) checkUploadAllowed(w http.ResponseWriter, r *http.Request, jsonMode bool) bool {
	if ok, retryAfter := a.limiter.Allow(clientIP(r)); !ok {
		secs := int(retryAfter.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		a.uploadErrorStatus(w, r, jsonMode, http.StatusTooManyRequests,
			fmt.Sprintf("Too many uploads, try again in %d minutes", (secs+59)/60))
		return false
	}
	if a.minFreeBytes > 0 {
		a.uploadsMu.Lock()
		free, err := diskFreeBytes(a.storageDir)
		// Room is needed for every upload in progress plus this new one.
		reserved := uint64(a.uploadsInFlight+1) * inFlightUploadBytes
		if err != nil {
			a.logger.Printf("disk free check: %v", err)
		} else if free < a.minFreeBytes+reserved {
			a.uploadsMu.Unlock()
			a.logger.Printf("refusing upload: only %d MB free on disk, %d uploads in progress", free>>20, a.uploadsInFlight)
			a.uploadErrorStatus(w, r, jsonMode, http.StatusServiceUnavailable,
				"Uploads are paused for a while, please try again later")
			return false
		}
		a.uploadsInFlight++
		a.uploadsMu.Unlock()
	}
	return true
}

// finishUpload releases the disk space checkUploadAllowed set aside.
func (a *App) finishUpload() {
	if a.minFreeBytes == 0 {
		return
	}
	a.uploadsMu.Lock()
	a.uploadsInFlight--
	a.uploadsMu.Unlock()
}

// serverError reports an unexpected failure as JSON or plain text.
func (a *App) serverError(w http.ResponseWriter, jsonMode bool) {
	if jsonMode {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Internal Server Error"})
		return
	}
	http.Error(w, "Internal Server Error", http.StatusInternalServerError)
}

// uploadDuration picks the expiry: the "expiration" field for the JSON API,
// the fixed browser choices (minutes) otherwise. A non-empty message means
// the API request asked for an expiry it may not have.
func (a *App) uploadDuration(r *http.Request, jsonMode bool) (time.Duration, string) {
	if jsonMode {
		return apiDuration(r)
	}
	if d, ok := allowedDurations[r.FormValue("image[duration]")]; ok {
		return d, ""
	}
	return defaultDuration, ""
}

// handleDocs renders the human- and agent-readable API documentation page.
func (a *App) handleDocs(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, "docs", pageData{
		Title:   "API Documentation - Img4.you",
		Tagline: "HTTP API for AI agents and automation",
		BaseURL: absURL(r, ""),
	})
}

// handleCreate accepts the multipart upload, validates it by magic bytes,
// stores the file as uploaded and records the row. Uploads are never decoded
// or resized: no image parser ever runs on a stranger's file.
func (a *App) handleCreate(w http.ResponseWriter, r *http.Request) {
	jsonMode := acceptsJSON(r) || strings.HasSuffix(r.URL.Path, ".json")

	if !a.checkUploadAllowed(w, r, jsonMode) {
		return
	}
	defer a.finishUpload()

	// A slow upload holds its disk reservation, so many slow ones could
	// pause uploads for everyone. Give each one a fixed time to arrive.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadReadTimeout)); err != nil {
		a.logger.Printf("set upload read deadline: %v", err)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	// 1 MB in memory; anything bigger spills to temp files on disk.
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			a.uploadError(w, r, jsonMode, "File is too large (max 10MB)")
			return
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			a.uploadErrorStatus(w, r, jsonMode, http.StatusRequestTimeout, uploadTimeoutMessage)
			return
		}
		a.uploadError(w, r, jsonMode, "File must be attached")
		return
	}
	defer r.MultipartForm.RemoveAll()

	duration, durationErr := a.uploadDuration(r, jsonMode)
	if durationErr != "" {
		a.uploadError(w, r, jsonMode, durationErr)
		return
	}

	// Accept the flat "file" field (for API clients) as well as the browser
	// form's namespaced "image[file]".
	file, header, err := formFile(r, "image[file]", "file")
	if err != nil || header.Filename == "" {
		a.uploadError(w, r, jsonMode, "File must be attached")
		return
	}
	defer file.Close()

	if header.Size > maxUploadBytes {
		a.uploadError(w, r, jsonMode, "File is too large (max 10MB)")
		return
	}

	// Detect the real content type from the first bytes, ignoring the
	// client-supplied Content-Type header entirely.
	sniff := make([]byte, 512)
	n, err := io.ReadFull(file, sniff)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		a.uploadError(w, r, jsonMode, "File must be attached")
		return
	}
	contentType := http.DetectContentType(sniff[:n])
	if _, ok := allowedTypes[contentType]; !ok {
		a.uploadError(w, r, jsonMode, "File must be a JPEG, PNG, or WebP image")
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		a.logger.Printf("seek upload: %v", err)
		a.serverError(w, jsonMode)
		return
	}

	img := Image{
		PublicID:    uuid.NewString(),
		ContentType: contentType,
		ExpiresAt:   time.Now().UTC().Add(duration),
	}

	dst, err := os.Create(a.originalPath(img))
	if err != nil {
		a.logger.Printf("create original: %v", err)
		a.serverError(w, jsonMode)
		return
	}
	_, copyErr := io.Copy(dst, file)
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		a.logger.Printf("write original: copy=%v close=%v", copyErr, closeErr)
		a.removeFiles(img)
		a.serverError(w, jsonMode)
		return
	}

	if err := a.store.Insert(img.PublicID, img.ContentType, img.ExpiresAt); err != nil {
		a.logger.Printf("insert image: %v", err)
		a.removeFiles(img)
		a.serverError(w, jsonMode)
		return
	}

	if jsonMode {
		writeJSON(w, http.StatusCreated, map[string]any{
			"public_id":  img.PublicID,
			"show_url":   absURL(r, "/i/"+img.PublicID),
			"download":   absURL(r, "/i/"+img.PublicID+"/raw"),
			"expires_at": iso8601(img.ExpiresAt),
		})
		return
	}

	setFlash(w, "notice", "Image uploaded successfully!")
	http.Redirect(w, r, "/i/"+img.PublicID, http.StatusSeeOther)
}

// lookup fetches a live image or writes the appropriate 404/410 response in
// the style selected by mode (HTML page, plain text, or JSON).
func (a *App) lookup(w http.ResponseWriter, r *http.Request, id string, mode errorMode) (Image, bool) {
	img, err := a.store.Get(id)
	if errors.Is(err, ErrNotFound) {
		a.lookupError(w, r, mode, http.StatusNotFound, "Image not found")
		return Image{}, false
	}
	if err != nil {
		a.logger.Printf("lookup image: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return Image{}, false
	}
	if img.Expired(time.Now().UTC()) {
		a.lookupError(w, r, mode, http.StatusGone, "Image has expired")
		return Image{}, false
	}
	return img, true
}

// lookupError writes a not-found (404) or expired (410) response for the mode.
func (a *App) lookupError(w http.ResponseWriter, r *http.Request, mode errorMode, status int, msg string) {
	switch mode {
	case errHTML:
		if status == http.StatusGone {
			a.renderExpired(w, r)
		} else {
			a.renderNotFound(w, r)
		}
	case errJSON:
		writeJSON(w, status, map[string]any{"error": msg})
	default: // errPlain
		http.Error(w, http.StatusText(status), status)
	}
}

// handleShow renders the share page, or JSON metadata when the client asks for
// it via an Accept header or a ".json" URL suffix.
func (a *App) handleShow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	jsonMode := acceptsJSON(r)
	if trimmed, ok := strings.CutSuffix(id, ".json"); ok {
		id = trimmed
		jsonMode = true
	}
	if jsonMode {
		a.showJSON(w, r, id)
		return
	}

	img, ok := a.lookup(w, r, id, errHTML)
	if !ok {
		return
	}
	notice, alert := takeFlash(w, r)
	words := timeInWords(time.Until(img.ExpiresAt))
	// PRIVACY: social previews use the site branding image, never the
	// uploaded content — a share link must not leak the image to link
	// unfurlers and their caches.
	a.render(w, r, http.StatusOK, "show", pageData{
		Title:           "Shared Image - Img4.you",
		Tagline:         "Shared image · expires in " + words,
		FlashNotice:     notice,
		FlashAlert:      alert,
		PublicID:        img.PublicID,
		RawURL:          absURL(r, "/i/"+img.PublicID+"/raw"),
		DisplayURL:      "/i/" + img.PublicID + "/display",
		ExpiresInWords:  words,
		OGTitle:         "Shared Image on " + siteName,
		MetaDescription: "View this temporarily shared image on Img4.you - fast, private image sharing.",
		OGType:          "article",
		OGImageAlt:      "Img4.you - Fast, private image sharing",
		JSONLD:          imageShareJSONLD(absURL(r, "/i/"+img.PublicID)),
	})
}

// showJSON returns metadata for a live image: {public_id, download, expires_at}.
func (a *App) showJSON(w http.ResponseWriter, r *http.Request, id string) {
	img, ok := a.lookup(w, r, id, errJSON)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"public_id":  img.PublicID,
		"download":   absURL(r, "/i/"+img.PublicID+"/raw"),
		"expires_at": iso8601(img.ExpiresAt),
	})
}

// handleRaw serves the original file inline.
func (a *App) handleRaw(w http.ResponseWriter, r *http.Request) {
	img, ok := a.lookup(w, r, r.PathValue("id"), errPlain)
	if !ok {
		return
	}
	a.serveImageFile(w, r, img, a.originalPath(img))
}

// handleDisplay serves the original inline. It used to serve a resized copy;
// the route stays so links to it keep working.
func (a *App) handleDisplay(w http.ResponseWriter, r *http.Request) {
	a.handleRaw(w, r)
}

func (a *App) serveImageFile(w http.ResponseWriter, r *http.Request, img Image, path string) {
	if _, err := os.Stat(path); err != nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", img.ContentType)
	w.Header().Set("Content-Disposition", "inline")
	http.ServeFile(w, r, path)
}

// handleDelete removes the image row and files, then redirects home.
func (a *App) handleDelete(w http.ResponseWriter, r *http.Request) {
	img, err := a.store.Get(r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		a.renderNotFound(w, r)
		return
	}
	if err != nil {
		a.logger.Printf("lookup image: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if err := a.store.Delete(img.PublicID); err != nil {
		a.logger.Printf("delete image: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	a.removeFiles(img)
	setFlash(w, "notice", "Image deleted successfully.")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
