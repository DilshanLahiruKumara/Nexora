package engine

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// ReliabilityCheck describes one factor contributing to a download's 0–100
// reliability score.
type ReliabilityCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Points int    `json:"points"`
	Max    int    `json:"max"`
	Detail string `json:"detail"`
}

// ReliabilityReport summarizes pre-download resume safety and multi-interface
// readiness on a 0–100 scale.
type ReliabilityReport struct {
	Score        int                `json:"score"`
	Grade        string             `json:"grade"` // "Excellent", "Good", "Fair", "Low"
	Summary      string             `json:"summary"`
	Checks       []ReliabilityCheck `json:"checks"`
	Preflight    *PreflightInfo     `json:"-"`
	Filename     string             `json:"filename"`
	TotalSize    int64              `json:"total_size"`
	SupportsRange bool              `json:"supports_range"`
	ETag         string             `json:"etag,omitempty"`
	LastModified string             `json:"last_modified,omitempty"`
	ResolvedURL  string             `json:"resolved_url"`
}

// AnalyzeReliability runs Preflight over client and scores resume safety and
// multi-interface suitability from 0 to 100.
func AnalyzeReliability(ctx context.Context, client *http.Client, rawURL string, activeIfaces int) (*ReliabilityReport, error) {
	pre, err := Preflight(ctx, client, rawURL)
	if err != nil {
		return nil, err
	}
	rep := ScorePreflight(pre, activeIfaces)
	return &rep, nil
}

// ScorePreflight computes a deterministic 0–100 ReliabilityReport from a
// PreflightInfo snapshot and active distinct-IP interface count.
func ScorePreflight(pre *PreflightInfo, activeIfaces int) ReliabilityReport {
	var checks []ReliabilityCheck
	total := 0

	// 1. HTTP Range support (35 pts)
	rangePts := 0
	rangeDetail := "Server returned 200 OK; single-stream fallback only (no segmented resume)"
	if pre.SupportsRange {
		rangePts = 35
		rangeDetail = "Server supports HTTP 206 Partial Content byte ranges"
	}
	total += rangePts
	checks = append(checks, ReliabilityCheck{
		Name:   "Byte-Range Resume",
		Passed: pre.SupportsRange,
		Points: rangePts,
		Max:    35,
		Detail: rangeDetail,
	})

	// 2. Strong entity validator (ETag / Last-Modified) (25 pts)
	valPts := 0
	valDetail := "Missing ETag and Last-Modified; resume cannot strongly verify file identity"
	switch {
	case IsStrongETag(pre.ETag):
		valPts = 25
		valDetail = "Strong ETag validator present for If-Range verification"
	case pre.ETag != "" && pre.LastModified != "":
		valPts = 18
		valDetail = "Weak ETag + Last-Modified present; partial resume validation"
	case pre.LastModified != "":
		valPts = 15
		valDetail = "Last-Modified header present (no strong ETag)"
	}
	total += valPts
	checks = append(checks, ReliabilityCheck{
		Name:   "Entity Identity (ETag)",
		Passed: valPts >= 20,
		Points: valPts,
		Max:    25,
		Detail: valDetail,
	})

	// 3. Known Content-Length (20 pts)
	sizePts := 0
	sizeDetail := "Unknown Content-Length; progress and segmented bounds unavailable"
	if pre.TotalSize > 0 {
		sizePts = 20
		sizeDetail = "Exact Content-Length reported"
	} else if pre.TotalSize == 0 {
		sizePts = 20
		sizeDetail = "Zero-byte file"
	}
	total += sizePts
	checks = append(checks, ReliabilityCheck{
		Name:   "Known File Size",
		Passed: sizePts == 20,
		Points: sizePts,
		Max:    20,
		Detail: sizeDetail,
	})

	// 4. URL / Signed Token stability (10 pts)
	urlPts := 10
	urlDetail := "Clean direct/stable URL"
	if hasExpiringSignedQuery(pre.ResolvedURL) || hasExpiringSignedQuery(pre.OriginalURL) {
		urlPts = 5
		urlDetail = "Signed/expiring CDN query parameters detected (may require link refresh if paused long)"
	}
	total += urlPts
	checks = append(checks, ReliabilityCheck{
		Name:   "Link Stability",
		Passed: urlPts == 10,
		Points: urlPts,
		Max:    10,
		Detail: urlDetail,
	})

	// 5. Multi-interface readiness (10 pts)
	ifPts := 0
	ifDetail := "No active interfaces detected"
	switch {
	case activeIfaces >= 2:
		ifPts = 10
		ifDetail = "2+ independent physical interfaces ready for aggregation"
	case activeIfaces == 1:
		ifPts = 6
		ifDetail = "1 active interface ready (connect a 2nd uplink for multi-NIC boost)"
	}
	total += ifPts
	checks = append(checks, ReliabilityCheck{
		Name:   "Multi-NIC Readiness",
		Passed: activeIfaces >= 2,
		Points: ifPts,
		Max:    10,
		Detail: ifDetail,
	})

	grade := "Low"
	summary := "Single-stream or unstable source; keep download in one session."
	switch {
	case total >= 85:
		grade = "Excellent"
		summary = "Safe for multi-interface segmented acceleration and crash-safe resume."
	case total >= 65:
		grade = "Good"
		summary = "Suitable for multi-connection download with minor caveats."
	case total >= 45:
		grade = "Fair"
		summary = "Limited resume or validator guarantees; monitor large transfers."
	}

	return ReliabilityReport{
		Score:         total,
		Grade:         grade,
		Summary:       summary,
		Checks:        checks,
		Preflight:     pre,
		Filename:      pre.SuggestedFilename,
		TotalSize:     pre.TotalSize,
		SupportsRange: pre.SupportsRange,
		ETag:          pre.ETag,
		LastModified:  pre.LastModified,
		ResolvedURL:   pre.ResolvedURL,
	}
}

func hasExpiringSignedQuery(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	q := strings.ToLower(u.RawQuery)
	for _, marker := range []string{"x-amz-expires=", "x-amz-signature=", "expires=", "sig=", "signature=", "token="} {
		if strings.Contains(q, marker) {
			return true
		}
	}
	return false
}
