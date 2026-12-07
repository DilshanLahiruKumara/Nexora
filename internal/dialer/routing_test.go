package dialer

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
)

func startForwardHTTPProxy(t *testing.T, wantUser, wantPass string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	expectedAuth := ""
	if wantUser != "" || wantPass != "" {
		expectedAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if expectedAuth != "" && r.Header.Get("Proxy-Authorization") != expectedAuth {
			w.Header().Set("Proxy-Authenticate", `Basic realm="nexora-test-proxy"`)
			http.Error(w, "proxy auth required", http.StatusProxyAuthRequired)
			return
		}
		hits.Add(1)

		if r.Method == http.MethodConnect {
			up, err := net.DialTimeout("tcp", r.Host, 4*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				_ = up.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			clientConn, brw, err := hj.Hijack()
			if err != nil {
				_ = up.Close()
				return
			}
			_, _ = brw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
			_ = brw.Flush()
			go func() {
				defer up.Close()
				defer clientConn.Close()
				go io.Copy(up, brw)
				_, _ = io.Copy(clientConn, up)
			}()
			return
		}

		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for k, vals := range r.Header {
			if strings.EqualFold(k, "Proxy-Authorization") || strings.EqualFold(k, "Proxy-Connection") {
				continue
			}
			for _, v := range vals {
				outReq.Header.Add(k, v)
			}
		}
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func startTestSOCKS5Proxy(t *testing.T, wantUser, wantPass string) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen SOCKS5: %v", err)
	}
	var hits atomic.Int64
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})

	requireAuth := wantUser != "" || wantPass != ""
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(15 * time.Second))

				var hdr [2]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, int(hdr[1]))
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				if requireAuth {
					_, _ = c.Write([]byte{0x05, 0x02})
					var aHdr [2]byte
					if _, err := io.ReadFull(c, aHdr[:]); err != nil || aHdr[0] != 0x01 {
						return
					}
					uBuf := make([]byte, int(aHdr[1]))
					if _, err := io.ReadFull(c, uBuf); err != nil {
						return
					}
					var pLen [1]byte
					if _, err := io.ReadFull(c, pLen[:]); err != nil {
						return
					}
					pBuf := make([]byte, int(pLen[0]))
					if _, err := io.ReadFull(c, pBuf); err != nil {
						return
					}
					if string(uBuf) != wantUser || string(pBuf) != wantPass {
						_, _ = c.Write([]byte{0x01, 0x01})
						return
					}
					_, _ = c.Write([]byte{0x01, 0x00})
				} else {
					_, _ = c.Write([]byte{0x05, 0x00})
				}

				var reqHdr [4]byte
				if _, err := io.ReadFull(c, reqHdr[:]); err != nil || reqHdr[0] != 0x05 || reqHdr[1] != 0x01 {
					return
				}
				var targetHost string
				switch reqHdr[3] {
				case 0x01:
					var ip4 [4]byte
					if _, err := io.ReadFull(c, ip4[:]); err != nil {
						return
					}
					targetHost = net.IP(ip4[:]).String()
				case 0x03:
					var dLen [1]byte
					if _, err := io.ReadFull(c, dLen[:]); err != nil {
						return
					}
					dom := make([]byte, int(dLen[0]))
					if _, err := io.ReadFull(c, dom); err != nil {
						return
					}
					targetHost = string(dom)
				case 0x04:
					var ip6 [16]byte
					if _, err := io.ReadFull(c, ip6[:]); err != nil {
						return
					}
					targetHost = net.IP(ip6[:]).String()
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(c, portBuf[:]); err != nil {
					return
				}
				port := int(binary.BigEndian.Uint16(portBuf[:]))

				hits.Add(1)
				up, err := net.DialTimeout("tcp", net.JoinHostPort(targetHost, strconvItoa(port)), 4*time.Second)
				if err != nil {
					_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
				_ = c.SetDeadline(time.Time{})
				go io.Copy(up, c)
				_, _ = io.Copy(c, up)
			}(conn)
		}
	}()
	return "socks5://" + ln.Addr().String(), &hits
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestCustomHTTPProxyRouting(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxied-http-ok"))
	}))
	defer origin.Close()

	proxySrv, hits := startForwardHTTPProxy(t, "alice", "s3cr3t")

	// Empty proxy URL in custom_proxy mode must fail closed (never leak direct).
	if _, err := NewRoutedHTTPClient(RoutingConfig{Mode: RoutingCustomProxy}, 4*time.Second); err == nil {
		t.Fatalf("expected error when custom_proxy URL is empty")
	}

	client, err := NewRoutedHTTPClient(RoutingConfig{
		Mode:          RoutingCustomProxy,
		ProxyURL:      proxySrv.URL,
		ProxyUsername: "alice",
		ProxyPassword: "s3cr3t",
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewRoutedHTTPClient(http proxy): %v", err)
	}
	defer client.CloseIdleConnections()

	resp, err := client.Get(origin.URL + "/payload")
	if err != nil {
		t.Fatalf("HTTP proxy GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "proxied-http-ok" {
		t.Fatalf("unexpected body: %q", string(body))
	}
	if hits.Load() == 0 {
		t.Fatalf("expected request to pass through forward HTTP proxy, got 0 proxy hits")
	}
}

func TestCustomSOCKS5ProxyRouting(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxied-socks5-ok"))
	}))
	defer origin.Close()

	socksURL, hits := startTestSOCKS5Proxy(t, "nex", "vpnpass")

	client, err := NewRoutedHTTPClient(RoutingConfig{
		Mode:          RoutingCustomProxy,
		ProxyURL:      strings.Replace(socksURL, "socks5://", "socks5h://", 1),
		ProxyUsername: "nex",
		ProxyPassword: "vpnpass",
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewRoutedHTTPClient(socks5): %v", err)
	}
	defer client.CloseIdleConnections()

	resp, err := client.Get(origin.URL + "/file.bin")
	if err != nil {
		t.Fatalf("SOCKS5 GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "proxied-socks5-ok" {
		t.Fatalf("unexpected body: %q", string(body))
	}
	if hits.Load() == 0 {
		t.Fatalf("expected request to pass through SOCKS5 proxy, got 0 hits")
	}
}

func TestSystemVPNModeSkipsUnicastIFBinding(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("vpn-os-route-ok"))
	}))
	defer origin.Close()

	// Virtual adapter with IfIndex=0 and nil LocalIPv4 MUST fail under Direct Multi-NIC
	// socket binding, proving SystemVPN bypasses IP_UNICAST_IF pinning cleanly.
	virt := VirtualRoutingInterface(RoutingConfig{Mode: RoutingSystemVPN})
	if virt.IfIndex != 0 || virt.LocalIPv4 != nil {
		t.Fatalf("expected virtual VPN interface without physical binding, got %+v", virt)
	}
	if _, err := NewBoundDownloadHTTPClientWithOptions(virt, 5*time.Second, ClientOptions{}); err == nil {
		t.Fatalf("expected direct physical binding on virtual IfIndex=0 interface to fail")
	}

	client, err := NewRoutedDownloadHTTPClient(virt, 5*time.Second, ClientOptions{
		Routing: RoutingConfig{Mode: RoutingSystemVPN},
	})
	if err != nil {
		t.Fatalf("NewRoutedDownloadHTTPClient(system_vpn): %v", err)
	}
	defer client.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SystemVPN client GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "vpn-os-route-ok" {
		t.Fatalf("unexpected body: %q", string(body))
	}
}

func TestParseWindowsProxyServerAndBypass(t *testing.T) {
	u, err := ParseWindowsProxyServer("http=127.0.0.1:10809;https=127.0.0.1:10809;socks=127.0.0.1:10808", "https")
	if err != nil || u == nil || u.String() != "http://127.0.0.1:10809" {
		t.Fatalf("unexpected map parse: u=%v err=%v", u, err)
	}

	u2, err := ParseWindowsProxyServer("socks=127.0.0.1:10808", "https")
	if err != nil || u2 == nil || u2.String() != "socks5://127.0.0.1:10808" {
		t.Fatalf("unexpected socks map parse: u=%v err=%v", u2, err)
	}

	u3, err := ParseWindowsProxyServer("127.0.0.1:7890", "https")
	if err != nil || u3 == nil || u3.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected bare host parse: u=%v err=%v", u3, err)
	}

	override := "localhost;127.*;*.corp.local;<local>"
	if !ShouldBypassProxy("127.0.0.1", override) || !ShouldBypassProxy("intranet", override) || !ShouldBypassProxy("git.corp.local", override) {
		t.Fatalf("expected bypass matches for loopback, <local>, and wildcard suffix")
	}
	if ShouldBypassProxy("download.cdn.example.com", override) {
		t.Fatalf("did not expect public domain to bypass proxy")
	}
	if got := SanitizedProxyDisplay("http://user:secretpass@127.0.0.1:10809"); got != "http://127.0.0.1:10809" {
		t.Fatalf("expected sanitized display without password, got %q", got)
	}
}

func TestSmartAutoRoutingDecisionMatrix(t *testing.T) {
	wifi := netif.Interface{
		GUID:         "{WIFI}",
		IfIndex:      10,
		FriendlyName: "Wi-Fi",
		IsUp:         true,
		Kind:         netif.KindWiFi,
		LocalIPv4:    net.IPv4(192, 168, 1, 20),
	}
	eth := netif.Interface{
		GUID:         "{ETH}",
		IfIndex:      11,
		FriendlyName: "Ethernet 2",
		IsUp:         true,
		Kind:         netif.KindEthernet,
		LocalIPv4:    net.IPv4(172, 20, 10, 4),
	}
	singTun := netif.Interface{
		GUID:         "{TUN}",
		IfIndex:      25,
		FriendlyName: "sing-tun",
		Description:  "sing-box Wintun Adapter",
		IfType:       netif.IfTypeTunnel,
		IsUp:         true,
		LocalIPv4:    net.IPv4(172, 19, 0, 1),
	}
	dockerSwitch := netif.Interface{
		GUID:         "{DOCKER}",
		IfIndex:      30,
		FriendlyName: "vEthernet (WSL)",
		Description:  "Hyper-V Virtual Ethernet Adapter",
		IsUp:         true,
		LocalIPv4:    net.IPv4(172, 28, 0, 1),
	}

	// 1. Active TUN VPN adapter -> must resolve to system_vpn even when 2 physical NICs exist.
	d1 := ResolveAutoRouting([]netif.Interface{wifi, eth, singTun}, []netif.Interface{wifi, eth}, "")
	if d1.EffectiveMode != RoutingSystemVPN || d1.Reason != "vpn_adapter" || d1.VPNAdapterName != "sing-tun" {
		t.Fatalf("expected active sing-tun to select system_vpn, got %+v", d1)
	}

	// 2. Active OS/System Proxy without TUN adapter -> must resolve to system_vpn.
	d2 := ResolveAutoRouting([]netif.Interface{wifi, eth}, []netif.Interface{wifi, eth}, "http://127.0.0.1:10809")
	if d2.EffectiveMode != RoutingSystemVPN || d2.Reason != "system_proxy" || d2.SystemProxyURL != "http://127.0.0.1:10809" {
		t.Fatalf("expected active OS proxy to select system_vpn, got %+v", d2)
	}

	// 3. No VPN/proxy + 2 distinct physical NICs (plus Hyper-V/WSL switch ignored) -> direct_multi_nic.
	d3 := ResolveAutoRouting([]netif.Interface{wifi, eth, dockerSwitch}, []netif.Interface{wifi, eth}, "")
	if d3.EffectiveMode != RoutingDirectMultiNIC || d3.Reason != "multi_nic" || d3.ActiveNICCount != 2 {
		t.Fatalf("expected 2 NICs without VPN to select direct_multi_nic, got %+v", d3)
	}

	// 4. No VPN/proxy + 1 physical NIC -> clean single_nic_os_default (OS default route).
	d4 := ResolveAutoRouting([]netif.Interface{wifi, dockerSwitch}, []netif.Interface{wifi}, "")
	if d4.EffectiveMode != RoutingSystemVPN || d4.Reason != "single_nic_os_default" || d4.ActiveNICCount != 1 {
		t.Fatalf("expected 1 NIC without VPN to select single_nic_os_default, got %+v", d4)
	}
}
