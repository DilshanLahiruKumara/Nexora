package dialer

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
)

const (
	primaryProbeURL  = "https://1.1.1.1/cdn-cgi/trace"
	fallbackProbeURL = "https://api.ipify.org"
	maxProbeBody     = 8 * 1024
)

type probeEndpoint struct {
	url    string
	parser func(string) (string, error)
}

var defaultProbeEndpoints = []probeEndpoint{
	{url: primaryProbeURL, parser: parseCloudflareTraceIP},
	{url: fallbackProbeURL, parser: parsePlainIP},
}

// ProbeResult captures the egress verification and OS byte-counter delta for
// a single interface probe.
type ProbeResult struct {
	Interface       netif.Interface `json:"interface"`
	PublicIP        string          `json:"public_ip,omitempty"`
	RTT             time.Duration   `json:"-"`
	RTTMs           float64         `json:"rtt_ms"`
	Endpoint        string          `json:"endpoint,omitempty"`
	RxBytesDelta    uint64          `json:"rx_bytes_delta"`
	TxBytesDelta    uint64          `json:"tx_bytes_delta"`
	CounterVerified bool            `json:"counter_verified"`
	CounterError    string          `json:"counter_error,omitempty"`
	Error           string          `json:"error,omitempty"`
}

// ProbeAll runs ProbeInterface concurrently across all provided interfaces and
// returns results in the same slice order as ifaces.
func ProbeAll(ctx context.Context, ifaces []netif.Interface, timeout time.Duration) []ProbeResult {
	results := make([]ProbeResult, len(ifaces))
	var wg sync.WaitGroup
	wg.Add(len(ifaces))
	for i, iface := range ifaces {
		go func(idx int, ifc netif.Interface) {
			defer wg.Done()
			results[idx] = ProbeInterface(ctx, ifc, timeout)
		}(i, iface)
	}
	wg.Wait()
	return results
}

// ProbeInterface verifies real outbound connectivity over iface by measuring
// public IP egress, RTT, and Windows GetIfEntry2Ex byte-counter deltas.
func ProbeInterface(ctx context.Context, iface netif.Interface, timeout time.Duration) ProbeResult {
	res := ProbeResult{Interface: iface}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}

	client, err := NewBoundHTTPClient(iface, timeout)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer client.CloseIdleConnections()

	before, beforeErr := netif.ReadInterfaceBytes(iface.IfIndex)

	var errs []string
	for _, ep := range defaultProbeEndpoints {
		ip, rtt, epErr := queryProbeEndpoint(ctx, client, ep.url, ep.parser)
		if epErr == nil {
			res.PublicIP = ip
			res.RTT = rtt
			res.RTTMs = float64(rtt.Microseconds()) / 1000.0
			res.Endpoint = ep.url
			break
		}
		errs = append(errs, fmt.Sprintf("%s: %v", ep.url, epErr))
	}

	after, afterErr := netif.ReadInterfaceBytes(iface.IfIndex)
	switch {
	case beforeErr != nil:
		res.CounterError = beforeErr.Error()
	case afterErr != nil:
		res.CounterError = afterErr.Error()
	default:
		delta := netif.CounterDelta(before, after)
		res.RxBytesDelta = delta.RxBytes
		res.TxBytesDelta = delta.TxBytes
		res.CounterVerified = delta.RxBytes > 0 && delta.TxBytes > 0
	}

	if res.PublicIP == "" {
		res.Error = strings.Join(errs, "; ")
	}
	return res
}

func queryProbeEndpoint(ctx context.Context, client *http.Client, rawURL string, parse func(string) (string, error)) (string, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "Nexora/0.1-probe")
	req.Close = true

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody))
	rtt := time.Since(start)
	if readErr != nil {
		return "", rtt, fmt.Errorf("read body: %w", readErr)
	}
	if resp.StatusCode != http.StatusOK {
		return "", rtt, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	ip, parseErr := parse(string(bodyBytes))
	if parseErr != nil {
		return "", rtt, parseErr
	}
	return ip, rtt, nil
}

func parseCloudflareTraceIP(body string) (string, error) {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ip=") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "ip="))
			return validateParsedIP(val)
		}
	}
	return "", fmt.Errorf("ip= field not found in trace response")
}

func parsePlainIP(body string) (string, error) {
	return validateParsedIP(strings.TrimSpace(body))
}

func validateParsedIP(raw string) (string, error) {
	ip := net.ParseIP(raw)
	if ip == nil {
		return "", fmt.Errorf("invalid IP returned by probe: %q", raw)
	}
	return ip.String(), nil
}

// DetectSharedPublicIPs groups successfully probed interface names by public IP
// and returns only public IPs shared by two or more interfaces.
func DetectSharedPublicIPs(results []ProbeResult) map[string][]string {
	byIP := make(map[string][]string)
	for _, r := range results {
		if r.Error != "" || r.PublicIP == "" {
			continue
		}
		name := r.Interface.FriendlyName
		if name == "" {
			name = r.Interface.StableID()
		}
		byIP[r.PublicIP] = append(byIP[r.PublicIP], name)
	}

	shared := make(map[string][]string)
	for ip, names := range byIP {
		if len(names) >= 2 {
			shared[ip] = names
		}
	}
	return shared
}
