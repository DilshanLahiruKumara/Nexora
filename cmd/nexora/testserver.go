package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/testserver"
)

func runTestServer(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("testserver", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		bindAddr       string
		port           int
		sizeStr        string
		ignoreRange    bool
		ipBound        bool
		printSHA       bool
		throttlePerIP  string
	)

	fs.StringVar(&bindAddr, "bind", "127.0.0.1", "bind IP address")
	fs.IntVar(&port, "port", 8080, "TCP port to listen on")
	fs.StringVar(&sizeStr, "size", "100MB", "virtual file size (e.g. 100MB, 2GiB)")
	fs.BoolVar(&ignoreRange, "ignore-range", false, "ignore Range headers and return 200 OK")
	fs.BoolVar(&ipBound, "ip-bound-redirects", false, "enforce IP-bound signed redirect URLs")
	fs.BoolVar(&printSHA, "print-sha256", true, "precompute and print expected SHA-256 on startup")
	fs.StringVar(&throttlePerIP, "throttle", "", "default per-client throttle rate (e.g. 5MB/s)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	sz, err := ParseByteSize(sizeStr)
	if err != nil || sz <= 0 {
		fmt.Fprintf(stderr, "error: invalid --size %q\n", sizeStr)
		return 2
	}

	var defaultThrottle int64
	if throttlePerIP != "" {
		r, err := ParseRate(throttlePerIP)
		if err != nil {
			fmt.Fprintf(stderr, "error: invalid --throttle %q: %v\n", throttlePerIP, err)
			return 2
		}
		defaultThrottle = r
	}

	handler := testserver.NewHandler(testserver.ChaosConfig{
		Size:                   sz,
		Filename:               fmt.Sprintf("nexora-test-%s.bin", sizeStr),
		IgnoreRange:            ignoreRange,
		IPBoundSignedRedirects: ipBound,
		DefaultThrottleBps:     defaultThrottle,
	})

	addr := fmt.Sprintf("%s:%d", bindAddr, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "error listening on %s: %v\n", addr, err)
		return 1
	}

	srv := &http.Server{Handler: handler}
	fmt.Fprintf(stdout, "Nexora Synthetic Chaos Test Server (%s)\n", version)
	fmt.Fprintf(stdout, "  Listening : http://%s/file/nexora-test.bin\n", ln.Addr().String())
	fmt.Fprintf(stdout, "  Size      : %s (%d bytes)\n", formatBytes(sz), sz)
	if printSHA {
		fmt.Fprintf(stdout, "  SHA-256   : %s\n", handler.ExpectedSHA256())
	}
	fmt.Fprintln(stdout, "Press Ctrl+C to stop.")

	sigCtx, sigCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer sigCancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case <-sigCtx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
		return 0
	case sErr := <-errCh:
		if sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "server error: %v\n", sErr)
			return 1
		}
		return 0
	}
}
