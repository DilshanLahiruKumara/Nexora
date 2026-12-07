package dialer

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"github.com/nexora-dl/nexora/internal/netif"
)

// RoutingMode controls how Nexora routes network traffic.
type RoutingMode string

const (
	// RoutingAuto dynamically inspects active VPN/TUN adapters, OS System Proxy,
	// and distinct physical uplinks before every operation so downloads work
	// out-of-the-box without leaking VPN traffic or sacrificing Multi-NIC speed.
	RoutingAuto RoutingMode = "auto"

	// RoutingDirectMultiNIC binds sockets directly to each physical network
	// adapter via IP_UNICAST_IF + LocalAddr and per-interface DNS/DoH.
	RoutingDirectMultiNIC RoutingMode = "direct_multi_nic"

	// RoutingSystemVPN skips IP_UNICAST_IF and LocalAddr pinning so traffic routes
	// through active OS VPN/TUN interfaces (sing-tun, WireGuard, OpenVPN) and
	// honors the Windows System Proxy and OS DNS resolver.
	RoutingSystemVPN RoutingMode = "system_vpn"

	// RoutingCustomProxy forces all traffic and DNS strictly through a
	// user-specified HTTP, HTTPS, or SOCKS5/SOCKS5h proxy (zero direct leak).
	RoutingCustomProxy RoutingMode = "custom_proxy"
)

// RoutingConfig specifies the active routing mode and optional proxy details.
type RoutingConfig struct {
	Mode          RoutingMode `json:"mode"`
	ProxyURL      string      `json:"proxy_url,omitempty"`
	ProxyUsername string      `json:"proxy_username,omitempty"`
	ProxyPassword string      `json:"proxy_password,omitempty"`
}

// AutoRoutingDecision describes the resolved runtime routing behavior when
// Smart Auto (or an explicit mode) is evaluated.
type AutoRoutingDecision struct {
	ConfiguredMode RoutingMode `json:"configured_mode"`
	EffectiveMode  RoutingMode `json:"effective_mode"`
	Reason         string      `json:"reason"` // "vpn_adapter", "system_proxy", "multi_nic", "single_nic_os_default", "manual_direct", "manual_vpn", "custom_proxy"
	VPNAdapterName string      `json:"vpn_adapter_name,omitempty"`
	SystemProxyURL string      `json:"system_proxy_url,omitempty"`
	ActiveNICCount int         `json:"active_nic_count"`
	ExitIP         string      `json:"exit_ip,omitempty"`
}

// NormalizeRoutingMode canonicalizes m and defaults unknown/empty values to
// RoutingAuto.
func NormalizeRoutingMode(m RoutingMode) RoutingMode {
	switch RoutingMode(strings.ToLower(strings.TrimSpace(string(m)))) {
	case RoutingDirectMultiNIC:
		return RoutingDirectMultiNIC
	case RoutingSystemVPN:
		return RoutingSystemVPN
	case RoutingCustomProxy:
		return RoutingCustomProxy
	default:
		return RoutingAuto
	}
}

// ResolveAutoRouting evaluates Nexora's zero-config Smart Auto decision matrix:
//  1. Active VPN/TUN adapter UP -> system_vpn (zero raw-ISP leak)
//  2. Active OS/env System Proxy -> system_vpn (zero proxy bypass)
//  3. >= 2 distinct-IP active physical NICs -> direct_multi_nic aggregation
//  4. 0-1 physical NIC -> system_vpn (clean OS default route)
func ResolveAutoRouting(allAdapters, activePhysical []netif.Interface, sysProxyURL string) AutoRoutingDecision {
	if vpnIfc, ok := netif.DetectActiveVPNAdapter(allAdapters); ok {
		return AutoRoutingDecision{
			ConfiguredMode: RoutingAuto,
			EffectiveMode:  RoutingSystemVPN,
			Reason:         "vpn_adapter",
			VPNAdapterName: vpnIfc.FriendlyName,
			SystemProxyURL: SanitizedProxyDisplay(sysProxyURL),
			ActiveNICCount: countDistinctPhysicalIPs(activePhysical),
		}
	}
	if trimmed := strings.TrimSpace(sysProxyURL); trimmed != "" {
		return AutoRoutingDecision{
			ConfiguredMode: RoutingAuto,
			EffectiveMode:  RoutingSystemVPN,
			Reason:         "system_proxy",
			SystemProxyURL: SanitizedProxyDisplay(trimmed),
			ActiveNICCount: countDistinctPhysicalIPs(activePhysical),
		}
	}
	nicCount := countDistinctPhysicalIPs(activePhysical)
	if nicCount >= 2 {
		return AutoRoutingDecision{
			ConfiguredMode: RoutingAuto,
			EffectiveMode:  RoutingDirectMultiNIC,
			Reason:         "multi_nic",
			ActiveNICCount: nicCount,
		}
	}
	return AutoRoutingDecision{
		ConfiguredMode: RoutingAuto,
		EffectiveMode:  RoutingSystemVPN,
		Reason:         "single_nic_os_default",
		ActiveNICCount: nicCount,
	}
}

func countDistinctPhysicalIPs(ifaces []netif.Interface) int {
	if len(ifaces) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(ifaces))
	for _, ifc := range ifaces {
		if ip4 := ifc.LocalIPv4.To4(); ip4 != nil {
			seen[ip4.String()] = struct{}{}
		} else {
			seen[ifc.StableID()] = struct{}{}
		}
	}
	return len(seen)
}

// SanitizedProxyDisplay formats rawURL as scheme://host:port without leaking
// any embedded username or password.
func SanitizedProxyDisplay(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := ParseProxyURL(rawURL)
	if err != nil || u == nil {
		return rawURL
	}
	return fmt.Sprintf("%s://%s", u.Scheme, u.Host)
}

// ParseProxyURL validates and normalizes a user-configured proxy URL
// (supporting http, https, socks5, socks5h, and bare host:port).
func ParseProxyURL(raw string) (*url.URL, error) {
	u, err := parseProxyURLWithDefaultScheme(raw, "http")
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, fmt.Errorf("proxy URL is required")
	}
	return u, nil
}

// VirtualRoutingInterface builds a virtual netif.Interface descriptor used by
// the UI and queue manager when System VPN or Custom Proxy mode is active.
func VirtualRoutingInterface(cfg RoutingConfig) netif.Interface {
	return VirtualRoutingInterfaceForDecision(cfg, AutoRoutingDecision{
		ConfiguredMode: NormalizeRoutingMode(cfg.Mode),
		EffectiveMode:  NormalizeRoutingMode(cfg.Mode),
	})
}

// VirtualRoutingInterfaceForDecision builds a descriptive virtual interface
// reflecting the resolved Smart Auto or manual routing path.
func VirtualRoutingInterfaceForDecision(cfg RoutingConfig, dec AutoRoutingDecision) netif.Interface {
	mode := dec.EffectiveMode
	if mode == "" {
		mode = NormalizeRoutingMode(cfg.Mode)
	}
	switch mode {
	case RoutingSystemVPN:
		name := "System VPN / OS Proxy"
		desc := "OS default routing table / TUN VPN & Windows System Proxy"
		switch dec.Reason {
		case "vpn_adapter":
			if dec.VPNAdapterName != "" {
				name = "System VPN (" + dec.VPNAdapterName + ")"
				desc = "Active TUN/VPN adapter detected — zero-leak OS routing & OS DNS"
			}
		case "system_proxy":
			if dec.SystemProxyURL != "" {
				name = "System Proxy"
				desc = "Windows System Proxy active (" + dec.SystemProxyURL + ")"
			}
		case "single_nic_os_default":
			name = "OS Default Route"
			desc = "Single uplink detected — clean OS default routing & DNS"
		default:
			if eff := EffectiveSystemProxyURL(); eff != "" {
				desc = "OS VPN + System Proxy (" + SanitizedProxyDisplay(eff) + ")"
			}
		}
		return netif.Interface{
			GUID:          "nexora-system-vpn",
			IfIndex:       0,
			FriendlyName:  name,
			Description:   desc,
			Kind:          netif.LinkKind("vpn"),
			LikelyMetered: false,
		}
	case RoutingCustomProxy:
		display := SanitizedProxyDisplay(cfg.ProxyURL)
		if display == "" {
			display = "Unconfigured Proxy"
		}
		return netif.Interface{
			GUID:          "nexora-custom-proxy",
			IfIndex:       0,
			FriendlyName:  "Custom Proxy",
			Description:   "Forced tunnel via " + display,
			Kind:          netif.LinkKind("proxy"),
			LikelyMetered: false,
		}
	default:
		return netif.Interface{
			GUID:         "nexora-direct",
			IfIndex:      0,
			FriendlyName: "Direct Multi-NIC",
			Description:  "Physical NIC socket binding",
			Kind:         netif.KindEthernet,
		}
	}
}

// EffectiveProxyURLForExternalTools returns a proxy URL suitable for passing
// to sidecar tools like `yt-dlp --proxy`, or "" when direct/TUN routing applies.
func EffectiveProxyURLForExternalTools(cfg RoutingConfig) string {
	switch NormalizeRoutingMode(cfg.Mode) {
	case RoutingCustomProxy:
		u, err := parseProxyWithAuth(cfg)
		if err != nil || u == nil {
			return ""
		}
		return u.String()
	case RoutingSystemVPN:
		return EffectiveSystemProxyURL()
	default:
		return ""
	}
}

func parseProxyWithAuth(cfg RoutingConfig) (*url.URL, error) {
	if strings.TrimSpace(cfg.ProxyURL) == "" {
		return nil, fmt.Errorf("custom proxy URL is empty")
	}
	u, err := ParseProxyURL(cfg.ProxyURL)
	if err != nil {
		return nil, err
	}
	if cfg.ProxyUsername != "" || cfg.ProxyPassword != "" {
		pw := cfg.ProxyPassword
		if pw == "" && u.User != nil {
			pw, _ = u.User.Password()
		}
		user := cfg.ProxyUsername
		if user == "" && u.User != nil {
			user = u.User.Username()
		}
		u.User = url.UserPassword(user, pw)
	}
	return u, nil
}

// NewRoutedHTTPClient builds an HTTP/1.1 client appropriate for the selected
// routing mode (primarily for preflight, media manifest fetch, and Exit IP probes).
func NewRoutedHTTPClient(cfg RoutingConfig, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	client, err := newRoutedHTTPClient(netif.Interface{}, timeout, timeout, 0, ClientOptions{
		Routing: cfg,
	})
	return client, err
}

// NewRoutedDownloadHTTPClient creates an HTTP/1.1 client adhering to
// opts.Routing:
//   - direct_multi_nic: strict IP_UNICAST_IF + LocalAddr bound dialer
//   - system_vpn: OS routing table + Windows/env System Proxy + OS DNS
//   - custom_proxy: strict HTTP/HTTPS/SOCKS5 proxy tunnel (no fallback)
//   - empty / auto: binds physical iface when valid, else uses OS routing
func NewRoutedDownloadHTTPClient(iface netif.Interface, headerTimeout time.Duration, opts ClientOptions) (*http.Client, error) {
	mode := NormalizeRoutingMode(opts.Routing.Mode)
	if mode == RoutingDirectMultiNIC || (mode == RoutingAuto && iface.IfIndex > 0 && netif.IsValidUsableIPv4(iface.LocalIPv4)) {
		return NewBoundDownloadHTTPClientWithOptions(iface, headerTimeout, opts)
	}
	if mode == RoutingAuto {
		opts.Routing.Mode = RoutingSystemVPN
	}
	if headerTimeout <= 0 {
		headerTimeout = 15 * time.Second
	}
	return newRoutedHTTPClient(iface, headerTimeout, 0, defaultConnIdleRead, opts)
}

func newRoutedHTTPClient(
	_ netif.Interface,
	headerTimeout, totalTimeout, idleReadTimeout time.Duration,
	opts ClientOptions,
) (*http.Client, error) {
	mode := NormalizeRoutingMode(opts.Routing.Mode)
	if mode == RoutingAuto {
		mode = RoutingSystemVPN
	}
	baseDialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	wrapIdle := func(conn net.Conn) net.Conn {
		if idleReadTimeout > 0 {
			return &idleTimeoutConn{Conn: conn, idleRead: idleReadTimeout}
		}
		return conn
	}
	rawDialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := baseDialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return wrapIdle(conn), nil
	}

	var transport *http.Transport

	switch mode {
	case RoutingSystemVPN:
		var tlsConfig *tls.Config
		if opts.InsecureSkipVerify {
			tlsConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- explicit test opt-in
		}
		// Inspect whether Windows / env system proxy specifies SOCKS5 vs HTTP.
		if eff := EffectiveSystemProxyURL(); eff != "" {
			if sysU, parseErr := url.Parse(eff); parseErr == nil && (sysU.Scheme == "socks5" || sysU.Scheme == "socks5h") {
				socksDialFn, sErr := buildSOCKS5Dialer(sysU, baseDialer, wrapIdle)
				if sErr != nil {
					return nil, sErr
				}
				if opts.UseChromeTLS {
					transport = NewChromeTLSTransport(socksDialFn, headerTimeout, opts.InsecureSkipVerify)
				} else {
					transport = newHTTP11Transport(socksDialFn, nil, tlsConfig, headerTimeout)
				}
				break
			}
		}
		if opts.UseChromeTLS {
			tunnelDialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
				req := &http.Request{URL: &url.URL{Scheme: "https", Host: addr}}
				proxyURL, pErr := ResolveSystemProxy(req)
				if pErr == nil && proxyURL != nil {
					return dialViaHTTPProxyConnect(ctx, rawDialFn, proxyURL, addr, opts.InsecureSkipVerify, wrapIdle)
				}
				return rawDialFn(ctx, network, addr)
			}
			transport = NewChromeTLSTransport(tunnelDialFn, headerTimeout, opts.InsecureSkipVerify)
			transport.Proxy = ResolveSystemProxy
		} else {
			transport = newHTTP11Transport(rawDialFn, ResolveSystemProxy, tlsConfig, headerTimeout)
		}

	case RoutingCustomProxy:
		proxyURL, err := parseProxyWithAuth(opts.Routing)
		if err != nil {
			return nil, err
		}
		var tlsConfig *tls.Config
		if opts.InsecureSkipVerify {
			tlsConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- explicit test opt-in
		}
		if proxyURL.Scheme == "socks5" || proxyURL.Scheme == "socks5h" {
			socksDialFn, sErr := buildSOCKS5Dialer(proxyURL, baseDialer, wrapIdle)
			if sErr != nil {
				return nil, sErr
			}
			if opts.UseChromeTLS {
				transport = NewChromeTLSTransport(socksDialFn, headerTimeout, opts.InsecureSkipVerify)
			} else {
				transport = newHTTP11Transport(socksDialFn, nil, tlsConfig, headerTimeout)
			}
		} else {
			if opts.UseChromeTLS {
				tunnelDialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
					return dialViaHTTPProxyConnect(ctx, rawDialFn, proxyURL, addr, opts.InsecureSkipVerify, wrapIdle)
				}
				transport = NewChromeTLSTransport(tunnelDialFn, headerTimeout, opts.InsecureSkipVerify)
				transport.Proxy = http.ProxyURL(proxyURL)
			} else {
				transport = newHTTP11Transport(rawDialFn, http.ProxyURL(proxyURL), tlsConfig, headerTimeout)
			}
		}
	}

	return &http.Client{
		Transport: transport,
		Timeout:   totalTimeout,
	}, nil
}

func newHTTP11Transport(
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	proxyFn func(*http.Request) (*url.URL, error),
	tlsCfg *tls.Config,
	headerTimeout time.Duration,
) *http.Transport {
	return &http.Transport{
		Proxy:                 proxyFn,
		DialContext:           dialFn,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		TLSClientConfig:       tlsCfg,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   minDuration(headerTimeout, 10*time.Second),
		ResponseHeaderTimeout: headerTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		DisableCompression:    true,
	}
}

func buildSOCKS5Dialer(
	proxyURL *url.URL,
	baseDialer *net.Dialer,
	wrap func(net.Conn) net.Conn,
) (func(ctx context.Context, network, addr string) (net.Conn, error), error) {
	var auth *proxy.Auth
	if proxyURL.User != nil {
		pw, _ := proxyURL.User.Password()
		auth = &proxy.Auth{
			User:     proxyURL.User.Username(),
			Password: pw,
		}
	}
	s5, err := proxy.SOCKS5("tcp", proxyURL.Host, auth, baseDialer)
	if err != nil {
		return nil, fmt.Errorf("init SOCKS5 proxy %s: %w", proxyURL.Host, err)
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if cd, ok := s5.(proxy.ContextDialer); ok {
			conn, dErr := cd.DialContext(ctx, "tcp", addr)
			if dErr != nil {
				return nil, dErr
			}
			return wrap(conn), nil
		}
		conn, dErr := s5.Dial("tcp", addr)
		if dErr != nil {
			return nil, dErr
		}
		return wrap(conn), nil
	}, nil
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func dialViaHTTPProxyConnect(
	ctx context.Context,
	baseDialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	proxyURL *url.URL,
	targetAddr string,
	insecureSkipVerify bool,
	wrap func(net.Conn) net.Conn,
) (net.Conn, error) {
	conn, err := baseDialFn(ctx, "tcp", proxyURL.Host)
	if err != nil {
		return nil, fmt.Errorf("dial HTTP proxy %s: %w", proxyURL.Host, err)
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName:         proxyURL.Hostname(),
			InsecureSkipVerify: insecureSkipVerify, // #nosec G402 -- matches client options
		})
		if hErr := tlsConn.HandshakeContext(ctx); hErr != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS handshake to HTTPS proxy %s: %w", proxyURL.Host, hErr)
		}
		conn = tlsConn
	}

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		pw, _ := proxyURL.User.Password()
		cred := proxyURL.User.Username() + ":" + pw
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cred)))
	}

	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send CONNECT to proxy %s: %w", proxyURL.Host, err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT response from %s: %w", proxyURL.Host, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("HTTP proxy %s rejected CONNECT %s: %s", proxyURL.Host, targetAddr, resp.Status)
	}

	if br.Buffered() > 0 {
		return wrap(&bufferedConn{Conn: conn, r: br}), nil
	}
	return wrap(conn), nil
}

// ProbeRouting verifies outbound Exit Public IP and RTT through cfg.
func ProbeRouting(ctx context.Context, cfg RoutingConfig, timeout time.Duration) ProbeResult {
	return probeRoutingWithEndpoints(ctx, cfg, timeout, defaultProbeEndpoints)
}

func probeRoutingWithEndpoints(ctx context.Context, cfg RoutingConfig, timeout time.Duration, endpoints []probeEndpoint) ProbeResult {
	res := ProbeResult{Interface: VirtualRoutingInterface(cfg)}
	if timeout <= 0 {
		timeout = 6 * time.Second
	}

	client, err := NewRoutedHTTPClient(cfg, timeout)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer client.CloseIdleConnections()

	var errs []string
	for _, ep := range endpoints {
		ip, rtt, epErr := queryProbeEndpoint(ctx, client, ep.url, ep.parser)
		if epErr == nil {
			res.PublicIP = ip
			res.RTT = rtt
			res.RTTMs = float64(rtt.Microseconds()) / 1000.0
			res.Endpoint = ep.url
			return res
		}
		errs = append(errs, fmt.Sprintf("%s: %v", ep.url, epErr))
	}
	res.Error = strings.Join(errs, "; ")
	return res
}
