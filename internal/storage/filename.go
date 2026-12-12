package storage

import (
	"mime"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

var (
	uuidRegex = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	hexRegex  = regexp.MustCompile(`(?i)^[0-9a-f]{24,}$`)
)

// ExtractFilenameFromContentDisposition extracts a filename from HTTP
// Content-Disposition headers, supporting RFC 5987 filename*=UTF-8”... and
// quoted/unquoted filename= parameters.
func ExtractFilenameFromContentDisposition(cd string) string {
	cd = strings.TrimSpace(cd)
	if cd == "" {
		return ""
	}
	if _, params, err := mime.ParseMediaType(cd); err == nil {
		if fn := strings.TrimSpace(params["filename"]); fn != "" {
			return fn
		}
	}

	// Fallback scanner when CDNs emit unquoted values containing spaces/special chars.
	parts := strings.Split(cd, ";")
	var quotedFallback string
	for _, rawPart := range parts {
		part := strings.TrimSpace(rawPart)
		lower := strings.ToLower(part)
		if strings.HasPrefix(lower, "filename*=") {
			val := strings.TrimSpace(part[len("filename*="):])
			val = strings.Trim(val, `"'`)
			// Format: UTF-8''encoded-name
			if idx := strings.Index(val, "''"); idx >= 0 {
				val = val[idx+2:]
			}
			if decoded, err := url.PathUnescape(val); err == nil && strings.TrimSpace(decoded) != "" {
				return strings.TrimSpace(decoded)
			}
			if val != "" {
				return val
			}
		} else if strings.HasPrefix(lower, "filename=") && quotedFallback == "" {
			val := strings.TrimSpace(part[len("filename="):])
			val = strings.Trim(val, `"'`)
			if val != "" {
				if decoded, err := url.PathUnescape(val); err == nil && strings.Contains(val, "%") {
					quotedFallback = strings.TrimSpace(decoded)
				} else {
					quotedFallback = val
				}
			}
		}
	}
	return quotedFallback
}

// ExtractFilenameFromURLQuery inspects signed/redirected CDN URL query parameters
// such as response-content-disposition, filename, file, and name.
func ExtractFilenameFromURLQuery(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	q := u.Query()
	if len(q) == 0 {
		return ""
	}

	// Normalize keys case-insensitively while preserving first value.
	lowerQuery := make(map[string]string, len(q))
	for k, vals := range q {
		if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			kl := strings.ToLower(strings.TrimSpace(k))
			if _, exists := lowerQuery[kl]; !exists {
				lowerQuery[kl] = vals[0]
			}
		}
	}

	if rcd := lowerQuery["response-content-disposition"]; rcd != "" {
		if fn := ExtractFilenameFromContentDisposition(rcd); fn != "" {
			return fn
		}
	}

	for _, key := range []string{"filename", "file", "name"} {
		if val := strings.TrimSpace(lowerQuery[key]); val != "" {
			val = strings.Trim(val, `"'`)
			if val != "" && !strings.HasPrefix(strings.ToLower(val), "http") {
				return val
			}
		}
	}
	return ""
}

// LooksLikeOpaqueFilename returns true when name is empty, generic ("download.bin"),
// extensionless, a UUID (e.g. GitHub release asset object ID), or a long hex hash.
func LooksLikeOpaqueFilename(name string) bool {
	cleaned := strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	cleaned = path.Base(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." || cleaned == "/" {
		return true
	}
	if strings.EqualFold(cleaned, "download.bin") || strings.EqualFold(cleaned, "download") {
		return true
	}
	ext := filepath.Ext(cleaned)
	if ext == "" {
		return true
	}
	stem := strings.TrimSuffix(cleaned, ext)
	return uuidRegex.MatchString(stem) || hexRegex.MatchString(stem)
}

// ResolveFilename chooses and sanitizes a safe local filename using strict priority:
//  1. HTTP Content-Disposition header
//  2. URL query parameters (response-content-disposition, filename, file, name)
//  3. URL path basename
func ResolveFilename(rawURL, contentDisposition string) string {
	return ResolveFilenameWithHint(rawURL, contentDisposition, "")
}

// ResolveFilenameWithHint chooses and sanitizes a safe local filename using strict priority:
//  1. HTTP Content-Disposition header
//  2. URL query parameters (response-content-disposition, filename, file, name)
//  3. Browser-supplied suggested filename (browserHint)
//  4. Final URL path basename
func ResolveFilenameWithHint(rawURL, contentDisposition, browserHint string) string {
	if fn := ExtractFilenameFromContentDisposition(contentDisposition); fn != "" {
		return SanitizeFilename(fn)
	}
	if fn := ExtractFilenameFromURLQuery(rawURL); fn != "" {
		return SanitizeFilename(fn)
	}

	var urlPathCandidate string
	if rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil {
			base := path.Base(strings.TrimSpace(u.Path))
			if base != "" && base != "." && base != "/" {
				if unescaped, err := url.PathUnescape(base); err == nil && unescaped != "" {
					urlPathCandidate = unescaped
				} else {
					urlPathCandidate = base
				}
			}
		}
	}

	hint := strings.TrimSpace(strings.ReplaceAll(browserHint, "\\", "/"))
	hintBase := path.Base(hint)
	if hintBase != "" && hintBase != "." && hintBase != ".." && hintBase != "/" {
		if !LooksLikeOpaqueFilename(hintBase) || LooksLikeOpaqueFilename(urlPathCandidate) {
			return SanitizeFilename(hintBase)
		}
	}

	return SanitizeFilename(urlPathCandidate)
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
	const maxUnits = 220
	if len(utf16.Encode([]rune(cleaned))) > maxUnits {
		ext = filepath.Ext(cleaned)
		// Bound pathological extensions too, keeping room for at least one stem rune.
		if len(utf16.Encode([]rune(ext))) > 80 {
			ext = ""
		}
		stem = strings.TrimSuffix(cleaned, filepath.Ext(cleaned))
		if ext == "" {
			stem = cleaned
		}
		limit := maxUnits - len(utf16.Encode([]rune(ext)))
		var out strings.Builder
		for _, r := range stem {
			n := 1
			if r > 0xffff {
				n = 2
			}
			if limit < n {
				break
			}
			out.WriteRune(r)
			limit -= n
		}
		cleaned = strings.TrimRight(out.String(), ". ") + ext
	}
	return cleaned
}
