package torrent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	bt "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	btstorage "github.com/anacrolix/torrent/storage"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/storage"
	"golang.org/x/time/rate"
)

// FileInfo describes a file inside a torrent or magnet metadata payload.
type FileInfo struct {
	Index          int    `json:"index"`
	Path           string `json:"path"`
	Length         int64  `json:"length"`
	BytesCompleted int64  `json:"bytes_completed"`
	Selected       bool   `json:"selected"`
}

// ProbeInfo summarizes inspected torrent/magnet metadata prior to adding.
type ProbeInfo struct {
	InfoHash   string     `json:"info_hash"`
	Name       string     `json:"name"`
	SourceType string     `json:"source_type"`
	TotalBytes int64      `json:"total_bytes"`
	Files      []FileInfo `json:"files,omitempty"`
}

// AddRequest configures adding a magnet URI or .torrent payload.
type AddRequest struct {
	MagnetOrPath    string   `json:"magnet_or_path,omitempty"`
	TorrentBase64   string   `json:"torrent_base64,omitempty"`
	SaveDir         string   `json:"save_dir,omitempty"`
	SelectedFiles   []int    `json:"selected_files,omitempty"`
	InterfaceID     string   `json:"interface_id,omitempty"`
	SeedRatioLimit  float64  `json:"seed_ratio_limit,omitempty"`
	AutoStopSeeding bool     `json:"auto_stop_seeding,omitempty"`
	DownloadLimit   int64    `json:"download_limit_bps,omitempty"`
	UploadLimit     int64    `json:"upload_limit_bps,omitempty"`
	StartPaused     bool     `json:"start_paused,omitempty"`
	PeerAddrs       []string `json:"peer_addrs,omitempty"` // optional direct peers
}

// Snapshot is the live UI/API view of a torrent job including Kill-Switch telemetry.
type Snapshot struct {
	ID                string     `json:"id"`
	InfoHash          string     `json:"info_hash"`
	Name              string     `json:"name"`
	Status            Status     `json:"status"`
	SaveDir           string     `json:"save_dir"`
	BoundIfaceID      string     `json:"bound_iface_id"`
	BoundIfaceName    string     `json:"bound_iface_name"`
	KillSwitchArmed   bool       `json:"kill_switch_armed"`
	KillSwitchTripped bool       `json:"kill_switch_tripped"`
	KillSwitchReason  string     `json:"kill_switch_reason,omitempty"`
	TotalBytes        int64      `json:"total_bytes"`
	DownloadedBytes   int64      `json:"downloaded_bytes"`
	UploadedBytes     int64      `json:"uploaded_bytes"`
	DownloadBps       float64    `json:"download_bps"`
	UploadBps         float64    `json:"upload_bps"`
	ShareRatio        float64    `json:"share_ratio"`
	SeedRatioLimit    float64    `json:"seed_ratio_limit"`
	AutoStopSeeding   bool       `json:"auto_stop_seeding"`
	PeersConnected    int        `json:"peers_connected"`
	Seeders           int        `json:"seeders"`
	Leechers          int        `json:"leechers"`
	TotalPieces       int        `json:"total_pieces"`
	CompletedPieces   int        `json:"completed_pieces"`
	Files             []FileInfo `json:"files,omitempty"`
	Error             string     `json:"error,omitempty"`
	CreatedAt         int64      `json:"created_at"`
	UpdatedAt         int64      `json:"updated_at"`
}

// ManagerOptions configures the single-interface kill-switched Torrent Manager.
type ManagerOptions struct {
	Store            *Store
	DefaultSaveDir   string
	ManagedBase      func() string // trusted desktop setting, never supplied by torrent metadata
	DiscoverFunc     func() ([]netif.Interface, error)
	Monitor          netif.Monitor
	PreferredIfaceID string
	DialOverride     DialFunc
	ClientConfigHook func(*bt.ClientConfig)
	ListenPort       int // 0 = ephemeral
}

type managedEntry struct {
	rec         Record
	tor         *bt.Torrent
	prevDLBytes int64
	prevULBytes int64
	dlBps       float64
	ulBps       float64
	lastSample  time.Time
}

// Manager orchestrates BitTorrent/Magnet downloads pinned strictly to a single
// unlimited interface with an automatic Kill-Switch on link drop.
type Manager struct {
	store            *Store
	defaultSaveDir   string
	managedBase      func() string
	discoverFunc     func() ([]netif.Interface, error)
	monitor          netif.Monitor
	preferredIfaceID string
	dialOverride     DialFunc
	cfgHook          func(*bt.ClientConfig)
	listenPort       int

	mu             sync.Mutex
	ks             *KillSwitch
	client         *bt.Client
	clientSaveDir  string
	storeImpl      btstorage.ClientImplCloser
	dlLimiter      *rate.Limiter
	ulLimiter      *rate.Limiter
	entries        map[string]*managedEntry
	monSubCh       <-chan netif.InterfaceEvent
	monUnsubscribe func()
	ctx            context.Context
	cancel         context.CancelFunc
	wg             sync.WaitGroup
}

// NewManager opens/initializes a Torrent Manager from store.
func NewManager(opts ManagerOptions) (*Manager, error) {
	if opts.Store == nil {
		return nil, fmt.Errorf("torrent.NewManager: Store is required")
	}
	saveDir := strings.TrimSpace(opts.DefaultSaveDir)
	if saveDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			saveDir = filepath.Join(home, "Downloads", "Nexora", "Torrents")
		} else {
			saveDir = filepath.Join("downloads", "Torrents")
		}
	}
	_ = os.MkdirAll(saveDir, 0o755)

	discover := opts.DiscoverFunc
	if discover == nil {
		discover = netif.DiscoverActiveIPv4
	}

	if opts.ManagedBase == nil {
		opts.ManagedBase = func() string { return saveDir }
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		store:            opts.Store,
		defaultSaveDir:   saveDir,
		managedBase:      opts.ManagedBase,
		discoverFunc:     discover,
		monitor:          opts.Monitor,
		preferredIfaceID: opts.PreferredIfaceID,
		dialOverride:     opts.DialOverride,
		cfgHook:          opts.ClientConfigHook,
		listenPort:       opts.ListenPort,
		ks:               NewKillSwitch(opts.DialOverride),
		dlLimiter:        rate.NewLimiter(rate.Inf, 256*1024),
		ulLimiter:        rate.NewLimiter(rate.Inf, 256*1024),
		entries:          make(map[string]*managedEntry),
		ctx:              ctx,
		cancel:           cancel,
	}

	if loaded, err := opts.Store.LoadAll(); err == nil {
		for _, rec := range loaded {
			r := rec
			if r.ManagedBase == "" {
				r.ManagedBase = opts.ManagedBase()
			}
			m.entries[r.ID] = &managedEntry{rec: r, lastSample: time.Now()}
		}
	}

	if opts.Monitor != nil {
		if sub, ok := opts.Monitor.(netif.Subscriber); ok {
			m.monSubCh, m.monUnsubscribe = sub.Subscribe()
		} else {
			m.monSubCh = opts.Monitor.Events()
		}
	}

	m.wg.Add(1)
	go m.loop()
	return m, nil
}

// Close shuts down the torrent client cleanly and flushes state.
func (m *Manager) Close() error {
	m.cancel()
	m.wg.Wait()
	if m.monUnsubscribe != nil {
		m.monUnsubscribe()
	}

	m.mu.Lock()
	cl := m.client
	st := m.storeImpl
	for _, e := range m.entries {
		_ = m.store.Save(e.rec)
	}
	m.client = nil
	m.storeImpl = nil
	m.mu.Unlock()

	if cl != nil {
		cl.Close()
	}
	if st != nil {
		_ = st.Close()
	}
	return nil
}

// Probe parses a magnet URI or .torrent file (path or raw bytes) without starting transfers.
func (m *Manager) Probe(magnetOrPath string, rawTorrent []byte) (*ProbeInfo, error) {
	s := strings.TrimSpace(magnetOrPath)
	if len(rawTorrent) > 0 {
		mi, err := metainfo.Load(bytes.NewReader(rawTorrent))
		if err != nil {
			return nil, fmt.Errorf("parse torrent bytes: %w", err)
		}
		info, err := mi.UnmarshalInfo()
		if err != nil {
			return nil, fmt.Errorf("unmarshal torrent info: %w", err)
		}
		files := make([]FileInfo, 0, len(info.UpvertedFiles()))
		for idx, f := range info.UpvertedFiles() {
			files = append(files, FileInfo{
				Index:    idx,
				Path:     filepath.Join(append([]string{info.Name}, f.Path...)...),
				Length:   f.Length,
				Selected: true,
			})
		}
		return &ProbeInfo{
			InfoHash:   mi.HashInfoBytes().HexString(),
			Name:       info.Name,
			SourceType: "file",
			TotalBytes: info.TotalLength(),
			Files:      files,
		}, nil
	}

	if strings.HasPrefix(strings.ToLower(s), "magnet:?") {
		mag, err := metainfo.ParseMagnetUri(s)
		if err != nil {
			return nil, fmt.Errorf("parse magnet URI: %w", err)
		}
		name := mag.DisplayName
		if name == "" {
			name = mag.InfoHash.HexString()
		}
		return &ProbeInfo{
			InfoHash:   mag.InfoHash.HexString(),
			Name:       name,
			SourceType: "magnet",
		}, nil
	}

	if s != "" {
		raw, err := os.ReadFile(s)
		if err != nil {
			return nil, fmt.Errorf("read torrent file: %w", err)
		}
		return m.Probe("", raw)
	}
	return nil, fmt.Errorf("magnet URI, file path, or .torrent bytes required")
}

// Add registers a torrent or magnet job pinned strictly to an unlimited interface.
func (m *Manager) Add(req AddRequest) (Snapshot, error) {
	var rawBytes []byte
	if req.TorrentBase64 != "" {
		dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.TorrentBase64))
		if err != nil {
			return Snapshot{}, fmt.Errorf("decode torrent base64: %w", err)
		}
		rawBytes = dec
	} else if req.MagnetOrPath != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.MagnetOrPath)), "magnet:?") {
		data, err := os.ReadFile(strings.TrimSpace(req.MagnetOrPath))
		if err != nil {
			return Snapshot{}, fmt.Errorf("read torrent file: %w", err)
		}
		rawBytes = data
	}

	probe, err := m.Probe(req.MagnetOrPath, rawBytes)
	if err != nil {
		return Snapshot{}, err
	}

	saveDir := strings.TrimSpace(req.SaveDir)
	if saveDir == "" {
		saveDir = m.defaultSaveDir
	}
	_ = os.MkdirAll(saveDir, 0o755)

	ifc, err := m.ensureClientLocked(req.InterfaceID, saveDir)
	if err != nil {
		return Snapshot{}, err
	}

	sourceData := strings.TrimSpace(req.MagnetOrPath)
	if len(rawBytes) > 0 {
		sourceData = base64.StdEncoding.EncodeToString(rawBytes)
	}

	status := StatusDownloading
	if req.StartPaused {
		status = StatusPaused
	}

	rec := Record{
		ManagedBase:     m.managedBase(),
		ID:              newTorrentID(),
		InfoHash:        probe.InfoHash,
		Name:            probe.Name,
		SourceType:      probe.SourceType,
		SourceData:      sourceData,
		SaveDir:         saveDir,
		BoundIfaceID:    ifc.StableID(),
		BoundIfaceName:  ifc.FriendlyName,
		Status:          status,
		SelectedFiles:   append([]int(nil), req.SelectedFiles...),
		TotalBytes:      probe.TotalBytes,
		SeedRatioLimit:  req.SeedRatioLimit,
		AutoStopSeeding: req.AutoStopSeeding,
		DownloadLimit:   req.DownloadLimit,
		UploadLimit:     req.UploadLimit,
		CreatedAt:       time.Now().Unix(),
		UpdatedAt:       time.Now().Unix(),
	}

	entry := &managedEntry{rec: rec, lastSample: time.Now()}
	if err := m.attachTorrentLocked(entry, rawBytes, req.PeerAddrs); err != nil {
		return Snapshot{}, err
	}

	if err := m.store.Save(entry.rec); err != nil {
		return Snapshot{}, err
	}

	m.mu.Lock()
	m.entries[entry.rec.ID] = entry
	snap := m.snapshotEntryLocked(entry)
	m.mu.Unlock()
	return snap, nil
}

// UpdateFiles updates selective file download priorities for an existing torrent.
func (m *Manager) UpdateFiles(id string, selected []int) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return Snapshot{}, fmt.Errorf("torrent %q not found", id)
	}
	e.rec.SelectedFiles = append([]int(nil), selected...)
	if e.tor != nil && e.tor.Info() != nil {
		applyFileSelection(e.tor, e.rec.SelectedFiles)
	}
	_ = m.store.Save(e.rec)
	return m.snapshotEntryLocked(e), nil
}

// Pause pauses a downloading or seeding torrent cleanly.
func (m *Manager) Pause(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return Snapshot{}, fmt.Errorf("torrent %q not found", id)
	}
	if e.tor != nil {
		e.tor.DisallowDataDownload()
		e.tor.DisallowDataUpload()
	}
	e.rec.Status = StatusPaused
	_ = m.store.Save(e.rec)
	return m.snapshotEntryLocked(e), nil
}

// Resume re-arms the bound interface (refusing metered adapters) and resumes torrent transfers.
func (m *Manager) Resume(id string) (Snapshot, error) {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("torrent %q not found", id)
	}
	prefID := e.rec.BoundIfaceID
	saveDir := e.rec.SaveDir
	m.mu.Unlock()

	ifc, err := m.ensureClientLocked(prefID, saveDir)
	if err != nil {
		return Snapshot{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	e.rec.BoundIfaceID = ifc.StableID()
	e.rec.BoundIfaceName = ifc.FriendlyName
	e.rec.Error = ""
	if e.tor == nil {
		var rawBytes []byte
		if e.rec.SourceType == "file" {
			rawBytes, _ = base64.StdEncoding.DecodeString(e.rec.SourceData)
		}
		m.mu.Unlock()
		attachErr := m.attachTorrentLocked(e, rawBytes, nil)
		m.mu.Lock()
		if attachErr != nil {
			return Snapshot{}, attachErr
		}
	}
	if e.tor != nil {
		e.tor.AllowDataDownload()
		e.tor.AllowDataUpload()
		if e.tor.Info() != nil {
			applyFileSelection(e.tor, e.rec.SelectedFiles)
		}
	}
	e.rec.Status = StatusDownloading
	_ = m.store.Save(e.rec)
	return m.snapshotEntryLocked(e), nil
}

// StopSeeding halts uploading while keeping completed downloaded files intact.
func (m *Manager) StopSeeding(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return Snapshot{}, fmt.Errorf("torrent %q not found", id)
	}
	if e.tor != nil {
		e.tor.DisallowDataUpload()
		e.tor.DisallowDataDownload()
	}
	if e.rec.DownloadedBytes >= e.rec.TotalBytes && e.rec.TotalBytes > 0 {
		if e.rec.Status == StatusDownloading {
			m.refreshCompletedFolders(e)
		}
		e.rec.Status = StatusCompleted
	} else {
		e.rec.Status = StatusPaused
	}
	_ = m.store.Save(e.rec)
	return m.snapshotEntryLocked(e), nil
}

// Delete removes a torrent from the manager and optionally removes downloaded files.
func (m *Manager) Delete(id string, deleteFiles bool) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("torrent %q not found", id)
	}
	delete(m.entries, id)
	tor := e.tor
	saveDir := e.rec.SaveDir
	m.mu.Unlock()

	if tor != nil {
		tor.Drop()
	}
	var err error
	if deleteFiles {
		err = m.store.removeOwned(id, saveDir)
	}
	if err == nil {
		err = m.store.Delete(id)
	}
	if err != nil {
		m.mu.Lock()
		e.tor = nil
		e.rec.Status = StatusPaused
		m.entries[id] = e
		m.mu.Unlock()
	}
	return err
}

// List returns snapshots of all managed torrents ordered newest-first.
func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, m.snapshotEntryLocked(e))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

// HandleInterfaceEvent processes OS network interface transitions; if the bound
// interface goes down or disappears, the hard Kill-Switch trips immediately.
func (m *Manager) HandleInterfaceEvent(ev netif.InterfaceEvent) {
	bound := m.ks.BoundInterface()
	if !m.ks.IsArmed() || bound.StableID() == "" {
		return
	}
	if ev.Interface.StableID() != bound.StableID() {
		return
	}
	if ev.Type == netif.EventRemoved || (ev.Type == netif.EventDegraded && ev.NewState == netif.HealthDown) {
		m.TripKillSwitch(fmt.Sprintf("bound interface %s unavailable (%s)", bound.FriendlyName, ev.Type))
	}
}

// TripKillSwitch engages the hard kill-switch, halts all active torrent
// peer/tracker traffic, and sets active jobs to StatusPausedKillSwitch.
func (m *Manager) TripKillSwitch(reason string) {
	m.ks.Trip(reason)

	m.mu.Lock()
	for _, e := range m.entries {
		if e.tor != nil {
			e.tor.DisallowDataDownload()
			e.tor.DisallowDataUpload()
			e.tor.Drop()
			e.tor = nil
		}
		if e.rec.Status == StatusDownloading || e.rec.Status == StatusSeeding {
			e.rec.Status = StatusPausedKillSwitch
			e.rec.Error = ErrKillSwitchTripped.Error()
			_ = m.store.Save(e.rec)
		}
	}
	cl := m.client
	st := m.storeImpl
	m.client = nil
	m.storeImpl = nil
	m.mu.Unlock()

	if cl != nil {
		cl.Close()
	}
	if st != nil {
		_ = st.Close()
	}
}

// KillSwitchDialer exposes the bound kill-switched DialContext for diagnostics/testing.
func (m *Manager) KillSwitchDialer() DialFunc {
	return m.ks.DialContext
}

func (m *Manager) pickUnlimitedInterface(preferredID string) (netif.Interface, error) {
	ifaces, err := m.discoverFunc()
	if err != nil {
		return netif.Interface{}, err
	}
	if len(ifaces) == 0 {
		return netif.Interface{}, fmt.Errorf("no active physical IPv4 interface available")
	}

	if preferredID != "" {
		for _, ifc := range ifaces {
			if strings.EqualFold(ifc.StableID(), preferredID) || strings.EqualFold(ifc.FriendlyName, preferredID) {
				if ifc.LikelyMetered {
					return netif.Interface{}, fmt.Errorf("%w: %s", ErrMeteredInterfaceBlocked, ifc.FriendlyName)
				}
				return ifc, nil
			}
		}
	}

	if m.preferredIfaceID != "" {
		for _, ifc := range ifaces {
			if !ifc.LikelyMetered && (strings.EqualFold(ifc.StableID(), m.preferredIfaceID) || strings.EqualFold(ifc.FriendlyName, m.preferredIfaceID)) {
				return ifc, nil
			}
		}
	}

	for _, ifc := range ifaces {
		if !ifc.LikelyMetered {
			return ifc, nil
		}
	}
	return netif.Interface{}, fmt.Errorf("%w: only metered interfaces (%s) detected", ErrMeteredInterfaceBlocked, ifaces[0].FriendlyName)
}

func (m *Manager) ensureClientLocked(preferredIfaceID, saveDir string) (netif.Interface, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing := m.client
	bound := m.ks.BoundInterface()
	tripped := m.ks.IsTripped()
	if existing != nil {
		if tripped {
			return netif.Interface{}, ErrKillSwitchTripped
		}
		if preferredIfaceID != "" && !strings.EqualFold(preferredIfaceID, bound.StableID()) && !strings.EqualFold(preferredIfaceID, bound.FriendlyName) {
			return netif.Interface{}, fmt.Errorf("torrent client already bound to %s", bound.FriendlyName)
		}
		if !strings.EqualFold(filepath.Clean(saveDir), filepath.Clean(m.clientSaveDir)) {
			return netif.Interface{}, fmt.Errorf("torrent client already uses save directory %s", m.clientSaveDir)
		}
		return bound, nil
	}

	ifc, err := m.pickUnlimitedInterface(preferredIfaceID)
	if err != nil {
		return netif.Interface{}, err
	}
	if err := m.ks.Arm(ifc); err != nil {
		return netif.Interface{}, err
	}

	storeImpl := btstorage.NewFileOpts(btstorage.NewFileClientOpts{
		ClientBaseDir:   saveDir,
		PieceCompletion: btstorage.NewMapPieceCompletion(),
		DisableMmap:     true,
	})

	cfg := bt.NewDefaultClientConfig()
	cfg.DataDir = saveDir
	cfg.DefaultStorage = storeImpl
	cfg.DisableIPv6 = true
	cfg.NoDefaultPortForwarding = true
	cfg.DisableWebtorrent = true
	cfg.DialForPeerConns = false // MUST use AddDialer(torrentDialerAdapter{ks}) ONLY
	cfg.HTTPDialContext = m.ks.DialContext
	cfg.Seed = true
	cfg.ListenPort = m.listenPort
	if ip4 := ifc.LocalIPv4.To4(); ip4 != nil {
		listenIP := ip4.String()
		cfg.ListenHost = func(string) string { return listenIP }
	}
	cfg.DownloadRateLimiter = m.dlLimiter
	cfg.UploadRateLimiter = m.ulLimiter
	if m.cfgHook != nil {
		m.cfgHook(cfg)
	}

	cl, err := bt.NewClient(cfg)
	if err != nil {
		_ = storeImpl.Close()
		return netif.Interface{}, fmt.Errorf("create bound torrent client: %w", err)
	}
	cl.AddDialer(torrentDialerAdapter{ks: m.ks})
	m.client = cl
	m.clientSaveDir = saveDir
	m.storeImpl = storeImpl
	return ifc, nil
}

func (m *Manager) attachTorrentLocked(e *managedEntry, rawBytes []byte, peerAddrs []string) error {
	m.mu.Lock()
	cl := m.client
	m.mu.Unlock()
	if cl == nil {
		return fmt.Errorf("torrent client not initialized")
	}

	var (
		spec *bt.TorrentSpec
		err  error
	)
	if len(rawBytes) > 0 {
		mi, mErr := metainfo.Load(bytes.NewReader(rawBytes))
		if mErr != nil {
			return mErr
		}
		spec, err = bt.TorrentSpecFromMetaInfoErr(mi)
	} else {
		spec, err = bt.TorrentSpecFromMagnetUri(e.rec.SourceData)
	}
	if err != nil {
		return fmt.Errorf("add torrent: %w", err)
	}

	backend := btstorage.NewFileOpts(btstorage.NewFileClientOpts{ClientBaseDir: e.rec.SaveDir, PieceCompletion: btstorage.NewMapPieceCompletion(), DisableMmap: true, KeepFileModes: true})
	spec.Storage = ownedStorage{backend, e.rec.SaveDir, e.rec.ID, m.store}
	t, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		return fmt.Errorf("attach torrent: %w", err)
	}
	e.tor = t
	if len(peerAddrs) > 0 {
		var peers []bt.PeerInfo
		for _, pa := range peerAddrs {
			if tcpAddr, rErr := net.ResolveTCPAddr("tcp4", pa); rErr == nil {
				peers = append(peers, bt.PeerInfo{Addr: tcpAddr})
			}
		}
		if len(peers) > 0 {
			t.AddPeers(peers)
		}
	}

	if e.rec.DownloadLimit > 0 {
		m.dlLimiter.SetLimit(rate.Limit(e.rec.DownloadLimit))
	}
	if e.rec.UploadLimit > 0 {
		m.ulLimiter.SetLimit(rate.Limit(e.rec.UploadLimit))
	}

	if e.rec.Status == StatusPaused || e.rec.Status == StatusPausedKillSwitch {
		t.DisallowDataDownload()
		t.DisallowDataUpload()
	} else {
		t.AllowDataDownload()
		t.AllowDataUpload()
		go func(tor *bt.Torrent, sel []int) {
			select {
			case <-tor.GotInfo():
				applyFileSelection(tor, sel)
			case <-m.ctx.Done():
			}
		}(t, append([]int(nil), e.rec.SelectedFiles...))
	}
	return nil
}

func applyFileSelection(t *bt.Torrent, selected []int) {
	if t == nil || t.Info() == nil {
		return
	}
	if len(selected) == 0 {
		t.DownloadAll()
		return
	}
	wanted := make(map[int]bool, len(selected))
	for _, idx := range selected {
		wanted[idx] = true
	}
	for idx, f := range t.Files() {
		if wanted[idx] {
			f.SetPriority(bt.PiecePriorityNormal)
		} else {
			f.SetPriority(bt.PiecePriorityNone)
		}
	}
}

func (m *Manager) loop() {
	defer m.wg.Done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-m.ctx.Done():
			return
		case ev, ok := <-m.monSubCh:
			if ok {
				m.HandleInterfaceEvent(ev)
			} else {
				m.monSubCh = nil
				if m.ctx.Err() == nil {
					m.TripKillSwitch("network monitor subscription closed")
				}
			}
		case <-ticker.C:
			m.refreshMetrics()
		}
	}
}

func (m *Manager) refreshMetrics() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, e := range m.entries {
		if e.tor == nil {
			continue
		}
		if e.tor.Info() != nil {
			e.rec.Name = e.tor.Name()
			e.rec.TotalBytes = selectedTotalLength(e.tor, e.rec.SelectedFiles)
			e.rec.DownloadedBytes = selectedCompletedLength(e.tor, e.rec.SelectedFiles)

			st := e.tor.Stats()
			ul := st.BytesWrittenData.Int64()
			e.rec.UploadedBytes = ul

			dt := now.Sub(e.lastSample).Seconds()
			if dt > 0.1 {
				dlDelta := e.rec.DownloadedBytes - e.prevDLBytes
				ulDelta := ul - e.prevULBytes
				if dlDelta >= 0 {
					e.dlBps = float64(dlDelta) / dt
				}
				if ulDelta >= 0 {
					e.ulBps = float64(ulDelta) / dt
				}
				e.prevDLBytes = e.rec.DownloadedBytes
				e.prevULBytes = ul
				e.lastSample = now
			}

			if e.rec.DownloadedBytes > 0 {
				e.rec.ShareRatio = float64(e.rec.UploadedBytes) / float64(e.rec.DownloadedBytes)
			}

			if e.rec.Status == StatusDownloading && e.rec.TotalBytes > 0 && e.rec.DownloadedBytes >= e.rec.TotalBytes {
				m.refreshCompletedFolders(e)
				if e.rec.AutoStopSeeding {
					e.tor.DisallowDataUpload()
					e.rec.Status = StatusCompleted
				} else {
					e.rec.Status = StatusSeeding
				}
				_ = m.store.Save(e.rec)
			} else if e.rec.Status == StatusSeeding && e.rec.AutoStopSeeding && e.rec.SeedRatioLimit > 0 && e.rec.ShareRatio >= e.rec.SeedRatioLimit {
				e.tor.DisallowDataUpload()
				e.rec.Status = StatusCompleted
				_ = m.store.Save(e.rec)
			}
		}
	}
}

// Snapshot selected paths while the torrent is attached. Filesystem work
// never holds the manager lock, and seeding ticks do not refresh dates.
func (m *Manager) refreshCompletedFolders(e *managedEntry) {
	if e.tor == nil || e.tor.Info() == nil {
		return
	}
	dirs := make(map[string]string)
	selected := make(map[int]bool, len(e.rec.SelectedFiles))
	for _, i := range e.rec.SelectedFiles {
		selected[i] = true
	}
	for i, f := range e.tor.Files() {
		if len(selected) > 0 && !selected[i] {
			continue
		}
		rel := filepath.FromSlash(f.Path())
		if !filepath.IsLocal(rel) {
			continue
		}
		file := filepath.Join(e.rec.SaveDir, rel)
		dirs[filepath.Dir(file)] = file
	}
	base := e.rec.ManagedBase
	go func() {
		for _, file := range dirs {
			_ = storage.TouchDirChain(file, base)
		}
	}()
}

func selectedTotalLength(t *bt.Torrent, selected []int) int64 {
	if len(selected) == 0 {
		return t.Length()
	}
	wanted := make(map[int]bool, len(selected))
	for _, idx := range selected {
		wanted[idx] = true
	}
	var sum int64
	for idx, f := range t.Files() {
		if wanted[idx] {
			sum += f.Length()
		}
	}
	return sum
}

func selectedCompletedLength(t *bt.Torrent, selected []int) int64 {
	if len(selected) == 0 {
		return t.BytesCompleted()
	}
	wanted := make(map[int]bool, len(selected))
	for _, idx := range selected {
		wanted[idx] = true
	}
	var sum int64
	for idx, f := range t.Files() {
		if wanted[idx] {
			sum += f.BytesCompleted()
		}
	}
	return sum
}

func (m *Manager) snapshotEntryLocked(e *managedEntry) Snapshot {
	snap := Snapshot{
		ID:                e.rec.ID,
		InfoHash:          e.rec.InfoHash,
		Name:              e.rec.Name,
		Status:            e.rec.Status,
		SaveDir:           e.rec.SaveDir,
		BoundIfaceID:      e.rec.BoundIfaceID,
		BoundIfaceName:    e.rec.BoundIfaceName,
		KillSwitchArmed:   m.ks.IsArmed(),
		KillSwitchTripped: m.ks.IsTripped(),
		KillSwitchReason:  m.ks.Reason(),
		TotalBytes:        e.rec.TotalBytes,
		DownloadedBytes:   e.rec.DownloadedBytes,
		UploadedBytes:     e.rec.UploadedBytes,
		DownloadBps:       e.dlBps,
		UploadBps:         e.ulBps,
		ShareRatio:        e.rec.ShareRatio,
		SeedRatioLimit:    e.rec.SeedRatioLimit,
		AutoStopSeeding:   e.rec.AutoStopSeeding,
		Error:             e.rec.Error,
		CreatedAt:         e.rec.CreatedAt,
		UpdatedAt:         e.rec.UpdatedAt,
	}

	if e.tor != nil && e.tor.Info() != nil {
		st := e.tor.Stats()
		snap.PeersConnected = st.ActivePeers
		snap.Seeders = st.ConnectedSeeders
		if st.ActivePeers >= st.ConnectedSeeders {
			snap.Leechers = st.ActivePeers - st.ConnectedSeeders
		}
		snap.TotalPieces = e.tor.NumPieces()
		snap.CompletedPieces = st.PiecesComplete

		selMap := make(map[int]bool, len(e.rec.SelectedFiles))
		for _, idx := range e.rec.SelectedFiles {
			selMap[idx] = true
		}
		for idx, f := range e.tor.Files() {
			snap.Files = append(snap.Files, FileInfo{
				Index:          idx,
				Path:           f.DisplayPath(),
				Length:         f.Length(),
				BytesCompleted: f.BytesCompleted(),
				Selected:       len(selMap) == 0 || selMap[idx],
			})
		}
	}
	return snap
}

func newTorrentID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "tor-" + hex.EncodeToString(b[:])
}
