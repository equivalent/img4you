package main

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when no image row matches a public id.
var ErrNotFound = errors.New("image not found")

// Image is one row of the images table.
type Image struct {
	ID          int64
	PublicID    string
	ContentType string
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

// Expired reports whether the image is past its expiry time.
func (img Image) Expired(now time.Time) bool {
	return img.ExpiresAt.Before(now)
}

// Store wraps the SQLite database holding image metadata.
type Store struct {
	db *sql.DB
}

// OpenStore opens (creating if needed) the SQLite database at path,
// enables WAL mode and ensures the schema exists.
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	// modernc.org/sqlite is happiest with a single connection; this app's
	// write volume is tiny, so serialise access and keep memory low.
	db.SetMaxOpenConns(1)

	schema := `
CREATE TABLE IF NOT EXISTS images (
  id INTEGER PRIMARY KEY,
  public_id TEXT UNIQUE NOT NULL,
  content_type TEXT NOT NULL,
  expires_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS index_images_on_expires_at ON images (expires_at);`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// Insert creates a new image row. Times are stored in UTC (RFC 3339).
func (s *Store) Insert(publicID, contentType string, expiresAt time.Time) error {
	_, err := s.db.Exec(
		`INSERT INTO images (public_id, content_type, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		publicID, contentType, expiresAt.UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

// Get returns the image with the given public id, or ErrNotFound.
func (s *Store) Get(publicID string) (Image, error) {
	row := s.db.QueryRow(
		`SELECT id, public_id, content_type, expires_at, created_at FROM images WHERE public_id = ?`,
		publicID,
	)
	return scanImage(row)
}

// Delete removes the row for the given public id (no-op if absent).
func (s *Store) Delete(publicID string) error {
	_, err := s.db.Exec(`DELETE FROM images WHERE public_id = ?`, publicID)
	return err
}

// Exists reports whether a row with the given public id is present. It makes
// no claim about expiry; a live-or-not-yet-swept row still counts.
func (s *Store) Exists(publicID string) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM images WHERE public_id = ?`, publicID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Expired returns every image whose expires_at is before now.
func (s *Store) Expired(now time.Time) ([]Image, error) {
	rows, err := s.db.Query(
		`SELECT id, public_id, content_type, expires_at, created_at FROM images WHERE expires_at < ?`,
		now.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var images []Image
	for rows.Next() {
		img, err := scanImage(rows)
		if err != nil {
			return nil, err
		}
		images = append(images, img)
	}
	return images, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanImage(row rowScanner) (Image, error) {
	var img Image
	var expiresAt, createdAt string
	err := row.Scan(&img.ID, &img.PublicID, &img.ContentType, &expiresAt, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, err
	}
	if img.ExpiresAt, err = parseTime(expiresAt); err != nil {
		return Image{}, err
	}
	if img.CreatedAt, err = parseTime(createdAt); err != nil {
		return Image{}, err
	}
	return img, nil
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02 15:04:05", s)
}
