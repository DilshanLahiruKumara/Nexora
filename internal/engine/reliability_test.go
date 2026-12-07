package engine

import (
	"testing"
)

func TestScorePreflightReliability(t *testing.T) {
	// 1. Healthy ranged download with strong ETag and 2 active NICs -> 100/100.
	rep := ScorePreflight(&PreflightInfo{
		OriginalURL:       "https://cdn.example.com/ubuntu.iso",
		ResolvedURL:       "https://cdn.example.com/ubuntu.iso",
		TotalSize:         4 * 1024 * 1024 * 1024,
		SupportsRange:     true,
		ETag:              `"abc123"`,
		LastModified:      "Mon, 07 Dec 2026 00:00:00 GMT",
		SuggestedFilename: "ubuntu.iso",
	}, 2)
	if rep.Score != 100 || rep.Grade != "Excellent" {
		t.Fatalf("expected 100/Excellent, got %d/%s (%+v)", rep.Score, rep.Grade, rep)
	}

	// 2. Non-range 200 OK with unknown size and signed token -> Low score.
	repLow := ScorePreflight(&PreflightInfo{
		OriginalURL:       "https://cdn.example.com/stream?X-Amz-Expires=300&X-Amz-Signature=deadbeef",
		ResolvedURL:       "https://cdn.example.com/stream?X-Amz-Expires=300&X-Amz-Signature=deadbeef",
		TotalSize:         -1,
		SupportsRange:     false,
		ETag:              `W/"weak"`,
		SuggestedFilename: "stream.bin",
	}, 1)
	if repLow.Score >= 45 || repLow.Grade != "Low" {
		t.Fatalf("expected low score < 45, got %d/%s", repLow.Score, repLow.Grade)
	}

	// 3. Ranged with missing ETag but Last-Modified present -> Fair/Good.
	repMid := ScorePreflight(&PreflightInfo{
		OriginalURL:   "https://cdn.example.com/archive.zip",
		ResolvedURL:   "https://cdn.example.com/archive.zip",
		TotalSize:     100 * 1024 * 1024,
		SupportsRange: true,
		LastModified:  "Mon, 07 Dec 2026 00:00:00 GMT",
	}, 1)
	if repMid.Score != 86 && repMid.Score != 82 {
		// 35 (range) + 15 (LastModified) + 20 (size) + 10 (url) + 6 (1 iface) = 86
		t.Fatalf("expected score 86, got %d", repMid.Score)
	}
}
