// Package torrent implements Nexora's pure-Go BitTorrent/Magnet engine pinned
// strictly to a single user-selected unlimited interface with a hard Kill-Switch.
package torrent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/nexora-dl/nexora/internal/dialer"
	"github.com/nexora-dl/nexora/internal/netif"
)

var (
	// ErrMeteredInterfaceBlocked indicates a metered / cellular / hotspot interface
	// was rejected for BitTorrent traffic per Nexora's zero-leak policy.
	ErrMeteredInterfaceBlocked = errors.New("torrents cannot run on metered or cellular interfaces")

	// ErrKillSwitchTripped indicates the pinned interface dropped or disconnected,
	// tripping the hard kill-switch so zero bytes fall back to default routes.
	ErrKillSwitchTripped = errors.New("torrent kill-switch tripped: bound interface unavailable")
)

// DialFunc dials a network endpoint strictly via a pinned interface.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// KillSwitch enforces strict single-interface binding for all torrent peer and
// tracker sockets and halts all traffic immediately if that interface drops.
type KillSwitch struct {
	mu           sync.RWMutex
	armed        atomic.Bool
	tripped      atomic.Bool
	iface        netif.Interface
	boundDialer  *dialer.BoundDialer
	dialOverride DialFunc
	reason       string
}

// NewKillSwitch creates an unarmed KillSwitch with optional custom test dialer.
func NewKillSwitch(dialOverride DialFunc) *KillSwitch {
	return &KillSwitch{dialOverride: dialOverride}
}

// Arm pins the KillSwitch strictly to iface (rejecting metered interfaces) and
// clears any prior tripped state.
func (k *KillSwitch) Arm(iface netif.Interface) error {
	if iface.LikelyMetered {
		return fmt.Errorf("%w: %s (%s)", ErrMeteredInterfaceBlocked, iface.FriendlyName, iface.Kind)
	}
	var bd *dialer.BoundDialer
	if k.dialOverride == nil {
		var err error
		bd, err = dialer.NewBoundDialer(iface)
		if err != nil {
			return fmt.Errorf("arm torrent kill-switch on %s: %w", iface.FriendlyName, err)
		}
	}

	k.mu.Lock()
	k.iface = iface
	k.boundDialer = bd
	k.reason = ""
	k.tripped.Store(false)
	k.armed.Store(true)
	k.mu.Unlock()
	return nil
}

// Trip engages the kill-switch immediately, causing every subsequent DialContext
// call to fail before creating or routing any OS socket.
func (k *KillSwitch) Trip(reason string) {
	k.mu.Lock()
	if reason == "" {
		reason = "bound interface disconnected"
	}
	k.reason = reason
	k.tripped.Store(true)
	k.mu.Unlock()
}

// IsArmed reports whether the kill-switch has been pinned to an interface.
func (k *KillSwitch) IsArmed() bool {
	return k.armed.Load()
}

// IsTripped reports whether the kill-switch is currently tripped.
func (k *KillSwitch) IsTripped() bool {
	return k.tripped.Load()
}

// Reason returns the human-readable reason for a tripped kill-switch.
func (k *KillSwitch) Reason() string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.reason
}

// BoundInterface returns the currently pinned unlimited network interface.
func (k *KillSwitch) BoundInterface() netif.Interface {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.iface
}

// DialContext dials TCP connections strictly over the bound interface, refusing
// all connections once tripped or when unarmed.
func (k *KillSwitch) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if !k.armed.Load() {
		return nil, fmt.Errorf("%w: kill-switch not armed", ErrKillSwitchTripped)
	}
	if k.tripped.Load() {
		return nil, fmt.Errorf("%w (%s)", ErrKillSwitchTripped, k.Reason())
	}

	k.mu.RLock()
	fn := k.dialOverride
	bd := k.boundDialer
	k.mu.RUnlock()

	if k.tripped.Load() {
		return nil, fmt.Errorf("%w (%s)", ErrKillSwitchTripped, k.Reason())
	}
	if fn != nil {
		return fn(ctx, network, addr)
	}
	if bd == nil {
		return nil, fmt.Errorf("%w: bound dialer unavailable", ErrKillSwitchTripped)
	}
	return bd.DialContext(ctx, network, addr)
}

// torrentDialerAdapter adapts KillSwitch to anacrolix/torrent's dialer.T.
type torrentDialerAdapter struct {
	ks *KillSwitch
}

func (a torrentDialerAdapter) Dial(ctx context.Context, addr string) (net.Conn, error) {
	return a.ks.DialContext(ctx, "tcp4", addr)
}

func (a torrentDialerAdapter) DialerNetwork() string {
	return "tcp4"
}
