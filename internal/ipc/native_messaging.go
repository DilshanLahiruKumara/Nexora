package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// NativeHostOptions configures the stdio Native Messaging host loop.
type NativeHostOptions struct {
	PipeName     string
	StartDaemon  func() error
	DialTimeout  time.Duration
	StartupWait  time.Duration
}

// RunNativeHost reads 4-byte length-prefixed JSON messages from stdin, relays
// each to the Nexora daemon over the ACL-secured Named Pipe (auto-launching the
// daemon once if needed), and writes length-prefixed JSON replies to stdout.
func RunNativeHost(ctx context.Context, stdin io.Reader, stdout io.Writer, opts NativeHostOptions) error {
	if opts.PipeName == "" {
		opts.PipeName = DefaultPipeName()
	}
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = 1500 * time.Millisecond
	}
	if opts.StartupWait <= 0 {
		opts.StartupWait = 5 * time.Second
	}

	var writeMu sync.Mutex
	writeReply := func(resp Response) error {
		if resp.Version == 0 {
			resp.Version = ProtocolVersion
		}
		out, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		if len(out) > MaxNativeMessageBytes {
			out, _ = json.Marshal(Response{
				Version:   ProtocolVersion,
				RequestID: resp.RequestID,
				OK:        false,
				Error:     "response exceeds 1 MiB native messaging limit",
			})
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return WriteFramed(stdout, out)
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		raw, err := ReadFramed(stdin)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}

		var msg Message
		if uErr := json.Unmarshal(raw, &msg); uErr != nil {
			_ = writeReply(Response{
				Version: ProtocolVersion,
				OK:      false,
				Error:   fmt.Sprintf("invalid native request: %v", uErr),
			})
			continue
		}
		if msg.Version == 0 {
			msg.Version = ProtocolVersion
		}

		resp, rErr := relayWithAutoStart(ctx, msg, opts)
		if rErr != nil {
			resp = Response{
				Version:   ProtocolVersion,
				RequestID: msg.RequestID,
				OK:        false,
				Error:     rErr.Error(),
			}
		}
		if wErr := writeReply(resp); wErr != nil {
			return wErr
		}
	}
}

func relayWithAutoStart(ctx context.Context, msg Message, opts NativeHostOptions) (Response, error) {
	resp, err := sendPipeRequest(ctx, opts.PipeName, msg, opts.DialTimeout, false)
	if err == nil {
		return resp, nil
	}
	if opts.StartDaemon == nil {
		return Response{}, err
	}

	// Only auto-launch the daemon when dialing failed (pipe absent/unavailable).
	// Do not re-launch or blindly replay on a read timeout after sending a mutating request.
	if ctx.Err() != nil || !errors.Is(err, ErrDaemonUnavailable) {
		return Response{}, err
	}

	// Daemon is not listening yet -> launch detached and wait up to StartupWait.
	if sErr := opts.StartDaemon(); sErr != nil {
		return Response{}, fmt.Errorf("auto-start daemon failed: %w", sErr)
	}

	return SendPipeRequest(ctx, opts.PipeName, msg, opts.StartupWait)
}
