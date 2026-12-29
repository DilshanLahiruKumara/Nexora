package media

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
)

func TestParseHLSMasterAndAES128MediaPlaylist(t *testing.T) {
	master := `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aud-aac",NAME="English",LANGUAGE="en",URI="audio/en.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720,CODECS="avc1.64001f,mp4a.40.2",AUDIO="aud-aac"
720p/index.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=6000000,RESOLUTION=1920x1080,CODECS="avc1.640028,mp4a.40.2",AUDIO="aud-aac"
1080p/index.m3u8
`
	mPl, err := ParseHLSPlaylist("https://cdn.example.com/videos/master.m3u8", []byte(master))
	if err != nil {
		t.Fatalf("ParseHLSPlaylist master: %v", err)
	}
	if !mPl.IsMaster || len(mPl.Variants) != 2 {
		t.Fatalf("expected master with 2 variants, got %+v", mPl)
	}
	if mPl.Variants[0].Height != 1080 || mPl.Variants[0].URL != "https://cdn.example.com/videos/1080p/index.m3u8" {
		t.Fatalf("expected 1080p sorted first with resolved URL, got %+v", mPl.Variants[0])
	}
	if len(mPl.MediaTracks) != 1 || mPl.MediaTracks[0].URL != "https://cdn.example.com/videos/audio/en.m3u8" {
		t.Fatalf("unexpected audio rendition: %+v", mPl.MediaTracks)
	}

	mediaPl := `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-MEDIA-SEQUENCE:10
#EXT-X-MAP:URI="init.mp4",BYTERANGE="512@0"
#EXT-X-KEY:METHOD=AES-128,URI="../keys/seg.key"
#EXTINF:4.5,
seg10.m4s
#EXT-X-BYTERANGE:1000@512
#EXTINF:4.5,
all.m4s
#EXT-X-ENDLIST
`
	vPl, err := ParseHLSPlaylist("https://cdn.example.com/videos/1080p/index.m3u8", []byte(mediaPl))
	if err != nil {
		t.Fatalf("ParseHLSPlaylist media: %v", err)
	}
	if !vPl.IsVOD || vPl.InitSegment == nil || vPl.InitSegment.ByteLength != 512 {
		t.Fatalf("unexpected VOD/init segment: %+v", vPl)
	}
	if len(vPl.Segments) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(vPl.Segments))
	}
	if vPl.Segments[0].KeyURI != "https://cdn.example.com/videos/keys/seg.key" {
		t.Fatalf("unexpected resolved key URI: %q", vPl.Segments[0].KeyURI)
	}
	if !bytes.Equal(vPl.Segments[0].IV, MediaSequenceIV(10)) {
		t.Fatalf("expected sequence IV=10, got %x", vPl.Segments[0].IV)
	}
	if vPl.Segments[1].ByteStart != 512 || vPl.Segments[1].ByteLength != 1000 {
		t.Fatalf("unexpected byterange on segment 1: %+v", vPl.Segments[1])
	}

	// DRM SAMPLE-AES must be rejected cleanly.
	drmPl := "#EXTM3U\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"skd://fairplay\"\n#EXTINF:4.0,\nseg0.ts\n#EXT-X-ENDLIST\n"
	if _, err := ParseHLSPlaylist("https://cdn.example.com/drm.m3u8", []byte(drmPl)); !errors.Is(err, ErrDRMProtected) {
		t.Fatalf("expected ErrDRMProtected for SAMPLE-AES, got %v", err)
	}

	// Live HLS playlist without #EXT-X-ENDLIST must be rejected cleanly.
	livePl := "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:500\n#EXTINF:4.0,\nlive500.ts\n"
	if _, err := ParseHLSPlaylist("https://cdn.example.com/live.m3u8", []byte(livePl)); !errors.Is(err, ErrLiveStreamUnsupported) {
		t.Fatalf("expected ErrLiveStreamUnsupported for live playlist, got %v", err)
	}
}

func TestParseDASHSegmentTemplateAndTimelineAndDRM(t *testing.T) {
	mpdXML := `<?xml version="1.0" encoding="utf-8"?>
<MPD type="static" mediaPresentationDuration="PT12S">
  <Period>
    <AdaptationSet contentType="video" mimeType="video/mp4">
      <SegmentTemplate timescale="1000" initialization="v-$RepresentationID$/init.mp4" media="v-$RepresentationID$/seg-$Number%03d$.m4s" startNumber="1">
        <SegmentTimeline>
          <S t="0" d="4000" r="2" />
        </SegmentTimeline>
      </SegmentTemplate>
      <Representation id="1080p" bandwidth="5000000" width="1920" height="1080" frameRate="60000/1001" codecs="avc1.64002a" />
      <Representation id="720p" bandwidth="2500000" width="1280" height="720" codecs="avc1.4d401f" />
    </AdaptationSet>
    <AdaptationSet contentType="audio" mimeType="audio/mp4">
      <SegmentTemplate timescale="1000" duration="4000" startNumber="1" initialization="a/init.mp4" media="a/seg-$Number$.m4s" />
      <Representation id="aac-128" bandwidth="128000" codecs="mp4a.40.2" />
    </AdaptationSet>
  </Period>
</MPD>`

	mpd, err := ParseDASHManifest("https://cdn.example.com/dash/stream.mpd", []byte(mpdXML))
	if err != nil {
		t.Fatalf("ParseDASHManifest: %v", err)
	}
	if len(mpd.Representations) != 3 {
		t.Fatalf("expected 3 representations, got %d", len(mpd.Representations))
	}
	v := mpd.Representations[0]
	if v.ID != "1080p" || v.InitSegment == nil || v.InitSegment.URL != "https://cdn.example.com/dash/v-1080p/init.mp4" {
		t.Fatalf("unexpected top video representation: %+v", v)
	}
	if len(v.Segments) != 3 || v.Segments[2].URL != "https://cdn.example.com/dash/v-1080p/seg-003.m4s" {
		t.Fatalf("unexpected expanded timeline segments: %+v", v.Segments)
	}
	aud := mpd.Representations[2]
	if aud.Kind != "audio" || len(aud.Segments) != 3 || aud.Segments[1].URL != "https://cdn.example.com/dash/a/seg-2.m4s" {
		t.Fatalf("unexpected audio duration-templated segments: %+v", aud)
	}

	// Widevine ContentProtection must return ErrDRMProtected.
	drmMPD := `<MPD type="static"><Period><AdaptationSet mimeType="video/mp4"><ContentProtection schemeIdUri="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"/><Representation id="1" bandwidth="1000"/></AdaptationSet></Period></MPD>`
	if _, err := ParseDASHManifest("https://cdn.example.com/drm.mpd", []byte(drmMPD)); !errors.Is(err, ErrDRMProtected) {
		t.Fatalf("expected ErrDRMProtected, got %v", err)
	}

	// Dynamic live MPD must return ErrLiveStreamUnsupported.
	liveMPD := `<MPD type="dynamic"><Period><AdaptationSet mimeType="video/mp4"><Representation id="1" bandwidth="1000"/></AdaptationSet></Period></MPD>`
	if _, err := ParseDASHManifest("https://cdn.example.com/live.mpd", []byte(liveMPD)); !errors.Is(err, ErrLiveStreamUnsupported) {
		t.Fatalf("expected ErrLiveStreamUnsupported, got %v", err)
	}
}

func TestParseYtDlpJSONAndDRMAndFormatSelection(t *testing.T) {
	sample := `{
		"id": "vid123",
		"title": "Sample Documentary",
		"extractor_key": "Generic",
		"webpage_url": "https://media.example.org/watch/123",
		"duration": 125.5,
		"formats": [
			{"format_id": "a140", "ext": "m4a", "url": "https://cdn/a140.m4a", "vcodec": "none", "acodec": "mp4a.40.2", "tbr": 128},
			{"format_id": "v137", "ext": "mp4", "url": "https://cdn/v137.mp4", "width": 1920, "height": 1080, "fps": 60, "vcodec": "avc1", "acodec": "none", "tbr": 4200},
			{"format_id": "v136", "ext": "mp4", "url": "https://cdn/v136.mp4", "width": 1280, "height": 720, "fps": 30, "vcodec": "avc1", "acodec": "mp4a.40.2", "tbr": 1800}
		],
		"subtitles": {
			"en": [{"ext": "vtt", "url": "https://cdn/subs.en.vtt", "name": "English"}]
		}
	}`

	info, err := ParseYtDlpJSON([]byte(sample))
	if err != nil {
		t.Fatalf("ParseYtDlpJSON: %v", err)
	}
	if len(info.Formats) != 3 || info.Formats[0].FormatID != "v137" || len(info.Subtitles) != 1 {
		t.Fatalf("unexpected parsed MediaInfo: %+v", info)
	}

	v, a, err := SelectFormats(info, "best", "", "")
	if err != nil || v.FormatID != "v137" || a == nil || a.FormatID != "a140" {
		t.Fatalf("SelectFormats(best) got v=%+v a=%+v err=%v", v, a, err)
	}
	v720, a720, err := SelectFormats(info, "720p", "", "")
	if err != nil || v720.FormatID != "v136" || a720 != nil {
		t.Fatalf("SelectFormats(720p) expected combined v136, got v=%+v a=%+v err=%v", v720, a720, err)
	}
	vAud, aAud, err := SelectFormats(info, "audio", "", "")
	if err != nil || vAud != nil || aAud.FormatID != "a140" {
		t.Fatalf("SelectFormats(audio) expected a140, got v=%+v a=%+v err=%v", vAud, aAud, err)
	}

	if _, err := ParseYtDlpJSON([]byte(`{"id":"x","has_drm":true,"formats":[]}`)); !errors.Is(err, ErrDRMProtected) {
		t.Fatalf("expected ErrDRMProtected, got %v", err)
	}
	if _, err := ParseYtDlpJSON([]byte(`{"id":"x","is_live":true,"formats":[]}`)); !errors.Is(err, ErrLiveStreamUnsupported) {
		t.Fatalf("expected ErrLiveStreamUnsupported, got %v", err)
	}
}

func TestBuildFFmpegArgsAndProgressParser(t *testing.T) {
	args := BuildFFmpegArgs(FFmpegOptions{
		VideoInput: "video.mp4",
		AudioInput: "audio.m4a",
		Subtitles:  []SubtitleInput{{Lang: "eng", Path: "en.vtt"}},
		OutputPath: "out.mp4",
		Preset:     PresetOriginal,
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{"-c copy", "-movflags +faststart", "-c:s:0 mov_text", "language=eng", "-progress pipe:1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in FFmpeg args: %s", want, joined)
		}
	}

	if pct, ok := ParseFFmpegProgressLine("out_time_us=5000000", 10.0); !ok || pct < 49.9 || pct > 50.1 {
		t.Fatalf("expected ~50%% progress, got pct=%v ok=%v", pct, ok)
	}
	if pct, ok := ParseFFmpegProgressLine("progress=end", 10.0); !ok || pct != 100.0 {
		t.Fatalf("expected 100%% on progress=end, got %v %v", pct, ok)
	}
}

func TestEndToEndSyntheticAES128HLSMultiInterfaceAndResume(t *testing.T) {
	const numSegs = 8
	const segSize = 64 * 1024
	aesKey := []byte("0123456789ABCDEF")

	// Prepare deterministic plaintext segments and compute expected final SHA-256.
	plainSegs := make([][]byte, numSegs)
	encSegs := make([][]byte, numSegs)
	h := sha256.New()
	for i := 0; i < numSegs; i++ {
		p := bytes.Repeat([]byte{byte('A' + i)}, segSize)
		plainSegs[i] = p
		h.Write(p)
		encSegs[i] = encryptAES128CBCForTest(p, aesKey, MediaSequenceIV(uint64(i)))
	}
	wantSHA := hex.EncodeToString(h.Sum(nil))

	var m3u8 strings.Builder
	m3u8.WriteString("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-KEY:METHOD=AES-128,URI=\"/enc.key\"\n")
	for i := 0; i < numSegs; i++ {
		m3u8.WriteString(fmt.Sprintf("#EXTINF:2.0,\n/seg/%d.ts\n", i))
	}
	m3u8.WriteString("#EXT-X-ENDLIST\n")

	var served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "hls=ok" {
			http.Error(w, "missing cookie", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/stream.m3u8":
			_, _ = w.Write([]byte(m3u8.String()))
		case r.URL.Path == "/enc.key":
			_, _ = w.Write(aesKey)
		case strings.HasPrefix(r.URL.Path, "/seg/"):
			idStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/seg/"), ".ts")
			idx, _ := strconv.Atoi(idStr)
			served.Add(1)
			time.Sleep(15 * time.Millisecond)
			_, _ = w.Write(encSegs[idx])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	headers := map[string]string{"Cookie": "hls=ok"}
	pl, err := FetchHLSPlaylist(context.Background(), srv.Client(), srv.URL+"/stream.m3u8", headers)
	if err != nil {
		t.Fatalf("FetchHLSPlaylist: %v", err)
	}

	dir := t.TempDir()
	outPath := filepath.Join(dir, "video.ts")
	ifaces := []engine.InterfaceSpec{
		{Interface: netif.Interface{GUID: "{PRI}", IfIndex: 1, FriendlyName: "Ethernet", Kind: netif.KindEthernet, LocalIPv4: net.IPv4(127, 0, 0, 1)}},
		{Interface: netif.Interface{GUID: "{CELL}", IfIndex: 2, FriendlyName: "iPhoneUSB", Kind: netif.KindUSBTether, LikelyMetered: true, LocalIPv4: net.IPv4(127, 0, 0, 1)}},
	}

	// Phase 1: Cancel mid-download after >= 3 segments complete.
	ctx1, cancel1 := context.WithCancel(context.Background())
	go func() {
		for served.Load() < 3 {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(25 * time.Millisecond)
		cancel1()
	}()

	_, err = RunSegmentedDownload(ctx1, SegmentRunConfig{
		JobID:      "hls-resume-test",
		OriginURL:  srv.URL + "/stream.m3u8",
		OutputPath: outPath,
		Segments:   pl.Segments,
		Headers:    headers,
		Interfaces: ifaces,
		Budget: scheduler.BoostBudgetPolicy{
			Mode:             scheduler.BudgetTailRescue,
			TailThresholdPct: 0.70,
			MeteredCapBytes:  512 * 1024,
		},
		MaxConnsPerIface: 1,
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return srv.Client(), nil
		},
	})
	if err == nil {
		t.Fatalf("expected Phase 1 cancellation error, got nil")
	}

	// Phase 2: Resume from SQLite WAL segment journal across primary + metered tail.
	var sawXRay atomic.Bool
	res, err := RunSegmentedDownload(context.Background(), SegmentRunConfig{
		JobID:      "hls-resume-test",
		OriginURL:  srv.URL + "/stream.m3u8",
		OutputPath: outPath,
		Segments:   pl.Segments,
		Headers:    headers,
		Interfaces: ifaces,
		Budget: scheduler.BoostBudgetPolicy{
			Mode:             scheduler.BudgetTailRescue,
			TailThresholdPct: 0.70,
			MeteredCapBytes:  512 * 1024,
		},
		MaxConnsPerIface: 2,
		ComputeSHA256:    true,
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return srv.Client(), nil
		},
		OnProgress: func(snap engine.ProgressSnapshot) {
			if len(snap.BlockMap) > 0 {
				sawXRay.Store(true)
			}
		},
	})
	if err != nil {
		t.Fatalf("RunSegmentedDownload resume: %v", err)
	}
	if res.ResumedSegments <= 0 {
		t.Fatalf("expected ResumedSegments > 0 after WAL checkpoint, got %d", res.ResumedSegments)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("decrypted HLS SHA-256 mismatch: got %s want %s", res.SHA256, wantSHA)
	}
	if !sawXRay.Load() {
		t.Fatalf("expected segment X-Ray BlockMap progress events")
	}
}

func TestEndToEndSyntheticDASHMultiInterface(t *testing.T) {
	initData := []byte("FTYP_INIT_HEADER_0001")
	const segCount = 6
	segsData := make([][]byte, segCount)
	h := sha256.New()
	h.Write(initData)
	for i := 0; i < segCount; i++ {
		d := bytes.Repeat([]byte{byte('0' + i)}, 32*1024)
		segsData[i] = d
		h.Write(d)
	}
	wantSHA := hex.EncodeToString(h.Sum(nil))

	mpdBody := `<?xml version="1.0" encoding="utf-8"?>
<MPD type="static" mediaPresentationDuration="PT12S">
  <Period>
    <AdaptationSet contentType="video" mimeType="video/mp4">
      <SegmentTemplate timescale="1000" duration="2000" startNumber="1" initialization="/dash/init.mp4" media="/dash/seg-$Number$.m4s" />
      <Representation id="1080p" bandwidth="4000000" width="1920" height="1080" />
    </AdaptationSet>
  </Period>
</MPD>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/stream.mpd":
			_, _ = w.Write([]byte(mpdBody))
		case r.URL.Path == "/dash/init.mp4":
			_, _ = w.Write(initData)
		case strings.HasPrefix(r.URL.Path, "/dash/seg-"):
			numStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/dash/seg-"), ".m4s")
			num, _ := strconv.Atoi(numStr)
			_, _ = w.Write(segsData[num-1])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mpd, err := FetchDASHManifest(context.Background(), srv.Client(), srv.URL+"/stream.mpd", nil)
	if err != nil {
		t.Fatalf("FetchDASHManifest: %v", err)
	}
	rep := mpd.Representations[0]

	dir := t.TempDir()
	res, err := RunSegmentedDownload(context.Background(), SegmentRunConfig{
		JobID:         "dash-e2e-test",
		OutputPath:    filepath.Join(dir, "dash_video.mp4"),
		InitSegment:   rep.InitSegment,
		Segments:      rep.Segments,
		ComputeSHA256: true,
		Interfaces: []engine.InterfaceSpec{
			{Interface: netif.Interface{GUID: "{ETH}", IfIndex: 1, FriendlyName: "Ethernet", Kind: netif.KindEthernet, LocalIPv4: net.IPv4(127, 0, 0, 1)}},
			{Interface: netif.Interface{GUID: "{WIFI}", IfIndex: 2, FriendlyName: "Wi-Fi", Kind: netif.KindWiFi, LocalIPv4: net.IPv4(127, 0, 0, 1)}},
		},
		Budget:           scheduler.BoostBudgetPolicy{Mode: scheduler.BudgetFullAggregate},
		MaxConnsPerIface: 2,
		ClientFactory: func(_ netif.Interface, _ time.Duration) (*http.Client, error) {
			return srv.Client(), nil
		},
	})
	if err != nil {
		t.Fatalf("RunSegmentedDownload DASH: %v", err)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("DASH assembled SHA-256 mismatch: got %s want %s", res.SHA256, wantSHA)
	}
	if res.PerInterfaceBytes["{ETH}"]+res.PerInterfaceBytes["{WIFI}"] != int64(segCount*32*1024) {
		t.Fatalf("unexpected interface byte accounting: %+v", res.PerInterfaceBytes)
	}
}

func encryptAES128CBCForTest(plain, key, iv []byte) []byte {
	pad := aes.BlockSize - (len(plain) % aes.BlockSize)
	padded := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out
}
