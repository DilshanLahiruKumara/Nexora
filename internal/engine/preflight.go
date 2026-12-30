// Package engine orchestrates multi-interface HTTP/1.1 downloads using
// per-interface bound clients, dynamic lease scheduling, crash-safe coalescing
// disk I/O, and live interface failover.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
)

// ErrEntityMismatch indicates the remote object's ETag, Last-Modified, or
// total size changed mid-transfer.
var ErrEntityMismatch = errors.New("remote entity identity changed")

// ErrLinkExpired indicates the server returned 401/403/410 because a signed
// URL or authenticated session expired mid-download.
var ErrLinkExpired = errors.New("download link expired")

// ErrRefreshIdentityMismatch indicates a refreshed URL does not match the
// partially downloaded file's size or 64 KiB sample-block SHA-256.
var ErrRefreshIdentityMismatch = errors.New("refreshed URL does not match existing download")

type ResumeCapability string

const (
	ResumeUnknown      ResumeCapability = "unknown"
	ResumeAdvertised   ResumeCapability = "advertised"
	ResumeVerified     ResumeCapability = "verified"
	ResumeSingleStream ResumeCapability = "single_stream"
)

// PreflightInfo captures server capabilities and file identity metadata.
type PreflightInfo struct {
	OriginalURL        string
	ResolvedURL        string
	TotalSize          int64 // -1 if unknown
	SupportsRange      bool
	ResumeCapability   ResumeCapability
	ETag               string
	LastModified       string
	ContentDisposition string
	SuggestedFilename  string
}

// Preflight probes rawURL with Range: bytes=0-0 and Accept-Encoding: identity
// (falling back to HEAD when needed) to inspect size, range support, filename,
// and entity validators.
func Preflight(ctx context.Context, client *http.Client, rawURL string) (*PreflightInfo, error) {
	return PreflightWithHeaders(ctx, client, rawURL, nil)
}

// PreflightWithHeaders runs Preflight while sending optional authenticated
// request headers (never logged).
func PreflightWithHeaders(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (*PreflightInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("preflight build request: %w", err)
	}
	applyCustomHeaders(req, headers)
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Nexora/0.2")
	}

	resp, err := security.ScopedClient(client, rawURL).Do(req)
	if err != nil {
		return nil, fmt.Errorf("preflight GET range=0-0: %w", err)
	}
	// A verified bytes=0-0 response contains exactly one byte.
	var sampleBytes int64
	var sampleErr error
	if resp.StatusCode == http.StatusPartialContent {
		sampleBytes, sampleErr = io.CopyN(io.Discard, resp.Body, 2)
	}
	_ = resp.Body.Close()

	resolved := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		resolved = resp.Request.URL.String()
	}

	info := &PreflightInfo{
		ResumeCapability:   ResumeSingleStream,
		OriginalURL:        rawURL,
		ResolvedURL:        resolved,
		TotalSize:          -1,
		ETag:               strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified:       strings.TrimSpace(resp.Header.Get("Last-Modified")),
		ContentDisposition: strings.TrimSpace(resp.Header.Get("Content-Disposition")),
	}

	switch resp.StatusCode {
	case http.StatusPartialContent:
		start, end, total, crErr := ParseContentRange(resp.Header.Get("Content-Range"))
		if crErr == nil && start == 0 && end == 0 && total > 0 && sampleBytes == 1 && errors.Is(sampleErr, io.EOF) {
			info.ResumeCapability = ResumeVerified
			info.TotalSize = total
			info.SupportsRange = true
		} else if total > 0 {
			info.TotalSize = total
		}
		info.SuggestedFilename = resolveBestPreflightFilename(rawURL, resolved, info.ContentDisposition)
		return info, nil

	case http.StatusOK:
		// Server ignored Range and returned 200 OK -> single-stream fallback.
		info.SupportsRange = false
		if resp.ContentLength >= 0 {
			info.TotalSize = resp.ContentLength
		}
		info.SuggestedFilename = resolveBestPreflightFilename(rawURL, resolved, info.ContentDisposition)
		return info, nil

	case http.StatusRequestedRangeNotSatisfiable, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return preflightHEAD(ctx, client, rawURL, headers)

	default:
		if resp.StatusCode >= 400 {
			// Some CDNs reject Range on initial redirect; attempt HEAD once.
			if headInfo, hErr := preflightHEAD(ctx, client, rawURL, headers); hErr == nil {
				return headInfo, nil
			}
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
			return nil, fmt.Errorf("%w: preflight HTTP %d", ErrLinkExpired, resp.StatusCode)
		}
		return nil, fmt.Errorf("preflight failed with HTTP %d", resp.StatusCode)
	}
}

func preflightHEAD(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (*PreflightInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return nil, err
	}
	applyCustomHeaders(req, headers)
	req.Header.Set("Accept-Encoding", "identity")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Nexora/0.2")
	}

	resp, err := security.ScopedClient(client, rawURL).Do(req)
	if err != nil {
		return nil, fmt.Errorf("preflight HEAD: %w", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("preflight HEAD returned HTTP %d", resp.StatusCode)
	}

	resolved := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		resolved = resp.Request.URL.String()
	}

	cd := strings.TrimSpace(resp.Header.Get("Content-Disposition"))
	acceptRanges := strings.ToLower(strings.TrimSpace(resp.Header.Get("Accept-Ranges")))
	capability := ResumeUnknown
	for _, unit := range strings.Split(acceptRanges, ",") {
		if strings.TrimSpace(unit) == "bytes" {
			capability = ResumeAdvertised
		}
	}
	supportsRange := capability == ResumeAdvertised && resp.ContentLength > 0

	return &PreflightInfo{
		OriginalURL:        rawURL,
		ResolvedURL:        resolved,
		TotalSize:          resp.ContentLength,
		SupportsRange:      supportsRange,
		ResumeCapability:   capability,
		ETag:               strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified:       strings.TrimSpace(resp.Header.Get("Last-Modified")),
		ContentDisposition: cd,
		SuggestedFilename:  resolveBestPreflightFilename(rawURL, resolved, cd),
	}, nil
}

func resolveBestPreflightFilename(rawURL, resolvedURL, cd string) string {
	best := storage.ResolveFilename(resolvedURL, cd)
	if storage.LooksLikeOpaqueFilename(best) && rawURL != "" && rawURL != resolvedURL {
		if orig := storage.ResolveFilename(rawURL, cd); !storage.LooksLikeOpaqueFilename(orig) {
			return orig
		}
	}
	return best
}

// ResolveInterfaceURL resolves redirects independently on a specific interface
// client so IP-bound signed CDN tokens belong to that interface's public IP.
func ResolveInterfaceURL(ctx context.Context, client *http.Client, originalURL string) (string, error) {
	return ResolveInterfaceURLWithHeaders(ctx, client, originalURL, nil)
}

// ResolveInterfaceURLWithHeaders resolves redirects with optional auth headers.
func ResolveInterfaceURLWithHeaders(ctx context.Context, client *http.Client, originalURL string, headers map[string]string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, originalURL, nil)
	if err != nil {
		return "", err
	}
	applyCustomHeaders(req, headers)
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Nexora/0.2")
	}

	resp, err := security.ScopedClient(client, originalURL).Do(req)
	if err != nil {
		return "", err
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 512)
	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
		return "", fmt.Errorf("%w: HTTP %d", ErrLinkExpired, resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("redirect resolution HTTP %d", resp.StatusCode)
	}
	if resp.Request != nil && resp.Request.URL != nil {
		return resp.Request.URL.String(), nil
	}
	return originalURL, nil
}

func applyCustomHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" || kl == "range" || kl == "accept-encoding" || kl == "if-range" || kl == "host" || kl == "content-length" {
			continue
		}
		req.Header.Set(k, v)
	}
}

// ParseContentRange parses an HTTP Content-Range header such as
// "bytes 0-1048575/20000000" or "bytes 0-0/*".
func ParseContentRange(header string) (start, end, total int64, err error) {
	h := strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(h), "bytes ") {
		return 0, 0, -1, fmt.Errorf("invalid Content-Range unit: %q", header)
	}
	rest := strings.TrimSpace(h[6:])
	slashIdx := strings.IndexByte(rest, '/')
	if slashIdx < 0 {
		return 0, 0, -1, fmt.Errorf("missing '/' in Content-Range: %q", header)
	}
	rangePart := strings.TrimSpace(rest[:slashIdx])
	totalPart := strings.TrimSpace(rest[slashIdx+1:])

	dashIdx := strings.IndexByte(rangePart, '-')
	if dashIdx < 0 {
		return 0, 0, -1, fmt.Errorf("missing '-' in Content-Range: %q", header)
	}

	start, err = strconv.ParseInt(strings.TrimSpace(rangePart[:dashIdx]), 10, 64)
	if err != nil || start < 0 {
		return 0, 0, -1, fmt.Errorf("invalid start in Content-Range: %q", header)
	}
	end, err = strconv.ParseInt(strings.TrimSpace(rangePart[dashIdx+1:]), 10, 64)
	if err != nil || end < start {
		return 0, 0, -1, fmt.Errorf("invalid end in Content-Range: %q", header)
	}

	if totalPart == "*" {
		total = -1
	} else {
		total, err = strconv.ParseInt(totalPart, 10, 64)
		if err != nil || total <= end {
			return 0, 0, -1, fmt.Errorf("invalid total in Content-Range: %q", header)
		}
	}
	return start, end, total, nil
}

// IsStrongETag reports whether etag is non-empty and not a weak W/ validator.
func IsStrongETag(etag string) bool {
	e := strings.TrimSpace(etag)
	if e == "" {
		return false
	}
	return !strings.HasPrefix(e, "W/") && !strings.HasPrefix(e, "w/")
}

// VerifyEntityMatch checks whether a chunk response matches the file identity
// established during preflight. Differing strong ETags are rejected; no
// cross-interface sample validation is currently available in this path.
func VerifyEntityMatch(expectedSize int64, expectedETag, expectedLastMod string, resp *http.Response, rangeTotal int64) error {
	if expectedSize > 0 && rangeTotal > 0 && rangeTotal != expectedSize {
		return fmt.Errorf("%w: total size %d != expected %d", ErrEntityMismatch, rangeTotal, expectedSize)
	}

	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	respLastMod := strings.TrimSpace(resp.Header.Get("Last-Modified"))

	if IsStrongETag(expectedETag) && respETag != "" && respETag != expectedETag {
		return fmt.Errorf("%w: ETag %q != %q", ErrEntityMismatch, respETag, expectedETag)
	}

	if expectedLastMod != "" && respLastMod != "" && respLastMod != expectedLastMod {
		return fmt.Errorf("%w: Last-Modified %q != %q", ErrEntityMismatch, respLastMod, expectedLastMod)
	}
	return nil
}
