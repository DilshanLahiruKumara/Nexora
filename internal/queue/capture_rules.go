package queue

import (
	"net/url"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultCaptureFileTypes returns the default list of auto-captured file extensions (uppercase, without dots).
func DefaultCaptureFileTypes() []string {
	return []string{
		"3GP", "7Z", "AAC", "AVI", "BIN", "BZ2", "DMG", "EXE", "FLV", "GZ",
		"IMG", "ISO", "M4A", "M4V", "MKV", "MOV", "MP3", "MP4", "MPEG", "MPG",
		"MSI", "OGG", "PDF", "PPT", "PPTX", "RAR", "TAR", "TGZ", "WAV", "WEBM",
		"WMV", "ZIP",
	}
}

// DefaultExcludedSites returns default wildcard host patterns skipped by automatic browser interception.
func DefaultExcludedSites() []string {
	return []string{
		"*.update.microsoft.com",
		"*.windowsupdate.com",
		"download.windowsupdate.com",
		"*.delivery.mp.microsoft.com",
		"*.msedge.net",
		"clients2.google.com",
		"clients2.googleusercontent.com",
		"update.googleapis.com",
		"*.gvt1.com",
		"addons.mozilla.org",
		"*.addons.mozilla.net",
	}
}

// MergeDefaultExcludedSites merges DefaultExcludedSites into an existing user exclusion slice cleanly.
func MergeDefaultExcludedSites(existing []string) []string {
	combined := make([]string, 0, len(existing)+12)
	combined = append(combined, existing...)
	combined = append(combined, DefaultExcludedSites()...)
	return NormalizeExcludedSites(combined)
}

// IsInternalBrowserArtifact checks if rawURL or filename ends in a browser extension package
// or browser partial/temporary download extension that should never be auto-intercepted.
func IsInternalBrowserArtifact(rawURL, filename string) bool {
	hasInternalExt := func(s string) bool {
		ext := strings.ToLower(strings.TrimSpace(filepath.Ext(strings.TrimSpace(s))))
		switch ext {
		case ".crx", ".xpi", ".crdownload", ".part", ".tmp":
			return true
		default:
			return false
		}
	}
	if hasInternalExt(filename) {
		return true
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if u, err := url.Parse(trimmed); err == nil {
		if hasInternalExt(u.Path) {
			return true
		}
	}
	return hasInternalExt(trimmed)
}

// NormalizeCaptureFileTypes uppercases, strips leading dots, deduplicates, and sorts extensions.
func NormalizeCaptureFileTypes(in []string) []string {
	if in == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		clean := strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(raw), "."))
		if clean == "" {
			continue
		}
		if _, exists := seen[clean]; exists {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

// NormalizeExcludedSites lowercases, trims whitespace/protocols, deduplicates, and sorts host patterns.
func NormalizeExcludedSites(in []string) []string {
	if in == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		clean := strings.ToLower(strings.TrimSpace(raw))
		clean = strings.TrimPrefix(clean, "https://")
		clean = strings.TrimPrefix(clean, "http://")
		if idx := strings.IndexByte(clean, '/'); idx >= 0 {
			clean = clean[:idx]
		}
		clean = strings.TrimSpace(clean)
		if clean == "" {
			continue
		}
		if _, exists := seen[clean]; exists {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

// MatchesExcludedSite checks whether rawURL (or a bare hostname) matches any wildcard site pattern.
func MatchesExcludedSite(rawURL string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	host := extractHostLower(rawURL)
	if host == "" {
		return false
	}
	for _, rawPat := range patterns {
		pat := strings.ToLower(strings.TrimSpace(rawPat))
		if pat == "" {
			continue
		}
		if pat == host {
			return true
		}
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".windowsupdate.com"
			bare := pat[2:]   // "windowsupdate.com"
			if host == bare || strings.HasSuffix(host, suffix) {
				return true
			}
			continue
		}
		if strings.ContainsAny(pat, "*?") {
			if ok, _ := filepath.Match(pat, host); ok {
				return true
			}
		}
	}
	return false
}

func extractHostLower(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		return strings.ToLower(u.Hostname())
	}
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 && !strings.Contains(s, "]") {
		s = s[:idx]
	}
	return strings.ToLower(strings.TrimSpace(s))
}
