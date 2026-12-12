//go:build windows

package netif

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"
)

var (
	notifyCallbackOnce sync.Once
	notifyCallbackPtr  uintptr
	nextMonitorID      atomic.Uint64
	activeNotifyChans  sync.Map // map[uint64]chan struct{}
)

func initWindowsNotifyCallback() {
	notifyCallbackOnce.Do(func() {
		// Windows NotifyIpInterfaceChange and NotifyUnicastIpAddressChange share
		// the exact 3-argument VOID callback ABI. The callback ONLY performs a
		// non-blocking channel wake-up; it never invokes IP Helper APIs inline.
		notifyCallbackPtr = windows.NewCallback(func(_, _, _ uintptr) uintptr {
			activeNotifyChans.Range(func(_, v any) bool {
				ch := v.(chan struct{})
				select {
				case ch <- struct{}{}:
				default:
				}
				return true
			})
			return 0
		})
	})
}

type windowsMonitor struct {
	opts      MonitorOptions
	id        uint64
	notifyCh  chan struct{}
	eventsCh  chan InterfaceEvent
	tracker   *healthTracker
	mu        sync.Mutex
	started   bool
	closed    bool
	ifHandle  windows.Handle
	ipHandle  windows.Handle
	cancel    context.CancelFunc
	doneCh    chan struct{}
	closeOnce sync.Once
	subs      map[chan InterfaceEvent]struct{}
}

// NewMonitor creates a Windows event-driven interface monitor backed by
// NotifyIpInterfaceChange, NotifyUnicastIpAddressChange, and a safety-net poll.
func NewMonitor(opts MonitorOptions) Monitor {
	return &windowsMonitor{
		opts:     opts.withDefaults(),
		id:       nextMonitorID.Add(1),
		notifyCh: make(chan struct{}, 1),
		eventsCh: make(chan InterfaceEvent, 64),
		tracker:  newHealthTracker(),
		doneCh:   make(chan struct{}),
		subs:     make(map[chan InterfaceEvent]struct{}),
	}
}

func (m *windowsMonitor) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("monitor is closed")
	}
	if m.started {
		m.mu.Unlock()
		return fmt.Errorf("monitor already started")
	}

	initWindowsNotifyCallback()
	activeNotifyChans.Store(m.id, m.notifyCh)

	initial, err := m.opts.DiscoverFunc()
	if err != nil {
		activeNotifyChans.Delete(m.id)
		m.mu.Unlock()
		return fmt.Errorf("initial interface discovery: %w", err)
	}
	m.tracker.ApplySnapshot(time.Now(), initial, false)

	var ifHandle, ipHandle windows.Handle
	if err := windows.NotifyIpInterfaceChange(windows.AF_INET, notifyCallbackPtr, nil, false, &ifHandle); err != nil {
		activeNotifyChans.Delete(m.id)
		m.mu.Unlock()
		return fmt.Errorf("NotifyIpInterfaceChange: %w", err)
	}
	if err := windows.NotifyUnicastIpAddressChange(windows.AF_INET, notifyCallbackPtr, nil, false, &ipHandle); err != nil {
		_ = windows.CancelMibChangeNotify2(ifHandle)
		activeNotifyChans.Delete(m.id)
		m.mu.Unlock()
		return fmt.Errorf("NotifyUnicastIpAddressChange: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	m.ifHandle = ifHandle
	m.ipHandle = ipHandle
	m.cancel = cancel
	m.started = true
	m.mu.Unlock()

	go m.loop(runCtx)
	return nil
}

func (m *windowsMonitor) Events() <-chan InterfaceEvent {
	return m.eventsCh
}

func (m *windowsMonitor) Subscribe() (<-chan InterfaceEvent, func()) {
	ch := make(chan InterfaceEvent, 64)
	m.mu.Lock()
	if m.closed {
		close(ch)
	} else {
		m.subs[ch] = struct{}{}
	}
	m.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			m.mu.Lock()
			if _, ok := m.subs[ch]; ok {
				delete(m.subs, ch)
				close(ch)
			}
			m.mu.Unlock()
		})
	}
}

func (m *windowsMonitor) Snapshot() []Interface {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tracker.Snapshot()
}

func (m *windowsMonitor) State(stableID string) HealthState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tracker.State(stableID)
}

func (m *windowsMonitor) ReportFailure(stableID, reason string) {
	m.mu.Lock()
	ev := m.tracker.ReportFailure(time.Now(), stableID, reason)
	m.mu.Unlock()
	if ev != nil {
		m.emit(*ev)
	}
}

func (m *windowsMonitor) ReportSuccess(stableID string) {
	m.mu.Lock()
	ev := m.tracker.ReportSuccess(time.Now(), stableID)
	m.mu.Unlock()
	if ev != nil {
		m.emit(*ev)
	}
}

func (m *windowsMonitor) Close() error {
	var closeErr error
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		for ch := range m.subs {
			close(ch)
			delete(m.subs, ch)
		}
		ifHandle := m.ifHandle
		ipHandle := m.ipHandle
		m.ifHandle = 0
		m.ipHandle = 0
		cancel := m.cancel
		started := m.started
		m.mu.Unlock()

		activeNotifyChans.Delete(m.id)
		if ifHandle != 0 {
			if err := windows.CancelMibChangeNotify2(ifHandle); err != nil && closeErr == nil {
				closeErr = err
			}
		}
		if ipHandle != 0 {
			if err := windows.CancelMibChangeNotify2(ipHandle); err != nil && closeErr == nil {
				closeErr = err
			}
		}
		if cancel != nil {
			cancel()
		}
		if started {
			<-m.doneCh
		}
		close(m.eventsCh)
	})
	return closeErr
}

func (m *windowsMonitor) loop(ctx context.Context) {
	defer close(m.doneCh)

	pollTicker := time.NewTicker(m.opts.PollInterval)
	defer pollTicker.Stop()

	probeInterval := 500 * time.Millisecond
	if m.opts.PollInterval < probeInterval {
		probeInterval = m.opts.PollInterval
	}
	probeTicker := time.NewTicker(probeInterval)
	defer probeTicker.Stop()

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	stopDebounce := func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer = nil
			debounceCh = nil
		}
	}
	defer stopDebounce()

	for {
		select {
		case <-ctx.Done():
			return
		case <-m.notifyCh:
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(m.opts.Debounce)
				debounceCh = debounceTimer.C
			} else {
				debounceTimer.Reset(m.opts.Debounce)
			}
		case <-debounceCh:
			debounceTimer = nil
			debounceCh = nil
			m.refresh()
		case <-pollTicker.C:
			m.refresh()
		case <-probeTicker.C:
			m.runRecoveryProbes(ctx)
		}
	}
}

func (m *windowsMonitor) refresh() {
	ifaces, err := m.opts.DiscoverFunc()
	if err != nil {
		return
	}
	m.mu.Lock()
	events := m.tracker.ApplySnapshot(time.Now(), ifaces, true)
	m.mu.Unlock()

	for _, ev := range events {
		m.emit(ev)
	}
}

func (m *windowsMonitor) runRecoveryProbes(ctx context.Context) {
	if m.opts.ProbeFunc == nil {
		return
	}
	m.mu.Lock()
	due := m.tracker.DueRecoveryProbes(time.Now())
	m.mu.Unlock()

	for _, ifc := range due {
		if ctx.Err() != nil {
			return
		}
		pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := m.opts.ProbeFunc(pCtx, ifc)
		cancel()
		if err == nil {
			m.ReportSuccess(ifc.StableID())
		} else {
			m.ReportFailure(ifc.StableID(), err.Error())
		}
	}
}

func (m *windowsMonitor) emit(ev InterfaceEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	for ch := range m.subs {
		select {
		case ch <- ev:
		default:
			close(ch)
			delete(m.subs, ch)
		}
	}
	select {
	case m.eventsCh <- ev:
	default:
	}
}
