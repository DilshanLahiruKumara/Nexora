package dialer

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
)

const (
	defaultDNSCacheTTL    = 2 * time.Minute
	perDNSServerTimeout   = 1200 * time.Millisecond
	dohTimeout            = 4 * time.Second
	defaultDialTCPTimeout = 5 * time.Second
	defaultConnIdleRead   = 15 * time.Second
)

type dnsCacheEntry struct {
	ips       []net.IP
	expiresAt time.Time
}

// BoundDialer dials TCP and DNS connections strictly through a single OS
// network interface using LocalAddr + IP_UNICAST_IF and per-interface DNS
// (UDP/53 with automatic bound DoH/443 fallback when port 53 is blocked).
type BoundDialer struct {
	iface      netif.Interface
	localIP    net.IP
	dnsServers []net.IP
	dohClient  *http.Client
	preferDoH  atomic.Bool

	mu       sync.RWMutex
	dnsCache map[string]dnsCacheEntry
}

// NewBoundDialer constructs a BoundDialer pinned to iface.
func NewBoundDialer(iface netif.Interface) (*BoundDialer, error) {
	if iface.IfIndex == 0 {
		return nil, fmt.Errorf("NewBoundDialer: interface %q has zero IfIndex", iface.FriendlyName)
	}
	ip4 := iface.LocalIPv4.To4()
	if ip4 == nil || !netif.IsValidUsableIPv4(ip4) {
		return nil, fmt.Errorf("NewBoundDialer: interface %q has invalid LocalIPv4 %v", iface.FriendlyName, iface.LocalIPv4)
	}

	localCopy := make(net.IP, net.IPv4len)
	copy(localCopy, ip4)

	bd := &BoundDialer{
		iface:      iface,
		localIP:    localCopy,
		dnsServers: buildDNSList(iface.DNSServers),
		dnsCache:   make(map[string]dnsCacheEntry),
	}
	bd.dohClient = &http.Client{
		Timeout: dohTimeout,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         bd.dialDirectIPv4,
			ForceAttemptHTTP2:   false,
			TLSNextProto:        make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
			TLSHandshakeTimeout: dohTimeout,
			DisableCompression:  true,
		},
	}
	return bd, nil
}

func buildDNSList(configured []net.IP) []net.IP {
	var out []net.IP
	seen := make(map[string]struct{})
	add := func(ip net.IP) {
		ip4 := ip.To4()
		if ip4 == nil || !netif.IsValidUsableIPv4(ip4) {
			return
		}
		key := ip4.String()
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		c := make(net.IP, net.IPv4len)
		copy(c, ip4)
		out = append(out, c)
	}

	for _, ip := range configured {
		add(ip)
	}
	// Public DNS fallbacks queried explicitly over the bound interface.
	add(net.IPv4(1, 1, 1, 1))
	add(net.IPv4(8, 8, 8, 8))
	return out
}

// ResolveIPv4 resolves host to IPv4 addresses exclusively over this interface's
// bound sockets and DNS servers, caching results per interface.
func (d *BoundDialer) ResolveIPv4(ctx context.Context, host string) ([]net.IP, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, fmt.Errorf("ResolveIPv4: empty host")
	}

	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			c := make(net.IP, net.IPv4len)
			copy(c, ip4)
			return []net.IP{c}, nil
		}
		return nil, fmt.Errorf("ResolveIPv4: IPv6 literal %q unsupported in IPv4-first mode", host)
	}

	cacheKey := strings.ToLower(host)
	if cached, ok := d.lookupCache(cacheKey); ok {
		return cached, nil
	}

	var errs []error
	if !d.preferDoH.Load() {
		for _, dnsIP := range d.dnsServers {
			if err := ctx.Err(); err != nil {
				return nil, err
			}

			ips, err := d.queryDNSServer(ctx, host, dnsIP)
			if err == nil && len(ips) > 0 {
				d.storeCache(cacheKey, ips)
				return cloneIPs(ips), nil
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("dns %s: %w", dnsIP, err))
			}
		}
	}

	// Fallback to bound DNS-over-HTTPS (port 443) when port 53 is blocked by a
	// local firewall, hotspot, or TUN/VPN DNS filter.
	ips, dohErr := d.queryDoH(ctx, host)
	if dohErr == nil && len(ips) > 0 {
		d.preferDoH.Store(true)
		d.storeCache(cacheKey, ips)
		return cloneIPs(ips), nil
	}
	if dohErr != nil {
		errs = append(errs, fmt.Errorf("doh: %w", dohErr))
	}

	return nil, fmt.Errorf("ResolveIPv4(%q) on %s failed: %w", host, d.iface.FriendlyName, errors.Join(errs...))
}

func (d *BoundDialer) dialDirectIPv4(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" {
		return nil, fmt.Errorf("dialDirectIPv4: unsupported network %q", network)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("dialDirectIPv4 requires IPv4 literal, got %q", host)
	}
	nd := &net.Dialer{
		LocalAddr: &net.TCPAddr{IP: d.localIP},
		Timeout:   defaultDialTCPTimeout,
		Control:   NewBoundControl(d.iface.IfIndex),
	}
	return nd.DialContext(ctx, "tcp4", net.JoinHostPort(ip.To4().String(), port))
}

var dohEndpoints = []string{
	"https://1.1.1.1/dns-query",
	"https://8.8.8.8/resolve",
}

func (d *BoundDialer) queryDoH(ctx context.Context, host string) ([]net.IP, error) {
	if d.dohClient == nil {
		return nil, fmt.Errorf("DoH client not initialized")
	}
	var errs []error
	qName := url.QueryEscape(host)
	for _, base := range dohEndpoints {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		qCtx, cancel := context.WithTimeout(ctx, dohTimeout)
		req, err := http.NewRequestWithContext(qCtx, http.MethodGet, base+"?name="+qName+"&type=A", nil)
		if err != nil {
			cancel()
			errs = append(errs, err)
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("User-Agent", "Nexora/0.2")

		resp, err := d.dohClient.Do(req)
		if err != nil {
			cancel()
			errs = append(errs, fmt.Errorf("%s: %w", base, err))
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			errs = append(errs, fmt.Errorf("%s read: %w", base, readErr))
			continue
		}
		if resp.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Errorf("%s HTTP %d", base, resp.StatusCode))
			continue
		}
		ips, parseErr := parseDoHJSON(body)
		if parseErr != nil {
			errs = append(errs, fmt.Errorf("%s parse: %w", base, parseErr))
			continue
		}
		return ips, nil
	}
	return nil, errors.Join(errs...)
}

type dohJSONResponse struct {
	Status int `json:"Status"`
	Answer []struct {
		Type int    `json:"type"`
		Data string `json:"data"`
	} `json:"Answer"`
}

func parseDoHJSON(body []byte) ([]net.IP, error) {
	var parsed dohJSONResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	if parsed.Status != 0 {
		return nil, fmt.Errorf("DNS status %d", parsed.Status)
	}
	var out []net.IP
	for _, ans := range parsed.Answer {
		if ans.Type != 1 { // A record only
			continue
		}
		if ip := net.ParseIP(strings.TrimSpace(ans.Data)); ip != nil {
			if ip4 := ip.To4(); ip4 != nil {
				c := make(net.IP, net.IPv4len)
				copy(c, ip4)
				out = append(out, c)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no IPv4 A records in DoH response")
	}
	return out, nil
}

func (d *BoundDialer) queryDNSServer(ctx context.Context, host string, dnsIP net.IP) ([]net.IP, error) {
	targetDNS := net.JoinHostPort(dnsIP.String(), "53")
	qCtx, cancel := context.WithTimeout(ctx, perDNSServerTimeout)
	defer cancel()

	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(dialCtx context.Context, network, _ string) (net.Conn, error) {
			// Force IPv4 and override the address with this interface's DNS server
			// so Go never routes DNS to a system-default VPN/TUN DNS resolver.
			net4 := forceIPv4Network(network)
			var localAddr net.Addr
			switch net4 {
			case "udp4":
				localAddr = &net.UDPAddr{IP: d.localIP}
			case "tcp4":
				localAddr = &net.TCPAddr{IP: d.localIP}
			default:
				return nil, fmt.Errorf("unsupported DNS network %q", network)
			}
			nd := &net.Dialer{
				LocalAddr: localAddr,
				Timeout:   perDNSServerTimeout,
				Control:   NewBoundControl(d.iface.IfIndex),
			}
			return nd.DialContext(dialCtx, net4, targetDNS)
		},
	}

	rawIPs, err := resolver.LookupIP(qCtx, "ip4", host)
	if err != nil {
		return nil, err
	}

	var out []net.IP
	for _, ip := range rawIPs {
		if ip4 := ip.To4(); ip4 != nil {
			c := make(net.IP, net.IPv4len)
			copy(c, ip4)
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no IPv4 A records for %q", host)
	}
	return out, nil
}

func forceIPv4Network(network string) string {
	switch network {
	case "udp", "udp4", "udp6":
		return "udp4"
	case "tcp", "tcp4", "tcp6":
		return "tcp4"
	default:
		return network
	}
}

func (d *BoundDialer) lookupCache(key string) ([]net.IP, bool) {
	now := time.Now()
	d.mu.RLock()
	entry, ok := d.dnsCache[key]
	d.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	return cloneIPs(entry.ips), true
}

func (d *BoundDialer) storeCache(key string, ips []net.IP) {
	d.mu.Lock()
	d.dnsCache[key] = dnsCacheEntry{
		ips:       cloneIPs(ips),
		expiresAt: time.Now().Add(defaultDNSCacheTTL),
	}
	d.mu.Unlock()
}

func cloneIPs(in []net.IP) []net.IP {
	out := make([]net.IP, len(in))
	for i, ip := range in {
		c := make(net.IP, len(ip))
		copy(c, ip)
		out[i] = c
	}
	return out
}

// DialContext resolves the target host over the bound interface and opens an
// IPv4 TCP connection pinned via LocalAddr and IP_UNICAST_IF.
func (d *BoundDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4":
	default:
		return nil, fmt.Errorf("BoundDialer: unsupported network %q (Phase 1 is IPv4 TCP)", network)
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("BoundDialer: split host/port %q: %w", addr, err)
	}

	ips, err := d.ResolveIPv4(ctx, host)
	if err != nil {
		return nil, err
	}

	var errs []error
	for _, ip := range ips {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		nd := &net.Dialer{
			LocalAddr: &net.TCPAddr{IP: d.localIP},
			Timeout:   defaultDialTCPTimeout,
			KeepAlive: 30 * time.Second,
			Control:   NewBoundControl(d.iface.IfIndex),
		}
		conn, dialErr := nd.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", ip, dialErr))
	}

	return nil, fmt.Errorf("dial %q via %s failed: %w", addr, d.iface.FriendlyName, errors.Join(errs...))
}

// NewBoundHTTPClient creates an HTTP/1.1-only *http.Client whose DNS and TCP
// connections are strictly bound to iface, bypassing any system proxy.
func NewBoundHTTPClient(iface netif.Interface, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return newBoundHTTPClient(iface, timeout, timeout, 0)
}

// NewBoundDownloadHTTPClient creates an HTTP/1.1-only *http.Client suitable
// for long-lived ranged chunk transfers (header timeout bounded, per-Read idle
// socket deadline bounded to prevent silent NAT/CDN hangs, no total request cap).
func NewBoundDownloadHTTPClient(iface netif.Interface, headerTimeout time.Duration) (*http.Client, error) {
	if headerTimeout <= 0 {
		headerTimeout = 15 * time.Second
	}
	return newBoundHTTPClient(iface, headerTimeout, 0, defaultConnIdleRead)
}

func newBoundHTTPClient(iface netif.Interface, headerTimeout, totalTimeout, idleReadTimeout time.Duration) (*http.Client, error) {
	bd, err := NewBoundDialer(iface)
	if err != nil {
		return nil, err
	}

	dialFn := bd.DialContext
	if idleReadTimeout > 0 {
		dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := bd.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &idleTimeoutConn{Conn: conn, idleRead: idleReadTimeout}, nil
		}
	}

	transport := &http.Transport{
		Proxy:                 nil, // Never inherit system/VPN proxy settings.
		DialContext:           dialFn,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   minDuration(headerTimeout, 10*time.Second),
		ResponseHeaderTimeout: headerTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		DisableCompression:    true,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   totalTimeout,
	}, nil
}

type idleTimeoutConn struct {
	net.Conn
	idleRead time.Duration
}

func (c *idleTimeoutConn) Read(p []byte) (int, error) {
	if c.idleRead > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.idleRead))
	}
	return c.Conn.Read(p)
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
