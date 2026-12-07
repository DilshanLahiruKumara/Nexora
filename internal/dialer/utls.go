package dialer

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/nexora-dl/nexora/internal/netif"
)

// ClientOptions configures optional transport hardening and routing modes on
// HTTP/1.1 download clients.
type ClientOptions struct {
	UseChromeTLS       bool
	InsecureSkipVerify bool
	Routing            RoutingConfig
}

// NewBoundDownloadHTTPClientWithOptions creates a bound HTTP/1.1-only *http.Client
// routed strictly through iface via IP_UNICAST_IF + LocalAddr, optionally using
// a Chrome TLS ClientHello fingerprint (ALPN forced to http/1.1).
func NewBoundDownloadHTTPClientWithOptions(iface netif.Interface, headerTimeout time.Duration, opts ClientOptions) (*http.Client, error) {
	if !opts.UseChromeTLS && !opts.InsecureSkipVerify {
		return NewBoundDownloadHTTPClient(iface, headerTimeout)
	}
	if headerTimeout <= 0 {
		headerTimeout = 15 * time.Second
	}

	bd, err := NewBoundDialer(iface)
	if err != nil {
		return nil, err
	}

	dialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := bd.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &idleTimeoutConn{Conn: conn, idleRead: defaultConnIdleRead}, nil
	}

	var transport *http.Transport
	if opts.UseChromeTLS {
		transport = NewChromeTLSTransport(dialFn, headerTimeout, opts.InsecureSkipVerify)
	} else {
		transport = &http.Transport{
			Proxy:                 nil,
			DialContext:           dialFn,
			ForceAttemptHTTP2:     false,
			TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
			TLSClientConfig:       &tls.Config{InsecureSkipVerify: opts.InsecureSkipVerify}, // #nosec G402 -- explicit test/caller opt-in
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   minDuration(headerTimeout, 10*time.Second),
			ResponseHeaderTimeout: headerTimeout,
			ExpectContinueTimeout: 1 * time.Second,
			DisableCompression:    true,
		}
	}

	return &http.Client{
		Transport: transport,
		Timeout:   0,
	}, nil
}

// NewChromeTLSTransport constructs an HTTP/1.1-only *http.Transport whose TLS
// handshakes emulate Chrome's ClientHello over dialFn while stripping h2 ALPN so
// multi-connection HTTP range downloads remain unaffected.
func NewChromeTLSTransport(
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	headerTimeout time.Duration,
	insecureSkipVerify bool,
) *http.Transport {
	if headerTimeout <= 0 {
		headerTimeout = 15 * time.Second
	}

	return &http.Transport{
		Proxy:       nil,
		DialContext: dialFn,
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			rawConn, err := dialFn(ctx, network, addr)
			if err != nil {
				return nil, err
			}

			host, _, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				host = addr
			}

			uconn := utls.UClient(rawConn, &utls.Config{
				ServerName:         host,
				InsecureSkipVerify: insecureSkipVerify, // #nosec G402 -- configurable only for synthetic TLS test harnesses
			}, utls.HelloCustom)

			spec, specErr := utls.UTLSIdToSpec(utls.HelloChrome_120)
			if specErr != nil {
				_ = rawConn.Close()
				return nil, fmt.Errorf("utls chrome spec: %w", specErr)
			}

			replacedALPN := false
			for _, ext := range spec.Extensions {
				if alpn, ok := ext.(*utls.ALPNExtension); ok {
					alpn.AlpnProtocols = []string{"http/1.1"}
					replacedALPN = true
				}
			}
			if !replacedALPN {
				spec.Extensions = append(spec.Extensions, &utls.ALPNExtension{
					AlpnProtocols: []string{"http/1.1"},
				})
			}

			if err := uconn.ApplyPreset(&spec); err != nil {
				_ = rawConn.Close()
				return nil, fmt.Errorf("utls apply preset: %w", err)
			}
			if err := uconn.HandshakeContext(ctx); err != nil {
				_ = rawConn.Close()
				return nil, fmt.Errorf("utls handshake: %w", err)
			}
			return uconn, nil
		},
		ForceAttemptHTTP2:     false,
		TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   minDuration(headerTimeout, 10*time.Second),
		ResponseHeaderTimeout: headerTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		DisableCompression:    true,
	}
}
