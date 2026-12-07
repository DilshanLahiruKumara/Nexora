package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// DaemonInfo is written to %LOCALAPPDATA%\Nexora\daemon.json with owner-only ACLs.
type DaemonInfo struct {
	Port      int    `json:"port"`
	Token     string `json:"token"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"started_at"`
}

// DefaultDataDir returns %LOCALAPPDATA%\Nexora (or fallback ~/.nexora).
func DefaultDataDir() string {
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		// On Windows os.UserConfigDir() is %AppData%; prefer %LocalAppData%\Nexora.
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "Nexora")
		}
		return filepath.Join(base, "Nexora")
	}
	return ".nexora"
}

// InfoPath returns the daemon.json path inside dataDir.
func InfoPath(dataDir string) string {
	return filepath.Join(dataDir, "daemon.json")
}

// ReadDaemonInfo loads daemon.json from dataDir.
func ReadDaemonInfo(dataDir string) (*DaemonInfo, error) {
	raw, err := os.ReadFile(InfoPath(dataDir))
	if err != nil {
		return nil, err
	}
	var info DaemonInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, err
	}
	if info.Port <= 0 || info.Token == "" {
		return nil, fmt.Errorf("invalid daemon.json")
	}
	return &info, nil
}

// RemoveDaemonInfo removes daemon.json on clean daemon shutdown.
func RemoveDaemonInfo(dataDir string) {
	_ = os.Remove(InfoPath(dataDir))
}

// GenerateSessionToken returns a cryptographically random 32-byte hex token.
func GenerateSessionToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func isAllowedLocalHost(hostHeader string) bool {
	if hostHeader == "" {
		return false
	}
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "127.0.0.1" || host == "localhost"
}

func isAllowedOrigin(origin, expectedHost string) bool {
	if origin == "" {
		return true
	}
	originLower := strings.ToLower(strings.TrimSpace(origin))
	expectedLower := strings.ToLower(strings.TrimSpace(expectedHost))
	if originLower == "http://"+expectedLower {
		return true
	}
	if h, p, err := net.SplitHostPort(expectedLower); err == nil && (h == "127.0.0.1" || h == "localhost") {
		if originLower == "http://127.0.0.1:"+p || originLower == "http://localhost:"+p {
			return true
		}
	}
	return false
}

func tokenMatches(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func extractRequestToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}
