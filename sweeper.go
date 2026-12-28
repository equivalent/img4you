package main

import (
	"log"
	"time"
)

// Sweeper periodically deletes expired images (rows + files).
type Sweeper struct {
	app    *App
	logger *log.Logger
}

// NewSweeper builds a sweeper for the given app.
func NewSweeper(app *App, logger *log.Logger) *Sweeper {
	return &Sweeper{app: app, logger: logger}
}

// RunOnce performs a single sweep pass: every image whose expires_at is
// before now loses its files and its row. Each deletion is logged.
func (s *Sweeper) RunOnce(now time.Time) {
	images, err := s.app.store.Expired(now)
	if err != nil {
		s.logger.Printf("sweeper: query expired: %v", err)
		return
	}
	for _, img := range images {
		s.app.removeFiles(img)
		if err := s.app.store.Delete(img.PublicID); err != nil {
			s.logger.Printf("sweeper: delete row %s: %v", img.PublicID, err)
			continue
		}
		s.logger.Printf("sweeper: deleted expired image %s", img.PublicID)
	}
}

// Start runs the sweeper in a goroutine on the given interval.
// Panics inside a pass are logged and never kill the loop.
func (s *Sweeper) Start(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			s.safeRun()
		}
	}()
}

func (s *Sweeper) safeRun() {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Printf("sweeper: recovered from panic: %v", r)
		}
	}()
	s.RunOnce(time.Now().UTC())
}
