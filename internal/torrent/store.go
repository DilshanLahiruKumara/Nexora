package torrent

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Status represents a persistent torrent job status.
type Status string

const (
	StatusDownloading      Status = "downloading"
	StatusSeeding          Status = "seeding"
	StatusPaused           Status = "paused"
	StatusPausedKillSwitch Status = "paused_killswitch"
	StatusCompleted        Status = "completed"
	StatusError            Status = "error"
)

// Record persists one torrent/magnet job in SQLite WAL.
type Record struct {
	ManagedBase     string  `json:"-"`
	ID              string  `json:"id"`
	InfoHash        string  `json:"info_hash"`
	Name            string  `json:"name"`
	SourceType      string  `json:"source_type"` // "magnet" or "file"
	SourceData      string  `json:"-"`           // magnet URI or base64 .torrent bytes
	SaveDir         string  `json:"save_dir"`
	BoundIfaceID    string  `json:"bound_iface_id"`
	BoundIfaceName  string  `json:"bound_iface_name"`
	Status          Status  `json:"status"`
	SelectedFiles   []int   `json:"selected_files,omitempty"` // empty = all files
	TotalBytes      int64   `json:"total_bytes"`
	DownloadedBytes int64   `json:"downloaded_bytes"`
	UploadedBytes   int64   `json:"uploaded_bytes"`
	ShareRatio      float64 `json:"share_ratio"`
	SeedRatioLimit  float64 `json:"seed_ratio_limit"`
	AutoStopSeeding bool    `json:"auto_stop_seeding"`
	DownloadLimit   int64   `json:"download_limit_bps"`
	UploadLimit     int64   `json:"upload_limit_bps"`
	Error           string  `json:"error,omitempty"`
	CreatedAt       int64   `json:"created_at"`
	UpdatedAt       int64   `json:"updated_at"`
}

// Store wraps SQLite WAL persistence for torrents.
type Store struct {
	db *sql.DB
}

// OpenStore initializes or opens the SQLite WAL torrents database at dbPath.
func OpenStore(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create torrent db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open torrent db: %w", err)
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`PRAGMA busy_timeout=5000;`,
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("pragma %q: %w", p, err)
		}
	}

	const schema = `
CREATE TABLE IF NOT EXISTS torrent_files (job_id TEXT, path TEXT, identity TEXT NOT NULL, PRIMARY KEY(job_id,path));
CREATE TABLE IF NOT EXISTS torrents (
	id                 TEXT PRIMARY KEY,
	info_hash          TEXT NOT NULL,
	name               TEXT NOT NULL,
	source_type        TEXT NOT NULL,
	source_data        TEXT NOT NULL,
	save_dir           TEXT NOT NULL,
	bound_iface_id     TEXT NOT NULL DEFAULT '',
	bound_iface_name   TEXT NOT NULL DEFAULT '',
	status             TEXT NOT NULL,
	selected_files     TEXT NOT NULL DEFAULT '[]',
	total_bytes        INTEGER NOT NULL DEFAULT 0,
	downloaded_bytes   INTEGER NOT NULL DEFAULT 0,
	uploaded_bytes     INTEGER NOT NULL DEFAULT 0,
	share_ratio        REAL NOT NULL DEFAULT 0,
	seed_ratio_limit   REAL NOT NULL DEFAULT 0,
	auto_stop_seeding  INTEGER NOT NULL DEFAULT 0,
	download_limit_bps INTEGER NOT NULL DEFAULT 0,
	upload_limit_bps   INTEGER NOT NULL DEFAULT 0,
	error              TEXT NOT NULL DEFAULT '',
	created_at         INTEGER NOT NULL,
	updated_at         INTEGER NOT NULL
);`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init torrent schema: %w", err)
	}
	var exists int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('torrents') WHERE name='managed_base'").Scan(&exists); err != nil {
		db.Close()
		return nil, err
	}
	if exists == 0 {
		if _, err := db.Exec("ALTER TABLE torrents ADD COLUMN managed_base TEXT NOT NULL DEFAULT ''"); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return s.db.Close()
}

func (s *Store) Save(r Record) error {
	now := time.Now().Unix()
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	selJSON, _ := json.Marshal(r.SelectedFiles)
	autoStop := 0
	if r.AutoStopSeeding {
		autoStop = 1
	}

	_, err := s.db.Exec(`
INSERT INTO torrents (
	id, info_hash, name, source_type, source_data, save_dir,
	bound_iface_id, bound_iface_name, status, selected_files,
	total_bytes, downloaded_bytes, uploaded_bytes, share_ratio,
	seed_ratio_limit, auto_stop_seeding, download_limit_bps, upload_limit_bps,
	error, created_at, updated_at, managed_base
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	info_hash = excluded.info_hash,
	name = excluded.name,
	source_type = excluded.source_type,
	source_data = excluded.source_data,
	save_dir = excluded.save_dir, managed_base = excluded.managed_base,
	bound_iface_id = excluded.bound_iface_id,
	bound_iface_name = excluded.bound_iface_name,
	status = excluded.status,
	selected_files = excluded.selected_files,
	total_bytes = excluded.total_bytes,
	downloaded_bytes = excluded.downloaded_bytes,
	uploaded_bytes = excluded.uploaded_bytes,
	share_ratio = excluded.share_ratio,
	seed_ratio_limit = excluded.seed_ratio_limit,
	auto_stop_seeding = excluded.auto_stop_seeding,
	download_limit_bps = excluded.download_limit_bps,
	upload_limit_bps = excluded.upload_limit_bps,
	error = excluded.error,
	updated_at = excluded.updated_at;`,
		r.ID, r.InfoHash, r.Name, r.SourceType, r.SourceData, r.SaveDir,
		r.BoundIfaceID, r.BoundIfaceName, string(r.Status), string(selJSON),
		r.TotalBytes, r.DownloadedBytes, r.UploadedBytes, r.ShareRatio,
		r.SeedRatioLimit, autoStop, r.DownloadLimit, r.UploadLimit,
		r.Error, r.CreatedAt, r.UpdatedAt, r.ManagedBase,
	)
	return err
}

func (s *Store) LoadAll() ([]Record, error) {
	rows, err := s.db.Query(`
SELECT id, info_hash, name, source_type, source_data, save_dir,
       bound_iface_id, bound_iface_name, status, selected_files,
       total_bytes, downloaded_bytes, uploaded_bytes, share_ratio,
       seed_ratio_limit, auto_stop_seeding, download_limit_bps, upload_limit_bps,
       error, created_at, updated_at, managed_base
FROM torrents ORDER BY created_at DESC;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Record
	for rows.Next() {
		var r Record
		var statusStr, selJSON string
		var autoStop int
		if err := rows.Scan(
			&r.ID, &r.InfoHash, &r.Name, &r.SourceType, &r.SourceData, &r.SaveDir,
			&r.BoundIfaceID, &r.BoundIfaceName, &statusStr, &selJSON,
			&r.TotalBytes, &r.DownloadedBytes, &r.UploadedBytes, &r.ShareRatio,
			&r.SeedRatioLimit, &autoStop, &r.DownloadLimit, &r.UploadLimit,
			&r.Error, &r.CreatedAt, &r.UpdatedAt, &r.ManagedBase,
		); err != nil {
			return nil, err
		}
		r.Status = Status(statusStr)
		r.AutoStopSeeding = autoStop != 0
		_ = json.Unmarshal([]byte(selJSON), &r.SelectedFiles)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Delete(id string) error {
	_, err := s.db.Exec(`DELETE FROM torrents WHERE id = ?1; DELETE FROM torrent_files WHERE job_id=?1;`, id)
	return err
}
