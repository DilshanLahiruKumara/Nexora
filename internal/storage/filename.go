package storage

import (
	"mime"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// ResolveFilename chooses and sanitizes a safe local filename from an HTTP
// Content-Disposition header (supporting RFC 6266 filename*=) or URL path.
func ResolveFilename(rawURL, contentDisposition string) string {
	var candidate string

	if contentDisposition != "" {
		if _, params, err := mime.ParseMediaType(contentDisposition); err == nil {
			if fn := strings.TrimSpace(params["filename"]); fn != "" {
				candidate = fn
			}
		}
	}

	if candidate == "" && rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil {
			base := path.Base(strings.TrimSpace(u.Path))
			if base != "" && base != "." && base != "/" {
				if unescaped, err := url.PathUnescape(base); err == nil && unescaped != "" {
					candidate = unescaped
				} else {
					candidate = base
				}
			}
		}
	}

	return SanitizeFilename(candidate)
}

// SanitizeFilename strips directory traversal, Windows-illegal characters,
// trailing dots/spaces, and Windows reserved device names.
func SanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." || name == "/" {
		return "download.bin"
	}

	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}

	cleaned := strings.TrimRight(strings.TrimSpace(b.String()), ". ")
	if cleaned == "" {
		return "download.bin"
	}

	ext := filepath.Ext(cleaned)
	stem := strings.TrimSuffix(cleaned, ext)
	if _, reserved := windowsReservedNames[strings.ToUpper(stem)]; reserved {
		cleaned = "_" + cleaned
	}
	return cleaned
}
