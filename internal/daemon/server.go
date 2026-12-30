// Package daemon implements Nexora's localhost-only authenticated HTTP/WebSocket
// API, embedded React Web UI, Windows ACL token file, Edge WebView2 launcher,
// and pure-Go Windows system tray.
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/queue"
	"github.com/nexora-dl/nexora/internal/torrent"
	"github.com/nexora-dl/nexora/internal/updater"
)

// Config configures the Nexora background daemon server.
type Config struct {
	Port        int
	DataDir     string
	Version     string
	Manager     *queue.Manager
	Torrents    *torrent.Manager
	Updater     *updater.Manager
	Token       string // optional; auto-generated if empty
	PipeName    string // optional; defaults to ipc.DefaultPipeName()
	DisablePipe bool
	OnOpenUI    func()
	LaunchPopup func(mode, targetID, popupURL string) error
	OnQuit      func()
}

// Server serves the authenticated REST + WebSocket API and embedded React UI
// strictly on 127.0.0.1, plus an owner-ACL Windows Named Pipe for browser IPC.
type Server struct {
	cfg      Config
	token    string
	port     int
	listener net.Listener
	httpSrv  *http.Server
	pipeSrv  *ipc.PipeServer
	ui       http.Handler

	upgrader websocket.Upgrader

	browserTickets sync.Map
	wsMu           sync.Mutex
	wsClients      map[*websocket.Conn]chan []byte

	transferViewsMu sync.Mutex
	transferViews   map[string]time.Time

	popupStateMu         sync.Mutex
	handoffMu            [64]sync.Mutex
	sessionInitiatedJobs map[string]time.Time
	completePopupShown   map[string]time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewServer creates and binds a localhost-only Server.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Manager == nil {
		return nil, fmt.Errorf("daemon.NewServer: Manager is required")
	}
	if cfg.DataDir == "" {
		cfg.DataDir = DefaultDataDir()
	}
	if cfg.Version == "" {
		cfg.Version = "1.5.1"
	}

	tok := cfg.Token
	if tok == "" {
		var err error
		tok, err = GenerateSessionToken()
		if err != nil {
			return nil, fmt.Errorf("generate session token: %w", err)
		}
	}

	bindAddr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", bindAddr, err)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:                  cfg,
		token:                tok,
		port:                 actualPort,
		listener:             ln,
		ui:                   webUIHandler(),
		wsClients:            make(map[*websocket.Conn]chan []byte),
		transferViews:        make(map[string]time.Time),
		sessionInitiatedJobs: make(map[string]time.Time),
		completePopupShown:   make(map[string]time.Time),
		ctx:                  ctx,
		cancel:               cancel,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  1024,
			WriteBufferSize: 16 * 1024,
			CheckOrigin: func(r *http.Request) bool {
				return isAllowedLocalHost(r.Host) && isAllowedOrigin(r.Header.Get("Origin"), r.Host)
			},
		},
	}

	info := DaemonInfo{
		Port:      actualPort,
		Token:     tok,
		PID:       os.Getpid(),
		StartedAt: time.Now().Unix(),
	}
	rawInfo, _ := json.MarshalIndent(info, "", "  ")
	if err := WriteOwnerOnlyFile(InfoPath(cfg.DataDir), rawInfo); err != nil {
		_ = ln.Close()
		cancel()
		return nil, fmt.Errorf("write daemon info: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/browser-ticket", s.issueBrowserTicket)
	mux.HandleFunc("GET /browser-launch", s.redeemBrowserTicket)
	mux.HandleFunc("/api/v1/health", s.handleHealth)
	mux.HandleFunc("/api/v1/shutdown", s.handleShutdown)
	mux.HandleFunc("/api/v1/interfaces", s.handleInterfaces)
	mux.HandleFunc("/api/v1/interfaces/probe", s.handleInterfacesProbe)
	mux.HandleFunc("/api/v1/routing/test", s.handleRoutingTest)
	mux.HandleFunc("/api/v1/preflight", s.handlePreflight)
	mux.HandleFunc("/api/v1/jobs/pause-all", s.handlePauseAll)
	mux.HandleFunc("/api/v1/jobs/", s.handleJobAction)
	mux.HandleFunc("/api/v1/jobs", s.handleJobs)
	mux.HandleFunc("/api/v1/recipes/", s.handleRecipeDelete)
	mux.HandleFunc("/api/v1/recipes", s.handleRecipes)
	mux.HandleFunc("/api/v1/categories/", s.handleCategoryDelete)
	mux.HandleFunc("/api/v1/categories", s.handleCategories)
	mux.HandleFunc("/api/v1/queues/", s.handleQueueAction)
	mux.HandleFunc("/api/v1/queues", s.handleQueues)
	mux.HandleFunc("/api/v1/torrents/probe", s.handleTorrentProbe)
	mux.HandleFunc("/api/v1/torrents/", s.handleTorrentAction)
	mux.HandleFunc("/api/v1/torrents", s.handleTorrents)
	mux.HandleFunc("/api/v1/pending/", s.handlePendingAction)
	mux.HandleFunc("/api/v1/media/probe", s.handleMediaProbe)
	mux.HandleFunc("/api/v1/media/download", s.handleMediaDownload)
	mux.HandleFunc("/api/v1/media", s.handleMedia)
	mux.HandleFunc("/api/v1/tools/status", s.handleToolsStatus)
	mux.HandleFunc("/api/v1/update/status", s.handleUpdateStatus)
	mux.HandleFunc("/api/v1/update/check", s.handleUpdateCheck)
	mux.HandleFunc("/api/v1/update/download", s.handleUpdateDownload)
	mux.HandleFunc("/api/v1/update/install", s.handleUpdateInstall)
	mux.HandleFunc("/api/v1/native-host/status", s.handleNativeHostStatus)
	mux.HandleFunc("/api/v1/native-host/register", s.handleNativeHostRegister)
	mux.HandleFunc("/api/v1/settings", s.handleSettings)
	mux.HandleFunc("/api/v1/events", s.handleWebSocket)
	mux.Handle("/", s.ui)

	s.httpSrv = &http.Server{
		Handler:           s.withSecurity(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if !cfg.DisablePipe {
		pipeSrv, pErr := ipc.StartPipeServer(cfg.PipeName, s.handlePipeMessage)
		if pErr != nil {
			_ = ln.Close()
			RemoveDaemonInfo(cfg.DataDir)
			cancel()
			return nil, fmt.Errorf("start named pipe server: %w", pErr)
		}
		s.pipeSrv = pipeSrv
	}

	cfg.Manager.SetOnJobCompleted(s.handleJobCompletedNotification)

	return s, nil
}

// PipeName returns the bound Named Pipe name (empty if disabled).
func (s *Server) PipeName() string {
	if s.pipeSrv == nil {
		return ""
	}
	return s.pipeSrv.PipeName()
}

// Port returns the bound 127.0.0.1 TCP port.
func (s *Server) Port() int {
	return s.port
}

// Token returns the session bearer token.
func (s *Server) Token() string {
	return s.token
}

// BaseURL returns http://127.0.0.1:<port>.
func (s *Server) BaseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", s.port)
}

// Browser fallback has no WebView2 init script. Exchange a single-use ticket
// on loopback instead of exposing the daemon bearer token in process listings.
func (s *Server) issueBrowserTicket(w http.ResponseWriter, r *http.Request) {
	ticket, err := GenerateSessionToken()
	if err != nil {
		http.Error(w, "browser launch unavailable", 500)
		return
	}
	s.browserTickets.Store(ticket, time.Now().Add(30*time.Second))
	time.AfterFunc(30*time.Second, func() { s.browserTickets.Delete(ticket) })
	json.NewEncoder(w).Encode(ticket)
}

func (s *Server) redeemBrowserTicket(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	expiry, ok := s.browserTickets.LoadAndDelete(q.Get("ticket"))
	if !ok || time.Now().After(expiry.(time.Time)) {
		http.Error(w, "Launch expired. Open Nexora again.", http.StatusGone)
		return
	}
	q.Del("ticket")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	token, _ := json.Marshal(s.token)
	fmt.Fprintf(w, `<!doctype html><script>sessionStorage.setItem("nexora_session_token",%s);location.replace("/?%s")</script>`, token, q.Encode())
}

// UIURL returns the authenticated launch URL for Edge WebView2 / browser.
func (s *Server) UIURL() string {
	return fmt.Sprintf("%s/?token=%s", s.BaseURL(), s.token)
}

// PopupURL returns an authenticated deep-link URL for standalone capture/transfer/complete windows.
func (s *Server) PopupURL(view, id string) string {
	return fmt.Sprintf("%s/?token=%s&view=%s&id=%s",
		s.BaseURL(),
		url.QueryEscape(s.token),
		url.QueryEscape(view),
		url.QueryEscape(id),
	)
}

func (s *Server) launchPopup(mode, targetID string) {
	u := s.PopupURL(mode, targetID)
	if s.cfg.LaunchPopup != nil {
		go func() { _ = s.cfg.LaunchPopup(mode, targetID, u) }()
		return
	}
	if exe, err := os.Executable(); err == nil && strings.HasSuffix(strings.ToLower(exe), ".test.exe") {
		return
	}
	go func() { _ = LaunchPopupWindow(mode, targetID, s.cfg.DataDir) }()
}

func (s *Server) recordTransferHeartbeat(jobID string) {
	s.transferViewsMu.Lock()
	s.transferViews[jobID] = time.Now()
	s.transferViewsMu.Unlock()
}

func (s *Server) markJobSessionInitiated(jobID string) {
	if jobID == "" {
		return
	}
	s.popupStateMu.Lock()
	if s.sessionInitiatedJobs != nil {
		s.sessionInitiatedJobs[jobID] = time.Now()
	}
	if s.completePopupShown != nil {
		delete(s.completePopupShown, jobID)
	}
	s.popupStateMu.Unlock()
}

func (s *Server) isJobSessionInitiated(jobID string) bool {
	if jobID == "" {
		return false
	}
	s.popupStateMu.Lock()
	_, ok := s.sessionInitiatedJobs[jobID]
	s.popupStateMu.Unlock()
	return ok
}

func (s *Server) markCompletePopupShownOnce(jobID string) bool {
	if jobID == "" {
		return false
	}
	s.popupStateMu.Lock()
	defer s.popupStateMu.Unlock()
	if s.completePopupShown == nil {
		s.completePopupShown = make(map[string]time.Time)
	}
	if _, already := s.completePopupShown[jobID]; already {
		return false
	}
	s.completePopupShown[jobID] = time.Now()
	return true
}

func (s *Server) isTransferPopupActive(jobID string) bool {
	s.transferViewsMu.Lock()
	defer s.transferViewsMu.Unlock()
	last, ok := s.transferViews[jobID]
	if !ok {
		return false
	}
	return time.Since(last) < 8*time.Second
}

func (s *Server) handleJobCompletedNotification(job queue.Job) {
	st := s.cfg.Manager.GetSettings()
	if !st.ShowCompletePopup {
		return
	}
	act := strings.ToLower(strings.TrimSpace(job.CompletionAction))
	if act != "" && act != "none" && act != "notify" && act != "show_complete" {
		return
	}
	if !s.isJobSessionInitiated(job.ID) {
		return
	}
	if s.isTransferPopupActive(job.ID) {
		go func() {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
				if s.markCompletePopupShownOnce(job.ID) {
					s.launchPopup("complete", job.ID)
				}
			}
		}()
		return
	}
	if !s.markCompletePopupShownOnce(job.ID) {
		return
	}
	s.launchPopup("complete", job.ID)
}

// Start begins serving HTTP/WebSocket requests and telemetry broadcasts.
func (s *Server) Start() {
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		if err := s.httpSrv.Serve(s.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = err
		}
	}()
	go s.broadcastLoop()
}

// Close gracefully shuts down HTTP/WebSocket listeners, Named Pipe, and removes daemon.json.
func (s *Server) Close() error {
	s.cancel()
	if s.pipeSrv != nil {
		_ = s.pipeSrv.Close()
	}
	s.wsMu.Lock()
	for conn := range s.wsClients {
		_ = conn.Close()
		delete(s.wsClients, conn)
	}
	s.wsMu.Unlock()

	shutCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	err := s.httpSrv.Shutdown(shutCtx)
	// Ensure any active WebSocket/streaming connections unblock immediately.
	_ = s.httpSrv.Close()
	RemoveDaemonInfo(s.cfg.DataDir)

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
	}
	return err
}

func (s *Server) withSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLocalHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if !isAllowedOrigin(r.Header.Get("Origin"), r.Host) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if !tokenMatches(extractRequestToken(r), s.token) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.cfg.Version,
		"pid":     os.Getpid(),
		"port":    s.port,
		"polite":  s.cfg.Manager.PoliteTelemetry(),
	})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if s.cfg.OnQuit != nil {
		go func() {
			time.Sleep(40 * time.Millisecond)
			s.cfg.OnQuit()
		}()
	} else {
		go func() { _ = s.Close() }()
	}
}

func (s *Server) handleInterfaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ifaces, err := s.cfg.Manager.InterfacesSnapshot(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"interfaces":     ifaces,
		"routing_status": s.cfg.Manager.RoutingStatus(r.Context()),
	})
}

func (s *Server) handleInterfacesProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ifaces, err := s.cfg.Manager.InterfacesSnapshot(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"interfaces":     ifaces,
		"routing_status": s.cfg.Manager.RoutingStatus(r.Context()),
	})
}

func (s *Server) handleRoutingTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		RoutingMode   dialer.RoutingMode `json:"routing_mode"`
		ProxyURL      string             `json:"proxy_url"`
		ProxyUsername string             `json:"proxy_username"`
		ProxyPassword string             `json:"proxy_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	mode := dialer.NormalizeRoutingMode(body.RoutingMode)
	override := dialer.RoutingConfig{
		Mode:          mode,
		ProxyURL:      strings.TrimSpace(body.ProxyURL),
		ProxyUsername: strings.TrimSpace(body.ProxyUsername),
		ProxyPassword: body.ProxyPassword,
	}
	res, dec := s.cfg.Manager.TestRouting(r.Context(), &override)
	sysProxy := dec.SystemProxyURL
	if sysProxy == "" && (mode == dialer.RoutingSystemVPN || dec.EffectiveMode == dialer.RoutingSystemVPN) {
		sysProxy = dialer.SanitizedProxyDisplay(dialer.EffectiveSystemProxyURL())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  res.Error == "" && res.PublicIP != "",
		"routing_mode":        mode,
		"effective_mode":      dec.EffectiveMode,
		"reason":              dec.Reason,
		"vpn_adapter_name":    dec.VPNAdapterName,
		"active_nic_count":    dec.ActiveNICCount,
		"public_ip":           res.PublicIP,
		"rtt_ms":              res.RTTMs,
		"endpoint":            res.Endpoint,
		"active_system_proxy": sysProxy,
		"error":               res.Error,
	})
}

func (s *Server) handlePreflight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	rep, cat, err := s.cfg.Manager.Preflight(r.Context(), body.URL)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	st := s.cfg.Manager.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"report":       rep,
		"category":     cat,
		"download_dir": st.DownloadDir,
	})
}

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"jobs": s.cfg.Manager.ListJobs()})
	case http.MethodPost:
		var req queue.AddJobRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		job, err := s.cfg.Manager.AddJob(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		s.markJobSessionInitiated(job.ID)
		writeJSON(w, http.StatusCreated, job)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePauseAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.cfg.Manager.PauseAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleJobAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/jobs/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}

	parts := strings.Split(rest, "/")
	id := parts[0]

	if len(parts) == 1 && r.Method == http.MethodDelete {
		delFiles := r.URL.Query().Get("delete_file") == "true"
		if err := s.cfg.Manager.DeleteJob(id, delFiles); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	if len(parts) == 1 && r.Method == http.MethodGet {
		j, ok := s.cfg.Manager.GetJob(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, j)
		return
	}

	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}

	action := parts[1]
	switch {
	case action == "pause" && r.Method == http.MethodPost:
		if err := s.cfg.Manager.PauseJob(id); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
	case action == "resume" && r.Method == http.MethodPost:
		if err := s.cfg.Manager.ResumeJob(id); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		s.markJobSessionInitiated(id)
	case action == "retry" && r.Method == http.MethodPost:
		if err := s.cfg.Manager.RetryJob(id); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		s.markJobSessionInitiated(id)
	case action == "cancel" && r.Method == http.MethodPost:
		if err := s.cfg.Manager.CancelJob(id); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
	case action == "refresh" && r.Method == http.MethodPost:
		var body struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers,omitempty"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		updated, err := s.cfg.Manager.RefreshJob(r.Context(), id, body.URL, body.Headers)
		if err != nil {
			if errors.Is(err, engine.ErrRefreshIdentityMismatch) {
				writeError(w, http.StatusConflict, err)
				return
			}
			writeError(w, http.StatusBadRequest, err)
			return
		}
		s.markJobSessionInitiated(id)
		writeJSON(w, http.StatusOK, updated)
		return
	case action == "priority" && r.Method == http.MethodPut:
		var body struct {
			Priority int `json:"priority"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if err := s.cfg.Manager.ReorderJob(id, body.Priority); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
	case action == "options" && r.Method == http.MethodPut:
		var patch queue.JobOptionsPatch
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&patch); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		updated, err := s.cfg.Manager.UpdateJobOptions(id, patch)
		if err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
		return
	case action == "open-folder" && r.Method == http.MethodPost:
		if err := s.cfg.Manager.OpenJobFolder(id); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case action == "open-file" && r.Method == http.MethodPost:
		j, ok := s.cfg.Manager.GetJob(id)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		if err := OpenFileDefault(j.FinalPath); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case action == "open-with" && r.Method == http.MethodPost:
		j, ok := s.cfg.Manager.GetJob(id)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		if err := OpenFileWithDialog(j.FinalPath); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case action == "copy-file" && r.Method == http.MethodPost:
		j, ok := s.cfg.Manager.GetJob(id)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		if err := CopyFileToClipboard(j.FinalPath); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case action == "popout" && r.Method == http.MethodPost:
		j, ok := s.cfg.Manager.GetJob(id)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		mode := strings.TrimSpace(r.URL.Query().Get("mode"))
		if mode == "" {
			if j.Status == queue.StatusCompleted {
				mode = "complete"
			} else {
				mode = "transfer"
			}
		}
		s.markJobSessionInitiated(id)
		s.launchPopup(mode, id)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": mode})
		return
	case action == "transfer-heartbeat" && r.Method == http.MethodPost:
		if _, ok := s.cfg.Manager.GetJob(id); !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		s.recordTransferHeartbeat(id)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case action == "completion-displayed" && r.Method == http.MethodPost:
		j, ok := s.cfg.Manager.GetJob(id)
		if !ok || j.Status != queue.StatusCompleted {
			http.Error(w, "job is not completed", http.StatusConflict)
			return
		}
		if !s.markCompletePopupShownOnce(id) {
			http.Error(w, "completion already displayed", http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	j, _ := s.cfg.Manager.GetJob(id)
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleRecipes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		recs, err := s.cfg.Manager.ListRecipes()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"recipes": recs})
	case http.MethodPut, http.MethodPost:
		var rec queue.Recipe
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&rec); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		saved, err := s.cfg.Manager.SaveRecipe(rec)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleRecipeDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/recipes/"), "/")
	if err := s.cfg.Manager.DeleteRecipe(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cats, err := s.cfg.Manager.ListCategories()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"categories": cats})
	case http.MethodPut, http.MethodPost:
		var cat queue.CategoryRule
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&cat); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		saved, err := s.cfg.Manager.SaveCategory(cat)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCategoryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/categories/"), "/")
	if err := s.cfg.Manager.DeleteCategory(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleQueues(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		qs, err := s.cfg.Manager.ListQueues()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"queues": qs})
	case http.MethodPut, http.MethodPost:
		var q queue.DownloadQueue
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&q); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		saved, err := s.cfg.Manager.SaveQueue(q)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleQueueAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/queues/"), "/")
	parts := strings.Split(rest, "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	if len(parts) == 1 && r.Method == http.MethodGet {
		queues, err := s.cfg.Manager.ListQueues()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, q := range queues {
			if q.ID == id {
				writeJSON(w, http.StatusOK, q)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if err := s.cfg.Manager.DeleteQueue(id); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "reorder" && r.Method == http.MethodPost {
		var body struct {
			JobIDs []string `json:"job_ids"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if err := s.cfg.Manager.ReorderQueueJobs(id, body.JobIDs); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (s *Server) handlePendingAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/pending/"), "/")
	parts := strings.Split(rest, "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	if len(parts) == 1 && r.Method == http.MethodGet {
		pc, ok := s.cfg.Manager.GetPendingConfirmation(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, pc)
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if !s.cfg.Manager.DismissPendingDownload(id) {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "confirm" && r.Method == http.MethodPost {
		var overrides queue.AddJobRequest
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&overrides)
		job, err := s.cfg.Manager.ConfirmPendingDownload(id, &overrides)
		if err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		s.markJobSessionInitiated(job.ID)
		writeJSON(w, http.StatusCreated, job)
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (s *Server) handleTorrents(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Torrents == nil {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"torrents": []any{}})
			return
		}
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("torrent engine not initialized"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"torrents": s.cfg.Torrents.List()})
	case http.MethodPost:
		var req torrent.AddRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		snap, err := s.cfg.Torrents.Add(req)
		if err != nil {
			if errors.Is(err, torrent.ErrMeteredInterfaceBlocked) {
				writeError(w, http.StatusUnprocessableEntity, err)
				return
			}
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, snap)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTorrentProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Torrents == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("torrent engine not initialized"))
		return
	}
	var req torrent.AddRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	info, err := s.cfg.Torrents.Probe(req.MagnetOrPath, nil)
	if err != nil && req.TorrentBase64 != "" {
		raw, dErr := decodeBase64Flexible(req.TorrentBase64)
		if dErr == nil {
			info, err = s.cfg.Torrents.Probe("", raw)
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleTorrentAction(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Torrents == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("torrent engine not initialized"))
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/torrents/"), "/")
	parts := strings.Split(rest, "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	if len(parts) == 1 && r.Method == http.MethodGet {
		for _, tor := range s.cfg.Torrents.List() {
			if tor.ID == id {
				writeJSON(w, http.StatusOK, tor)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		delFiles := r.URL.Query().Get("delete_files") == "true"
		if err := s.cfg.Torrents.Delete(id, delFiles); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if len(parts) != 2 || r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var (
		snap torrent.Snapshot
		err  error
	)
	switch parts[1] {
	case "files":
		var body struct {
			SelectedFiles []int `json:"selected_files"`
		}
		if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		snap, err = s.cfg.Torrents.UpdateFiles(id, body.SelectedFiles)
	case "pause":
		snap, err = s.cfg.Torrents.Pause(id)
	case "resume":
		snap, err = s.cfg.Torrents.Resume(id)
	case "stop-seeding":
		snap, err = s.cfg.Torrents.StopSeeding(id)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"media": s.cfg.Manager.ListDetectedMedia()})
}

func (s *Server) handleToolsStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, media.CheckToolsStatus(r.Context()))
}

func (s *Server) handleMediaProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL          string            `json:"url"`
		Headers      map[string]string `json:"headers,omitempty"`
		PlaylistMode bool              `json:"playlist_mode,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	info, err := s.cfg.Manager.ProbeMedia(r.Context(), body.URL, body.Headers, body.PlaylistMode)
	if err != nil {
		switch {
		case errors.Is(err, media.ErrDRMProtected):
			writeError(w, http.StatusUnprocessableEntity, err)
		case errors.Is(err, media.ErrLiveStreamUnsupported):
			writeError(w, http.StatusBadRequest, err)
		case errors.Is(err, media.ErrToolNotFound):
			writeError(w, http.StatusServiceUnavailable, err)
		default:
			writeError(w, http.StatusBadGateway, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleMediaDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req queue.AddMediaJobRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	job, err := s.cfg.Manager.AddMediaJob(r.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, media.ErrDRMProtected):
			writeError(w, http.StatusUnprocessableEntity, err)
		case errors.Is(err, media.ErrToolNotFound):
			writeError(w, http.StatusServiceUnavailable, err)
		default:
			writeError(w, http.StatusBadRequest, err)
		}
		return
	}
	s.markJobSessionInitiated(job.ID)
	writeJSON(w, http.StatusCreated, job)
}

// A bounded set of locks keeps lookups behind the corresponding add, even
// across native connections. Unrelated IDs can usually proceed independently.
func (s *Server) handoffLock(id string) *sync.Mutex {
	hash := sha256.Sum256([]byte(id))
	return &s.handoffMu[int(hash[0])%len(s.handoffMu)]
}

func (s *Server) handlePipeMessage(ctx context.Context, msg ipc.Message) ipc.Response {
	if msg.Type != ipc.MsgAddDownload {
		return s.handlePipeMessageUncached(ctx, msg)
	}
	msg.RequestID = strings.TrimSpace(msg.RequestID)
	if msg.RequestID == "" || len(msg.RequestID) > 128 {
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        false,
			ErrorCode: ipc.ErrCodeInternal,
			Error:     "request_id is required",
		}
	}
	lock := s.handoffLock(msg.RequestID)
	lock.Lock()
	defer lock.Unlock()

	sum := sha256.Sum256(msg.Payload)
	payloadHash := hex.EncodeToString(sum[:])

	if existing, found, err := s.cfg.Manager.LookupBrowserHandoff(msg.RequestID); err != nil {
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        false,
			ErrorCode: ipc.ErrCodeInternal,
			Error:     err.Error(),
		}
	} else if found {
		if existing.PayloadHash != payloadHash {
			return ipc.Response{
				Version:   ipc.ProtocolVersion,
				RequestID: msg.RequestID,
				OK:        false,
				ErrorCode: ipc.ErrCodeInternal,
				Error:     "request ID reused with different payload",
			}
		}
		var response ipc.Response
		if existing.Response != "" && json.Unmarshal([]byte(existing.Response), &response) == nil {
			if response.RequestID == "" {
				response.RequestID = msg.RequestID
			}
			if response.Version == 0 {
				response.Version = ipc.ProtocolVersion
			}
			return response
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        false,
			ErrorCode: ipc.ErrCodeInternal,
			Error:     "earlier handoff outcome is unknown; check Nexora before retrying",
		}
	}

	reject := func(code ipc.ErrorCode, message string) ipc.Response {
		resp := ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        false,
			ErrorCode: code,
			Error:     message,
		}
		encoded, _ := json.Marshal(resp)
		_, _, _ = s.cfg.Manager.RecordRejectedBrowserHandoff(queue.HandoffRecord{
			RequestID:   msg.RequestID,
			PayloadHash: payloadHash,
			ErrorCode:   string(code),
			Response:    string(encoded),
		})
		return resp
	}

	var p ipc.AddDownloadPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return reject(ipc.ErrCodeInvalidURL, err.Error())
	}
	parsedURL, uErr := url.Parse(strings.TrimSpace(p.URL))
	if uErr != nil || parsedURL == nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return reject(ipc.ErrCodeInvalidURL, "only valid http/https URLs are supported")
	}

	st := s.cfg.Manager.GetSettings()
	if queue.IsInternalBrowserArtifact(p.URL, p.Filename) || queue.MatchesExcludedSite(p.URL, st.ExcludedSites) {
		return reject(ipc.ErrCodeExcluded, "ignored internal browser/system update download")
	}

	req := queue.AddJobRequest{
		URL:           p.URL,
		Filename:      p.Filename,
		SourcePageURL: p.SourcePageURL,
		TotalSize:     p.ContentLength,
		Headers:       p.Headers,
	}

	if st.ConfirmBrowserDownloads {
		pc, rec, replayed, err := s.cfg.Manager.AcceptBrowserHandoffPending(
			msg.RequestID,
			payloadHash,
			req,
			func(pc queue.PendingConfirmation) (string, error) {
				b, mErr := json.Marshal(ipc.Response{
					Version:   ipc.ProtocolVersion,
					RequestID: msg.RequestID,
					OK:        true,
					Payload:   ipc.MarshalPayload(map[string]any{"pending_id": pc.ID, "confirm": true, "filename": pc.SuggestedName}),
				})
				return string(b), mErr
			},
		)
		if err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInternal, Error: err.Error()}
		}
		if replayed {
			var response ipc.Response
			if rec.Response != "" && json.Unmarshal([]byte(rec.Response), &response) == nil {
				return response
			}
		}
		s.launchPopup("capture", pc.ID)
		var out ipc.Response
		_ = json.Unmarshal([]byte(rec.Response), &out)
		return out
	}

	job, rec, replayed, err := s.cfg.Manager.AcceptBrowserHandoffJob(
		msg.RequestID,
		payloadHash,
		req,
		func(j queue.Job) (string, error) {
			b, mErr := json.Marshal(ipc.Response{
				Version:   ipc.ProtocolVersion,
				RequestID: msg.RequestID,
				OK:        true,
				Payload:   ipc.MarshalPayload(map[string]any{"job_id": j.ID, "filename": j.Filename}),
			})
			return string(b), mErr
		},
	)
	if err != nil {
		return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInternal, Error: err.Error()}
	}
	if replayed {
		var response ipc.Response
		if rec.Response != "" && json.Unmarshal([]byte(rec.Response), &response) == nil {
			return response
		}
	}
	s.markJobSessionInitiated(job.ID)
	if st.ShowTransferPopup {
		s.launchPopup("transfer", job.ID)
	}
	var out ipc.Response
	_ = json.Unmarshal([]byte(rec.Response), &out)
	return out
}

func (s *Server) handlePipeMessageUncached(ctx context.Context, msg ipc.Message) ipc.Response {
	switch msg.Type {
	case ipc.MsgPing:
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload: ipc.MarshalPayload(ipc.StatusPayload{
				Status:  "ok",
				Version: s.cfg.Version,
			}),
		}

	case ipc.MsgStatus:
		jobs := s.cfg.Manager.ListJobs()
		activeCnt := 0
		completedCnt := 0
		refreshCnt := 0
		for _, j := range jobs {
			if j.Status == queue.StatusActive || j.Status == queue.StatusQueued || j.Status == queue.StatusMuxing {
				activeCnt++
			} else if j.Status == queue.StatusCompleted {
				completedCnt++
			} else if j.Status == queue.StatusNeedsRefresh {
				refreshCnt++
			}
		}
		dec := s.cfg.Manager.RoutingStatus(ctx)
		routeLabel := "Auto: Direct"
		switch dec.EffectiveMode {
		case dialer.RoutingSystemVPN:
			if dec.Reason == "vpn_adapter" || dec.Reason == "system_proxy" || dec.ConfiguredMode == dialer.RoutingSystemVPN {
				routeLabel = "Auto: VPN"
			} else {
				routeLabel = "Direct"
			}
		case dialer.RoutingCustomProxy:
			routeLabel = "Custom Proxy"
		case dialer.RoutingDirectMultiNIC:
			if dec.ActiveNICCount >= 2 {
				routeLabel = fmt.Sprintf("Dual-ISP (%d)", dec.ActiveNICCount)
			} else {
				routeLabel = "Multi-NIC"
			}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload: ipc.MarshalPayload(ipc.StatusPayload{
				Status:            "ok",
				Version:           s.cfg.Version,
				ActiveJobs:        activeCnt,
				CompletedJobs:     completedCnt,
				TotalJobs:         len(jobs),
				NeedsRefreshCount: refreshCnt,
				RoutingLabel:      routeLabel,
			}),
		}

	case ipc.MsgGetHandoffStatus:
		var p ipc.GetHandoffStatusPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInternal, Error: err.Error()}
		}
		reqID := strings.TrimSpace(p.RequestID)
		if reqID == "" {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInternal, Error: "request_id is required"}
		}
		lock := s.handoffLock(reqID)
		lock.Lock()
		defer lock.Unlock()
		rec, found, err := s.cfg.Manager.LookupBrowserHandoff(reqID)
		if err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInternal, Error: err.Error()}
		}
		if !found {
			return ipc.Response{
				Version:   ipc.ProtocolVersion,
				RequestID: msg.RequestID,
				OK:        true,
				Payload: ipc.MarshalPayload(ipc.HandoffStatusPayload{
					RequestID: reqID,
					State:     ipc.HandoffStateAbsent,
				}),
			}
		}
		state := ipc.HandoffStatusState(rec.State)
		if state == "" {
			var prior ipc.Response
			if rec.Response != "" && json.Unmarshal([]byte(rec.Response), &prior) == nil {
				if prior.OK {
					state = ipc.HandoffStateAccepted
				} else {
					state = ipc.HandoffStateRejected
				}
			} else {
				return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, ErrorCode: ipc.ErrCodeInternal, Error: "handoff outcome unknown"}
			}
		}
		errMsg := ""
		if state == ipc.HandoffStateRejected && rec.Response != "" {
			var prior ipc.Response
			if json.Unmarshal([]byte(rec.Response), &prior) == nil {
				errMsg = prior.Error
			}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload: ipc.MarshalPayload(ipc.HandoffStatusPayload{
				RequestID: reqID,
				State:     state,
				JobID:     rec.JobID,
				PendingID: rec.PendingID,
				ErrorCode: ipc.ErrorCode(rec.ErrorCode),
				Error:     errMsg,
			}),
		}

	case ipc.MsgAddMediaDownload:
		var p ipc.AddMediaDownloadPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInvalidURL, Error: err.Error()}
		}
		parsedURL, uErr := url.Parse(strings.TrimSpace(p.URL))
		if uErr != nil || parsedURL == nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInvalidURL, Error: "only valid http/https media URLs are supported"}
		}
		title := strings.TrimSpace(p.Title)
		if title == "" {
			title = strings.TrimSpace(p.Filename)
		}
		quality := strings.TrimSpace(p.Quality)
		if quality == "" {
			quality = "best"
		}
		mCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		job, err := s.cfg.Manager.AddMediaJob(mCtx, queue.AddMediaJobRequest{
			URL:      p.URL,
			Title:    title,
			MimeType: p.MimeType,
			Quality:  quality,
			Headers:  p.Headers,
		})
		if err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, ErrorCode: ipc.ErrCodeInternal, Error: err.Error()}
		}
		s.markJobSessionInitiated(job.ID)
		if s.cfg.Manager.GetSettings().ShowTransferPopup {
			s.launchPopup("transfer", job.ID)
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload: ipc.MarshalPayload(map[string]any{
				"job_id":     job.ID,
				"filename":   job.Filename,
				"media_kind": job.MediaKind,
			}),
		}

	case ipc.MsgGetCaptureRules:
		st := s.cfg.Manager.GetSettings()
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload: ipc.MarshalPayload(ipc.CaptureRulesPayload{
				CaptureFileTypes:        st.CaptureFileTypes,
				ExcludedSites:           st.ExcludedSites,
				ShowTransferPopup:       st.ShowTransferPopup,
				ConfirmBrowserDownloads: st.ConfirmBrowserDownloads,
			}),
		}

	case ipc.MsgAddBatchDownloads:
		var p ipc.AddBatchDownloadsPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		st := s.cfg.Manager.GetSettings()
		var ids []string
		for _, item := range p.Items {
			if strings.TrimSpace(item.URL) == "" {
				continue
			}
			if queue.IsInternalBrowserArtifact(item.URL, item.Filename) || queue.MatchesExcludedSite(item.URL, st.ExcludedSites) {
				continue
			}
			j, err := s.cfg.Manager.AddJob(queue.AddJobRequest{
				URL:           item.URL,
				Filename:      item.Filename,
				SourcePageURL: item.SourcePageURL,
				TotalSize:     item.ContentLength,
				Headers:       item.Headers,
			})
			if err == nil {
				s.markJobSessionInitiated(j.ID)
				ids = append(ids, j.ID)
			}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload:   ipc.MarshalPayload(map[string]any{"queued": len(ids), "job_ids": ids}),
		}

	case ipc.MsgAddTorrent:
		if s.cfg.Torrents == nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: "torrent engine unavailable"}
		}
		var p ipc.AddTorrentPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		snap, err := s.cfg.Torrents.Add(torrent.AddRequest{
			MagnetOrPath:  p.MagnetOrPath,
			TorrentBase64: p.TorrentBase64,
		})
		if err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload:   ipc.MarshalPayload(map[string]any{"torrent_id": snap.ID, "name": snap.Name}),
		}

	case ipc.MsgGetProgress:
		jobs := s.cfg.Manager.ListJobs()
		items := make([]ipc.ProgressSummaryItem, 0, len(jobs))
		for _, j := range jobs {
			if j.Status == queue.StatusActive || j.Status == queue.StatusQueued || j.Status == queue.StatusMuxing {
				items = append(items, ipc.ProgressSummaryItem{
					ID:              j.ID,
					Filename:        j.Filename,
					Status:          string(j.Status),
					TotalSize:       j.TotalSize,
					DownloadedBytes: j.DownloadedBytes,
					SpeedBps:        j.SpeedBps,
				})
				if len(items) >= 5 {
					break
				}
			}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload:   ipc.MarshalPayload(map[string]any{"items": items}),
		}

	case ipc.MsgRefreshJob:
		var p ipc.RefreshJobPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		job, err := s.cfg.Manager.RefreshJob(ctx, p.JobID, p.URL, p.Headers)
		if err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload:   ipc.MarshalPayload(map[string]any{"job_id": job.ID, "status": job.Status}),
		}

	case ipc.MsgOpenUI:
		if s.cfg.OnOpenUI != nil {
			go s.cfg.OnOpenUI()
		} else {
			go func() { _ = LaunchAppWindow(s.cfg.DataDir) }()
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload:   ipc.MarshalPayload(map[string]any{"port": s.port}),
		}

	case ipc.MsgMediaDetected:
		var p ipc.MediaDetectedPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		s.cfg.Manager.RecordDetectedMedia(queue.DetectedMedia{
			URL:           p.URL,
			Filename:      p.Filename,
			MimeType:      p.MimeType,
			ContentLength: p.ContentLength,
			SourcePageURL: p.SourcePageURL,
			TabTitle:      p.TabTitle,
			Headers:       p.Headers,
		})
		return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: true}

	default:
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        false,
			Error:     fmt.Sprintf("unknown message type %q", msg.Type),
		}
	}
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	isTestBinary := false
	exePath, exeErr := os.Executable()
	if exeErr == nil && strings.HasSuffix(strings.ToLower(exePath), ".test.exe") {
		isTestBinary = true
	}

	switch r.Method {
	case http.MethodGet:
		st := s.cfg.Manager.GetSettings()
		if !isTestBinary {
			st.RunOnStartup = IsRunOnStartupEnabled()
		}
		writeJSON(w, http.StatusOK, queue.SanitizeSettingsForAPI(st))
	case http.MethodPut:
		var st queue.Settings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&st); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		updated, err := s.cfg.Manager.UpdateSettings(st)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if !isTestBinary && exeErr == nil {
			if err := SetRunOnStartup(updated.RunOnStartup, exePath); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, queue.SanitizeSettingsForAPI(updated))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	out := make(chan []byte, 1)
	done := make(chan struct{})
	s.wsMu.Lock()
	s.wsClients[conn] = out
	s.wsMu.Unlock()
	defer func() {
		s.wsMu.Lock()
		delete(s.wsClients, conn)
		s.wsMu.Unlock()
		close(done)
		conn.Close()
	}()
	go func() {
		defer conn.Close()
		write := func(payload []byte) error {
			if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
				return err
			}
			return conn.WriteMessage(websocket.TextMessage, payload)
		}
		if initial, err := s.buildTelemetryFrame(r.Context()); err == nil && write(initial) != nil {
			return
		}
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-done:
				return
			case payload := <-out:
				if write(payload) != nil {
					return
				}
			}
		}
	}()
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (s *Server) broadcast(payload []byte) {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	for _, out := range s.wsClients {
		select {
		case <-out:
		default:
		}
		out <- payload // one producer under wsMu, one free slot
	}
}

func (s *Server) prunePopupState(now time.Time) {
	cutoff := now.Add(-24 * time.Hour)
	prune := func(entries map[string]time.Time) {
		for id, at := range entries {
			if at.Before(cutoff) {
				delete(entries, id)
			}
		}
	}
	s.popupStateMu.Lock()
	prune(s.sessionInitiatedJobs)
	prune(s.completePopupShown)
	s.popupStateMu.Unlock()
	s.transferViewsMu.Lock()
	prune(s.transferViews)
	s.transferViewsMu.Unlock()
}

func (s *Server) broadcastLoop() {
	defer s.wg.Done()
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-prune.C:
			s.prunePopupState(now)
		case <-ticker.C:
			s.wsMu.Lock()
			count := len(s.wsClients)
			s.wsMu.Unlock()
			if count == 0 {
				continue
			}

			payload, err := s.buildTelemetryFrame(s.ctx)
			if err != nil {
				continue
			}

			s.broadcast(payload)
		}
	}
}

func (s *Server) buildTelemetryFrame(ctx context.Context) ([]byte, error) {
	jobs := s.cfg.Manager.ListJobs()
	ifaces, _ := s.cfg.Manager.InterfacesSnapshot(ctx, false)
	polite := s.cfg.Manager.PoliteTelemetry()
	settings := queue.SanitizeSettingsForAPI(s.cfg.Manager.GetSettings())

	var totalSpeed float64
	needsRefreshCount := 0
	ifaceSpeeds := make(map[string]float64)
	for _, j := range jobs {
		if j.Status == queue.StatusActive {
			if len(j.Interfaces) > 0 {
				var jobSum float64
				for _, ip := range j.Interfaces {
					ifaceSpeeds[ip.Name] += ip.SpeedBps
					jobSum += ip.SpeedBps
				}
				totalSpeed += jobSum
			} else {
				totalSpeed += j.SpeedBps
			}
		} else if j.Status == queue.StatusNeedsRefresh {
			needsRefreshCount++
		}
	}

	var torrents []torrent.Snapshot
	if s.cfg.Torrents != nil {
		torrents = s.cfg.Torrents.List()
	}
	queues, _ := s.cfg.Manager.ListQueues()
	categories, _ := s.cfg.Manager.ListCategories()

	var updateStatus updater.Status
	if s.cfg.Updater != nil {
		updateStatus = s.cfg.Updater.Status()
	} else {
		updateStatus = updater.Status{
			CurrentVersion: s.cfg.Version,
			State:          "idle",
		}
	}

	return json.Marshal(map[string]any{
		"type":                  "telemetry",
		"timestamp":             time.Now().UnixMilli(),
		"jobs":                  jobs,
		"interfaces":            ifaces,
		"routing_status":        s.cfg.Manager.RoutingStatus(ctx),
		"polite":                polite,
		"settings":              settings,
		"total_speed_bps":       totalSpeed,
		"interface_speeds":      ifaceSpeeds,
		"needs_refresh_count":   needsRefreshCount,
		"media":                 s.cfg.Manager.ListDetectedMedia(),
		"torrents":              torrents,
		"queues":                queues,
		"categories":            categories,
		"pending_confirmations": s.cfg.Manager.ListPendingConfirmations(),
		"update":                updateStatus,
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func decodeBase64Flexible(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
}
