package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nexora-dl/nexora/internal/storage"
)

var (
	// ErrDRMProtected is returned whenever a webpage, HLS key, or DASH MPD
	// declares DRM protection (Widevine, FairPlay, PlayReady, SAMPLE-AES).
	ErrDRMProtected = errors.New("media is DRM-protected (Widevine/FairPlay/PlayReady unsupported)")

	// ErrLiveStreamUnsupported is returned for unbounded live HLS/DASH streams.
	ErrLiveStreamUnsupported = errors.New("live streams are unsupported in V1; only VOD / bounded streams are supported")
)

// MediaFormat represents a single extracted video, audio, or combined stream.
type MediaFormat struct {
	FormatID       string            `json:"format_id"`
	Ext            string            `json:"ext"`
	URL            string            `json:"url"`
	Protocol       string            `json:"protocol,omitempty"` // https, m3u8_native, http_dash_segments
	Width          int               `json:"width,omitempty"`
	Height         int               `json:"height,omitempty"`
	FPS            float64           `json:"fps,omitempty"`
	VideoCodec     string            `json:"vcodec,omitempty"`
	AudioCodec     string            `json:"acodec,omitempty"`
	TBRKbps        float64           `json:"tbr_kbps,omitempty"`
	Filesize       int64             `json:"filesize,omitempty"`
	FilesizeApprox int64             `json:"filesize_approx,omitempty"`
	HasVideo       bool              `json:"has_video"`
	HasAudio       bool              `json:"has_audio"`
	Label          string            `json:"label"`
	HTTPHeaders    map[string]string `json:"http_headers,omitempty"`
}

// SubtitleTrack describes an extracted closed-caption or subtitle file.
type SubtitleTrack struct {
	Lang string `json:"lang"`
	Ext  string `json:"ext"`
	URL  string `json:"url"`
	Name string `json:"name,omitempty"`
}

// PlaylistEntry describes an item when probing a multi-video playlist.
type PlaylistEntry struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	URL      string  `json:"url"`
	Duration float64 `json:"duration,omitempty"`
}

// MediaInfo is the normalized metadata returned by probing a webpage URL,
// HLS (.m3u8) playlist, or DASH (.mpd) manifest.
type MediaInfo struct {
	ID             string            `json:"id,omitempty"`
	Title          string            `json:"title"`
	Extractor      string            `json:"extractor"`
	WebpageURL     string            `json:"webpage_url"`
	DirectKind     string            `json:"direct_kind"` // "formats", "hls", "dash", "playlist"
	Uploader       string            `json:"uploader,omitempty"`
	Duration       float64           `json:"duration,omitempty"`
	Thumbnail      string            `json:"thumbnail,omitempty"`
	IsLive         bool              `json:"is_live,omitempty"`
	HasDRM         bool              `json:"has_drm,omitempty"`
	Formats        []MediaFormat     `json:"formats"`
	Subtitles      []SubtitleTrack   `json:"subtitles,omitempty"`
	PlaylistCount  int               `json:"playlist_count,omitempty"`
	Entries        []PlaylistEntry   `json:"entries,omitempty"`
	DefaultHeaders map[string]string `json:"default_headers,omitempty"`
}

// ExtractOptions configures yt-dlp metadata extraction.
type ExtractOptions struct {
	URL          string
	PlaylistMode bool
	Headers      map[string]string
	ProxyURL     string
	BinaryPath   string // optional override (primarily for tests)
	Timeout      time.Duration
}

// ProbeOptions configures unified media probing.
type ProbeOptions struct {
	PlaylistMode bool
	ProxyURL     string
	YtDlpPath    string
}

type rawYtDlpSub struct {
	Ext  string `json:"ext"`
	URL  string `json:"url"`
	Name string `json:"name"`
}

type rawYtDlpFormat struct {
	FormatID       string            `json:"format_id"`
	FormatNote     string            `json:"format_note"`
	Ext            string            `json:"ext"`
	URL            string            `json:"url"`
	Protocol       string            `json:"protocol"`
	Width          int               `json:"width"`
	Height         int               `json:"height"`
	FPS            float64           `json:"fps"`
	VCodec         string            `json:"vcodec"`
	ACodec         string            `json:"acodec"`
	TBR            float64           `json:"tbr"`
	Filesize       int64             `json:"filesize"`
	FilesizeApprox int64             `json:"filesize_approx"`
	HasDRM         any               `json:"has_drm"`
	DRM            any               `json:"drm"`
	HTTPHeaders    map[string]string `json:"http_headers"`
}

type rawYtDlpEntry struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	URL      string  `json:"url"`
	Webpage  string  `json:"webpage_url"`
	Duration float64 `json:"duration"`
}

type rawYtDlpPayload struct {
	Type        string                   `json:"_type"`
	ID          string                   `json:"id"`
	Title       string                   `json:"title"`
	Extractor   string                   `json:"extractor_key"`
	ExtractorLC string                   `json:"extractor"`
	WebpageURL  string                   `json:"webpage_url"`
	OriginalURL string                   `json:"original_url"`
	Uploader    string                   `json:"uploader"`
	Duration    float64                  `json:"duration"`
	Thumbnail   string                   `json:"thumbnail"`
	IsLive      bool                     `json:"is_live"`
	LiveStatus  string                   `json:"live_status"`
	HasDRM      any                      `json:"has_drm"`
	Formats     []rawYtDlpFormat         `json:"formats"`
	Subtitles   map[string][]rawYtDlpSub `json:"subtitles"`
	Entries     []rawYtDlpEntry          `json:"entries"`
	HTTPHeaders map[string]string        `json:"http_headers"`
}

// ParseYtDlpJSON decodes yt-dlp `--dump-single-json` output, enforcing DRM and
// live-stream safety gates while sorting extracted formats best-first.
func ParseYtDlpJSON(raw []byte) (*MediaInfo, error) {
	var p rawYtDlpPayload
	if err := json.Unmarshal(bytes.TrimSpace(raw), &p); err != nil {
		return nil, fmt.Errorf("parse yt-dlp JSON: %w", err)
	}

	if isTruthyDRM(p.HasDRM) {
		return nil, ErrDRMProtected
	}
	if p.IsLive || strings.EqualFold(p.LiveStatus, "is_live") {
		return nil, ErrLiveStreamUnsupported
	}

	extName := p.Extractor
	if extName == "" {
		extName = p.ExtractorLC
	}
	if extName == "" {
		extName = "yt-dlp"
	}

	webURL := p.WebpageURL
	if webURL == "" {
		webURL = p.OriginalURL
	}

	info := &MediaInfo{
		ID:             p.ID,
		Title:          strings.TrimSpace(p.Title),
		Extractor:      extName,
		WebpageURL:     webURL,
		DirectKind:     "formats",
		Uploader:       p.Uploader,
		Duration:       p.Duration,
		Thumbnail:      p.Thumbnail,
		DefaultHeaders: sanitizeHeadersMap(p.HTTPHeaders),
	}
	if info.Title == "" {
		info.Title = storage.ResolveFilename(webURL, "")
	}

	if p.Type == "playlist" && len(p.Entries) > 0 && len(p.Formats) == 0 {
		info.DirectKind = "playlist"
		info.PlaylistCount = len(p.Entries)
		for _, e := range p.Entries {
			u := e.Webpage
			if u == "" {
				u = e.URL
			}
			info.Entries = append(info.Entries, PlaylistEntry{
				ID:       e.ID,
				Title:    strings.TrimSpace(e.Title),
				URL:      u,
				Duration: e.Duration,
			})
		}
		return info, nil
	}

	drmOnly := len(p.Formats) > 0
	for _, f := range p.Formats {
		if isTruthyDRM(f.HasDRM) || isTruthyDRM(f.DRM) {
			continue
		}
		if f.URL == "" {
			continue
		}
		drmOnly = false

		hasVideo := f.VCodec != "" && !strings.EqualFold(f.VCodec, "none")
		hasAudio := f.ACodec != "" && !strings.EqualFold(f.ACodec, "none")
		if !hasVideo && !hasAudio {
			// When codecs are omitted, infer from dimensions or extension.
			if f.Height > 0 || f.Width > 0 {
				hasVideo = true
			} else {
				hasAudio = true
			}
		}

		label := buildFormatLabel(f.Height, f.FPS, f.Ext, f.VideoCodecOrDefault(f.VCodec), f.ACodec, hasVideo, hasAudio)
		info.Formats = append(info.Formats, MediaFormat{
			FormatID:       f.FormatID,
			Ext:            strings.ToLower(f.Ext),
			URL:            f.URL,
			Protocol:       f.Protocol,
			Width:          f.Width,
			Height:         f.Height,
			FPS:            f.FPS,
			VideoCodec:     f.VCodec,
			AudioCodec:     f.ACodec,
			TBRKbps:        f.TBR,
			Filesize:       f.Filesize,
			FilesizeApprox: f.FilesizeApprox,
			HasVideo:       hasVideo,
			HasAudio:       hasAudio,
			Label:          label,
			HTTPHeaders:    sanitizeHeadersMap(f.HTTPHeaders),
		})
	}

	if drmOnly {
		return nil, ErrDRMProtected
	}

	sort.Slice(info.Formats, func(i, j int) bool {
		a, b := info.Formats[i], info.Formats[j]
		if a.HasVideo != b.HasVideo {
			return a.HasVideo
		}
		if a.Height != b.Height {
			return a.Height > b.Height
		}
		if a.FPS != b.FPS {
			return a.FPS > b.FPS
		}
		if a.TBRKbps != b.TBRKbps {
			return a.TBRKbps > b.TBRKbps
		}
		return a.FormatID < b.FormatID
	})

	for lang, tracks := range p.Subtitles {
		for _, tr := range tracks {
			if tr.URL == "" {
				continue
			}
			ext := strings.ToLower(tr.Ext)
			if ext != "vtt" && ext != "srt" && ext != "ass" {
				continue
			}
			info.Subtitles = append(info.Subtitles, SubtitleTrack{
				Lang: lang,
				Ext:  ext,
				URL:  tr.URL,
				Name: tr.Name,
			})
			break // pick first clean text subtitle per language
		}
	}
	sort.Slice(info.Subtitles, func(i, j int) bool {
		return info.Subtitles[i].Lang < info.Subtitles[j].Lang
	})

	return info, nil
}

func (f rawYtDlpFormat) VideoCodecOrDefault(v string) string {
	return v
}

func isTruthyDRM(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		return s != "" && s != "false" && s != "none" && s != "no"
	default:
		return true
	}
}

func sanitizeHeadersMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if strings.TrimSpace(k) != "" && v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildFormatLabel(height int, fps float64, ext, vcodec, acodec string, hasVideo, hasAudio bool) string {
	var parts []string
	if hasVideo && height > 0 {
		res := fmt.Sprintf("%dp", height)
		if fps > 30 {
			res += fmt.Sprintf("%.0f", fps)
		}
		parts = append(parts, res)
	} else if hasVideo {
		parts = append(parts, "video")
	} else if hasAudio {
		parts = append(parts, "audio-only")
	}
	if ext != "" {
		parts = append(parts, strings.ToUpper(ext))
	}
	if hasVideo && vcodec != "" && vcodec != "none" {
		parts = append(parts, strings.Split(vcodec, ".")[0])
	}
	if hasAudio && acodec != "" && acodec != "none" {
		if !hasVideo {
			parts = append(parts, strings.Split(acodec, ".")[0])
		}
	} else if hasVideo && !hasAudio {
		parts = append(parts, "video-only")
	}
	return strings.Join(parts, " • ")
}

// WriteNetscapeCookieFile writes a temporary owner-only Netscape cookies.txt file
// derived from rawURL and a Cookie header string. Callers MUST defer os.Remove.
func WriteNetscapeCookieFile(rawURL, cookieHeader string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("invalid URL for cookie file")
	}
	host := u.Hostname()
	secure := "FALSE"
	if strings.EqualFold(u.Scheme, "https") {
		secure = "TRUE"
	}

	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n")
	exp := strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10)
	for _, pair := range strings.Split(cookieHeader, ";") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		eq := strings.IndexByte(pair, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(pair[:eq])
		val := strings.TrimSpace(pair[eq+1:])
		b.WriteString(fmt.Sprintf("%s\tFALSE\t/\t%s\t%s\t%s\t%s\n", host, secure, exp, name, val))
	}

	f, err := os.CreateTemp("", "nexora-cookies-*.txt")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_ = os.Chmod(path, 0o600)
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// ExtractWithYtDlp invokes yt-dlp strictly as a metadata extractor (`--dump-single-json`).
// Bulk downloading is never delegated to yt-dlp.
func ExtractWithYtDlp(ctx context.Context, opts ExtractOptions) (*MediaInfo, error) {
	if strings.TrimSpace(opts.URL) == "" {
		return nil, fmt.Errorf("URL is required")
	}
	bin := opts.BinaryPath
	if bin == "" {
		var ok bool
		bin, _, ok = ResolveTool("yt-dlp")
		if !ok {
			return nil, fmt.Errorf("%w: yt-dlp not found (%s)", ErrToolNotFound, WingetInstallHint)
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 35 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := []string{"--dump-single-json", "--no-warnings", "--no-check-formats"}
	if strings.TrimSpace(opts.ProxyURL) != "" {
		args = append(args, "--proxy", strings.TrimSpace(opts.ProxyURL))
	}
	if opts.PlaylistMode {
		args = append(args, "--flat-playlist")
	} else {
		args = append(args, "--no-playlist")
	}

	var cookieFile string
	for k, v := range opts.Headers {
		if v == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "cookie":
			cf, err := WriteNetscapeCookieFile(opts.URL, v)
			if err == nil {
				cookieFile = cf
			}
		case "user-agent":
			args = append(args, "--user-agent", v)
		case "referer":
			args = append(args, "--referer", v)
		default:
			args = append(args, "--add-header", k+": "+v)
		}
	}
	if cookieFile != "" {
		defer os.Remove(cookieFile)
		args = append(args, "--cookies", cookieFile)
	}
	args = append(args, opts.URL)

	cmd := exec.CommandContext(runCtx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		lower := strings.ToLower(errText)
		if strings.Contains(lower, "drm") || strings.Contains(lower, "widevine") || strings.Contains(lower, "fairplay") {
			return nil, ErrDRMProtected
		}
		if errText == "" {
			errText = err.Error()
		}
		return nil, fmt.Errorf("yt-dlp extraction failed: %s", errText)
	}

	return ParseYtDlpJSON(stdout.Bytes())
}

// ProbeMedia inspects rawURL cleanly: direct `.m3u8` / `.mpd` URLs are parsed
// natively in Go (zero external tools required), while webpage URLs use
// extractor-only yt-dlp.
func ProbeMedia(ctx context.Context, client *http.Client, rawURL string, headers map[string]string, opts ProbeOptions) (*MediaInfo, error) {
	cleanURL := strings.TrimSpace(rawURL)
	if cleanURL == "" {
		return nil, fmt.Errorf("media URL is required")
	}
	lowerPath := strings.ToLower(strings.Split(cleanURL, "?")[0])

	if strings.HasSuffix(lowerPath, ".m3u8") {
		pl, err := FetchHLSPlaylist(ctx, client, cleanURL, headers)
		if err != nil {
			return nil, err
		}
		title := strings.TrimSuffix(storage.ResolveFilename(cleanURL, ""), ".m3u8")
		if title == "" {
			title = "hls-stream"
		}
		info := &MediaInfo{
			Title:          title,
			Extractor:      "nexora-hls",
			WebpageURL:     cleanURL,
			DirectKind:     "hls",
			Duration:       pl.TotalDuration,
			DefaultHeaders: sanitizeHeadersMap(headers),
		}
		if pl.IsMaster && len(pl.Variants) > 0 {
			for i, v := range pl.Variants {
				info.Formats = append(info.Formats, MediaFormat{
					FormatID:    fmt.Sprintf("hls-v%d", i),
					Ext:         "mp4",
					URL:         v.URL,
					Protocol:    "m3u8_native",
					Width:       v.Width,
					Height:      v.Height,
					TBRKbps:     float64(v.Bandwidth) / 1000.0,
					HasVideo:    true,
					HasAudio:    v.AudioGroup == "",
					Label:       buildFormatLabel(v.Height, 0, "mp4", v.Codecs, "", true, v.AudioGroup == ""),
					HTTPHeaders: sanitizeHeadersMap(headers),
				})
			}
		} else {
			info.Formats = []MediaFormat{{
				FormatID:    "hls-0",
				Ext:         "mp4",
				URL:         cleanURL,
				Protocol:    "m3u8_native",
				HasVideo:    true,
				HasAudio:    true,
				Label:       fmt.Sprintf("HLS VOD (%d segments)", len(pl.Segments)),
				HTTPHeaders: sanitizeHeadersMap(headers),
			}}
		}
		return info, nil
	}

	if strings.HasSuffix(lowerPath, ".mpd") {
		mpd, err := FetchDASHManifest(ctx, client, cleanURL, headers)
		if err != nil {
			return nil, err
		}
		title := strings.TrimSuffix(storage.ResolveFilename(cleanURL, ""), ".mpd")
		if title == "" {
			title = "dash-stream"
		}
		info := &MediaInfo{
			Title:          title,
			Extractor:      "nexora-dash",
			WebpageURL:     cleanURL,
			DirectKind:     "dash",
			Duration:       mpd.DurationSec,
			DefaultHeaders: sanitizeHeadersMap(headers),
		}
		for _, rep := range mpd.Representations {
			hasVid := rep.Kind == "video"
			hasAud := rep.Kind == "audio"
			info.Formats = append(info.Formats, MediaFormat{
				FormatID:    rep.ID,
				Ext:         rep.Ext,
				URL:         cleanURL,
				Protocol:    "http_dash_segments",
				Width:       rep.Width,
				Height:      rep.Height,
				FPS:         rep.FPS,
				VideoCodec:  rep.Codecs,
				TBRKbps:     float64(rep.Bandwidth) / 1000.0,
				HasVideo:    hasVid,
				HasAudio:    hasAud,
				Label:       buildFormatLabel(rep.Height, rep.FPS, rep.Ext, rep.Codecs, rep.Codecs, hasVid, hasAud),
				HTTPHeaders: sanitizeHeadersMap(headers),
			})
		}
		return info, nil
	}

	return ExtractWithYtDlp(ctx, ExtractOptions{
		URL:          cleanURL,
		PlaylistMode: opts.PlaylistMode,
		Headers:      headers,
		ProxyURL:     opts.ProxyURL,
		BinaryPath:   opts.YtDlpPath,
	})
}

// SelectFormats chooses video and/or audio formats matching quality ("best",
// "2160p"/"4k", "1440p", "1080p", "720p", "480p", "audio") or explicit IDs.
func SelectFormats(info *MediaInfo, quality, videoID, audioID string) (*MediaFormat, *MediaFormat, error) {
	if info == nil || len(info.Formats) == 0 {
		return nil, nil, fmt.Errorf("no downloadable media formats found")
	}

	findByID := func(id string) *MediaFormat {
		if id == "" {
			return nil
		}
		for i := range info.Formats {
			if info.Formats[i].FormatID == id {
				cp := info.Formats[i]
				return &cp
			}
		}
		return nil
	}

	q := strings.ToLower(strings.TrimSpace(quality))
	if q == "" {
		q = "best"
	}

	if q == "audio" {
		if a := findByID(audioID); a != nil {
			return nil, a, nil
		}
		var bestAudio *MediaFormat
		for i := range info.Formats {
			f := &info.Formats[i]
			if !f.HasAudio {
				continue
			}
			// Prefer pure audio track, else combined stream.
			if bestAudio == nil || (!f.HasVideo && bestAudio.HasVideo) || (f.HasVideo == bestAudio.HasVideo && f.TBRKbps > bestAudio.TBRKbps) {
				cp := *f
				bestAudio = &cp
			}
		}
		if bestAudio == nil {
			return nil, nil, fmt.Errorf("no audio stream available")
		}
		return nil, bestAudio, nil
	}

	maxHeight := 0
	switch q {
	case "4k", "2160p":
		maxHeight = 2160
	case "1440p":
		maxHeight = 1440
	case "1080p":
		maxHeight = 1080
	case "720p":
		maxHeight = 720
	case "480p":
		maxHeight = 480
	}

	vid := findByID(videoID)
	if vid == nil {
		for i := range info.Formats {
			f := &info.Formats[i]
			if !f.HasVideo {
				continue
			}
			if maxHeight > 0 && f.Height > maxHeight {
				continue
			}
			cp := *f
			vid = &cp
			break
		}
		if vid == nil {
			// Fallback to smallest available video if everything exceeds maxHeight, or first format.
			for i := len(info.Formats) - 1; i >= 0; i-- {
				if info.Formats[i].HasVideo {
					cp := info.Formats[i]
					vid = &cp
					break
				}
			}
		}
	}

	if vid == nil {
		// Audio-only source when user didn't pass quality=audio.
		return nil, &info.Formats[0], nil
	}

	if vid.HasAudio && audioID == "" {
		return vid, nil, nil
	}

	aud := findByID(audioID)
	if aud == nil && !vid.HasAudio {
		for i := range info.Formats {
			f := &info.Formats[i]
			if f.HasAudio && !f.HasVideo {
				cp := *f
				aud = &cp
				break
			}
		}
	}
	return vid, aud, nil
}
