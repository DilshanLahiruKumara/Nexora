package security

import "strings"

var sensitiveHeaderNames = map[string]struct{}{
	"cookie":              {},
	"set-cookie":          {},
	"authorization":       {},
	"proxy-authorization": {},
	"x-api-key":           {},
	"x-auth-token":        {},
}

// IsSensitiveHeader reports whether headerName carries credentials or cookies
// that must never be logged or exposed in REST/WS responses.
func IsSensitiveHeader(headerName string) bool {
	_, ok := sensitiveHeaderNames[strings.ToLower(strings.TrimSpace(headerName))]
	return ok
}

// RedactHeaders returns a copy of headers with all sensitive values replaced
// by "[REDACTED]".
func RedactHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		if IsSensitiveHeader(k) {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// HasAuthHeaders reports whether any key in headers is a sensitive credential
// or cookie header.
func HasAuthHeaders(headers map[string]string) bool {
	for k := range headers {
		if IsSensitiveHeader(k) {
			return true
		}
	}
	return false
}
