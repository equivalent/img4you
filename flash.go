package main

import (
	"net/http"
	"net/url"
	"strings"
)

const flashCookie = "img4you_flash"

// setFlash stores a one-shot flash message ("notice" or "alert") in a cookie.
func setFlash(w http.ResponseWriter, kind, message string) {
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookie,
		Value:    url.QueryEscape(kind + "|" + message),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// takeFlash reads and clears the flash cookie, returning (notice, alert).
func takeFlash(w http.ResponseWriter, r *http.Request) (notice, alert string) {
	cookie, err := r.Cookie(flashCookie)
	if err != nil {
		return "", ""
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: "", Path: "/", MaxAge: -1})
	decoded, err := url.QueryUnescape(cookie.Value)
	if err != nil {
		return "", ""
	}
	kind, message, ok := strings.Cut(decoded, "|")
	if !ok {
		return "", ""
	}
	if kind == "alert" {
		return "", message
	}
	return message, ""
}
