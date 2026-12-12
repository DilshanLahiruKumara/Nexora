//go:build windows

package netif

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestHealthTrackerStateMachineAndSnapshots(t *testing.T) {
	ht := newHealthTracker()
	t0 := time.Unix(1700000000, 0)

	eth := Interface{
		GUID:         "{ETH-1}",
		IfIndex:      5,
		FriendlyName: "Ethernet",
		LocalIPv4:    net.IPv4(192, 168, 1, 10),
		Gateways:     []net.IP{net.IPv4(192, 168, 1, 1)},
	}
	wifi := Interface{
		GUID:         "{WIFI-1}",
		IfIndex:      12,
		FriendlyName: "Wi-Fi",
		LocalIPv4:    net.IPv4(172, 20, 10, 4),
		Gateways:     []net.IP{net.IPv4(172, 20, 10, 1)},
	}

	// Initial seed does not emit EventAdded when emitInitial=false.
	if evs := ht.ApplySnapshot(t0, []Interface{eth}, false); len(evs) != 0 {
		t.Fatalf("expected 0 initial events, got %d", len(evs))
	}
	if got := ht.State(eth.StableID()); got != HealthHealthy {
		t.Fatalf("initial state = %s, want healthy", got)
	}

	// Adding Wi-Fi emits EventAdded.
	evs := ht.ApplySnapshot(t0.Add(time.Second), []Interface{eth, wifi}, true)
	if len(evs) != 1 || evs[0].Type != EventAdded || evs[0].Interface.StableID() != "{WIFI-1}" {
		t.Fatalf("expected EventAdded for wifi, got %+v", evs)
	}

	// 1st failure stays healthy.
	if ev := ht.ReportFailure(t0.Add(2*time.Second), "{WIFI-1}", "timeout"); ev != nil {
		t.Fatalf("1st failure should not degrade, got %+v", ev)
	}
	// 2nd failure transitions Healthy -> Degraded.
	ev := ht.ReportFailure(t0.Add(3*time.Second), "{WIFI-1}", "timeout")
	if ev == nil || ev.Type != EventDegraded || ev.NewState != HealthDegraded {
		t.Fatalf("2nd failure should transition to Degraded, got %+v", ev)
	}
	// Failures 3..4 stay Degraded, failure 5 -> Down.
	_ = ht.ReportFailure(t0.Add(4*time.Second), "{WIFI-1}", "timeout")
	_ = ht.ReportFailure(t0.Add(5*time.Second), "{WIFI-1}", "timeout")
	ev = ht.ReportFailure(t0.Add(6*time.Second), "{WIFI-1}", "timeout")
	if ev == nil || ev.Type != EventDegraded || ev.NewState != HealthDown {
		t.Fatalf("5th failure should transition to Down, got %+v", ev)
	}

	// DueRecoveryProbes respects backoff.
	if due := ht.DueRecoveryProbes(t0.Add(6 * time.Second)); len(due) != 0 {
		t.Fatalf("expected no due probes immediately, got %d", len(due))
	}
	if due := ht.DueRecoveryProbes(t0.Add(15 * time.Second)); len(due) != 1 {
		t.Fatalf("expected 1 due probe after backoff, got %d", len(due))
	}

	// ReportSuccess transitions Down -> Healthy with EventRecovered.
	rec := ht.ReportSuccess(t0.Add(16*time.Second), "{WIFI-1}")
	if rec == nil || rec.Type != EventRecovered || rec.PrevState != HealthDown || rec.NewState != HealthHealthy {
		t.Fatalf("expected EventRecovered, got %+v", rec)
	}

	// Address change emits EventAddressChanged.
	wifiChanged := wifi
	wifiChanged.LocalIPv4 = net.IPv4(172, 20, 10, 99)
	evs = ht.ApplySnapshot(t0.Add(17*time.Second), []Interface{eth, wifiChanged}, true)
	if len(evs) != 1 || evs[0].Type != EventAddressChanged {
		t.Fatalf("expected EventAddressChanged, got %+v", evs)
	}

	// Removing Wi-Fi emits EventRemoved.
	evs = ht.ApplySnapshot(t0.Add(18*time.Second), []Interface{eth}, true)
	if len(evs) != 1 || evs[0].Type != EventRemoved || evs[0].Interface.StableID() != "{WIFI-1}" {
		t.Fatalf("expected EventRemoved, got %+v", evs)
	}
}

func TestWindowsMonitorLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mon := NewMonitor(MonitorOptions{
		PollInterval: 500 * time.Millisecond,
		Debounce:     50 * time.Millisecond,
	})
	if err := mon.Start(ctx); err != nil {
		t.Fatalf("Monitor.Start failed: %v", err)
	}

	snap := mon.Snapshot()
	if len(snap) == 0 {
		t.Log("warning: no active physical IPv4 interface on host during monitor test")
	}

	time.Sleep(100 * time.Millisecond)
	if err := mon.Close(); err != nil {
		t.Fatalf("Monitor.Close failed: %v", err)
	}
}

func TestMonitorBroadcastSubscribers(t *testing.T) {
	m := NewMonitor(MonitorOptions{}).(*windowsMonitor)
	a, stopA := m.Subscribe()
	b, stopB := m.Subscribe()
	defer stopA()
	defer stopB()
	ev := InterfaceEvent{Type: EventRemoved, Interface: Interface{GUID: "test"}}
	m.emit(ev)
	for _, ch := range []<-chan InterfaceEvent{a, b} {
		select {
		case got := <-ch:
			if got.Type != ev.Type || got.Interface.GUID != ev.Interface.GUID {
				t.Fatalf("unexpected event: %+v", got)
			}
		default:
			t.Fatal("subscriber missed event")
		}
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}
