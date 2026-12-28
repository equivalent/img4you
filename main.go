package main

import (
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)

	dbPath := envOr("DB_PATH", "db/production.sqlite3")
	storageDir := envOr("STORAGE_DIR", "storage")
	port := envOr("PORT", "3001")

	sweepSeconds, err := strconv.Atoi(envOr("SWEEP_INTERVAL_SECONDS", "60"))
	if err != nil || sweepSeconds <= 0 {
		sweepSeconds = 60
	}

	reconcileSeconds, err := strconv.Atoi(envOr("RECONCILE_INTERVAL_SECONDS", "600"))
	if err != nil || reconcileSeconds <= 0 {
		reconcileSeconds = 600
	}

	store, err := OpenStore(dbPath)
	if err != nil {
		logger.Fatalf("open store: %v", err)
	}
	defer store.Close()

	app, err := NewApp(store, storageDir, logger)
	if err != nil {
		logger.Fatalf("init app: %v", err)
	}

	// Defaults: 30 uploads an hour is far above what one person sharing
	// images needs, and 5 GB of free disk is kept as a safety margin.
	uploadsPerHour, err := strconv.Atoi(envOr("UPLOADS_PER_HOUR_PER_IP", "30"))
	if err != nil || uploadsPerHour < 0 {
		uploadsPerHour = 30
	}
	app.limiter = NewUploadLimiter(uploadsPerHour, time.Hour)
	minFreeMB, err := strconv.Atoi(envOr("MIN_FREE_DISK_MB", "5120"))
	if err != nil || minFreeMB < 0 {
		minFreeMB = 5120
	}
	app.minFreeBytes = uint64(minFreeMB) << 20

	NewSweeper(app, logger).Start(time.Duration(sweepSeconds) * time.Second)
	NewReconciler(app, logger).Start(time.Duration(reconcileSeconds) * time.Second)

	addr := ":" + port
	logger.Printf("img4you listening on %s (sweep every %ds, reconcile every %ds)", addr, sweepSeconds, reconcileSeconds)
	server := &http.Server{
		Addr:              addr,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil {
		logger.Fatalf("server: %v", err)
	}
}
