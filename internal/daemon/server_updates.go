package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/nexora-dl/nexora/internal/ipc"
	"github.com/nexora-dl/nexora/internal/updater"
)

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Updater == nil {
		writeJSON(w, http.StatusOK, updater.Status{
			CurrentVersion: s.cfg.Version,
			State:          "idle",
		})
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Updater.Status())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Updater == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("updater is not initialized"))
		return
	}
	st, err := s.cfg.Updater.CheckForUpdate(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  err.Error(),
			"status": st,
		})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Updater == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("updater is not initialized"))
		return
	}
	if r.URL.Query().Get("sync") == "true" {
		st, err := s.cfg.Updater.DownloadUpdate(r.Context())
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":  err.Error(),
				"status": st,
			})
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}

	cur := s.cfg.Updater.Status()
	if cur.State == "downloading" {
		writeJSON(w, http.StatusAccepted, cur)
		return
	}
	go func() {
		_, _ = s.cfg.Updater.DownloadUpdate(s.ctx)
	}()
	writeJSON(w, http.StatusAccepted, s.cfg.Updater.Status())
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Updater == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("updater is not initialized"))
		return
	}
	st, err := s.cfg.Updater.ApplyUpdate(context.Background())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":  err.Error(),
			"status": st,
		})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleNativeHostStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	status, err := ipc.GetNativeHostStatus(ipc.InstallOptions{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleNativeHostRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ChromeID     string   `json:"chrome_id"`
		EdgeID       string   `json:"edge_id"`
		BraveID      string   `json:"brave_id"`
		VivaldiID    string   `json:"vivaldi_id"`
		OperaID      string   `json:"opera_id"`
		FirefoxID    string   `json:"firefox_id"`
		ExtraOrigins []string `json:"extra_origins"`
		Auto         bool     `json:"auto"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body)
	}
	opts := ipc.InstallOptions{
		ChromeID:     strings.TrimSpace(body.ChromeID),
		EdgeID:       strings.TrimSpace(body.EdgeID),
		BraveID:      strings.TrimSpace(body.BraveID),
		VivaldiID:    strings.TrimSpace(body.VivaldiID),
		OperaID:      strings.TrimSpace(body.OperaID),
		ExtraOrigins: body.ExtraOrigins,
		Auto:         true,
	}
	if strings.TrimSpace(body.FirefoxID) != "" {
		opts.FirefoxIDs = []string{strings.TrimSpace(body.FirefoxID)}
	}
	status, err := ipc.InstallNativeHost(opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
