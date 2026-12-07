// Package ipc implements Nexora's versioned Native Messaging framing,
// ACL-secured Windows Named Pipe client/server, and browser-to-daemon relay.
package ipc

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

const (
	ProtocolVersion       = 1
	MaxNativeMessageBytes = 1024 * 1024 // Browser Native Messaging host-to-browser limit (1 MiB)
)

// MessageType identifies an IPC command between browser extension / native
// host and the Nexora daemon.
type MessageType string

const (
	MsgPing              MessageType = "ping"
	MsgStatus            MessageType = "status"
	MsgAddDownload       MessageType = "add_download"
	MsgAddBatchDownloads MessageType = "add_batch_downloads"
	MsgAddTorrent        MessageType = "add_torrent"
	MsgGetProgress       MessageType = "get_progress"
	MsgRefreshJob        MessageType = "refresh_job"
	MsgOpenUI            MessageType = "open_ui"
	MsgMediaDetected     MessageType = "media_detected"
	MsgGetCaptureRules   MessageType = "get_capture_rules"
)

// Message is the versioned request envelope sent over Native Messaging and Named Pipes.
type Message struct {
	Version   int             `json:"version"`
	RequestID string          `json:"request_id,omitempty"`
	Type      MessageType     `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// Response is the versioned reply envelope returned to the caller.
type Response struct {
	Version   int             `json:"version"`
	RequestID string          `json:"request_id,omitempty"`
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// AddDownloadPayload carries browser-intercepted download metadata and auth headers.
type AddDownloadPayload struct {
	URL           string            `json:"url"`
	Filename      string            `json:"filename,omitempty"`
	SourcePageURL string            `json:"source_page_url,omitempty"`
	ContentLength int64             `json:"content_length,omitempty"`
	MimeType      string            `json:"mime_type,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
}

// RefreshJobPayload carries a refreshed URL and headers for an expired job.
type RefreshJobPayload struct {
	JobID   string            `json:"job_id"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// MediaDetectedPayload carries a sniffed media/stream candidate from a browser tab.
type MediaDetectedPayload struct {
	URL           string            `json:"url"`
	Filename      string            `json:"filename,omitempty"`
	MimeType      string            `json:"mime_type,omitempty"`
	ContentLength int64             `json:"content_length,omitempty"`
	SourcePageURL string            `json:"source_page_url,omitempty"`
	TabTitle      string            `json:"tab_title,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
}

// AddBatchDownloadsPayload submits multiple selected links from a browser tab.
type AddBatchDownloadsPayload struct {
	Items []AddDownloadPayload `json:"items"`
}

// AddTorrentPayload submits a magnet URI or torrent file path/base64 from a browser.
type AddTorrentPayload struct {
	MagnetOrPath  string `json:"magnet_or_path"`
	TorrentBase64 string `json:"torrent_base64,omitempty"`
}

// ProgressSummaryItem provides lightweight active download progress for browser overlays.
type ProgressSummaryItem struct {
	ID              string  `json:"id"`
	Filename        string  `json:"filename"`
	Status          string  `json:"status"`
	TotalSize       int64   `json:"total_size"`
	DownloadedBytes int64   `json:"downloaded_bytes"`
	SpeedBps        float64 `json:"speed_bps"`
}

// StatusPayload describes daemon health and interception readiness.
type StatusPayload struct {
	Status            string `json:"status"`
	Version           string `json:"version"`
	ActiveJobs        int    `json:"active_jobs"`
	CompletedJobs     int    `json:"completed_jobs"`
	TotalJobs         int    `json:"total_jobs"`
	NeedsRefreshCount int    `json:"needs_refresh_count"`
	RoutingLabel      string `json:"routing_label,omitempty"`
}

// CaptureRulesPayload syncs Nexora desktop interception preferences to browser extensions.
type CaptureRulesPayload struct {
	CaptureFileTypes        []string `json:"capture_file_types"`
	ExcludedSites           []string `json:"excluded_sites"`
	ShowTransferPopup       bool     `json:"show_transfer_popup"`
	ConfirmBrowserDownloads bool     `json:"confirm_browser_downloads"`
}

// ReadFramed reads one 4-byte little-endian length-prefixed JSON frame.
func ReadFramed(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(lenBuf[:])
	if n == 0 {
		return nil, fmt.Errorf("ipc: empty frame (length 0)")
	}
	if n > MaxNativeMessageBytes {
		return nil, fmt.Errorf("ipc: frame length %d exceeds max %d bytes", n, MaxNativeMessageBytes)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// WriteFramed writes one 4-byte little-endian length-prefixed JSON frame.
func WriteFramed(w io.Writer, payload []byte) error {
	if len(payload) == 0 {
		return fmt.Errorf("ipc: cannot write empty frame")
	}
	if len(payload) > MaxNativeMessageBytes {
		return fmt.Errorf("ipc: frame length %d exceeds max %d bytes", len(payload), MaxNativeMessageBytes)
	}
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// MarshalPayload encodes v into json.RawMessage.
func MarshalPayload(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	return b
}
