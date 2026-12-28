package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Reconciler is the filesystem-side counterpart to the Sweeper. The Sweeper is
// database-driven: it only removes files for rows it finds. That leaves two
// orphan cases it can never reclaim — a file whose row was deleted before the
// file itself could be removed, and a file written by an upload that crashed
// before inserting its row. The Reconciler walks the storage directory and
// deletes any file that has no matching row and is older than the maximum image
// lifetime (so an in-flight upload is never touched).
type Reconciler struct {
	app    *App
	logger *log.Logger
}

// NewReconciler builds a reconciler for the given app.
func NewReconciler(app *App, logger *log.Logger) *Reconciler {
	return &Reconciler{app: app, logger: logger}
}

// publicIDFromName extracts the image public id from a stored filename. Files
// are named "<publicID>.<ext>" or "<publicID>.display.<ext>", and the public id
// (a UUID) never contains a dot, so everything up to the first dot is the id.
func publicIDFromName(name string) string {
	id, _, _ := strings.Cut(name, ".")
	return id
}

// RunOnce performs a single reconciliation pass: every file in the storage
// directory that is older than maxImageLifetime and has no matching row is
// deleted. Each removal is logged.
func (r *Reconciler) RunOnce(now time.Time) {
	entries, err := os.ReadDir(r.app.storageDir)
	if err != nil {
		r.logger.Printf("reconciler: read storage dir: %v", err)
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			r.logger.Printf("reconciler: stat %s: %v", entry.Name(), err)
			continue
		}
		// Too young to judge: could be a live image or an upload still in
		// flight whose row has not been inserted yet.
		if now.Sub(info.ModTime()) <= maxImageLifetime {
			continue
		}
		publicID := publicIDFromName(entry.Name())
		exists, err := r.app.store.Exists(publicID)
		if err != nil {
			r.logger.Printf("reconciler: exists %s: %v", publicID, err)
			continue
		}
		if exists {
			continue // a row owns this file; the Sweeper will handle it
		}
		path := filepath.Join(r.app.storageDir, entry.Name())
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			r.logger.Printf("reconciler: remove %s: %v", path, err)
			continue
		}
		r.logger.Printf("reconciler: reclaimed orphan file %s", entry.Name())
	}
}

// Start runs the reconciler in a goroutine on the given interval.
// Panics inside a pass are logged and never kill the loop.
func (r *Reconciler) Start(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			r.safeRun()
		}
	}()
}

func (r *Reconciler) safeRun() {
	defer func() {
		if rec := recover(); rec != nil {
			r.logger.Printf("reconciler: recovered from panic: %v", rec)
		}
	}()
	r.RunOnce(time.Now().UTC())
}
