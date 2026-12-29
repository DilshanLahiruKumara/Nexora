package media

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/nexora-dl/nexora/internal/security"
)

// HLSVariant represents one stream variant declared in a Master HLS playlist.
type HLSVariant struct {
	URL        string `json:"url"`
	Bandwidth  int64  `json:"bandwidth"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Codecs     string `json:"codecs,omitempty"`
	AudioGroup string `json:"audio_group,omitempty"`
}

// HLSMediaTrack represents a separate audio/subtitle rendition from `#EXT-X-MEDIA`.
type HLSMediaTrack struct {
	Type     string `json:"type"`
	GroupID  string `json:"group_id"`
	Name     string `json:"name"`
	Language string `json:"language,omitempty"`
	URL      string `json:"url"`
}

// MediaSegment represents an ordered segment (HLS or DASH) for multi-interface execution.
type MediaSegment struct {
	Index      int    `json:"index"`
	URL        string `json:"url"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	ByteStart  int64  `json:"byte_start,omitempty"`
	ByteLength int64  `json:"byte_length,omitempty"` // 0 = full response body
	KeyMethod  string `json:"key_method,omitempty"`  // "", "NONE", "AES-128"
	KeyURI     string `json:"key_uri,omitempty"`
	IV         []byte `json:"iv,omitempty"`
}

// HLSPlaylist represents either a Master Playlist or a Media Playlist.
type HLSPlaylist struct {
	URL           string          `json:"url"`
	IsMaster      bool            `json:"is_master"`
	IsVOD         bool            `json:"is_vod"`
	MediaSequence uint64          `json:"media_sequence"`
	TotalDuration float64         `json:"total_duration"`
	InitSegment   *MediaSegment   `json:"init_segment,omitempty"`
	Variants      []HLSVariant    `json:"variants,omitempty"`
	MediaTracks   []HLSMediaTrack `json:"media_tracks,omitempty"`
	Segments      []MediaSegment  `json:"segments,omitempty"`
}

// FetchHLSPlaylist downloads and parses an HLS playlist from rawURL.
func FetchHLSPlaylist(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (*HLSPlaylist, error) {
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
		return nil, fmt.Errorf("fetch HLS playlist %s: HTTP %d", rawURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return ParseHLSPlaylist(finalURL, body)
}

// ParseHLSPlaylist parses a master or media HLS manifest resolving relative URLs
// against baseURL, enforcing DRM and VOD-only safety checks.
func ParseHLSPlaylist(baseURL string, body []byte) (*HLSPlaylist, error) {
	text := strings.TrimPrefix(string(body), "\xef\xbb\xbf")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	pl := &HLSPlaylist{URL: baseURL}
	var (
		hasEndList    bool
		isVODTag      bool
		pendingStream *HLSVariant
		pendingDurSec float64
		hasDuration   bool
		pendingBR     *byteRangeSpec
		lastBROffset  int64
		curKeyMethod  string
		curKeyURI     string
		curKeyIV      []byte
		segIdx        int
	)

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "#") {
			switch {
			case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
				val := strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"))
				if seq, err := strconv.ParseUint(val, 10, 64); err == nil {
					pl.MediaSequence = seq
				}

			case strings.HasPrefix(line, "#EXT-X-PLAYLIST-TYPE:"):
				pt := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-PLAYLIST-TYPE:")))
				if pt == "VOD" {
					isVODTag = true
				}

			case line == "#EXT-X-ENDLIST":
				hasEndList = true

			case strings.HasPrefix(line, "#EXT-X-KEY:"):
				attrs := parseHLSAttrs(strings.TrimPrefix(line, "#EXT-X-KEY:"))
				method := strings.ToUpper(attrs["METHOD"])
				keyformat := strings.ToLower(attrs["KEYFORMAT"])
				if method == "SAMPLE-AES" || method == "SAMPLE-AES-CTR" ||
					strings.Contains(keyformat, "streamingkeydelivery") ||
					strings.Contains(keyformat, "edef8ba9") ||
					strings.Contains(keyformat, "9a04f079") {
					return nil, ErrDRMProtected
				}
				curKeyMethod = method
				if method == "" || method == "NONE" {
					curKeyURI = ""
					curKeyIV = nil
				} else if method == "AES-128" {
					u := attrs["URI"]
					if u == "" {
						return nil, fmt.Errorf("HLS AES-128 key missing URI")
					}
					curKeyURI = resolveRelURL(baseURL, u)
					curKeyIV = nil
					if ivStr := attrs["IV"]; ivStr != "" {
						ivBytes, err := parseHLSHexIV(ivStr)
						if err != nil {
							return nil, fmt.Errorf("invalid HLS IV %q: %w", ivStr, err)
						}
						curKeyIV = ivBytes
					}
				} else {
					return nil, fmt.Errorf("unsupported HLS key method %q", method)
				}

			case strings.HasPrefix(line, "#EXT-X-MAP:"):
				attrs := parseHLSAttrs(strings.TrimPrefix(line, "#EXT-X-MAP:"))
				if u := attrs["URI"]; u != "" {
					initSeg := &MediaSegment{
						Index:     -1,
						URL:       resolveRelURL(baseURL, u),
						KeyMethod: curKeyMethod,
						KeyURI:    curKeyURI,
					}
					if curKeyIV != nil {
						initSeg.IV = append([]byte(nil), curKeyIV...)
					} else if curKeyMethod == "AES-128" {
						initSeg.IV = MediaSequenceIV(pl.MediaSequence)
					}
					if brStr := attrs["BYTERANGE"]; brStr != "" {
						if br, err := parseHLSByteRange(brStr, 0); err == nil {
							initSeg.ByteStart = br.start
							initSeg.ByteLength = br.length
						}
					}
					pl.InitSegment = initSeg
				}

			case strings.HasPrefix(line, "#EXT-X-MEDIA:"):
				pl.IsMaster = true
				attrs := parseHLSAttrs(strings.TrimPrefix(line, "#EXT-X-MEDIA:"))
				if attrs["URI"] != "" {
					pl.MediaTracks = append(pl.MediaTracks, HLSMediaTrack{
						Type:     attrs["TYPE"],
						GroupID:  attrs["GROUP-ID"],
						Name:     attrs["NAME"],
						Language: attrs["LANGUAGE"],
						URL:      resolveRelURL(baseURL, attrs["URI"]),
					})
				}

			case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
				pl.IsMaster = true
				attrs := parseHLSAttrs(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"))
				bw, _ := strconv.ParseInt(attrs["BANDWIDTH"], 10, 64)
				w, h := parseResolutionAttr(attrs["RESOLUTION"])
				pendingStream = &HLSVariant{
					Bandwidth:  bw,
					Width:      w,
					Height:     h,
					Codecs:     attrs["CODECS"],
					AudioGroup: attrs["AUDIO"],
				}

			case strings.HasPrefix(line, "#EXTINF:"):
				rest := strings.TrimPrefix(line, "#EXTINF:")
				if comma := strings.IndexByte(rest, ','); comma >= 0 {
					rest = rest[:comma]
				}
				if d, err := strconv.ParseFloat(strings.TrimSpace(rest), 64); err == nil {
					pendingDurSec = d
					hasDuration = true
				}

			case strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
				brStr := strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-BYTERANGE:"))
				br, err := parseHLSByteRange(brStr, lastBROffset)
				if err != nil {
					return nil, err
				}
				pendingBR = &br
			}
			continue
		}

		// Non-comment URI line
		resolved := resolveRelURL(baseURL, line)
		if pendingStream != nil {
			pendingStream.URL = resolved
			pl.Variants = append(pl.Variants, *pendingStream)
			pendingStream = nil
			continue
		}

		if hasDuration {
			seqNum := pl.MediaSequence + uint64(segIdx)
			seg := MediaSegment{
				Index:      segIdx,
				URL:        resolved,
				DurationMs: int64(pendingDurSec * 1000),
				KeyMethod:  curKeyMethod,
				KeyURI:     curKeyURI,
			}
			if curKeyMethod == "AES-128" {
				if len(curKeyIV) == aes.BlockSize {
					seg.IV = append([]byte(nil), curKeyIV...)
				} else {
					seg.IV = MediaSequenceIV(seqNum)
				}
			}
			if pendingBR != nil {
				seg.ByteStart = pendingBR.start
				seg.ByteLength = pendingBR.length
				lastBROffset = pendingBR.start + pendingBR.length
				pendingBR = nil
			}
			pl.Segments = append(pl.Segments, seg)
			pl.TotalDuration += pendingDurSec
			segIdx++
			hasDuration = false
			pendingDurSec = 0
		}
	}

	if pl.IsMaster {
		sort.Slice(pl.Variants, func(i, j int) bool {
			if pl.Variants[i].Height != pl.Variants[j].Height {
				return pl.Variants[i].Height > pl.Variants[j].Height
			}
			return pl.Variants[i].Bandwidth > pl.Variants[j].Bandwidth
		})
		return pl, nil
	}

	if len(pl.Segments) == 0 {
		return nil, fmt.Errorf("HLS playlist %s contains no segments", baseURL)
	}
	if !hasEndList && !isVODTag {
		return nil, ErrLiveStreamUnsupported
	}
	pl.IsVOD = true
	return pl, nil
}

// MediaSequenceIV computes the RFC 8216 default 16-byte big-endian IV from a
// segment's media sequence number.
func MediaSequenceIV(seq uint64) []byte {
	iv := make([]byte, aes.BlockSize)
	binary.BigEndian.PutUint64(iv[8:], seq)
	return iv
}

// DecryptAES128CBC decrypts AES-128-CBC ciphertext and removes valid PKCS#7 padding.
func DecryptAES128CBC(ciphertext, key, iv []byte) ([]byte, error) {
	if len(key) != aes.BlockSize {
		return nil, fmt.Errorf("invalid AES-128 key length %d", len(key))
	}
	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("invalid AES-128 IV length %d", len(iv))
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid AES-128-CBC ciphertext length %d", len(ciphertext))
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)

	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(plain) {
		return nil, fmt.Errorf("invalid PKCS#7 padding size %d", pad)
	}
	for i := len(plain) - pad; i < len(plain); i++ {
		if int(plain[i]) != pad {
			return nil, fmt.Errorf("corrupt PKCS#7 padding byte")
		}
	}
	return plain[:len(plain)-pad], nil
}

type byteRangeSpec struct {
	start  int64
	length int64
}

func parseHLSByteRange(spec string, prevEnd int64) (byteRangeSpec, error) {
	parts := strings.SplitN(spec, "@", 2)
	length, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	if err != nil || length <= 0 {
		return byteRangeSpec{}, fmt.Errorf("invalid HLS BYTERANGE %q", spec)
	}
	start := prevEnd
	if len(parts) == 2 {
		s, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err != nil || s < 0 {
			return byteRangeSpec{}, fmt.Errorf("invalid HLS BYTERANGE offset %q", spec)
		}
		start = s
	}
	return byteRangeSpec{start: start, length: length}, nil
}

func parseHLSHexIV(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(strings.ToLower(s), "0x")
	if len(s) > 32 {
		return nil, fmt.Errorf("IV hex too long")
	}
	if len(s) < 32 {
		s = strings.Repeat("0", 32-len(s)) + s
	}
	return hex.DecodeString(s)
}

func parseResolutionAttr(res string) (int, int) {
	parts := strings.SplitN(strings.ToLower(strings.TrimSpace(res)), "x", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	w, _ := strconv.Atoi(parts[0])
	h, _ := strconv.Atoi(parts[1])
	return w, h
}

func parseHLSAttrs(raw string) map[string]string {
	out := make(map[string]string)
	i := 0
	n := len(raw)
	for i < n {
		for i < n && (raw[i] == ',' || raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		eq := strings.IndexByte(raw[i:], '=')
		if eq < 0 {
			break
		}
		key := strings.ToUpper(strings.TrimSpace(raw[i : i+eq]))
		i += eq + 1
		var val string
		if i < n && raw[i] == '"' {
			i++
			end := strings.IndexByte(raw[i:], '"')
			if end < 0 {
				val = raw[i:]
				i = n
			} else {
				val = raw[i : i+end]
				i += end + 1
			}
		} else {
			end := strings.IndexByte(raw[i:], ',')
			if end < 0 {
				val = strings.TrimSpace(raw[i:])
				i = n
			} else {
				val = strings.TrimSpace(raw[i : i+end])
				i += end + 1
			}
		}
		out[key] = val
	}
	return out
}

func resolveRelURL(baseStr, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return baseStr
	}
	b, err := url.Parse(baseStr)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func applyHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		if strings.TrimSpace(k) != "" && v != "" {
			req.Header.Set(k, v)
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Nexora/0.6")
	}
}
