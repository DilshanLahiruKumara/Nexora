package media

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ConvertPreset identifies the FFmpeg post-download remux/transcode profile.
type ConvertPreset string

const (
	PresetOriginal ConvertPreset = "original" // lossless -c copy remux (+faststart for MP4)
	PresetMP4      ConvertPreset = "mp4"      // H.264 + AAC compatible MP4
	PresetMP3      ConvertPreset = "mp3"      // Audio only MP3 320 kbps
	PresetM4A      ConvertPreset = "m4a"      // Audio only AAC/M4A
)

// SubtitleInput links a downloaded subtitle file with its ISO language code.
type SubtitleInput struct {
	Lang string
	Path string
}

// FFmpegOptions configures FFmpeg remuxing or transcoding.
type FFmpegOptions struct {
	FFmpegPath       string
	VideoInput       string
	AudioInput       string
	Subtitles        []SubtitleInput
	OutputPath       string
	Preset           ConvertPreset
	TotalDurationSec float64
	OnProgress       func(percent float64)
}

// BuildFFmpegArgs constructs deterministic FFmpeg CLI arguments for remuxing,
// audio extraction, and optional subtitle embedding with `-progress pipe:1`.
func BuildFFmpegArgs(opts FFmpegOptions) []string {
	preset := opts.Preset
	if preset == "" {
		preset = PresetOriginal
	}

	args := []string{"-y", "-hide_banner", "-loglevel", "error"}
	if opts.VideoInput != "" {
		args = append(args, "-i", opts.VideoInput)
	}
	if opts.AudioInput != "" {
		args = append(args, "-i", opts.AudioInput)
	}

	hasVideo := opts.VideoInput != ""
	hasAudio := opts.AudioInput != ""

	subAllowed := preset == PresetOriginal || preset == PresetMP4
	if subAllowed {
		for _, sub := range opts.Subtitles {
			if sub.Path != "" {
				args = append(args, "-i", sub.Path)
			}
		}
	}

	switch preset {
	case PresetMP3:
		if hasAudio && hasVideo {
			args = append(args, "-map", "1:a:0")
		} else {
			args = append(args, "-map", "0:a:0")
		}
		args = append(args, "-vn", "-c:a", "libmp3lame", "-b:a", "320k")

	case PresetM4A:
		if hasAudio && hasVideo {
			args = append(args, "-map", "1:a:0")
		} else {
			args = append(args, "-map", "0:a:0")
		}
		args = append(args, "-vn", "-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart")

	case PresetMP4:
		if hasVideo && hasAudio {
			args = append(args, "-map", "0:v:0", "-map", "1:a:0")
		} else {
			args = append(args, "-map", "0")
		}
		args = append(args, "-c:v", "libx264", "-preset", "medium", "-crf", "20", "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart")

	default: // PresetOriginal
		if hasVideo && hasAudio {
			args = append(args, "-map", "0:v:0", "-map", "1:a:0")
		} else {
			args = append(args, "-map", "0")
		}
		args = append(args, "-c", "copy")
		if strings.EqualFold(filepath.Ext(opts.OutputPath), ".mp4") || strings.EqualFold(filepath.Ext(opts.OutputPath), ".m4a") {
			args = append(args, "-movflags", "+faststart")
		}
	}

	if subAllowed {
		baseInputIdx := 0
		if hasVideo {
			baseInputIdx++
		}
		if hasAudio {
			baseInputIdx++
		}
		subIdx := 0
		for _, sub := range opts.Subtitles {
			if sub.Path == "" {
				continue
			}
			args = append(args, "-map", fmt.Sprintf("%d:0", baseInputIdx+subIdx))
			if strings.EqualFold(filepath.Ext(opts.OutputPath), ".mp4") {
				args = append(args, fmt.Sprintf("-c:s:%d", subIdx), "mov_text")
			} else {
				args = append(args, fmt.Sprintf("-c:s:%d", subIdx), "srt")
			}
			if sub.Lang != "" {
				args = append(args, fmt.Sprintf("-metadata:s:s:%d", subIdx), "language="+sub.Lang)
			}
			subIdx++
		}
	}

	args = append(args, "-progress", "pipe:1", opts.OutputPath)
	return args
}

// ParseFFmpegProgressLine extracts completion percentage from an FFmpeg
// `-progress pipe:1` key=value line given totalDurationSec.
func ParseFFmpegProgressLine(line string, totalDurationSec float64) (float64, bool) {
	line = strings.TrimSpace(line)
	if line == "progress=end" {
		return 100.0, true
	}
	if strings.HasPrefix(line, "out_time_us=") && totalDurationSec > 0 {
		raw := strings.TrimPrefix(line, "out_time_us=")
		us, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || us < 0 {
			return 0, false
		}
		pct := (float64(us) / 1_000_000.0) / totalDurationSec * 100.0
		if pct > 99.5 {
			pct = 99.5
		}
		if pct < 0 {
			pct = 0
		}
		return pct, true
	}
	return 0, false
}

// RemuxOrConvert executes FFmpeg with real-time progress reporting.
func RemuxOrConvert(ctx context.Context, opts FFmpegOptions) error {
	bin := opts.FFmpegPath
	if bin == "" {
		var ok bool
		bin, _, ok = ResolveTool("ffmpeg")
		if !ok {
			return fmt.Errorf("%w: ffmpeg not found (%s)", ErrToolNotFound, WingetInstallHint)
		}
	}

	args := BuildFFmpegArgs(opts)
	cmd := exec.CommandContext(ctx, bin, args...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errBuf strings.Builder
	cmd.Stderr = &errBuf

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if pct, ok := ParseFFmpegProgressLine(scanner.Text(), opts.TotalDurationSec); ok && opts.OnProgress != nil {
			opts.OnProgress(pct)
		}
	}

	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("ffmpeg failed: %s", msg)
	}
	if opts.OnProgress != nil {
		opts.OnProgress(100.0)
	}
	return nil
}

// ProbeFileWithFFprobe validates a generated media file using ffprobe.
func ProbeFileWithFFprobe(ctx context.Context, ffprobePath, filePath string) error {
	if ffprobePath == "" {
		var ok bool
		ffprobePath, _, ok = ResolveTool("ffprobe")
		if !ok {
			return fmt.Errorf("%w: ffprobe not found", ErrToolNotFound)
		}
	}
	out, err := exec.CommandContext(ctx, ffprobePath, "-v", "error", "-show_format", "-show_streams", filePath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffprobe %s failed: %s (%w)", filePath, strings.TrimSpace(string(out)), err)
	}
	return nil
}
