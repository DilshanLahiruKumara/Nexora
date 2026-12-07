// Package daemon implements Nexora's localhost-only authenticated HTTP/WebSocket
// API, embedded React Web UI, Windows ACL token file, Edge WebView2 launcher,
// and pure-Go Windows system tray.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/queue"
)

// Config configures the Nexora background daemon server.
type Config struct {
	Port        int
	DataDir     string
	Version     string
	Manager     *queue.Manager
	Token       string // optional; auto-generated if empty
	PipeName    string // optional; defaults to ipc.DefaultPipeName()
	DisablePipe bool
	OnOpenUI    func()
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

	wsMu      sync.Mutex
	wsClients map[*websocket.Conn]struct{}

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
		cfg.Version = "0.4.0"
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
		cfg:       cfg,
		token:     tok,
		port:      actualPort,
		listener:  ln,
		ui:        webUIHandler(),
		wsClients: make(map[*websocket.Conn]struct{}),
		ctx:       ctx,
		cancel:    cancel,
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
	mux.HandleFunc("/api/v1/health", s.handleHealth)
	mux.HandleFunc("/api/v1/interfaces", s.handleInterfaces)
	mux.HandleFunc("/api/v1/interfaces/probe", s.handleInterfacesProbe)
	mux.HandleFunc("/api/v1/preflight", s.handlePreflight)
	mux.HandleFunc("/api/v1/jobs/pause-all", s.handlePauseAll)
	mux.HandleFunc("/api/v1/jobs/", s.handleJobAction)
	mux.HandleFunc("/api/v1/jobs", s.handleJobs)
	mux.HandleFunc("/api/v1/recipes/", s.handleRecipeDelete)
	mux.HandleFunc("/api/v1/recipes", s.handleRecipes)
	mux.HandleFunc("/api/v1/media/probe", s.handleMediaProbe)
	mux.HandleFunc("/api/v1/media/download", s.handleMediaDownload)
	mux.HandleFunc("/api/v1/media", s.handleMedia)
	mux.HandleFunc("/api/v1/tools/status", s.handleToolsStatus)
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

// UIURL returns the authenticated launch URL for Edge WebView2 / browser.
func (s *Server) UIURL() string {
	return fmt.Sprintf("%s/?token=%s", s.BaseURL(), s.token)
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

	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := s.httpSrv.Shutdown(shutCtx)
	RemoveDaemonInfo(s.cfg.DataDir)
	s.wg.Wait()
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
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": ifaces})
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
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": ifaces})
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
	case action == "retry" && r.Method == http.MethodPost:
		if err := s.cfg.Manager.RetryJob(id); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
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
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) handlePipeMessage(ctx context.Context, msg ipc.Message) ipc.Response {
	switch msg.Type {
	case ipc.MsgPing, ipc.MsgStatus:
		jobs := s.cfg.Manager.ListJobs()
		activeCnt := 0
		refreshCnt := 0
		for _, j := range jobs {
			if j.Status == queue.StatusActive {
				activeCnt++
			} else if j.Status == queue.StatusNeedsRefresh {
				refreshCnt++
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
				TotalJobs:         len(jobs),
				NeedsRefreshCount: refreshCnt,
			}),
		}

	case ipc.MsgAddDownload:
		var p ipc.AddDownloadPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		job, err := s.cfg.Manager.AddJob(queue.AddJobRequest{
			URL:           p.URL,
			Filename:      p.Filename,
			SourcePageURL: p.SourcePageURL,
			TotalSize:     p.ContentLength,
			Headers:       p.Headers,
		})
		if err != nil {
			return ipc.Response{Version: ipc.ProtocolVersion, RequestID: msg.RequestID, OK: false, Error: err.Error()}
		}
		return ipc.Response{
			Version:   ipc.ProtocolVersion,
			RequestID: msg.RequestID,
			OK:        true,
			Payload:   ipc.MarshalPayload(map[string]any{"job_id": job.ID, "filename": job.Filename}),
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
			go func() { _ = LaunchAppWindow(s.UIURL()) }()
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
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.cfg.Manager.GetSettings())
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
		writeJSON(w, http.StatusOK, updated)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	s.wsMu.Lock()
	s.wsClients[conn] = struct{}{}
	s.wsMu.Unlock()

	// Send immediate initial telemetry frame.
	if payload, err := s.buildTelemetryFrame(r.Context()); err == nil {
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = conn.WriteMessage(websocket.TextMessage, payload)
	}

	// Read loop detects client disconnect.
	go func() {
		defer func() {
			s.wsMu.Lock()
			delete(s.wsClients, conn)
			s.wsMu.Unlock()
			_ = conn.Close()
		}()
		for {
			if _, _, rErr := conn.ReadMessage(); rErr != nil {
				return
			}
		}
	}()
}

func (s *Server) broadcastLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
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

			s.wsMu.Lock()
			for conn := range s.wsClients {
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
					_ = conn.Close()
					delete(s.wsClients, conn)
				}
			}
			s.wsMu.Unlock()
		}
	}
}

func (s *Server) buildTelemetryFrame(ctx context.Context) ([]byte, error) {
	jobs := s.cfg.Manager.ListJobs()
	ifaces, _ := s.cfg.Manager.InterfacesSnapshot(ctx, false)
	polite := s.cfg.Manager.PoliteTelemetry()
	settings := s.cfg.Manager.GetSettings()

	var totalSpeed float64
	needsRefreshCount := 0
	ifaceSpeeds := make(map[string]float64)
	for _, j := range jobs {
		if j.Status == queue.StatusActive {
			totalSpeed += j.SpeedBps
			for _, ip := range j.Interfaces {
				ifaceSpeeds[ip.Name] += ip.SpeedBps
			}
		} else if j.Status == queue.StatusNeedsRefresh {
			needsRefreshCount++
		}
	}

	return json.Marshal(map[string]any{
		"type":                "telemetry",
		"timestamp":           time.Now().UnixMilli(),
		"jobs":                jobs,
		"interfaces":          ifaces,
		"polite":              polite,
		"settings":            settings,
		"total_speed_bps":     totalSpeed,
		"interface_speeds":    ifaceSpeeds,
		"needs_refresh_count": needsRefreshCount,
		"media":               s.cfg.Manager.ListDetectedMedia(),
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
