//go:build windows

package dialer

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const internetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// ReadWindowsSystemProxy reads the zero-admin HKCU Windows System Proxy
// settings (ProxyEnable, ProxyServer, ProxyOverride).
func ReadWindowsSystemProxy() (enabled bool, proxyServer string, proxyOverride string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return false, "", ""
	}
	defer k.Close()

	enVal, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enVal == 0 {
		return false, "", ""
	}
	srv, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return false, "", ""
	}
	srv = strings.TrimSpace(srv)
	if srv == "" {
		return false, "", ""
	}
	ov, _, _ := k.GetStringValue("ProxyOverride")
	return true, srv, strings.TrimSpace(ov)
}

// ParseWindowsProxyServer parses Windows ProxyServer strings, which may be:
//   - bare host:port ("127.0.0.1:10809")
//   - explicit URL ("socks5://127.0.0.1:10808", "http://127.0.0.1:10809")
//   - semicolon protocol map ("http=127.0.0.1:10809;https=127.0.0.1:10809;socks=127.0.0.1:10808")
func ParseWindowsProxyServer(raw, targetScheme string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	targetScheme = strings.ToLower(strings.TrimSpace(targetScheme))
	if targetScheme == "" {
		targetScheme = "https"
	}

	if strings.Contains(raw, "=") {
		entries := make(map[string]string)
		for _, part := range strings.Split(raw, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(part[:eq]))
			v := strings.TrimSpace(part[eq+1:])
			if v != "" {
				entries[k] = v
			}
		}

		// Prefer exact scheme match, then opposite HTTP/HTTPS, then socks.
		var chosenScheme, chosenAddr string
		switch targetScheme {
		case "https":
			if v := entries["https"]; v != "" {
				chosenScheme, chosenAddr = "http", v
			} else if v := entries["http"]; v != "" {
				chosenScheme, chosenAddr = "http", v
			} else if v := entries["socks"]; v != "" {
				chosenScheme, chosenAddr = "socks5", v
			}
		case "http":
			if v := entries["http"]; v != "" {
				chosenScheme, chosenAddr = "http", v
			} else if v := entries["https"]; v != "" {
				chosenScheme, chosenAddr = "http", v
			} else if v := entries["socks"]; v != "" {
				chosenScheme, chosenAddr = "socks5", v
			}
		default:
			if v := entries["socks"]; v != "" {
				chosenScheme, chosenAddr = "socks5", v
			}
		}
		if chosenAddr == "" {
			return nil, nil
		}
		return parseProxyURLWithDefaultScheme(chosenAddr, chosenScheme)
	}

	return parseProxyURLWithDefaultScheme(raw, "http")
}

func parseProxyURLWithDefaultScheme(raw, defaultScheme string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty proxy URL")
	}
	if !strings.Contains(raw, "://") {
		if strings.HasPrefix(strings.ToLower(raw), "socks=") {
			raw = strings.TrimPrefix(raw, "socks=")
			defaultScheme = "socks5"
		}
		raw = defaultScheme + "://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid proxy URL %q", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "socks":
		u.Scheme = "socks5"
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (supported: http, https, socks5, socks5h)", u.Scheme)
	}
	if u.Port() == "" {
		switch u.Scheme {
		case "https":
			u.Host = net.JoinHostPort(u.Hostname(), "443")
		case "socks5", "socks5h":
			u.Host = net.JoinHostPort(u.Hostname(), "1080")
		default:
			u.Host = net.JoinHostPort(u.Hostname(), "8080")
		}
	}
	return u, nil
}

// ShouldBypassProxy checks Windows ProxyOverride rules (including `<local>`,
// loopback addresses, and simple wildcard suffixes/prefixes).
func ShouldBypassProxy(host, override string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if bare, _, err := net.SplitHostPort(h); err == nil {
		h = bare
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if override == "" {
		return false
	}
	for _, rawRule := range strings.Split(override, ";") {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(h, ".") {
				return true
			}
			continue
		}
		if rule == h {
			return true
		}
		if strings.HasPrefix(rule, "*.") {
			suffix := strings.TrimPrefix(rule, "*")
			if strings.HasSuffix(h, suffix) {
				return true
			}
			continue
		}
		if strings.HasSuffix(rule, "*") {
			prefix := strings.TrimSuffix(rule, "*")
			if strings.HasPrefix(h, prefix) {
				return true
			}
		}
	}
	return false
}

// ResolveSystemProxy determines the effective OS proxy URL for req, checking
// standard environment variables first and falling back to Windows HKCU
// Internet Settings when enabled.
func ResolveSystemProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if envProxy, err := http.ProxyFromEnvironment(req); err == nil && envProxy != nil {
		return envProxy, nil
	}
	enabled, srv, override := ReadWindowsSystemProxy()
	if !enabled || srv == "" {
		return nil, nil
	}
	if ShouldBypassProxy(req.URL.Hostname(), override) {
		return nil, nil
	}
	return ParseWindowsProxyServer(srv, req.URL.Scheme)
}

// EffectiveSystemProxyURL returns an active OS/env HTTPS proxy URL (for UI
// visibility and yt-dlp `--proxy` pass-through), or "" if direct TUN/OS routing.
func EffectiveSystemProxyURL() string {
	probeReq, err := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	if err != nil {
		return ""
	}
	u, err := ResolveSystemProxy(probeReq)
	if err != nil || u == nil {
		return ""
	}
	return u.String()
}
