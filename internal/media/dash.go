package media

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/nexora-dl/nexora/internal/security"
)

// DASHRepresentation represents one selectable video or audio representation
// extracted from a DASH MPD manifest with concrete segment URLs.
type DASHRepresentation struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"` // "video" or "audio"
	MimeType    string         `json:"mime_type"`
	Ext         string         `json:"ext"`
	Codecs      string         `json:"codecs,omitempty"`
	Bandwidth   int64          `json:"bandwidth"`
	Width       int            `json:"width,omitempty"`
	Height      int            `json:"height,omitempty"`
	FPS         float64        `json:"fps,omitempty"`
	InitSegment *MediaSegment  `json:"init_segment,omitempty"`
	Segments    []MediaSegment `json:"segments"`
}

// DASHManifest holds parsed metadata and VOD tracks from an MPD file.
type DASHManifest struct {
	URL             string               `json:"url"`
	Type            string               `json:"type"`
	DurationSec     float64              `json:"duration_sec"`
	Representations []DASHRepresentation `json:"representations"`
}

type xmlMPD struct {
	Type                      string      `xml:"type,attr"`
	MediaPresentationDuration string      `xml:"mediaPresentationDuration,attr"`
	BaseURL                   []string    `xml:"BaseURL"`
	Periods                   []xmlPeriod `xml:"Period"`
}

type xmlPeriod struct {
	Duration       string             `xml:"duration,attr"`
	BaseURL        []string           `xml:"BaseURL"`
	AdaptationSets []xmlAdaptationSet `xml:"AdaptationSet"`
}

type xmlAdaptationSet struct {
	ContentType       string              `xml:"contentType,attr"`
	MimeType          string              `xml:"mimeType,attr"`
	Codecs            string              `xml:"codecs,attr"`
	BaseURL           []string            `xml:"BaseURL"`
	ContentProtection []xmlContentProtect `xml:"ContentProtection"`
	SegmentTemplate   *xmlSegmentTemplate `xml:"SegmentTemplate"`
	Representations   []xmlRepresentation `xml:"Representation"`
}

type xmlContentProtect struct {
	SchemeIDURI string `xml:"schemeIdUri,attr"`
	Value       string `xml:"value,attr"`
}

type xmlRepresentation struct {
	ID                string              `xml:"id,attr"`
	MimeType          string              `xml:"mimeType,attr"`
	Codecs            string              `xml:"codecs,attr"`
	Bandwidth         int64               `xml:"bandwidth,attr"`
	Width             int                 `xml:"width,attr"`
	Height            int                 `xml:"height,attr"`
	FrameRate         string              `xml:"frameRate,attr"`
	BaseURL           []string            `xml:"BaseURL"`
	ContentProtection []xmlContentProtect `xml:"ContentProtection"`
	SegmentTemplate   *xmlSegmentTemplate `xml:"SegmentTemplate"`
	SegmentList       *xmlSegmentList     `xml:"SegmentList"`
	SegmentBase       *xmlSegmentBase     `xml:"SegmentBase"`
}

type xmlSegmentTemplate struct {
	Timescale      int64               `xml:"timescale,attr"`
	Duration       int64               `xml:"duration,attr"`
	StartNumber    int64               `xml:"startNumber,attr"`
	Media          string              `xml:"media,attr"`
	Initialization string              `xml:"initialization,attr"`
	Timeline       *xmlSegmentTimeline `xml:"SegmentTimeline"`
}

type xmlSegmentTimeline struct {
	Entries []xmlTimelineS `xml:"S"`
}

type xmlTimelineS struct {
	T    int64 `xml:"t,attr"`
	HasT bool  `xml:"-"`
	D    int64 `xml:"d,attr"`
	R    int64 `xml:"r,attr"`
}

func (s *xmlTimelineS) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	for _, a := range start.Attr {
		switch a.Name.Local {
		case "t":
			v, err := strconv.ParseInt(a.Value, 10, 64)
			if err != nil {
				return err
			}
			s.T = v
			s.HasT = true
		case "d":
			v, err := strconv.ParseInt(a.Value, 10, 64)
			if err != nil {
				return err
			}
			s.D = v
		case "r":
			v, err := strconv.ParseInt(a.Value, 10, 64)
			if err != nil {
				return err
			}
			s.R = v
		}
	}
	return d.Skip()
}

type xmlSegmentList struct {
	Timescale      int64           `xml:"timescale,attr"`
	Duration       int64           `xml:"duration,attr"`
	Initialization *xmlURLRange    `xml:"Initialization"`
	SegmentURLs    []xmlSegmentURL `xml:"SegmentURL"`
}

type xmlSegmentBase struct {
	IndexRange     string       `xml:"indexRange,attr"`
	Initialization *xmlURLRange `xml:"Initialization"`
}

type xmlURLRange struct {
	SourceURL string `xml:"sourceURL,attr"`
	Range     string `xml:"range,attr"`
}

type xmlSegmentURL struct {
	Media      string `xml:"media,attr"`
	MediaRange string `xml:"mediaRange,attr"`
}

// FetchDASHManifest downloads and parses an MPEG-DASH MPD manifest from rawURL.
func FetchDASHManifest(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (*DASHManifest, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	applyHeaders(req, headers)
	resp, err := security.ScopedClient(client, rawURL).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch DASH MPD %s: HTTP %d", rawURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return ParseDASHManifest(finalURL, body)
}

// ParseDASHManifest decodes an MPD XML document into concrete VOD representations
// with segment URLs, rejecting DRM-encrypted and dynamic live streams.
func ParseDASHManifest(baseURL string, body []byte) (*DASHManifest, error) {
	var mpd xmlMPD
	if err := xml.Unmarshal(body, &mpd); err != nil {
		return nil, fmt.Errorf("parse DASH MPD XML: %w", err)
	}

	if strings.EqualFold(strings.TrimSpace(mpd.Type), "dynamic") {
		return nil, ErrLiveStreamUnsupported
	}

	mpdDur := parseISO8601Duration(mpd.MediaPresentationDuration)
	mpdBase := resolveChainBase(baseURL, mpd.BaseURL)

	out := &DASHManifest{
		URL:         baseURL,
		Type:        mpd.Type,
		DurationSec: mpdDur,
	}

	for _, period := range mpd.Periods {
		periodBase := resolveChainBase(mpdBase, period.BaseURL)
		periodDur := mpdDur
		if d := parseISO8601Duration(period.Duration); d > 0 {
			periodDur = d
			if out.DurationSec == 0 {
				out.DurationSec = d
			}
		}

		for _, as := range period.AdaptationSets {
			if hasDASHDRM(as.ContentProtection) {
				return nil, ErrDRMProtected
			}
			asBase := resolveChainBase(periodBase, as.BaseURL)

			for _, rep := range as.Representations {
				if hasDASHDRM(rep.ContentProtection) {
					return nil, ErrDRMProtected
				}
				repBase := resolveChainBase(asBase, rep.BaseURL)

				mime := rep.MimeType
				if mime == "" {
					mime = as.MimeType
				}
				codecs := rep.Codecs
				if codecs == "" {
					codecs = as.Codecs
				}
				kind := classifyDASHKind(as.ContentType, mime, rep.Height)
				ext := extFromDASHMime(mime, kind)

				tmpl := mergeTemplates(as.SegmentTemplate, rep.SegmentTemplate)
				var initSeg *MediaSegment
				var segs []MediaSegment

				switch {
				case tmpl != nil:
					initSeg, segs = expandSegmentTemplate(repBase, tmpl, rep.ID, rep.Bandwidth, periodDur)
				case rep.SegmentList != nil:
					initSeg, segs = expandSegmentList(repBase, rep.SegmentList)
				default:
					if len(rep.BaseURL) > 0 || repBase != baseURL {
						segs = []MediaSegment{{
							Index: 0,
							URL:   repBase,
						}}
					}
				}

				if len(segs) == 0 {
					continue
				}

				out.Representations = append(out.Representations, DASHRepresentation{
					ID:          rep.ID,
					Kind:        kind,
					MimeType:    mime,
					Ext:         ext,
					Codecs:      codecs,
					Bandwidth:   rep.Bandwidth,
					Width:       rep.Width,
					Height:      rep.Height,
					FPS:         parseDASHFrameRate(rep.FrameRate),
					InitSegment: initSeg,
					Segments:    segs,
				})
			}
		}
	}

	if len(out.Representations) == 0 {
		return nil, fmt.Errorf("DASH MPD %s contains no downloadable representations", baseURL)
	}

	sort.Slice(out.Representations, func(i, j int) bool {
		a, b := out.Representations[i], out.Representations[j]
		if a.Kind != b.Kind {
			return a.Kind == "video"
		}
		if a.Height != b.Height {
			return a.Height > b.Height
		}
		return a.Bandwidth > b.Bandwidth
	})
	return out, nil
}

func hasDASHDRM(items []xmlContentProtect) bool {
	for _, cp := range items {
		uri := strings.ToLower(strings.TrimSpace(cp.SchemeIDURI))
		val := strings.ToLower(strings.TrimSpace(cp.Value))
		if uri == "" && val == "" {
			continue
		}
		if strings.Contains(uri, "mp4protection") ||
			strings.Contains(uri, "edef8ba9-79d6-4ace-a3c8-27dcd51d21ed") || // Widevine
			strings.Contains(uri, "9a04f079-9840-4286-ab92-e65be0885f95") || // PlayReady
			strings.Contains(uri, "94ce86fb-07ff-4f43-adb8-93d2fa968ca2") || // FairPlay
			strings.Contains(val, "cenc") ||
			strings.Contains(val, "cbcs") {
			return true
		}
	}
	return false
}

func resolveChainBase(parent string, bases []string) string {
	if len(bases) == 0 || strings.TrimSpace(bases[0]) == "" {
		return parent
	}
	return resolveRelURL(parent, bases[0])
}

func classifyDASHKind(contentType, mime string, height int) string {
	ct := strings.ToLower(contentType)
	m := strings.ToLower(mime)
	if ct == "audio" || strings.HasPrefix(m, "audio/") {
		return "audio"
	}
	if ct == "video" || strings.HasPrefix(m, "video/") || height > 0 {
		return "video"
	}
	return "video"
}

func extFromDASHMime(mime, kind string) string {
	m := strings.ToLower(mime)
	switch {
	case strings.Contains(m, "webm"):
		return "webm"
	case strings.Contains(m, "mp4") && kind == "audio":
		return "m4a"
	case kind == "audio":
		return "m4a"
	default:
		return "mp4"
	}
}

func mergeTemplates(asT, repT *xmlSegmentTemplate) *xmlSegmentTemplate {
	if asT == nil && repT == nil {
		return nil
	}
	merged := &xmlSegmentTemplate{Timescale: 1, StartNumber: 1}
	apply := func(t *xmlSegmentTemplate) {
		if t == nil {
			return
		}
		if t.Timescale > 0 {
			merged.Timescale = t.Timescale
		}
		if t.Duration > 0 {
			merged.Duration = t.Duration
		}
		if t.StartNumber > 0 {
			merged.StartNumber = t.StartNumber
		}
		if t.Media != "" {
			merged.Media = t.Media
		}
		if t.Initialization != "" {
			merged.Initialization = t.Initialization
		}
		if t.Timeline != nil {
			merged.Timeline = t.Timeline
		}
	}
	apply(asT)
	apply(repT)
	return merged
}

func expandSegmentTemplate(base string, tmpl *xmlSegmentTemplate, repID string, bw int64, durSec float64) (*MediaSegment, []MediaSegment) {
	var initSeg *MediaSegment
	if tmpl.Initialization != "" {
		u := formatDASHTemplate(tmpl.Initialization, repID, bw, tmpl.StartNumber, 0)
		initSeg = &MediaSegment{
			Index: -1,
			URL:   resolveRelURL(base, u),
		}
	}

	timescale := tmpl.Timescale
	if timescale <= 0 {
		timescale = 1
	}

	var segs []MediaSegment
	if tmpl.Timeline != nil && len(tmpl.Timeline.Entries) > 0 {
		var curTime int64
		num := tmpl.StartNumber
		idx := 0
		for _, entry := range tmpl.Timeline.Entries {
			if entry.HasT {
				curTime = entry.T
			}
			repeat := entry.R
			if repeat < 0 {
				// Negative r means repeat to fill duration; clamp safely if unknown.
				repeat = 0
				if durSec > 0 && entry.D > 0 {
					rem := int64(durSec*float64(timescale)) - curTime
					if rem > entry.D {
						repeat = (rem / entry.D) - 1
					}
				}
			}
			for r := int64(0); r <= repeat; r++ {
				u := formatDASHTemplate(tmpl.Media, repID, bw, num, curTime)
				segs = append(segs, MediaSegment{
					Index:      idx,
					URL:        resolveRelURL(base, u),
					DurationMs: (entry.D * 1000) / timescale,
				})
				curTime += entry.D
				num++
				idx++
			}
		}
		return initSeg, segs
	}

	if tmpl.Duration > 0 && durSec > 0 && tmpl.Media != "" {
		segDurSec := float64(tmpl.Duration) / float64(timescale)
		count := int((durSec + segDurSec*0.49) / segDurSec)
		if count < 1 {
			count = 1
		}
		for i := 0; i < count; i++ {
			num := tmpl.StartNumber + int64(i)
			t := int64(i) * tmpl.Duration
			u := formatDASHTemplate(tmpl.Media, repID, bw, num, t)
			segs = append(segs, MediaSegment{
				Index:      i,
				URL:        resolveRelURL(base, u),
				DurationMs: int64(segDurSec * 1000),
			})
		}
	}
	return initSeg, segs
}

func expandSegmentList(base string, sl *xmlSegmentList) (*MediaSegment, []MediaSegment) {
	var initSeg *MediaSegment
	if sl.Initialization != nil && sl.Initialization.SourceURL != "" {
		s, l := parseDASHRange(sl.Initialization.Range)
		initSeg = &MediaSegment{
			Index:      -1,
			URL:        resolveRelURL(base, sl.Initialization.SourceURL),
			ByteStart:  s,
			ByteLength: l,
		}
	}
	var segs []MediaSegment
	var durMs int64
	if sl.Timescale > 0 && sl.Duration > 0 {
		durMs = (sl.Duration * 1000) / sl.Timescale
	}
	for i, su := range sl.SegmentURLs {
		s, l := parseDASHRange(su.MediaRange)
		u := base
		if su.Media != "" {
			u = resolveRelURL(base, su.Media)
		}
		segs = append(segs, MediaSegment{
			Index:      i,
			URL:        u,
			DurationMs: durMs,
			ByteStart:  s,
			ByteLength: l,
		})
	}
	return initSeg, segs
}

func parseDASHRange(r string) (int64, int64) {
	parts := strings.SplitN(strings.TrimSpace(r), "-", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	s, err1 := strconv.ParseInt(parts[0], 10, 64)
	e, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || e < s {
		return 0, 0
	}
	return s, e - s + 1
}

func formatDASHTemplate(tmpl, repID string, bw, num, tm int64) string {
	s := strings.ReplaceAll(tmpl, "$RepresentationID$", repID)
	s = strings.ReplaceAll(s, "$Bandwidth$", strconv.FormatInt(bw, 10))
	s = strings.ReplaceAll(s, "$Number$", strconv.FormatInt(num, 10))
	s = strings.ReplaceAll(s, "$Time$", strconv.FormatInt(tm, 10))
	s = replacePaddedToken(s, "$Number%", num)
	s = replacePaddedToken(s, "$Time%", tm)
	s = strings.ReplaceAll(s, "$$", "$")
	return s
}

func replacePaddedToken(s, prefix string, val int64) string {
	for {
		idx := strings.Index(s, prefix)
		if idx < 0 {
			return s
		}
		rest := s[idx+len(prefix):]
		end := strings.IndexByte(rest, '$')
		if end < 0 {
			return s
		}
		spec := rest[:end] // e.g. "05d"
		formatted := fmt.Sprintf("%"+spec, val)
		s = s[:idx] + formatted + rest[end+1:]
	}
}

func parseISO8601Duration(raw string) float64 {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if !strings.HasPrefix(s, "PT") {
		if idx := strings.Index(s, "T"); idx >= 0 {
			s = s[idx:]
		} else {
			return 0
		}
	}
	s = strings.TrimPrefix(s, "PT")
	s = strings.TrimPrefix(s, "T")
	var total float64
	var cur strings.Builder
	for _, ch := range s {
		if (ch >= '0' && ch <= '9') || ch == '.' {
			cur.WriteRune(ch)
			continue
		}
		v, _ := strconv.ParseFloat(cur.String(), 64)
		cur.Reset()
		switch ch {
		case 'H':
			total += v * 3600
		case 'M':
			total += v * 60
		case 'S':
			total += v
		}
	}
	return total
}

func parseDASHFrameRate(fr string) float64 {
	fr = strings.TrimSpace(fr)
	if fr == "" {
		return 0
	}
	if slash := strings.IndexByte(fr, '/'); slash > 0 {
		num, _ := strconv.ParseFloat(fr[:slash], 64)
		den, _ := strconv.ParseFloat(fr[slash+1:], 64)
		if den > 0 {
			return num / den
		}
	}
	v, _ := strconv.ParseFloat(fr, 64)
	return v
}
