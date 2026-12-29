// Package storage provides crash-safe SQLite WAL journaling, CRC32C block
// verification, NTFS-safe coalescing disk I/O, Windows filename/filesystem
// guards, and sleep prevention during active downloads.
package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	StateActive    = "active"
	StatePaused    = "paused"
	StateCompleted = "completed"
)

var castagnoliTable = crc32.MakeTable(crc32.Castagnoli)

// DownloadRecord stores persistent metadata for a single download job.
type DownloadRecord struct {
	ID            string
	URL           string
	FinalPath     string
	TempPath      string
	ExpectedSize  int64
	BlockSize     int64
	ETag          string
	LastModified  string
	SupportsRange bool
	SampleOffset  int64
	SampleSHA256  string
	State         string
	CreatedAt     int64
	UpdatedAt     int64
}

// CompletedBlock records a flushed and CRC32C-verified block on disk.
type CompletedBlock struct {
	DownloadID string
	BlockIndex int64
	Offset     int64
	Length     int64
	CRC32C     uint32
	IfaceID    string
}

// Journal wraps a pure-Go SQLite database in WAL mode for crash-safe resume.
type Journal struct {
	db     *sql.DB
	dbPath string
}

// DownloadID derives a deterministic identifier from URL and destination path.
func DownloadID(rawURL, finalPath string) string {
	cleanPath := strings.ToLower(filepath.Clean(finalPath))
	sum := sha256.Sum256([]byte(rawURL + "\x00" + cleanPath))
	return hex.EncodeToString(sum[:16])
}

// TempPathFor returns the .nexora.part staging path for finalPath.
func TempPathFor(finalPath string) string {
	return finalPath + ".nexora.part"
}

// JournalPathFor returns the .nexora.db SQLite journal path for finalPath.
func JournalPathFor(finalPath string) string {
	return finalPath + ".nexora.db"
}

// StagingPaths returns per-job staging names, retaining an existing legacy
// journal only when it belongs to this job.
func StagingPaths(finalPath, jobID string) (string, string) {
	if jobID == "" {
		return TempPathFor(finalPath), JournalPathFor(finalPath)
	}
	sum := sha256.Sum256([]byte(jobID))
	base := filepath.Join(filepath.Dir(finalPath), ".nexora-"+hex.EncodeToString(sum[:16]))
	part, db := base+".part", base+".journal"
	if _, err := os.Stat(NormalizeLongPath(db)); err == nil {
		return part, db
	}
	legacyDB := JournalPathFor(finalPath)
	if _, err := os.Stat(NormalizeLongPath(legacyDB)); err == nil {
		if j, err := OpenJournal(legacyDB); err == nil {
			_, loadErr := j.LoadDownload(jobID)
			_ = j.Close()
			if loadErr == nil {
				return TempPathFor(finalPath), legacyDB
			}
		}
	}
	return part, db
}

// OpenJournal opens or creates the SQLite WAL journal at dbPath.
func OpenJournal(dbPath string) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create journal dir: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite journal: %w", err)
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("sqlite pragma %q: %w", p, err)
		}
	}

	const schema = `
CREATE TABLE IF NOT EXISTS staging_identity (id TEXT PRIMARY KEY, identity TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS downloads (
	id             TEXT PRIMARY KEY,
	url            TEXT NOT NULL,
	final_path     TEXT NOT NULL,
	temp_path      TEXT NOT NULL,
	expected_size  INTEGER NOT NULL,
	block_size     INTEGER NOT NULL,
	etag           TEXT NOT NULL DEFAULT '',
	last_modified  TEXT NOT NULL DEFAULT '',
	supports_range INTEGER NOT NULL DEFAULT 0,
	sample_offset  INTEGER NOT NULL DEFAULT 0,
	sample_sha256  TEXT NOT NULL DEFAULT '',
	state          TEXT NOT NULL,
	created_at     INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS completed_blocks (
	download_id TEXT NOT NULL,
	block_index INTEGER NOT NULL,
	offset      INTEGER NOT NULL,
	length      INTEGER NOT NULL,
	crc32c      INTEGER NOT NULL,
	iface_id    TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (download_id, block_index),
	FOREIGN KEY (download_id) REFERENCES downloads(id) ON DELETE CASCADE
);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init sqlite schema: %w", err)
	}

	return &Journal{db: db, dbPath: dbPath}, nil
}

// Close closes the SQLite journal cleanly.
func (j *Journal) Close() error {
	if j == nil || j.db == nil {
		return nil
	}
	// Checkpoint WAL before closing so sidecars can be cleaned up cleanly.
	_, _ = j.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return j.db.Close()
}

// SaveDownload inserts or updates a download record.
func (j *Journal) SaveDownload(rec DownloadRecord) error {
	now := time.Now().Unix()
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	if rec.State == "" {
		rec.State = StateActive
	}
	supRange := 0
	if rec.SupportsRange {
		supRange = 1
	}

	_, err := j.db.Exec(`
INSERT INTO downloads (
	id, url, final_path, temp_path, expected_size, block_size,
	etag, last_modified, supports_range, sample_offset, sample_sha256,
	state, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	url = excluded.url,
	final_path = excluded.final_path,
	temp_path = excluded.temp_path,
	expected_size = excluded.expected_size,
	block_size = excluded.block_size,
	etag = excluded.etag,
	last_modified = excluded.last_modified,
	supports_range = excluded.supports_range,
	sample_offset = excluded.sample_offset,
	sample_sha256 = excluded.sample_sha256,
	state = excluded.state,
	updated_at = excluded.updated_at;
`,
		rec.ID, rec.URL, rec.FinalPath, rec.TempPath, rec.ExpectedSize, rec.BlockSize,
		rec.ETag, rec.LastModified, supRange, rec.SampleOffset, rec.SampleSHA256,
		rec.State, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("save download %q: %w", rec.ID, err)
	}
	return nil
}

// Remember the actual file created for this journal, independently of
// the final destination, which may change after Content-Disposition.
func (j *Journal) RememberPart(id string, f *os.File) error {
	identity, err := FileIdentity(f)
	if err != nil {
		return err
	}
	_, err = j.db.Exec("INSERT OR REPLACE INTO staging_identity(id,identity) VALUES (?,?)", id, identity)
	return err
}

func (j *Journal) PartIdentity(id string) (string, error) {
	var identity string
	err := j.db.QueryRow("SELECT identity FROM staging_identity WHERE id=?", id).Scan(&identity)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return identity, err
}

// LoadDownload fetches a download record by ID. Returns sql.ErrNoRows if absent.
func (j *Journal) LoadDownload(id string) (DownloadRecord, error) {
	var rec DownloadRecord
	var supRange int
	err := j.db.QueryRow(`
SELECT id, url, final_path, temp_path, expected_size, block_size,
       etag, last_modified, supports_range, sample_offset, sample_sha256,
       state, created_at, updated_at
FROM downloads WHERE id = ?;`, id).Scan(
		&rec.ID, &rec.URL, &rec.FinalPath, &rec.TempPath, &rec.ExpectedSize, &rec.BlockSize,
		&rec.ETag, &rec.LastModified, &supRange, &rec.SampleOffset, &rec.SampleSHA256,
		&rec.State, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return DownloadRecord{}, err
	}
	rec.SupportsRange = supRange != 0
	return rec, nil
}

// UpdateState updates the download state and timestamp.
func (j *Journal) UpdateState(id, state string) error {
	_, err := j.db.Exec(`UPDATE downloads SET state = ?, updated_at = ? WHERE id = ?;`,
		state, time.Now().Unix(), id)
	return err
}

// UpdateSampleHash stores the verified sample-block hash for cross-ISP identity checks.
func (j *Journal) UpdateSampleHash(id string, offset int64, sha256Hex string) error {
	_, err := j.db.Exec(`UPDATE downloads SET sample_offset = ?, sample_sha256 = ?, updated_at = ? WHERE id = ?;`,
		offset, sha256Hex, time.Now().Unix(), id)
	return err
}

// CommitBlocks persists a batch of already-flushed blocks in a single WAL transaction.
func (j *Journal) CommitBlocks(downloadID string, blocks []CompletedBlock) error {
	if len(blocks) == 0 {
		return nil
	}

	tx, err := j.db.Begin()
	if err != nil {
		return fmt.Errorf("begin block commit tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	stmt, err := tx.Prepare(`
INSERT INTO completed_blocks (download_id, block_index, offset, length, crc32c, iface_id)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(download_id, block_index) DO UPDATE SET
	offset = excluded.offset,
	length = excluded.length,
	crc32c = excluded.crc32c,
	iface_id = excluded.iface_id;
`)
	if err != nil {
		return fmt.Errorf("prepare block insert: %w", err)
	}
	defer stmt.Close()

	for _, b := range blocks {
		if _, err := stmt.Exec(downloadID, b.BlockIndex, b.Offset, b.Length, b.CRC32C, b.IfaceID); err != nil {
			return fmt.Errorf("insert block %d: %w", b.BlockIndex, err)
		}
	}

	if _, err := tx.Exec(`UPDATE downloads SET updated_at = ? WHERE id = ?;`, time.Now().Unix(), downloadID); err != nil {
		return fmt.Errorf("touch download updated_at: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit blocks tx: %w", err)
	}
	return nil
}

// LoadCompletedBlocks returns all recorded blocks for downloadID ordered by block_index.
func (j *Journal) LoadCompletedBlocks(downloadID string) ([]CompletedBlock, error) {
	rows, err := j.db.Query(`
SELECT download_id, block_index, offset, length, crc32c, iface_id
FROM completed_blocks
WHERE download_id = ?
ORDER BY block_index ASC;`, downloadID)
	if err != nil {
		return nil, fmt.Errorf("query completed blocks: %w", err)
	}
	defer rows.Close()

	var out []CompletedBlock
	for rows.Next() {
		var b CompletedBlock
		if err := rows.Scan(&b.DownloadID, &b.BlockIndex, &b.Offset, &b.Length, &b.CRC32C, &b.IfaceID); err != nil {
			return nil, fmt.Errorf("scan block: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// DeleteBlocks removes specific block indices from the journal.
func (j *Journal) DeleteBlocks(downloadID string, indices []int64) error {
	if len(indices) == 0 {
		return nil
	}
	tx, err := j.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	stmt, err := tx.Prepare(`DELETE FROM completed_blocks WHERE download_id = ? AND block_index = ?;`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, idx := range indices {
		if _, err := stmt.Exec(downloadID, idx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// VerifyBlocks verifies every journaled block's CRC32C against partFile. Any
// block with a read error or CRC32C mismatch is removed from the journal so it
// will be re-downloaded cleanly on resume.
func (j *Journal) VerifyBlocks(downloadID string, partFile *os.File) (valid []CompletedBlock, corrupted []CompletedBlock, err error) {
	blocks, err := j.LoadCompletedBlocks(downloadID)
	if err != nil {
		return nil, nil, err
	}
	if len(blocks) == 0 {
		return nil, nil, nil
	}

	const chunkBufSize = 256 * 1024
	buf := make([]byte, chunkBufSize)

	var badIndices []int64
	for _, b := range blocks {
		ok, vErr := verifySingleBlockCRC32C(partFile, b, buf)
		if vErr != nil {
			return nil, nil, vErr
		}
		if ok {
			valid = append(valid, b)
		} else {
			corrupted = append(corrupted, b)
			badIndices = append(badIndices, b.BlockIndex)
		}
	}

	if len(badIndices) > 0 {
		if err := j.DeleteBlocks(downloadID, badIndices); err != nil {
			return nil, nil, fmt.Errorf("prune corrupted blocks: %w", err)
		}
	}
	return valid, corrupted, nil
}

func verifySingleBlockCRC32C(f *os.File, b CompletedBlock, buf []byte) (bool, error) {
	if b.Length <= 0 || b.Offset < 0 {
		return false, nil
	}
	h := crc32.New(castagnoliTable)
	remaining := b.Length
	off := b.Offset
	for remaining > 0 {
		toRead := int64(len(buf))
		if remaining < toRead {
			toRead = remaining
		}
		n, err := f.ReadAt(buf[:toRead], off)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			off += int64(n)
			remaining -= int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				if remaining == 0 {
					break
				}
				return false, nil
			}
			return false, fmt.Errorf("read block %d at %d: %w", b.BlockIndex, off, err)
		}
	}
	return h.Sum32() == b.CRC32C, nil
}

// RemoveSidecarFiles deletes the SQLite journal and its WAL/SHM sidecar files.
func RemoveSidecarFiles(dbPath string) error {
	var firstErr error
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ChecksumCRC32C computes the hardware-accelerated Castagnoli CRC32C of data.
func ChecksumCRC32C(data []byte) uint32 {
	return crc32.Checksum(data, castagnoliTable)
}
