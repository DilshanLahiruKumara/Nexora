package queue

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	_ "modernc.org/sqlite"
)

type JobStatus string

const (
	StatusWaitingNetwork JobStatus = "waiting_network"
	StatusQueued         JobStatus = "queued"
	StatusActive         JobStatus = "active"
	StatusMuxing         JobStatus = "muxing"
	StatusPaused         JobStatus = "paused"
	StatusNeedsRefresh   JobStatus = "needs_refresh"
	StatusCompleted      JobStatus = "completed"
	StatusFailed         JobStatus = "failed"
	StatusCanceled       JobStatus = "canceled"
)

// InterfacePref persists user-configured per-interface caps, speed limits, and
// enablement keyed by adapter StableID.
type InterfacePref struct {
	Enabled      bool  `json:"enabled"`
	CapBytes     int64 `json:"cap_bytes"`
	RateLimitBps int64 `json:"rate_limit_bps"`
}

// Settings stores persistent global daemon, scheduler, Polite Mode, and Boost
// Budget settings.
type Settings struct {
	DownloadDir             string                      `json:"download_dir"`
	MaxConcurrentJobs       int                         `json:"max_concurrent_jobs"`
	AutoCategorize          bool                        `json:"auto_categorize"`
	ConfirmBrowserDownloads bool                        `json:"confirm_browser_downloads"`
	ShowTransferPopup       bool                        `json:"show_transfer_popup"`
	ShowCompletePopup       bool                        `json:"show_complete_popup"`
	CaptureFileTypes        []string                    `json:"capture_file_types"`
	ExcludedSites           []string                    `json:"excluded_sites"`
	AutoCheckUpdates        bool                        `json:"auto_check_updates"`
	GlobalLimitBps          int64                       `json:"global_limit_bps"`
	MaxConnsPerIface        int                         `json:"max_conns_per_iface"`
	Polite                  netif.PoliteConfig          `json:"polite"`
	Budget                  scheduler.BoostBudgetPolicy `json:"budget"`
	Schedule                TimeWindow                  `json:"schedule"`
	PostQueueAction         PostQueueAction             `json:"post_queue_action"`
	AllowPowerActions       bool                        `json:"allow_power_actions"`
	RunOnStartup            bool                        `json:"run_on_startup"`
	RoutingMode             dialer.RoutingMode          `json:"routing_mode"`
	ProxyURL                string                      `json:"proxy_url,omitempty"`
	ProxyUsername           string                      `json:"proxy_username,omitempty"`
	ProxyPasswordEnc        string                      `json:"proxy_password_enc,omitempty"`
	ProxyPassword           string                      `json:"proxy_password,omitempty"`
	HasProxyPassword        bool                        `json:"has_proxy_password,omitempty"`
	InterfacePrefs          map[string]InterfacePref    `json:"interface_prefs"`
}

// SanitizeSettingsForAPI clears any encrypted/plaintext proxy secrets while
// setting HasProxyPassword for UI visibility.
func SanitizeSettingsForAPI(st Settings) Settings {
	st.HasProxyPassword = st.ProxyPasswordEnc != ""
	st.ProxyPassword = ""
	st.ProxyPasswordEnc = ""
	st.RoutingMode = dialer.NormalizeRoutingMode(st.RoutingMode)
	return st
}

// DefaultSettings returns safe production defaults.
func DefaultSettings(downloadDir string) Settings {
	if downloadDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			downloadDir = filepath.Join(home, "Downloads", "Nexora")
		} else {
			downloadDir = "downloads"
		}
	}
	return Settings{
		DownloadDir:             downloadDir,
		MaxConcurrentJobs:       3,
		AutoCategorize:          false,
		ConfirmBrowserDownloads: true,
		ShowTransferPopup:       true,
		ShowCompletePopup:       true,
		CaptureFileTypes:        DefaultCaptureFileTypes(),
		ExcludedSites:           DefaultExcludedSites(),
		AutoCheckUpdates:        true,
		MaxConnsPerIface:        16,
		Polite: netif.PoliteConfig{
			Enabled:          false,
			SpikeThresholdMs: netif.DefaultPoliteSpikeThresholdMs,
			MinRateBps:       netif.DefaultPoliteMinRateBps,
			MaxRateBps:       netif.DefaultPoliteMaxRateBps,
			BackoffFactor:    netif.DefaultPoliteBackoffFactor,
		},
		Budget: scheduler.BoostBudgetPolicy{
			Mode:             scheduler.BudgetFullAggregate,
			TailThresholdPct: scheduler.DefaultTailThresholdPct,
			MeteredCapBytes:  scheduler.DefaultMeteredCapBytes,
			AllowStallRescue: true,
		},
		Schedule: TimeWindow{
			Enabled:   false,
			StartHHMM: "00:00",
			EndHHMM:   "08:00",
		},
		PostQueueAction: ActionNone,
		RoutingMode:     dialer.RoutingAuto,
		InterfacePrefs:  make(map[string]InterfacePref),
	}
}

// Job represents a persistent queued, active, or completed download job.
type Job struct {
	ManagedBase      string                      `json:"-"`
	AttemptRoute     *dialer.AutoRoutingDecision `json:"attempt_route,omitempty"`
	ResumeCapability engine.ResumeCapability     `json:"resume_capability"`
	ID               string                      `json:"id"`
	URL              string                      `json:"url"`
	Filename         string                      `json:"filename"`
	FinalPath        string                      `json:"final_path"`
	Category         string                      `json:"category"`
	QueueID          string                      `json:"queue_id,omitempty"`
	RecipeID         string                      `json:"recipe_id,omitempty"`
	Description      string                      `json:"description,omitempty"`
	Status           JobStatus                   `json:"status"`
	Priority         int                         `json:"priority"`
	TotalSize        int64                       `json:"total_size"`
	DownloadedBytes  int64                       `json:"downloaded_bytes"`
	ResumedBytes     int64                       `json:"resumed_bytes"`
	SpeedBps         float64                     `json:"speed_bps"`
	SpeedLimitBps    int64                       `json:"speed_limit_bps,omitempty"`
	CompletionAction string                      `json:"completion_action,omitempty"`
	RetryCount       int                         `json:"retry_count,omitempty"`
	MaxRetries       int                         `json:"max_retries,omitempty"`
	ETASeconds       float64                     `json:"eta_seconds"`
	TotalSteals      int64                       `json:"total_steals"`
	SingleStream     bool                        `json:"single_stream_fallback"`
	ReliabilityScore int                         `json:"reliability_score"`
	ReliabilityGrade string                      `json:"reliability_grade,omitempty"`
	BudgetMode       scheduler.BudgetMode        `json:"budget_mode"`
	MeteredCapBytes  int64                       `json:"metered_cap_bytes"`
	MaxConnsPerIface int                         `json:"max_conns_per_iface"`
	ScheduledOnly    bool                        `json:"scheduled_only"`
	SourcePageURL    string                      `json:"source_page_url,omitempty"`
	HeadersEnc       string                      `json:"-"` // DPAPI-encrypted; NEVER exposed in REST/WS/UI
	HasAuthHeaders   bool                        `json:"has_auth_headers"`
	SampleOffset     int64                       `json:"sample_offset,omitempty"`
	SampleSHA256     string                      `json:"sample_sha256,omitempty"`
	MuxProgress      float64                     `json:"mux_progress,omitempty"`
	MediaKind        string                      `json:"media_kind,omitempty"`
	ConvertPreset    string                      `json:"convert_preset,omitempty"`
	UseChromeTLS     bool                        `json:"use_chrome_tls,omitempty"`
	FileID           string                      `json:"-"`
	MediaSpecJSON    string                      `json:"-"` // persisted media spec for HLS/DASH/AV jobs
	SHA256           string                      `json:"sha256,omitempty"`
	Error            string                      `json:"error,omitempty"`
	CreatedAt        int64                       `json:"created_at"`
	UpdatedAt        int64                       `json:"updated_at"`
	CompletedAt      int64                       `json:"completed_at,omitempty"`
	NextRetryAt      int64                       `json:"next_retry_at,omitempty"` // live only: next automatic network retry
	Interfaces       []engine.InterfaceProgress  `json:"interfaces,omitempty"`
	Workers          []engine.WorkerProgress     `json:"workers,omitempty"`
	BlockMap         []scheduler.XRayCell        `json:"block_map,omitempty"`
}

// Store wraps SQLite WAL persistence for jobs, recipes, and settings.
type Store struct {
	db     *sql.DB
	dbPath string
}

// OpenStore opens or initializes the persistent queue SQLite WAL database.
func OpenStore(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create queue db dir: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open queue db: %w", err)
	}
	db.SetMaxOpenConns(1)

	for _, p := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=FULL;",
		"PRAGMA busy_timeout=5000;",
	} {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("sqlite pragma %q: %w", p, err)
		}
	}

	const schema = `
CREATE TABLE IF NOT EXISTS jobs (
	id                TEXT PRIMARY KEY,
	url               TEXT NOT NULL,
	filename          TEXT NOT NULL,
	final_path        TEXT NOT NULL,
	category          TEXT NOT NULL,
	recipe_id         TEXT NOT NULL DEFAULT '',
	status            TEXT NOT NULL,
	priority          INTEGER NOT NULL DEFAULT 0,
	total_size        INTEGER NOT NULL DEFAULT 0,
	downloaded_bytes  INTEGER NOT NULL DEFAULT 0,
	resumed_bytes     INTEGER NOT NULL DEFAULT 0,
	speed_bps         REAL NOT NULL DEFAULT 0,
	eta_seconds       REAL NOT NULL DEFAULT 0,
	total_steals      INTEGER NOT NULL DEFAULT 0,
	single_stream     INTEGER NOT NULL DEFAULT 0,
	reliability_score INTEGER NOT NULL DEFAULT 0,
	reliability_grade TEXT NOT NULL DEFAULT '',
	budget_mode       TEXT NOT NULL DEFAULT 'full_aggregate',
	metered_cap_bytes INTEGER NOT NULL DEFAULT 0,
	max_conns         INTEGER NOT NULL DEFAULT 8,
	scheduled_only    INTEGER NOT NULL DEFAULT 0,
	source_page_url   TEXT NOT NULL DEFAULT '',
	headers_enc       TEXT NOT NULL DEFAULT '',
	has_auth_headers  INTEGER NOT NULL DEFAULT 0,
	sample_offset     INTEGER NOT NULL DEFAULT 0,
	sample_sha256     TEXT NOT NULL DEFAULT '',
	mux_progress      REAL NOT NULL DEFAULT 0,
	media_kind        TEXT NOT NULL DEFAULT '',
	convert_preset    TEXT NOT NULL DEFAULT '',
	use_chrome_tls    INTEGER NOT NULL DEFAULT 0,
	media_spec_json   TEXT NOT NULL DEFAULT '',
	sha256            TEXT NOT NULL DEFAULT '',
	error             TEXT NOT NULL DEFAULT '',
	created_at        INTEGER NOT NULL,
	updated_at        INTEGER NOT NULL,
	completed_at      INTEGER NOT NULL DEFAULT 0,
	ifaces_json       TEXT NOT NULL DEFAULT '[]',
	xray_json         TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS recipes (
	id      TEXT PRIMARY KEY,
	name    TEXT NOT NULL,
	builtin INTEGER NOT NULL DEFAULT 0,
	data    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS categories (
	id      TEXT PRIMARY KEY,
	name    TEXT NOT NULL,
	builtin INTEGER NOT NULL DEFAULT 0,
	data    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS queues (
	id      TEXT PRIMARY KEY,
	name    TEXT NOT NULL,
	builtin INTEGER NOT NULL DEFAULT 0,
	data    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS browser_handoffs (
 request_id TEXT PRIMARY KEY,
 payload_hash TEXT NOT NULL,
 response TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS browser_pending (
 id TEXT PRIMARY KEY,
 encrypted_data TEXT NOT NULL
);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init queue schema: %w", err)
	}

	s := &Store{db: db, dbPath: dbPath}
	if err := s.initHandoffs(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.ensureJobColumns(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Remove retained session credentials from downloads completed by older builds.
	if _, err := db.Exec("UPDATE jobs SET headers_enc='', has_auth_headers=0 WHERE status=? AND (headers_enc<>'' OR has_auth_headers<>0)", StatusCompleted); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.seedBuiltinRecipes(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.seedBuiltinCategories(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.seedBuiltinQueues(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.migrateExcludedSitesV131(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) initHandoffs() error {
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"created_at", "ALTER TABLE browser_handoffs ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0"},
		{"state", "ALTER TABLE browser_handoffs ADD COLUMN state TEXT NOT NULL DEFAULT ''"},
		{"job_id", "ALTER TABLE browser_handoffs ADD COLUMN job_id TEXT NOT NULL DEFAULT ''"},
		{"pending_id", "ALTER TABLE browser_handoffs ADD COLUMN pending_id TEXT NOT NULL DEFAULT ''"},
		{"error_code", "ALTER TABLE browser_handoffs ADD COLUMN error_code TEXT NOT NULL DEFAULT ''"},
	} {
		var has int
		if err := s.db.QueryRow("SELECT count(*) FROM pragma_table_info('browser_handoffs') WHERE name=?", col.name).Scan(&has); err != nil {
			return err
		}
		if has == 0 {
			if _, err := s.db.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	if _, err := s.db.Exec("UPDATE browser_handoffs SET created_at=unixepoch() WHERE created_at=0"); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE browser_handoffs SET state=CASE WHEN response LIKE '%"ok":true%' THEN 'accepted' ELSE 'rejected' END WHERE state='' AND response!=''`); err != nil {
		return err
	}
	return s.pruneHandoffs()
}

// HandoffRecord describes a durably recorded browser handoff decision in SQLite.
type HandoffRecord struct {
	RequestID   string
	PayloadHash string
	State       string // "accepted" | "rejected"
	JobID       string
	PendingID   string
	ErrorCode   string
	Response    string
	CreatedAt   int64
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *Store) pruneHandoffs() error {
	_, err := s.db.Exec("DELETE FROM browser_handoffs WHERE created_at < unixepoch()-86400")
	return err
}

// GetBrowserHandoff returns the durable handoff record for requestID, if present.
func (s *Store) GetBrowserHandoff(requestID string) (HandoffRecord, bool, error) {
	var rec HandoffRecord
	err := s.db.QueryRow(
		`SELECT request_id, payload_hash, state, job_id, pending_id, error_code, response, created_at FROM browser_handoffs WHERE request_id=?`,
		requestID,
	).Scan(&rec.RequestID, &rec.PayloadHash, &rec.State, &rec.JobID, &rec.PendingID, &rec.ErrorCode, &rec.Response, &rec.CreatedAt)
	if err == sql.ErrNoRows {
		return HandoffRecord{}, false, nil
	}
	if err != nil {
		return HandoffRecord{}, false, err
	}
	return rec, true, nil
}

func getBrowserHandoffTx(tx *sql.Tx, requestID string) (HandoffRecord, bool, error) {
	var rec HandoffRecord
	err := tx.QueryRow(
		`SELECT request_id, payload_hash, state, job_id, pending_id, error_code, response, created_at FROM browser_handoffs WHERE request_id=?`,
		requestID,
	).Scan(&rec.RequestID, &rec.PayloadHash, &rec.State, &rec.JobID, &rec.PendingID, &rec.ErrorCode, &rec.Response, &rec.CreatedAt)
	if err == sql.ErrNoRows {
		return HandoffRecord{}, false, nil
	}
	if err != nil {
		return HandoffRecord{}, false, err
	}
	return rec, true, nil
}

// CommitBrowserHandoffJob atomically persists a new download job and its accepted
// browser_handoffs record in a single SQLite transaction.
func (s *Store) CommitBrowserHandoffJob(rec HandoffRecord, job Job) (HandoffRecord, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return HandoffRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if existing, found, gErr := getBrowserHandoffTx(tx, rec.RequestID); gErr != nil {
		return HandoffRecord{}, false, gErr
	} else if found {
		if existing.PayloadHash != rec.PayloadHash {
			return existing, true, fmt.Errorf("request ID reused with different payload")
		}
		return existing, true, nil
	}

	if err := saveJobExec(tx, job); err != nil {
		return HandoffRecord{}, false, err
	}
	rec.State = "accepted"
	rec.JobID = job.ID
	if rec.CreatedAt == 0 {
		rec.CreatedAt = time.Now().Unix()
	}
	if _, err := tx.Exec(
		`INSERT INTO browser_handoffs(request_id, payload_hash, state, job_id, pending_id, error_code, response, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		rec.RequestID, rec.PayloadHash, rec.State, rec.JobID, rec.PendingID, rec.ErrorCode, rec.Response, rec.CreatedAt,
	); err != nil {
		return HandoffRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return HandoffRecord{}, false, err
	}
	return rec, false, nil
}

// CommitBrowserHandoffPending atomically persists an encrypted pending confirmation
// and its accepted browser_handoffs record in a single SQLite transaction.
func (s *Store) CommitBrowserHandoffPending(rec HandoffRecord, pendingID, encryptedPending string) (HandoffRecord, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return HandoffRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if existing, found, gErr := getBrowserHandoffTx(tx, rec.RequestID); gErr != nil {
		return HandoffRecord{}, false, gErr
	} else if found {
		if existing.PayloadHash != rec.PayloadHash {
			return existing, true, fmt.Errorf("request ID reused with different payload")
		}
		return existing, true, nil
	}

	if _, err := tx.Exec(`INSERT OR REPLACE INTO browser_pending(id, encrypted_data) VALUES (?,?)`, pendingID, encryptedPending); err != nil {
		return HandoffRecord{}, false, err
	}
	rec.State = "accepted"
	rec.PendingID = pendingID
	if rec.CreatedAt == 0 {
		rec.CreatedAt = time.Now().Unix()
	}
	if _, err := tx.Exec(
		`INSERT INTO browser_handoffs(request_id, payload_hash, state, job_id, pending_id, error_code, response, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		rec.RequestID, rec.PayloadHash, rec.State, rec.JobID, rec.PendingID, rec.ErrorCode, rec.Response, rec.CreatedAt,
	); err != nil {
		return HandoffRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return HandoffRecord{}, false, err
	}
	return rec, false, nil
}

// CommitBrowserHandoffRejected atomically records a rejected browser handoff decision.
func (s *Store) CommitBrowserHandoffRejected(rec HandoffRecord) (HandoffRecord, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return HandoffRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if existing, found, gErr := getBrowserHandoffTx(tx, rec.RequestID); gErr != nil {
		return HandoffRecord{}, false, gErr
	} else if found {
		if existing.PayloadHash != rec.PayloadHash {
			return existing, true, fmt.Errorf("request ID reused with different payload")
		}
		return existing, true, nil
	}

	rec.State = "rejected"
	if rec.CreatedAt == 0 {
		rec.CreatedAt = time.Now().Unix()
	}
	if _, err := tx.Exec(
		`INSERT INTO browser_handoffs(request_id, payload_hash, state, job_id, pending_id, error_code, response, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		rec.RequestID, rec.PayloadHash, rec.State, rec.JobID, rec.PendingID, rec.ErrorCode, rec.Response, rec.CreatedAt,
	); err != nil {
		return HandoffRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return HandoffRecord{}, false, err
	}
	return rec, false, nil
}

// BeginBrowserHandoff reserves a request ID before any side effect occurs.
// An empty response on a duplicate means an earlier attempt had an uncertain outcome.
func (s *Store) BeginBrowserHandoff(id, digest string) (bool, string, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO browser_handoffs(request_id,payload_hash,created_at) VALUES (?,?,unixepoch())`, id, digest)
	if err != nil {
		return false, "", err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, "", err
	}
	if n == 1 {
		return false, "", nil
	}
	var storedDigest, response string
	if err := s.db.QueryRow(`SELECT payload_hash,response FROM browser_handoffs WHERE request_id=?`, id).Scan(&storedDigest, &response); err != nil {
		return false, "", err
	}
	if storedDigest != digest {
		return true, "", fmt.Errorf("request ID reused with different payload")
	}
	return true, response, nil
}

func (s *Store) FinishBrowserHandoff(id, response string) error {
	_, err := s.db.Exec(`UPDATE browser_handoffs SET response=? WHERE request_id=?`, response, id)
	return err
}

func (s *Store) SaveBrowserPending(id, encrypted string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO browser_pending(id,encrypted_data) VALUES (?,?)`, id, encrypted)
	return err
}

func (s *Store) LoadBrowserPending() ([]string, error) {
	rows, err := s.db.Query(`SELECT encrypted_data FROM browser_pending`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		out = append(out, data)
	}
	return out, rows.Err()
}

func (s *Store) DeleteBrowserPending(id string) error {
	_, err := s.db.Exec(`DELETE FROM browser_pending WHERE id=?`, id)
	return err
}

const excludedSitesMigrationV131Key = "migration_excluded_sites_v131"

func (s *Store) migrateExcludedSitesV131() error {
	var done string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?;`, excludedSitesMigrationV131Key).Scan(&done); err == nil {
		return nil
	} else if err != sql.ErrNoRows {
		return err
	}

	var raw string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = 'global';`).Scan(&raw)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == nil {
		var rawMap map[string]json.RawMessage
		if uErr := json.Unmarshal([]byte(raw), &rawMap); uErr == nil {
			if rawExcl, ok := rawMap["excluded_sites"]; ok {
				var existing []string
				if exErr := json.Unmarshal(rawExcl, &existing); exErr == nil {
					merged := MergeDefaultExcludedSites(existing)
					if encodedExcl, mErr := json.Marshal(merged); mErr == nil {
						rawMap["excluded_sites"] = encodedExcl
						if updatedGlobal, gErr := json.Marshal(rawMap); gErr == nil {
							if _, execErr := s.db.Exec(`
INSERT INTO settings (key, value) VALUES ('global', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value;`, string(updatedGlobal)); execErr != nil {
								return execErr
							}
						}
					}
				}
			}
		}
	}

	_, err = s.db.Exec(`
INSERT INTO settings (key, value) VALUES (?, '1')
ON CONFLICT(key) DO UPDATE SET value = excluded.value;`, excludedSitesMigrationV131Key)
	return err
}

func (s *Store) ensureJobColumns() error {
	existing := make(map[string]bool)
	rows, err := s.db.Query(`PRAGMA table_info(jobs);`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil {
			existing[name] = true
		}
	}

	migrations := []struct {
		col string
		ddl string
	}{
		{"managed_base", `ALTER TABLE jobs ADD COLUMN managed_base TEXT NOT NULL DEFAULT '';`},
		{"attempt_route", `ALTER TABLE jobs ADD COLUMN attempt_route TEXT NOT NULL DEFAULT 'null';`},
		{"resume_capability", `ALTER TABLE jobs ADD COLUMN resume_capability TEXT NOT NULL DEFAULT 'unknown';`},
		{"file_id", `ALTER TABLE jobs ADD COLUMN file_id TEXT NOT NULL DEFAULT '';`},
		{"source_page_url", `ALTER TABLE jobs ADD COLUMN source_page_url TEXT NOT NULL DEFAULT '';`},
		{"headers_enc", `ALTER TABLE jobs ADD COLUMN headers_enc TEXT NOT NULL DEFAULT '';`},
		{"has_auth_headers", `ALTER TABLE jobs ADD COLUMN has_auth_headers INTEGER NOT NULL DEFAULT 0;`},
		{"sample_offset", `ALTER TABLE jobs ADD COLUMN sample_offset INTEGER NOT NULL DEFAULT 0;`},
		{"sample_sha256", `ALTER TABLE jobs ADD COLUMN sample_sha256 TEXT NOT NULL DEFAULT '';`},
		{"mux_progress", `ALTER TABLE jobs ADD COLUMN mux_progress REAL NOT NULL DEFAULT 0;`},
		{"media_kind", `ALTER TABLE jobs ADD COLUMN media_kind TEXT NOT NULL DEFAULT '';`},
		{"convert_preset", `ALTER TABLE jobs ADD COLUMN convert_preset TEXT NOT NULL DEFAULT '';`},
		{"use_chrome_tls", `ALTER TABLE jobs ADD COLUMN use_chrome_tls INTEGER NOT NULL DEFAULT 0;`},
		{"media_spec_json", `ALTER TABLE jobs ADD COLUMN media_spec_json TEXT NOT NULL DEFAULT '';`},
		{"queue_id", `ALTER TABLE jobs ADD COLUMN queue_id TEXT NOT NULL DEFAULT 'main';`},
		{"description", `ALTER TABLE jobs ADD COLUMN description TEXT NOT NULL DEFAULT '';`},
		{"speed_limit_bps", `ALTER TABLE jobs ADD COLUMN speed_limit_bps INTEGER NOT NULL DEFAULT 0;`},
		{"completion_action", `ALTER TABLE jobs ADD COLUMN completion_action TEXT NOT NULL DEFAULT '';`},
		{"retry_count", `ALTER TABLE jobs ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0;`},
		{"max_retries", `ALTER TABLE jobs ADD COLUMN max_retries INTEGER NOT NULL DEFAULT 0;`},
	}
	for _, m := range migrations {
		if !existing[m.col] {
			if _, err := s.db.Exec(m.ddl); err != nil {
				return fmt.Errorf("migrate jobs.%s: %w", m.col, err)
			}
		}
	}
	return nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return s.db.Close()
}

func (s *Store) seedBuiltinRecipes() error {
	for _, r := range BuiltinRecipes() {
		var raw string
		err := s.db.QueryRow("SELECT data FROM recipes WHERE id=?", r.ID).Scan(&raw)
		if err == nil {
			var saved Recipe
			if json.Unmarshal([]byte(raw), &saved) != nil || !saved.Builtin || saved.Description == r.Description {
				continue
			}
			saved.Description = r.Description
			r = saved
		} else if err != sql.ErrNoRows {
			return err
		}
		if err := s.SaveRecipe(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SaveJob(j Job) error {
	return saveJobExec(s.db, j)
}

func (j *Job) clearCompletedHeaders() {
	if j.Status == StatusCompleted {
		j.HeadersEnc = ""
		j.HasAuthHeaders = false
	}
}

func saveJobExec(ex sqlExecer, j Job) error {
	j.clearCompletedHeaders()
	now := time.Now().Unix()
	if j.CreatedAt == 0 {
		j.CreatedAt = now
	}
	j.UpdatedAt = now
	if j.Status == "" {
		j.Status = StatusQueued
	}
	if j.QueueID == "" {
		j.QueueID = "main"
	}
	routeJSON, _ := json.Marshal(j.AttemptRoute)
	if j.ResumeCapability == "" {
		j.ResumeCapability = engine.ResumeUnknown
	}
	ifacesJSON, _ := json.Marshal(j.Interfaces)
	xrayJSON, _ := json.Marshal(j.BlockMap)

	_, err := ex.Exec(`
INSERT INTO jobs (
	id, url, filename, final_path, category, recipe_id, status, priority,
	total_size, downloaded_bytes, resumed_bytes, speed_bps, eta_seconds,
	total_steals, single_stream, reliability_score, reliability_grade,
	budget_mode, metered_cap_bytes, max_conns, scheduled_only,
	source_page_url, headers_enc, has_auth_headers, sample_offset, sample_sha256,
	mux_progress, media_kind, convert_preset, use_chrome_tls, media_spec_json,
	queue_id, description, speed_limit_bps, completion_action, retry_count, max_retries,
	sha256, error, created_at, updated_at, completed_at, ifaces_json, xray_json, file_id, managed_base, attempt_route, resume_capability
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	url = excluded.url,
	filename = excluded.filename,
	final_path = excluded.final_path,
	category = excluded.category,
	recipe_id = excluded.recipe_id,
	status = excluded.status,
	priority = excluded.priority,
	total_size = excluded.total_size,
	downloaded_bytes = excluded.downloaded_bytes,
	resumed_bytes = excluded.resumed_bytes,
	speed_bps = excluded.speed_bps,
	eta_seconds = excluded.eta_seconds,
	total_steals = excluded.total_steals,
	single_stream = excluded.single_stream,
	reliability_score = excluded.reliability_score,
	reliability_grade = excluded.reliability_grade,
	budget_mode = excluded.budget_mode,
	metered_cap_bytes = excluded.metered_cap_bytes,
	max_conns = excluded.max_conns,
	scheduled_only = excluded.scheduled_only,
	source_page_url = excluded.source_page_url,
	headers_enc = excluded.headers_enc,
	has_auth_headers = excluded.has_auth_headers,
	sample_offset = excluded.sample_offset,
	sample_sha256 = excluded.sample_sha256,
	mux_progress = excluded.mux_progress,
	media_kind = excluded.media_kind,
	convert_preset = excluded.convert_preset,
	use_chrome_tls = excluded.use_chrome_tls,
	media_spec_json = excluded.media_spec_json,
	queue_id = excluded.queue_id,
	description = excluded.description,
	speed_limit_bps = excluded.speed_limit_bps,
	completion_action = excluded.completion_action,
	retry_count = excluded.retry_count,
	max_retries = excluded.max_retries,
	sha256 = excluded.sha256,
	error = excluded.error,
	updated_at = excluded.updated_at,
	completed_at = excluded.completed_at,
	ifaces_json = excluded.ifaces_json,
	xray_json = excluded.xray_json, file_id = excluded.file_id,
	managed_base = excluded.managed_base,
	attempt_route = excluded.attempt_route,
	resume_capability = excluded.resume_capability;
`,
		j.ID, j.URL, j.Filename, j.FinalPath, j.Category, j.RecipeID, string(j.Status), j.Priority,
		j.TotalSize, j.DownloadedBytes, j.ResumedBytes, j.SpeedBps, j.ETASeconds,
		j.TotalSteals, boolToInt(j.SingleStream), j.ReliabilityScore, j.ReliabilityGrade,
		string(j.BudgetMode), j.MeteredCapBytes, j.MaxConnsPerIface, boolToInt(j.ScheduledOnly),
		j.SourcePageURL, j.HeadersEnc, boolToInt(j.HasAuthHeaders), j.SampleOffset, j.SampleSHA256,
		j.MuxProgress, j.MediaKind, j.ConvertPreset, boolToInt(j.UseChromeTLS), j.MediaSpecJSON,
		j.QueueID, j.Description, j.SpeedLimitBps, j.CompletionAction, j.RetryCount, j.MaxRetries,
		j.SHA256, j.Error, j.CreatedAt, j.UpdatedAt, j.CompletedAt, string(ifacesJSON), string(xrayJSON), j.FileID, j.ManagedBase, string(routeJSON), j.ResumeCapability,
	)
	return err
}

func (s *Store) LoadJobs() ([]Job, error) {
	rows, err := s.db.Query(`
SELECT id, url, filename, final_path, category, recipe_id, status, priority,
       total_size, downloaded_bytes, resumed_bytes, speed_bps, eta_seconds,
       total_steals, single_stream, reliability_score, reliability_grade,
       budget_mode, metered_cap_bytes, max_conns, scheduled_only,
       source_page_url, headers_enc, has_auth_headers, sample_offset, sample_sha256,
       mux_progress, media_kind, convert_preset, use_chrome_tls, media_spec_json,
       queue_id, description, speed_limit_bps, completion_action, retry_count, max_retries,
       sha256, error, created_at, updated_at, completed_at, ifaces_json, xray_json, file_id, managed_base, attempt_route, resume_capability
FROM jobs
ORDER BY priority DESC, created_at ASC;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Job
	for rows.Next() {
		var j Job
		var statusStr, budgetStr, ifacesJSON, xrayJSON, routeJSON string
		var singleStream, schedOnly, hasAuth, useChromeTLS int
		if err := rows.Scan(
			&j.ID, &j.URL, &j.Filename, &j.FinalPath, &j.Category, &j.RecipeID, &statusStr, &j.Priority,
			&j.TotalSize, &j.DownloadedBytes, &j.ResumedBytes, &j.SpeedBps, &j.ETASeconds,
			&j.TotalSteals, &singleStream, &j.ReliabilityScore, &j.ReliabilityGrade,
			&budgetStr, &j.MeteredCapBytes, &j.MaxConnsPerIface, &schedOnly,
			&j.SourcePageURL, &j.HeadersEnc, &hasAuth, &j.SampleOffset, &j.SampleSHA256,
			&j.MuxProgress, &j.MediaKind, &j.ConvertPreset, &useChromeTLS, &j.MediaSpecJSON,
			&j.QueueID, &j.Description, &j.SpeedLimitBps, &j.CompletionAction, &j.RetryCount, &j.MaxRetries,
			&j.SHA256, &j.Error, &j.CreatedAt, &j.UpdatedAt, &j.CompletedAt, &ifacesJSON, &xrayJSON, &j.FileID, &j.ManagedBase, &routeJSON, &j.ResumeCapability,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(routeJSON), &j.AttemptRoute)
		j.Status = JobStatus(statusStr)
		j.BudgetMode = scheduler.BudgetMode(budgetStr)
		j.SingleStream = singleStream != 0
		j.ScheduledOnly = schedOnly != 0
		j.HasAuthHeaders = hasAuth != 0
		j.UseChromeTLS = useChromeTLS != 0
		_ = json.Unmarshal([]byte(ifacesJSON), &j.Interfaces)
		_ = json.Unmarshal([]byte(xrayJSON), &j.BlockMap)
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) DeleteJob(id string) error {
	_, err := s.db.Exec(`DELETE FROM jobs WHERE id = ?;`, id)
	return err
}

func (s *Store) SaveRecipe(r Recipe) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO recipes (id, name, builtin, data) VALUES (?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET name = excluded.name, builtin = excluded.builtin, data = excluded.data;`,
		r.ID, r.Name, boolToInt(r.Builtin), string(raw))
	return err
}

func (s *Store) LoadRecipes() ([]Recipe, error) {
	rows, err := s.db.Query(`SELECT data FROM recipes ORDER BY builtin DESC, name ASC;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Recipe
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var r Recipe
		if err := json.Unmarshal([]byte(raw), &r); err == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteRecipe(id string) error {
	res, err := s.db.Exec(`DELETE FROM recipes WHERE id = ? AND builtin = 0;`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("recipe %q not found or is built-in", id)
	}
	return nil
}

func (s *Store) LoadSettings(fallbackDownloadDir string) (Settings, error) {
	def := DefaultSettings(fallbackDownloadDir)
	var raw string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = 'global';`).Scan(&raw)
	if err == sql.ErrNoRows {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	var rawKeys map[string]json.RawMessage
	_ = json.Unmarshal([]byte(raw), &rawKeys)

	loaded := Settings{
		ConfirmBrowserDownloads: true,
		ShowTransferPopup:       true,
		ShowCompletePopup:       true,
		AutoCheckUpdates:        true,
	}
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		return def, err
	}
	if _, ok := rawKeys["capture_file_types"]; !ok {
		loaded.CaptureFileTypes = DefaultCaptureFileTypes()
	} else {
		loaded.CaptureFileTypes = NormalizeCaptureFileTypes(loaded.CaptureFileTypes)
	}
	if _, ok := rawKeys["excluded_sites"]; !ok {
		loaded.ExcludedSites = DefaultExcludedSites()
	} else {
		loaded.ExcludedSites = NormalizeExcludedSites(loaded.ExcludedSites)
	}
	if loaded.DownloadDir == "" {
		loaded.DownloadDir = def.DownloadDir
	}
	if loaded.MaxConcurrentJobs <= 0 {
		loaded.MaxConcurrentJobs = def.MaxConcurrentJobs
	}
	if loaded.MaxConnsPerIface <= 0 {
		loaded.MaxConnsPerIface = def.MaxConnsPerIface
	}
	if loaded.InterfacePrefs == nil {
		loaded.InterfacePrefs = make(map[string]InterfacePref)
	}
	loaded.Polite = loaded.Polite.Normalize()
	loaded.Budget = loaded.Budget.Normalize()
	return loaded, nil
}

func (s *Store) SaveSettings(st Settings) error {
	if st.InterfacePrefs == nil {
		st.InterfacePrefs = make(map[string]InterfacePref)
	}
	st.Polite = st.Polite.Normalize()
	st.Budget = st.Budget.Normalize()
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO settings (key, value) VALUES ('global', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value;`, string(raw))
	return err
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) seedBuiltinCategories() error {
	for _, c := range BuiltinCategories() {
		var exists int
		if err := s.db.QueryRow(`SELECT COUNT(1) FROM categories WHERE id = ?;`, c.ID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if err := s.SaveCategory(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) SaveCategory(c CategoryRule) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO categories (id, name, builtin, data) VALUES (?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET name = excluded.name, builtin = excluded.builtin, data = excluded.data;`,
		c.ID, c.Name, boolToInt(c.Builtin), string(raw))
	return err
}

func (s *Store) LoadCategories() ([]CategoryRule, error) {
	rows, err := s.db.Query(`SELECT data FROM categories ORDER BY builtin DESC, name ASC;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CategoryRule
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c CategoryRule
		if err := json.Unmarshal([]byte(raw), &c); err == nil {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteCategory(id string) error {
	res, err := s.db.Exec(`DELETE FROM categories WHERE id = ? AND builtin = 0;`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("category %q not found or is built-in", id)
	}
	return nil
}

func (s *Store) seedBuiltinQueues() error {
	for _, q := range BuiltinQueues() {
		var exists int
		if err := s.db.QueryRow(`SELECT COUNT(1) FROM queues WHERE id = ?;`, q.ID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if err := s.SaveQueue(q); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) SaveQueue(q DownloadQueue) error {
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO queues (id, name, builtin, data) VALUES (?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET name = excluded.name, builtin = excluded.builtin, data = excluded.data;`,
		q.ID, q.Name, boolToInt(q.Builtin), string(raw))
	return err
}

func (s *Store) LoadQueues() ([]DownloadQueue, error) {
	rows, err := s.db.Query(`SELECT data FROM queues ORDER BY builtin DESC, name ASC;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DownloadQueue
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var q DownloadQueue
		if err := json.Unmarshal([]byte(raw), &q); err == nil {
			out = append(out, q)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteQueue(id string) error {
	res, err := s.db.Exec(`DELETE FROM queues WHERE id = ? AND builtin = 0;`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("queue %q not found or is built-in", id)
	}
	return nil
}
