//go:build !windows

package dialer

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ReadWindowsSystemProxy is unavailable on non-Windows hosts.
func ReadWindowsSystemProxy() (enabled bool, proxyServer string, proxyOverride string) {
	return false, "", ""
}

// ParseWindowsProxyServer parses proxy URLs on non-Windows builds for tests/portability.
func ParseWindowsProxyServer(raw, targetScheme string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid proxy URL %q", raw)
	}
	return u, nil
}

// ShouldBypassProxy checks basic localhost bypasses on non-Windows platforms.
func ShouldBypassProxy(host, _ string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// ResolveSystemProxy uses environment proxy variables on non-Windows hosts.
func ResolveSystemProxy(req *http.Request) (*url.URL, error) {
	return http.ProxyFromEnvironment(req)
}

// EffectiveSystemProxyURL returns the HTTPS environment proxy URL if set.
func EffectiveSystemProxyURL() string {
	req, err := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	if err != nil {
		return ""
	}
	u, err := http.ProxyFromEnvironment(req)
	if err != nil || u == nil {
		return ""
	}
	return u.String()
}
