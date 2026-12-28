package main

import (
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// apiDefaultDuration is the JSON API's expiry when no "expiration" is sent.
const apiDefaultDuration = 5 * time.Minute

// apiExpirations are the only values the API's "expiration" field accepts.
var apiExpirations = map[string]time.Duration{
	"5m":  5 * time.Minute,
	"15m": 15 * time.Minute,
	"1h":  time.Hour,
	"5h":  5 * time.Hour,
}

// apiOldExpiryFields are the expiry fields the API used to take. They now
// fail with a message that points to "expiration", so callers notice the change.
var apiOldExpiryFields = []string{"expires_in_minutes", "minutes", "expires_in_hours", "hours"}

const apiExpirationHelp = `Allowed values for "expiration": 5m, 15m, 1h, 5h (default 5m)`

// acceptsJSON reports whether the client asked for a JSON response via the
// Accept header. A ".json" URL suffix is the caller's responsibility (it lives
// in the request path) and is OR-ed in at the handler.
func acceptsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

// writeJSON writes body as an indented JSON response with the given status.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(body)
}

// absURL builds an absolute URL for path, honouring X-Forwarded-Proto so links
// are correct behind the TLS-terminating proxy.
func absURL(r *http.Request, path string) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + path
}

// formFile returns the first form file found under any of the given field
// names, so the API can accept a flat "file" as well as the browser form's
// "image[file]".
func formFile(r *http.Request, names ...string) (multipart.File, *multipart.FileHeader, error) {
	var err error
	for _, name := range names {
		var (
			f multipart.File
			h *multipart.FileHeader
		)
		if f, h, err = r.FormFile(name); err == nil {
			return f, h, nil
		}
	}
	return nil, nil, err
}

// apiDuration reads the API's "expiration" field. With no value it is 5
// minutes. An unknown value, or any old expiry field, returns an error message.
func apiDuration(r *http.Request) (time.Duration, string) {
	for _, name := range apiOldExpiryFields {
		if _, ok := r.Form[name]; ok {
			return 0, fmt.Sprintf(`The %q field is no longer supported. Use "expiration" instead. %s`, name, apiExpirationHelp)
		}
	}
	raw := strings.TrimSpace(r.FormValue("expiration"))
	if raw == "" {
		return apiDefaultDuration, ""
	}
	d, ok := apiExpirations[raw]
	if !ok {
		return 0, fmt.Sprintf(`Invalid expiration %q. %s`, raw, apiExpirationHelp)
	}
	return d, ""
}

// iso8601 formats a time as a UTC RFC 3339 string for JSON responses.
func iso8601(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
