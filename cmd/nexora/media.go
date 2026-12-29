package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/engine"
	"github.com/nexora-dl/nexora/internal/media"
	"github.com/nexora-dl/nexora/internal/netif"
	"github.com/nexora-dl/nexora/internal/scheduler"
	"github.com/nexora-dl/nexora/internal/security"
	"github.com/nexora-dl/nexora/internal/storage"
)

func runMedia(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: nexora media <probe|download> <url> [flags]")
		return 2
	}
	switch args[0] {
	case "probe":
		return runMediaProbe(args[1:], stdout, stderr)
	case "download":
		return runMediaDownload(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown media subcommand %q\n", args[0])
		return 2
	}
}

func runMediaProbe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("media probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	playlistMode := fs.Bool("playlist", false, "extract playlist entries without individual formats")
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON output")
	chromeTLS := fs.Bool("chrome-tls", false, "use Chrome uTLS ClientHello fingerprint")

	reordered := reorderArgs(args, map[string]bool{
		"playlist":   true,
		"json":       true,
		"chrome-tls": true,
		"h":          true,
		"help":       true,
	})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "error: missing media URL")
		return 2
	}
	rawURL := fs.Arg(0)

	client, err := firstBoundClient(*chromeTLS)
	if err != nil {
		fmt.Fprintf(stderr, "error initializing network client: %v\n", err)
		return 1
	}
	defer client.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	info, err := media.ProbeMedia(ctx, client, rawURL, nil, media.ProbeOptions{
		PlaylistMode: *playlistMode,
	})
	if err != nil {
		fmt.Fprintf(stderr, "media probe error: %v\n", err)
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
		return 0
	}

	fmt.Fprintf(stdout, "Title:     %s\n", info.Title)
	fmt.Fprintf(stdout, "Extractor: %s (%s)\n", info.Extractor, info.DirectKind)
	if info.Uploader != "" {
		fmt.Fprintf(stdout, "Uploader:  %s\n", info.Uploader)
	}
	if info.Duration > 0 {
		fmt.Fprintf(stdout, "Duration:  %.1fs\n", info.Duration)
	}
	if len(info.Entries) > 0 {
		fmt.Fprintf(stdout, "\nPlaylist Entries (%d):\n", len(info.Entries))
		for i, e := range info.Entries {
			fmt.Fprintf(stdout, "  %2d. %s (%s)\n", i+1, e.Title, e.URL)
		}
	}
	if len(info.Formats) > 0 {
		fmt.Fprintf(stdout, "\nAvailable Formats (%d):\n", len(info.Formats))
		for _, f := range info.Formats {
			sz := "unknown size"
			if f.Filesize > 0 {
				sz = formatBytes(f.Filesize)
			} else if f.FilesizeApprox > 0 {
				sz = "~" + formatBytes(f.FilesizeApprox)
			}
			fmt.Fprintf(stdout, "  %-10s %-26s %.0f kbps  %s\n", f.FormatID, f.Label, f.TBRKbps, sz)
		}
	}
	if len(info.Subtitles) > 0 {
		fmt.Fprintf(stdout, "\nSubtitles (%d):\n", len(info.Subtitles))
		for _, s := range info.Subtitles {
			fmt.Fprintf(stdout, "  - %s (%s)\n", s.Lang, s.Ext)
		}
	}
	return 0
}

func runMediaDownload(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("media download", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		outputShort string
		outputLong  string
		quality     string
		formatStr   string
		subLang     string
		ifacesFlag  string
		noMetered   bool
		maxConns    int
		chromeTLS   bool
	)

	fs.StringVar(&outputShort, "o", "", "output file path")
	fs.StringVar(&outputLong, "output", "", "output file path")
	fs.StringVar(&quality, "quality", "best", "desired quality: best|4k|1440p|1080p|720p|480p|audio")
	fs.StringVar(&formatStr, "format", "original", "output preset/format: original|mp4|mkv|mp3|m4a")
	fs.StringVar(&subLang, "subtitles", "", "subtitle language code to embed (e.g. en)")
	fs.StringVar(&ifacesFlag, "interfaces", "", "comma-separated interface names or GUIDs")
	fs.BoolVar(&noMetered, "no-metered", false, "exclude metered/USB-tether interfaces")
	fs.IntVar(&maxConns, "max-conns", 8, "max concurrent workers per interface")
	fs.BoolVar(&chromeTLS, "chrome-tls", false, "use Chrome uTLS fingerprint over bound HTTP/1.1 dialer")

	reordered := reorderArgs(args, map[string]bool{
		"no-metered": true,
		"chrome-tls": true,
		"h":          true,
		"help":       true,
	})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "error: missing media URL")
		return 2
	}
	rawURL := fs.Arg(0)

	active, err := netif.DiscoverActiveIPv4()
	if err != nil {
		fmt.Fprintf(stderr, "error discovering interfaces: %v\n", err)
		return 1
	}
	selected := filterSelectedInterfaces(active, ifacesFlag, noMetered)
	if len(selected) == 0 {
		fmt.Fprintln(stderr, "error: no eligible active physical IPv4 interfaces found")
		return 1
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 6*time.Second)
	probeResults := dialer.ProbeAll(probeCtx, selected, 5*time.Second)
	probeCancel()
	selected = deduplicateSharedIPs(selected, probeResults, stderr)
	if len(selected) == 0 {
		fmt.Fprintln(stderr, "error: no usable interfaces remaining after validation")
		return 1
	}

	specs := make([]engine.InterfaceSpec, 0, len(selected))
	for _, ifc := range selected {
		specs = append(specs, engine.InterfaceSpec{Interface: ifc})
	}

	probeClient, err := dialer.NewBoundDownloadHTTPClientWithOptions(specs[0].Interface, 15*time.Second, dialer.ClientOptions{UseChromeTLS: chromeTLS})
	if err != nil {
		fmt.Fprintf(stderr, "error initializing client: %v\n", err)
		return 1
	}
	defer probeClient.CloseIdleConnections()

	sigCtx, sigCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	info, err := media.ProbeMedia(sigCtx, probeClient, rawURL, nil, media.ProbeOptions{})
	if err != nil {
		fmt.Fprintf(stderr, "media probe error: %v\n", err)
		return 1
	}

	vid, aud, err := media.SelectFormats(info, quality, "", "")
	if err != nil {
		fmt.Fprintf(stderr, "format selection error: %v\n", err)
		return 1
	}

	preset := media.PresetOriginal
	ext := ".mp4"
	switch strings.ToLower(strings.TrimSpace(formatStr)) {
	case "mp3":
		preset = media.PresetMP3
		ext = ".mp3"
	case "m4a":
		preset = media.PresetM4A
		ext = ".m4a"
	case "mp4":
		preset = media.PresetMP4
		ext = ".mp4"
	case "mkv":
		preset = media.PresetOriginal
		ext = ".mkv"
	default:
		if vid == nil && aud != nil && aud.Ext != "" {
			ext = "." + strings.TrimPrefix(aud.Ext, ".")
		} else if vid != nil && aud == nil && vid.Ext != "" {
			ext = "." + strings.TrimPrefix(vid.Ext, ".")
		}
	}

	outPath := outputLong
	if outPath == "" {
		outPath = outputShort
	}
	if outPath == "" {
		name := storage.SanitizeFilename(info.Title)
		if !strings.HasSuffix(strings.ToLower(name), strings.ToLower(ext)) {
			name += ext
		}
		outPath = name
	}
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		fmt.Fprintf(stderr, "error resolving output path: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Downloading %q via %d interface(s) -> %s\n", info.Title, len(specs), absOut)

	runTrack := func(trackID string, f *media.MediaFormat, target string) (string, error) {
		hdrs := make(map[string]string)
		for k, v := range info.DefaultHeaders {
			hdrs[k] = v
		}
		for k, v := range f.HTTPHeaders {
			hdrs[k] = v
		}
		hdrs = security.ScopedHeaders(rawURL, f.URL, hdrs)
		if f.Protocol == "m3u8_native" || strings.HasSuffix(strings.ToLower(strings.Split(f.URL, "?")[0]), ".m3u8") {
			pl, pErr := media.FetchHLSPlaylist(sigCtx, probeClient, f.URL, hdrs)
			if pErr != nil {
				return "", pErr
			}
			if pl.IsMaster && len(pl.Variants) > 0 {
				pl, pErr = media.FetchHLSPlaylist(sigCtx, probeClient, pl.Variants[0].URL, security.ScopedHeaders(f.URL, pl.Variants[0].URL, hdrs))
				if pErr != nil {
					return "", pErr
				}
			}
			seg, sErr := media.RunSegmentedDownload(sigCtx, media.SegmentRunConfig{
				OriginURL:        f.URL,
				JobID:            trackID,
				Title:            info.Title,
				OutputPath:       target,
				InitSegment:      pl.InitSegment,
				Segments:         pl.Segments,
				Headers:          hdrs,
				Interfaces:       specs,
				Budget:           scheduler.BoostBudgetPolicy{Mode: scheduler.BudgetFullAggregate},
				MaxConnsPerIface: maxConns,
				UseChromeTLS:     chromeTLS,
			})
			if sErr != nil {
				return "", sErr
			}
			return seg.FinalPath, nil
		}
		if f.Protocol == "http_dash_segments" || strings.HasSuffix(strings.ToLower(strings.Split(f.URL, "?")[0]), ".mpd") {
			mpd, dErr := media.FetchDASHManifest(sigCtx, probeClient, f.URL, hdrs)
			if dErr != nil {
				return "", dErr
			}
			var rep *media.DASHRepresentation
			for i := range mpd.Representations {
				if mpd.Representations[i].ID == f.FormatID {
					rep = &mpd.Representations[i]
					break
				}
			}
			if rep == nil {
				rep = &mpd.Representations[0]
			}
			seg, sErr := media.RunSegmentedDownload(sigCtx, media.SegmentRunConfig{
				OriginURL:        f.URL,
				JobID:            trackID,
				Title:            info.Title,
				OutputPath:       target,
				InitSegment:      rep.InitSegment,
				Segments:         rep.Segments,
				Headers:          hdrs,
				Interfaces:       specs,
				Budget:           scheduler.BoostBudgetPolicy{Mode: scheduler.BudgetFullAggregate},
				MaxConnsPerIface: maxConns,
				UseChromeTLS:     chromeTLS,
			})
			if sErr != nil {
				return "", sErr
			}
			return seg.FinalPath, nil
		}
		result, dErr := engine.Download(sigCtx, engine.Config{
			JobID:            trackID,
			URL:              f.URL,
			Headers:          hdrs,
			OutputPath:       target,
			Interfaces:       specs,
			Budget:           scheduler.BoostBudgetPolicy{Mode: scheduler.BudgetFullAggregate},
			MaxConnsPerIface: maxConns,
			UseChromeTLS:     chromeTLS,
		})
		if dErr != nil {
			return "", dErr
		}
		return result.FinalPath, nil
	}

	needsMux := (vid != nil && aud != nil) || preset != media.PresetOriginal || subLang != "" || strings.EqualFold(formatStr, "mkv")
	if !needsMux {
		trk := vid
		if trk == nil {
			trk = aud
		}
		actual, err := runTrack(storage.DownloadID(rawURL, absOut), trk, absOut)
		if err != nil {
			fmt.Fprintf(stderr, "media download failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Completed -> %s\n", actual)
		return 0
	}

	ffmpegPath, _, hasFFmpeg := media.ResolveTool("ffmpeg")
	if !hasFFmpeg {
		fmt.Fprintf(stderr, "error: ffmpeg not found (%s)\n", media.WingetInstallHint)
		return 1
	}

	stage, release, err := media.OpenStage(filepath.Dir(absOut), "mux:"+storage.DownloadID(rawURL, absOut))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	published := false
	defer func() { release(published) }()
	var vPath, aPath string
	if vid != nil {
		vPath = filepath.Join(stage, "video.tmp")
		vPath, err = runTrack(storage.DownloadID(vid.URL, vPath), vid, vPath)
		if err != nil {
			fmt.Fprintf(stderr, "video track failed: %v\n", err)
			return 1
		}
	}
	if aud != nil {
		aPath = filepath.Join(stage, "audio.tmp")
		aPath, err = runTrack(storage.DownloadID(aud.URL, aPath), aud, aPath)
		if err != nil {
			fmt.Fprintf(stderr, "audio track failed: %v\n", err)
			return 1
		}
	}

	var subs []media.SubtitleInput
	if subLang != "" {
		for _, s := range info.Subtitles {
			if strings.EqualFold(s.Lang, subLang) {
				sPath := filepath.Join(stage, storage.SanitizeFilename("subtitle."+s.Ext))
				if result, dErr := engine.Download(sigCtx, engine.Config{
					URL:        s.URL,
					OutputPath: sPath,
					Interfaces: specs[:1],
				}); dErr == nil {
					subs = append(subs, media.SubtitleInput{Lang: s.Lang, Path: result.FinalPath})
				}
				break
			}
		}
	}

	fmt.Fprintln(stdout, "Muxing tracks with FFmpeg...")
	muxTmp := filepath.Join(stage, "mux.tmp"+filepath.Ext(absOut))
	if err := media.RemuxOrConvert(sigCtx, media.FFmpegOptions{
		FFmpegPath:       ffmpegPath,
		VideoInput:       vPath,
		AudioInput:       aPath,
		Subtitles:        subs,
		OutputPath:       muxTmp,
		Preset:           preset,
		TotalDurationSec: info.Duration,
	}); err != nil {
		_ = os.Remove(muxTmp)
		fmt.Fprintf(stderr, "ffmpeg remux failed: %v\n", err)
		return 1
	}
	actual, _, err := storage.FinalizeUnique(muxTmp, absOut)
	if err != nil {
		fmt.Fprintf(stderr, "finalize output failed: %v\n", err)
		return 1
	}
	published = true
	fmt.Fprintf(stdout, "Completed -> %s\n", actual)
	return 0
}

func firstBoundClient(useChromeTLS bool) (*http.Client, error) {
	active, err := netif.DiscoverActiveIPv4()
	if err != nil || len(active) == 0 {
		return &http.Client{Timeout: 20 * time.Second}, nil
	}
	return dialer.NewBoundDownloadHTTPClientWithOptions(active[0], 15*time.Second, dialer.ClientOptions{
		UseChromeTLS: useChromeTLS,
	})
}
