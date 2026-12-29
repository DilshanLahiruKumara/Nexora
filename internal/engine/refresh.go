package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
)

// SampleBlockSize is the 64 KiB sample window hashed to prove file identity
// before rebinding an expired download URL onto an existing .nexora.part file.
const SampleBlockSize int64 = 64 * 1024

// ComputePartSampleHash hashes up to SampleBlockSize (64 KiB) from partPath
// starting at offset (typically the first verified block in the SQLite journal).
func ComputePartSampleHash(partPath string, totalSize, offset int64) (string, bool) {
	if totalSize <= 0 || offset < 0 || offset >= totalSize {
		return "", false
	}
	sampleLen := SampleBlockSize
	if totalSize-offset < sampleLen {
		sampleLen = totalSize - offset
	}
	f, err := os.Open(storage.NormalizeLongPath(partPath))
	if err != nil {
		return "", false
	}
	defer f.Close()

	buf := make([]byte, sampleLen)
	if _, err := io.ReadFull(io.NewSectionReader(f, offset, sampleLen), buf); err != nil {
		return "", false
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), true
}

// VerifyRefreshedURL preflights newURL with headers, checks that total size
// matches expectedSize, and (when sampleSHA256 is present) fetches the exact
// 64 KiB sample block at sampleOffset to prove byte-level identity before
// resuming on an existing .nexora.part file.
func VerifyRefreshedURL(
	ctx context.Context,
	client *http.Client,
	newURL string,
	headers map[string]string,
	expectedSize int64,
	sampleOffset int64,
	sampleSHA256 string,
) (*PreflightInfo, error) {
	pre, err := PreflightWithHeaders(ctx, client, newURL, headers)
	if err != nil {
		return nil, err
	}

	if expectedSize > 0 && pre.TotalSize != expectedSize {
		return nil, fmt.Errorf("%w: content length %d != expected %d", ErrRefreshIdentityMismatch, pre.TotalSize, expectedSize)
	}

	if sampleSHA256 != "" {
		if !pre.SupportsRange {
			return nil, fmt.Errorf("%w: refreshed URL does not support Range resume", ErrRefreshIdentityMismatch)
		}
		sampleLen := SampleBlockSize
		if expectedSize > 0 && expectedSize-sampleOffset < sampleLen {
			sampleLen = expectedSize - sampleOffset
		}
		if sampleLen <= 0 {
			return nil, fmt.Errorf("%w: invalid sample window", ErrRefreshIdentityMismatch)
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, pre.ResolvedURL, nil)
		if err != nil {
			return nil, err
		}
		applyCustomHeaders(req, headers)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", sampleOffset, sampleOffset+sampleLen-1))
		req.Header.Set("Accept-Encoding", "identity")
		if req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", "Nexora/0.2")
		}

		resp, err := security.ScopedClient(client, newURL).Do(req)
		if err != nil {
			return nil, fmt.Errorf("verify sample range: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, sampleLen+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read sample range: %w", readErr)
		}
		start, end, total, rangeErr := ParseContentRange(resp.Header.Get("Content-Range"))
		if resp.StatusCode != http.StatusPartialContent || int64(len(body)) != sampleLen || rangeErr != nil || start != sampleOffset || end != sampleOffset+sampleLen-1 || total != pre.TotalSize {
			return nil, fmt.Errorf("%w: unexpected sample range response HTTP %d (len=%d)", ErrRefreshIdentityMismatch, resp.StatusCode, len(body))
		}

		sum := sha256.Sum256(body)
		gotSHA := hex.EncodeToString(sum[:])
		if gotSHA != sampleSHA256 {
			return nil, fmt.Errorf("%w: 64 KiB sample SHA-256 mismatch (%s != %s)", ErrRefreshIdentityMismatch, gotSHA, sampleSHA256)
		}
	}

	return pre, nil
}
