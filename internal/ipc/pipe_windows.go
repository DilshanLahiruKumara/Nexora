//go:build windows

package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Handler handles one incoming IPC Message and returns a Response.
type Handler func(ctx context.Context, msg Message) Response

// DefaultPipeName returns a user-SID-scoped Windows Named Pipe path so each
// local user account owns an isolated daemon pipe.
func DefaultPipeName() string {
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return `\\.\pipe\nexora-daemon`
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return `\\.\pipe\nexora-daemon`
	}
	return `\\.\pipe\nexora-daemon-` + user.User.Sid.String()
}

// PipeServer listens on an owner-ACL-secured Windows Named Pipe using
// overlapped I/O so Shutdown/Close unblocks immediately.
type PipeServer struct {
	pipeName  string
	handler   Handler
	stopEvent windows.Handle

	connsMu sync.Mutex
	conns   map[*pipeConn]struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// StartPipeServer creates and starts an ACL-secured Named Pipe server.
func StartPipeServer(pipeName string, handler Handler) (*PipeServer, error) {
	if pipeName == "" {
		pipeName = DefaultPipeName()
	}
	if handler == nil {
		return nil, fmt.Errorf("ipc.StartPipeServer: handler is required")
	}

	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateEvent(stop): %w", err)
	}

	sd, err := ownerOnlyPipeSD()
	if err != nil {
		_ = windows.CloseHandle(stopEv)
		return nil, err
	}

	// Verify we can bind the first instance synchronously before returning.
	firstPipe, err := createPipeInstance(pipeName, sd)
	if err != nil {
		_ = windows.CloseHandle(stopEv)
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	ps := &PipeServer{
		pipeName:  pipeName,
		handler:   handler,
		stopEvent: stopEv,
		conns:     make(map[*pipeConn]struct{}),
		ctx:       ctx,
		cancel:    cancel,
	}

	ps.wg.Add(1)
	go ps.acceptLoop(firstPipe, sd)
	return ps, nil
}

// PipeName returns the Named Pipe path this server is listening on.
func (s *PipeServer) PipeName() string {
	return s.pipeName
}

// Close stops accepting new connections, cancels any blocked overlapped I/O,
// and waits briefly for active handlers to exit without deadlocking daemon quit.
func (s *PipeServer) Close() error {
	s.once.Do(func() {
		s.cancel()
		if s.stopEvent != 0 {
			_ = windows.SetEvent(s.stopEvent)
		}

		s.connsMu.Lock()
		active := make([]*pipeConn, 0, len(s.conns))
		for c := range s.conns {
			active = append(active, c)
		}
		s.connsMu.Unlock()
		for _, c := range active {
			c.Cancel()
		}

		done := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(1500 * time.Millisecond):
		}

		if s.stopEvent != 0 {
			_ = windows.CloseHandle(s.stopEvent)
			s.stopEvent = 0
		}
	})
	return nil
}

func (s *PipeServer) acceptLoop(initialPipe windows.Handle, sd *windows.SECURITY_DESCRIPTOR) {
	defer s.wg.Done()

	curPipe := initialPipe
	for {
		if curPipe == windows.InvalidHandle {
			var err error
			curPipe, err = createPipeInstance(s.pipeName, sd)
			if err != nil {
				return
			}
		}

		connEv, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(curPipe)
			return
		}
		ov := windows.Overlapped{HEvent: connEv}

		connErr := windows.ConnectNamedPipe(curPipe, &ov)
		connected := false
		switch {
		case connErr == nil || errors.Is(connErr, windows.ERROR_PIPE_CONNECTED):
			connected = true
		case errors.Is(connErr, windows.ERROR_IO_PENDING):
			waitRes, _ := windows.WaitForMultipleObjects([]windows.Handle{connEv, s.stopEvent}, false, windows.INFINITE)
			if waitRes == windows.WAIT_OBJECT_0 {
				var dummy uint32
				if windows.GetOverlappedResult(curPipe, &ov, &dummy, false) == nil {
					connected = true
				}
			} else {
				_ = windows.CancelIoEx(curPipe, &ov)
				_ = windows.CloseHandle(connEv)
				_ = windows.CloseHandle(curPipe)
				return
			}
		default:
			_ = windows.CloseHandle(connEv)
			_ = windows.CloseHandle(curPipe)
			return
		}
		_ = windows.CloseHandle(connEv)

		if !connected {
			_ = windows.CloseHandle(curPipe)
			curPipe = windows.InvalidHandle
			continue
		}

		accepted := curPipe
		curPipe = windows.InvalidHandle

		s.wg.Add(1)
		go func(h windows.Handle) {
			defer s.wg.Done()
			s.serveConn(h)
		}(accepted)

		if s.ctx.Err() != nil {
			return
		}
	}
}

func (s *PipeServer) serveConn(h windows.Handle) {
	conn, err := newPipeConn(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		return
	}
	s.connsMu.Lock()
	s.conns[conn] = struct{}{}
	s.connsMu.Unlock()
	defer func() {
		s.connsMu.Lock()
		delete(s.conns, conn)
		s.connsMu.Unlock()
		_ = windows.FlushFileBuffers(h)
		_ = windows.DisconnectNamedPipe(h)
		_ = conn.Close()
	}()

	for {
		if s.ctx.Err() != nil {
			return
		}
		raw, err := ReadFramed(conn)
		if err != nil {
			return
		}

		var msg Message
		var resp Response
		if uErr := json.Unmarshal(raw, &msg); uErr != nil {
			resp = Response{
				Version: ProtocolVersion,
				OK:      false,
				Error:   fmt.Sprintf("invalid JSON request: %v", uErr),
			}
		} else {
			if msg.Version == 0 {
				msg.Version = ProtocolVersion
			}
			resp = s.handler(s.ctx, msg)
			if resp.Version == 0 {
				resp.Version = ProtocolVersion
			}
			if resp.RequestID == "" {
				resp.RequestID = msg.RequestID
			}
		}

		out, err := json.Marshal(resp)
		if err != nil {
			continue
		}
		if wErr := WriteFramed(conn, out); wErr != nil {
			return
		}
	}
}

func ownerOnlyPipeSD() (*windows.SECURITY_DESCRIPTOR, error) {
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return nil, fmt.Errorf("OpenCurrentProcessToken: %w", err)
	}
	defer tok.Close()

	user, err := tok.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("GetTokenUser: %w", err)
	}
	sddl := fmt.Sprintf("D:P(A;;GA;;;%s)(A;;GA;;;SY)", user.User.Sid.String())
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("SecurityDescriptorFromString: %w", err)
	}
	return sd, nil
}

func createPipeInstance(pipeName string, sd *windows.SECURITY_DESCRIPTOR) (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return windows.InvalidHandle, err
	}

	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}

	const openMode = windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED
	const pipeMode = windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | windows.PIPE_REJECT_REMOTE_CLIENTS

	h, err := windows.CreateNamedPipe(
		namePtr,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		64*1024,
		64*1024,
		0,
		&sa,
	)
	runtime.KeepAlive(sd)
	if err != nil {
		return windows.InvalidHandle, fmt.Errorf("CreateNamedPipe(%q): %w", pipeName, err)
	}
	return h, nil
}

// pipeConn wraps an overlapped Windows Named Pipe handle as an io.ReadWriteCloser.
type pipeConn struct {
	h       windows.Handle
	readEv  windows.Handle
	writeEv windows.Handle
	closeMu sync.Mutex
	closed  bool
}

func newPipeConn(h windows.Handle) (*pipeConn, error) {
	rEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	wEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(rEv)
		return nil, err
	}
	return &pipeConn{h: h, readEv: rEv, writeEv: wEv}, nil
}

func (c *pipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	_ = windows.ResetEvent(c.readEv)
	ov := windows.Overlapped{HEvent: c.readEv}
	var done uint32
	err := windows.ReadFile(c.h, p, &done, &ov)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(c.h, &ov, &done, true)
	}
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_HANDLE_EOF) || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return int(done), io.EOF
		}
		return int(done), err
	}
	if done == 0 {
		return 0, io.EOF
	}
	return int(done), nil
}

func (c *pipeConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	_ = windows.ResetEvent(c.writeEv)
	ov := windows.Overlapped{HEvent: c.writeEv}
	var done uint32
	err := windows.WriteFile(c.h, p, &done, &ov)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(c.h, &ov, &done, true)
	}
	if err != nil {
		return int(done), err
	}
	return int(done), nil
}

func (c *pipeConn) Cancel() {
	c.closeMu.Lock()
	h := c.h
	closed := c.closed
	c.closeMu.Unlock()
	if !closed && h != 0 && h != windows.InvalidHandle {
		_ = windows.CancelIoEx(h, nil)
	}
	_ = c.Close()
}

func (c *pipeConn) Close() error {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.h != 0 && c.h != windows.InvalidHandle {
		_ = windows.CancelIoEx(c.h, nil)
		_ = windows.CloseHandle(c.h)
		c.h = windows.InvalidHandle
	}
	if c.readEv != 0 {
		_ = windows.CloseHandle(c.readEv)
		c.readEv = 0
	}
	if c.writeEv != 0 {
		_ = windows.CloseHandle(c.writeEv)
		c.writeEv = 0
	}
	return nil
}

// DialPipe connects to an ACL-secured Windows Named Pipe until timeout or ctx cancel.
func DialPipe(ctx context.Context, pipeName string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return dialPipe(ctx, pipeName, timeout, true)
}

func dialPipe(ctx context.Context, pipeName string, timeout time.Duration, waitForCreate bool) (io.ReadWriteCloser, error) {
	if pipeName == "" {
		pipeName = DefaultPipeName()
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	for {
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION,
			0,
		)
		if err == nil {
			conn, cErr := newPipeConn(h)
			if cErr != nil {
				_ = windows.CloseHandle(h)
				return nil, cErr
			}
			return conn, nil
		}

		if !waitForCreate && errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, fmt.Errorf("%w: dial named pipe %q: %v", ErrDaemonUnavailable, pipeName, err)
		}

		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("%w: dial named pipe %q: %v", ErrDaemonUnavailable, pipeName, err)
		}

		if !errors.Is(err, windows.ERROR_PIPE_BUSY) && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, fmt.Errorf("%w: dial named pipe %q: %v", ErrDaemonUnavailable, pipeName, err)
		}

		timer := time.NewTimer(75 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("%w: %v", ErrDaemonUnavailable, ctx.Err())
		case <-timer.C:
		}
	}
}

// SendPipeRequest opens a Named Pipe connection, sends one framed Message, and
// reads one framed Response within an overall deadline covering dial, write, and read.
func SendPipeRequest(ctx context.Context, pipeName string, msg Message, timeout time.Duration) (Response, error) {
	return sendPipeRequest(ctx, pipeName, msg, timeout, true)
}

func sendPipeRequest(ctx context.Context, pipeName string, msg Message, timeout time.Duration, waitForCreate bool) (Response, error) {
	if msg.Version == 0 {
		msg.Version = ProtocolVersion
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := dialPipe(reqCtx, pipeName, timeout, waitForCreate)
	if err != nil {
		return Response{}, err
	}

	doneCh := make(chan struct{})
	go func() {
		select {
		case <-reqCtx.Done():
			if pc, ok := conn.(*pipeConn); ok {
				pc.Cancel()
			} else {
				_ = conn.Close()
			}
		case <-doneCh:
		}
	}()
	defer func() {
		close(doneCh)
		_ = conn.Close()
	}()

	raw, err := json.Marshal(msg)
	if err != nil {
		return Response{}, err
	}
	if err := WriteFramed(conn, raw); err != nil {
		if reqCtx.Err() != nil {
			return Response{}, fmt.Errorf("pipe request %q timed out: %w", msg.Type, reqCtx.Err())
		}
		return Response{}, err
	}
	respBytes, err := ReadFramed(conn)
	if err != nil {
		if reqCtx.Err() != nil {
			return Response{}, fmt.Errorf("pipe request %q timed out: %w", msg.Type, reqCtx.Err())
		}
		return Response{}, err
	}
	var resp Response
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return Response{}, fmt.Errorf("decode pipe response: %w", err)
	}
	return resp, nil
}
