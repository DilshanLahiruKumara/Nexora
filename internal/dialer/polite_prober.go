package dialer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/nexora-dl/nexora/internal/netif"
)

// GatewayRTTProber measures lightweight application-layer TCP RTT to the
// primary active interface's default gateway (falling back to 1.1.1.1:443)
// without requiring Administrator privileges or a QoS driver.
type GatewayRTTProber struct{}

// NewGatewayRTTProber creates a zero-admin gateway RTT prober.
func NewGatewayRTTProber() *GatewayRTTProber {
	return &GatewayRTTProber{}
}

// ProbeRTT probes the first active non-metered (or any active) interface's
// default gateway TCP RTT. Even a fast TCP RST from a router confirms round-trip
// latency cleanly in user space.
func (g *GatewayRTTProber) ProbeRTT(ctx context.Context) (float64, string, error) {
	ifaces, err := netif.DiscoverActiveIPv4()
	if err != nil || len(ifaces) == 0 {
		return 0, "", fmt.Errorf("no active interface for RTT probe")
	}

	chosen := ifaces[0]
	for _, ifc := range ifaces {
		if !ifc.LikelyMetered {
			chosen = ifc
			break
		}
	}

	targets := make([]string, 0, 4)
	if len(chosen.Gateways) > 0 {
		gw := chosen.Gateways[0].String()
		targets = append(targets, net.JoinHostPort(gw, "80"), net.JoinHostPort(gw, "443"), net.JoinHostPort(gw, "53"))
	}
	targets = append(targets, "1.1.1.1:443")

	for _, target := range targets {
		nd := &net.Dialer{
			LocalAddr: &net.TCPAddr{IP: chosen.LocalIPv4},
			Timeout:   800 * time.Millisecond,
			Control:   NewBoundControl(chosen.IfIndex),
		}
		start := time.Now()
		conn, dErr := nd.DialContext(ctx, "tcp4", target)
		elapsed := time.Since(start)
		if conn != nil {
			_ = conn.Close()
			return float64(elapsed.Microseconds()) / 1000.0, target, nil
		}
		// Connection refused (WSAECONNREFUSED) from the local gateway proves
		// round-trip packet delivery to/from the router in user space.
		if isConnRefused(dErr) {
			return float64(elapsed.Microseconds()) / 1000.0, target, nil
		}
	}

	return 0, "", fmt.Errorf("gateway RTT probe timed out")
}

func isConnRefused(err error) bool {
	if err == nil {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		var sysErr syscall.Errno
		if errors.As(opErr.Err, &sysErr) {
			// WSAECONNREFUSED = 10061 on Windows
			return sysErr == syscall.Errno(10061) || sysErr == syscall.ECONNREFUSED
		}
	}
	return false
}
