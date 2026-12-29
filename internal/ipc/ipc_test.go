//go:build windows

package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestFramingBounds(t *testing.T) {
	var buf bytes.Buffer
	msg := []byte(`{"version":1,"type":"ping"}`)
	if err := WriteFramed(&buf, msg); err != nil {
		t.Fatalf("WriteFramed: %v", err)
	}
	got, err := ReadFramed(&buf)
	if err != nil {
		t.Fatalf("ReadFramed: %v", err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("framing round-trip mismatch: got %q want %q", got, msg)
	}

	// Reject > 1 MiB frames.
	oversized := bytes.Repeat([]byte("x"), MaxNativeMessageBytes+1)
	if err := WriteFramed(&buf, oversized); err == nil {
		t.Fatalf("expected WriteFramed to reject > 1 MiB payload")
	}

	// Reject zero-length frame header.
	if _, err := ReadFramed(bytes.NewReader([]byte{0, 0, 0, 0})); err == nil {
		t.Fatalf("expected ReadFramed to reject 0-length frame")
	}
}

func TestWindowsNamedPipeACLAndNativeHostRelay(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\nexora-test-%d`, time.Now().UnixNano())
	var started atomic.Bool

	var srv *PipeServer
	startSrv := func() error {
		if srv != nil {
			return nil
		}
		var err error
		srv, err = StartPipeServer(pipeName, func(_ context.Context, msg Message) Response {
			return Response{
				Version:   ProtocolVersion,
				RequestID: msg.RequestID,
				OK:        true,
				Payload:   MarshalPayload(map[string]string{"echo": string(msg.Type)}),
			}
		})
		if err == nil {
			started.Store(true)
		}
		return err
	}

	// Test RunNativeHost auto-start + length-prefixed stdio relay.
	var stdinBuf bytes.Buffer
	reqBytes, _ := json.Marshal(Message{
		Version:   ProtocolVersion,
		RequestID: "req-42",
		Type:      MsgPing,
	})
	if err := WriteFramed(&stdinBuf, reqBytes); err != nil {
		t.Fatalf("WriteFramed stdin: %v", err)
	}

	var stdoutBuf bytes.Buffer
	err := RunNativeHost(context.Background(), &stdinBuf, &stdoutBuf, NativeHostOptions{
		PipeName:    pipeName,
		StartDaemon: startSrv,
		StartupWait: 3 * time.Second,
	})
	if srv != nil {
		defer srv.Close()
	}
	if err != nil {
		t.Fatalf("RunNativeHost failed: %v", err)
	}
	if !started.Load() {
		t.Fatalf("expected StartDaemon callback to trigger")
	}

	respBytes, err := ReadFramed(&stdoutBuf)
	if err != nil {
		t.Fatalf("ReadFramed stdout: %v", err)
	}
	var resp Response
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || resp.RequestID != "req-42" {
		t.Fatalf("unexpected native host response: %+v", resp)
	}

	// Also verify direct pipe client round-trip against running PipeServer.
	directResp, err := SendPipeRequest(context.Background(), pipeName, Message{
		Version:   ProtocolVersion,
		RequestID: "req-direct",
		Type:      MsgStatus,
	}, 2*time.Second)
	if err != nil || !directResp.OK || directResp.RequestID != "req-direct" {
		t.Fatalf("direct SendPipeRequest failed: resp=%+v err=%v", directResp, err)
	}
}

func TestSendPipeRequestOverallTimeout(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\nexora-timeout-%d`, time.Now().UnixNano())
	srv, err := StartPipeServer(pipeName, func(ctx context.Context, msg Message) Response {
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
		return Response{Version: ProtocolVersion, RequestID: msg.RequestID, OK: true}
	})
	if err != nil {
		t.Fatalf("StartPipeServer: %v", err)
	}
	defer srv.Close()

	start := time.Now()
	_, reqErr := SendPipeRequest(context.Background(), pipeName, Message{
		Version:   ProtocolVersion,
		RequestID: "req-slow",
		Type:      MsgPing,
	}, 180*time.Millisecond)
	elapsed := time.Since(start)
	if reqErr == nil {
		t.Fatalf("expected timeout error from stalled pipe server")
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("SendPipeRequest ignored overall timeout; took %s", elapsed)
	}
}
