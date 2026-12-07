package testserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ChaosConfig configures synthetic file serving and fault injection modes.
type ChaosConfig struct {
	Size         int64
	Seed         uint64
	Filename     string
	ETag         string
	LastModified string

	// Fault injection modes:
	IgnoreRange            bool
	MutateETagAfterBytes   int64
	ThrottlePerIPBps       map[string]int64
	DefaultThrottleBps     int64
	Inject429EveryN        int
	Max429Count            int
	RetryAfterSeconds      int
	IPBoundSignedRedirects bool
	StallClientID          string
	StallAfterBytes        int64
	StallDuration          time.Duration
	DropEveryN             int
	DropAfterBytes         int64
	MaxDrops               int
}

// Stats captures server request and fault-injection counters.
type Stats struct {
	Requests       int64
	RangeRequests  int64
	BytesServed    int64
	Status429Count int64
	Status403Count int64
	DropsCount     int64
}

// ChaosHandler implements http.Handler with programmable fault injection.
type ChaosHandler struct {
	cfg           ChaosConfig
	expectedSHA   string
	hmacSecret    []byte
	mutatedETag   string
	mutatedLastMd string

	mu            sync.Mutex
	requests      atomic.Int64
	rangeRequests atomic.Int64
	bytesServed   atomic.Int64
	status429     atomic.Int64
	status403     atomic.Int64
	drops         atomic.Int64
}

// NewHandler constructs a standalone ChaosHandler usable with net/http.Server.
func NewHandler(cfg ChaosConfig) *ChaosHandler {
	if cfg.Size < 0 {
		cfg.Size = 0
	}
	if cfg.Seed == 0 {
		cfg.Seed = defaultSeed
	}
	if cfg.Filename == "" {
		cfg.Filename = "nexora-chaos.bin"
	}
	if cfg.ETag == "" {
		cfg.ETag = fmt.Sprintf(`"nexora-%x-%d"`, cfg.Seed, cfg.Size)
	}
	if cfg.LastModified == "" {
		cfg.LastModified = "Mon, 07 Dec 2026 00:00:00 GMT"
	}
	if cfg.RetryAfterSeconds <= 0 {
		cfg.RetryAfterSeconds = 1
	}

	return &ChaosHandler{
		cfg:           cfg,
		expectedSHA:   ComputeSHA256(cfg.Seed, cfg.Size),
		hmacSecret:    []byte("nexora-chaos-signing-key"),
		mutatedETag:   `"nexora-mutated-v2"`,
		mutatedLastMd: "Tue, 08 Dec 2026 00:00:00 GMT",
	}
}

// Server wraps an httptest.Server backed by ChaosHandler.
type Server struct {
	Handler *ChaosHandler
	HTTP    *httptest.Server
}

// New starts an httptest.Server configured with cfg.
func New(cfg ChaosConfig) *Server {
	h := NewHandler(cfg)
	ts := httptest.NewServer(h)
	return &Server{
		Handler: h,
		HTTP:    ts,
	}
}

// URL returns the base server URL.
func (s *Server) URL() string {
	return s.HTTP.URL
}

// FileURL returns the full URL for the virtual test file.
func (s *Server) FileURL() string {
	return s.HTTP.URL + "/file/" + url.PathEscape(s.Handler.cfg.Filename)
}

// ExpectedSHA256 returns the precomputed SHA-256 hex digest of the file.
func (s *Server) ExpectedSHA256() string {
	return s.Handler.expectedSHA
}

// Stats returns a snapshot of server request/fault counters.
func (s *Server) Stats() Stats {
	return s.Handler.Stats()
}

// Close shuts down the test server.
func (s *Server) Close() {
	s.HTTP.Close()
}

// ExpectedSHA256 returns the precomputed SHA-256 hex digest of the file.
func (h *ChaosHandler) ExpectedSHA256() string {
	return h.expectedSHA
}

// Stats returns current server counters.
func (h *ChaosHandler) Stats() Stats {
	return Stats{
		Requests:       h.requests.Load(),
		RangeRequests:  h.rangeRequests.Load(),
		BytesServed:    h.bytesServed.Load(),
		Status429Count: h.status429.Load(),
		Status403Count: h.status403.Load(),
		DropsCount:     h.drops.Load(),
	}
}

func (h *ChaosHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.requests.Add(1)
	clientID := h.clientKey(r)

	// 1. IP-bound signed redirects.
	if h.cfg.IPBoundSignedRedirects {
		if !strings.HasPrefix(r.URL.Path, "/signed") {
			tok := h.signClient(clientID)
			target := fmt.Sprintf("/signed/%s?client=%s&token=%s",
				url.PathEscape(h.cfg.Filename), url.QueryEscape(clientID), tok)
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		q := r.URL.Query()
		qClient := q.Get("client")
		qToken := q.Get("token")
		if qClient == "" || qClient != clientID || qToken != h.signClient(qClient) {
			h.status403.Add(1)
			http.Error(w, "forbidden: signed token bound to different client IP", http.StatusForbidden)
			return
		}
	}

	activeETag, activeLastMod := h.activeValidators()
	w.Header().Set("ETag", activeETag)
	w.Header().Set("Last-Modified", activeLastMod)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, h.cfg.Filename))

	if h.cfg.IgnoreRange {
		h.serveFull200(w, r, clientID)
		return
	}

	w.Header().Set("Accept-Ranges", "bytes")
	rangeHdr := r.Header.Get("Range")
	if rangeHdr == "" {
		h.serveFull200(w, r, clientID)
		return
	}

	// Enforce RFC 9110 If-Range if provided.
	if ifRange := strings.TrimSpace(r.Header.Get("If-Range")); ifRange != "" && ifRange != activeETag {
		h.serveFull200(w, r, clientID)
		return
	}

	start, end, ok := parseRangeHeader(rangeHdr, h.cfg.Size)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", h.cfg.Size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}

	isProbe := start == 0 && end == 0
	var reqNum int64
	if !isProbe {
		reqNum = h.rangeRequests.Add(1)
	}

	// 2. Inject 429 Too Many Requests + Retry-After on non-probe range requests.
	if !isProbe && h.cfg.Inject429EveryN > 0 && reqNum%int64(h.cfg.Inject429EveryN) == 0 {
		h.mu.Lock()
		can429 := h.cfg.Max429Count <= 0 || h.status429.Load() < int64(h.cfg.Max429Count)
		if can429 {
			h.status429.Add(1)
		}
		h.mu.Unlock()
		if can429 {
			w.Header().Set("Retry-After", strconv.Itoa(h.cfg.RetryAfterSeconds))
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
	}

	// 3. Artificial stall for a specific client/range (triggers tail stealing).
	if !isProbe && h.cfg.StallDuration > 0 &&
		(h.cfg.StallClientID == "" || h.cfg.StallClientID == clientID) &&
		start >= h.cfg.StallAfterBytes {
		timer := time.NewTimer(h.cfg.StallDuration)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}

	length := end - start + 1
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, h.cfg.Size))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)
	if r.Method == http.MethodHead {
		return
	}

	shouldDrop := false
	if !isProbe && h.cfg.DropEveryN > 0 && reqNum%int64(h.cfg.DropEveryN) == 0 {
		h.mu.Lock()
		if h.cfg.MaxDrops <= 0 || h.drops.Load() < int64(h.cfg.MaxDrops) {
			h.drops.Add(1)
			shouldDrop = true
		}
		h.mu.Unlock()
	}

	h.streamRange(w, r, clientID, start, length, shouldDrop)
}

func (h *ChaosHandler) serveFull200(w http.ResponseWriter, r *http.Request, clientID string) {
	w.Header().Set("Content-Length", strconv.FormatInt(h.cfg.Size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	h.streamRange(w, r, clientID, 0, h.cfg.Size, false)
}

func (h *ChaosHandler) streamRange(w http.ResponseWriter, r *http.Request, clientID string, start, length int64, shouldDrop bool) {
	const chunkCap = 32 * 1024
	buf := make([]byte, chunkCap)

	throttleBps := h.throttleForClient(clientID)
	flusher, canFlush := w.(http.Flusher)

	var sent int64
	dropLimit := h.cfg.DropAfterBytes
	if dropLimit <= 0 {
		dropLimit = 64 * 1024
	}

	for sent < length {
		if r.Context().Err() != nil {
			return
		}
		n := int64(chunkCap)
		if length-sent < n {
			n = length - sent
		}
		if shouldDrop && sent >= dropLimit {
			if hij, ok := w.(http.Hijacker); ok {
				if conn, _, err := hij.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			return
		}

		FillRange(h.cfg.Seed, start+sent, buf[:n])
		written, err := w.Write(buf[:n])
		if written > 0 {
			sent += int64(written)
			h.bytesServed.Add(int64(written))
		}
		if err != nil {
			return
		}
		if canFlush {
			flusher.Flush()
		}

		if throttleBps > 0 && written > 0 {
			sleepDur := time.Duration((float64(written) / float64(throttleBps)) * float64(time.Second))
			if sleepDur > 0 {
				timer := time.NewTimer(sleepDur)
				select {
				case <-r.Context().Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
	}
}

func (h *ChaosHandler) activeValidators() (string, string) {
	if h.cfg.MutateETagAfterBytes > 0 && h.bytesServed.Load() >= h.cfg.MutateETagAfterBytes {
		return h.mutatedETag, h.mutatedLastMd
	}
	return h.cfg.ETag, h.cfg.LastModified
}

func (h *ChaosHandler) throttleForClient(clientID string) int64 {
	if h.cfg.ThrottlePerIPBps != nil {
		if bps, ok := h.cfg.ThrottlePerIPBps[clientID]; ok {
			return bps
		}
	}
	return h.cfg.DefaultThrottleBps
}

func (h *ChaosHandler) clientKey(r *http.Request) string {
	if id := strings.TrimSpace(r.Header.Get("X-Nexora-Client-ID")); id != "" {
		return id
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func (h *ChaosHandler) signClient(clientID string) string {
	mac := hmac.New(sha256.New, h.hmacSecret)
	_, _ = mac.Write([]byte(clientID))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func parseRangeHeader(hdr string, total int64) (int64, int64, bool) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(hdr)), "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(hdr[6:])
	if strings.Contains(spec, ",") {
		return 0, 0, false
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	if parts[0] == "" {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	if err != nil || start < 0 || start >= total {
		return 0, 0, false
	}
	end := total - 1
	if strings.TrimSpace(parts[1]) != "" {
		e, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err != nil || e < start {
			return 0, 0, false
		}
		if e < end {
			end = e
		}
	}
	return start, end, true
}
