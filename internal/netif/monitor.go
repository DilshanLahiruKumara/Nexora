package netif

import (
	"context"
	"net"
	"sort"
	"time"
)

// HealthState tracks the runtime connectivity health of an active interface.
type HealthState string

const (
	HealthHealthy  HealthState = "healthy"
	HealthDegraded HealthState = "degraded"
	HealthDown     HealthState = "down"
)

// EventType identifies a dynamic network interface lifecycle or health change.
type EventType string

const (
	EventAdded          EventType = "added"
	EventRemoved        EventType = "removed"
	EventAddressChanged EventType = "address_changed"
	EventDegraded       EventType = "degraded"
	EventRecovered      EventType = "recovered"
)

// InterfaceEvent represents an interface topology or health transition.
type InterfaceEvent struct {
	Type      EventType   `json:"type"`
	Interface Interface   `json:"interface"`
	PrevState HealthState `json:"prev_state,omitempty"`
	NewState  HealthState `json:"new_state,omitempty"`
	Reason    string      `json:"reason,omitempty"`
	Timestamp time.Time   `json:"timestamp"`
}

// MonitorOptions configures dynamic interface monitoring.
type MonitorOptions struct {
	PollInterval time.Duration
	Debounce     time.Duration
	DiscoverFunc func() ([]Interface, error)
	ProbeFunc    func(context.Context, Interface) error
}

func (o MonitorOptions) withDefaults() MonitorOptions {
	if o.PollInterval <= 0 {
		o.PollInterval = 2 * time.Second
	}
	if o.Debounce <= 0 {
		o.Debounce = 150 * time.Millisecond
	}
	if o.DiscoverFunc == nil {
		o.DiscoverFunc = DiscoverActiveIPv4
	}
	return o
}

// Monitor watches network adapters for hot-plug, address changes, and health
// transitions across an active download session.
type Monitor interface {
	Start(ctx context.Context) error
	Events() <-chan InterfaceEvent
	Snapshot() []Interface
	State(stableID string) HealthState
	ReportFailure(stableID, reason string)
	ReportSuccess(stableID string)
	Close() error
}

// Subscriber provides a dedicated stream of interface events.
type Subscriber interface {
	Subscribe() (<-chan InterfaceEvent, func())
}

const (
	degradedThreshold  = 2
	downThreshold      = 5
	initialBackoff     = 1 * time.Second
	maxRecoveryBackoff = 30 * time.Second
)

type trackedAdapter struct {
	iface               Interface
	state               HealthState
	consecutiveFailures int
	backoff             time.Duration
	nextProbeAt         time.Time
}

// healthTracker manages the OS-agnostic interface snapshot diffing and
// Healthy -> Degraded -> Down state machine with exponential backoff recovery.
type healthTracker struct {
	adapters map[string]*trackedAdapter
}

func newHealthTracker() *healthTracker {
	return &healthTracker{
		adapters: make(map[string]*trackedAdapter),
	}
}

func (h *healthTracker) Snapshot() []Interface {
	out := make([]Interface, 0, len(h.adapters))
	for _, entry := range h.adapters {
		out = append(out, entry.iface)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LikelyMetered != out[j].LikelyMetered {
			return !out[i].LikelyMetered
		}
		return out[i].IfIndex < out[j].IfIndex
	})
	return out
}

func (h *healthTracker) State(stableID string) HealthState {
	if entry, ok := h.adapters[stableID]; ok {
		return entry.state
	}
	return HealthDown
}

func (h *healthTracker) ApplySnapshot(now time.Time, current []Interface, emitInitial bool) []InterfaceEvent {
	var events []InterfaceEvent
	seen := make(map[string]Interface, len(current))
	for _, ifc := range current {
		seen[ifc.StableID()] = ifc
	}

	// Detect removed adapters first.
	for id, entry := range h.adapters {
		if _, ok := seen[id]; !ok {
			events = append(events, InterfaceEvent{
				Type:      EventRemoved,
				Interface: entry.iface,
				PrevState: entry.state,
				NewState:  HealthDown,
				Reason:    "interface no longer active",
				Timestamp: now,
			})
			delete(h.adapters, id)
		}
	}

	// Detect added or address-changed adapters.
	for _, ifc := range current {
		id := ifc.StableID()
		entry, exists := h.adapters[id]
		if !exists {
			h.adapters[id] = &trackedAdapter{
				iface: ifc,
				state: HealthHealthy,
			}
			if emitInitial {
				events = append(events, InterfaceEvent{
					Type:      EventAdded,
					Interface: ifc,
					NewState:  HealthHealthy,
					Timestamp: now,
				})
			}
			continue
		}

		if interfaceChanged(entry.iface, ifc) {
			prevState := entry.state
			entry.iface = ifc
			entry.state = HealthHealthy
			entry.consecutiveFailures = 0
			entry.backoff = 0
			entry.nextProbeAt = time.Time{}
			events = append(events, InterfaceEvent{
				Type:      EventAddressChanged,
				Interface: ifc,
				PrevState: prevState,
				NewState:  HealthHealthy,
				Reason:    "IPv4 address, gateway, or index changed",
				Timestamp: now,
			})
		} else {
			entry.iface = ifc
		}
	}

	return events
}

func (h *healthTracker) ReportFailure(now time.Time, stableID, reason string) *InterfaceEvent {
	entry, ok := h.adapters[stableID]
	if !ok {
		return nil
	}

	entry.consecutiveFailures++
	prev := entry.state

	switch {
	case entry.consecutiveFailures >= downThreshold && entry.state != HealthDown:
		entry.state = HealthDown
		entry.backoff = nextBackoff(entry.backoff)
		entry.nextProbeAt = now.Add(entry.backoff)
		return &InterfaceEvent{
			Type:      EventDegraded,
			Interface: entry.iface,
			PrevState: prev,
			NewState:  HealthDown,
			Reason:    reason,
			Timestamp: now,
		}
	case entry.consecutiveFailures >= degradedThreshold && entry.state == HealthHealthy:
		entry.state = HealthDegraded
		entry.backoff = initialBackoff
		entry.nextProbeAt = now.Add(entry.backoff)
		return &InterfaceEvent{
			Type:      EventDegraded,
			Interface: entry.iface,
			PrevState: prev,
			NewState:  HealthDegraded,
			Reason:    reason,
			Timestamp: now,
		}
	case entry.state != HealthHealthy:
		entry.backoff = nextBackoff(entry.backoff)
		entry.nextProbeAt = now.Add(entry.backoff)
	}
	return nil
}

func (h *healthTracker) ReportSuccess(now time.Time, stableID string) *InterfaceEvent {
	entry, ok := h.adapters[stableID]
	if !ok {
		return nil
	}

	prev := entry.state
	entry.consecutiveFailures = 0
	entry.backoff = 0
	entry.nextProbeAt = time.Time{}
	if prev != HealthHealthy {
		entry.state = HealthHealthy
		return &InterfaceEvent{
			Type:      EventRecovered,
			Interface: entry.iface,
			PrevState: prev,
			NewState:  HealthHealthy,
			Reason:    "recovery probe or transfer succeeded",
			Timestamp: now,
		}
	}
	return nil
}

func (h *healthTracker) DueRecoveryProbes(now time.Time) []Interface {
	var due []Interface
	for _, entry := range h.adapters {
		if entry.state == HealthHealthy {
			continue
		}
		if entry.nextProbeAt.IsZero() || !now.Before(entry.nextProbeAt) {
			entry.backoff = nextBackoff(entry.backoff)
			entry.nextProbeAt = now.Add(entry.backoff)
			due = append(due, entry.iface)
		}
	}
	return due
}

func nextBackoff(cur time.Duration) time.Duration {
	if cur <= 0 {
		return initialBackoff
	}
	next := cur * 2
	if next > maxRecoveryBackoff {
		return maxRecoveryBackoff
	}
	return next
}

func interfaceChanged(a, b Interface) bool {
	if a.IfIndex != b.IfIndex {
		return true
	}
	if !a.LocalIPv4.Equal(b.LocalIPv4) {
		return true
	}
	return !ipSliceEqual(a.Gateways, b.Gateways)
}

func ipSliceEqual(a, b []net.IP) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Equal(b[i]) {
			return false
		}
	}
	return true
}
