//go:build windows

package storage

import (
	"runtime"
	"sync"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     uintptr = 0x80000000
	esSystemRequired uintptr = 0x00000001
)

var (
	kernel32DLL                 = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32DLL.NewProc("SetThreadExecutionState")
)

// SleepGuard prevents Windows from entering system sleep while an active
// download holds it, executing SetThreadExecutionState on a locked OS thread.
type SleepGuard struct {
	mu      sync.Mutex
	active  bool
	reqCh   chan bool
	doneCh  chan struct{}
	started bool
}

// NewSleepGuard creates a SleepGuard.
func NewSleepGuard() *SleepGuard {
	return &SleepGuard{}
}

// Acquire enables ES_CONTINUOUS | ES_SYSTEM_REQUIRED on the dedicated thread.
func (g *SleepGuard) Acquire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active {
		return
	}
	if !g.started {
		g.reqCh = make(chan bool)
		g.doneCh = make(chan struct{})
		g.started = true
		go g.run()
	}
	g.reqCh <- true
	g.active = true
}

// Release clears the system-required execution state and stops the helper thread.
func (g *SleepGuard) Release() {
	g.mu.Lock()
	if !g.started {
		g.mu.Unlock()
		return
	}
	reqCh := g.reqCh
	doneCh := g.doneCh
	g.active = false
	g.started = false
	g.mu.Unlock()

	reqCh <- false
	close(reqCh)
	<-doneCh
}

func (g *SleepGuard) run() {
	// SetThreadExecutionState applies per-thread on Windows, so pin this goroutine.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(g.doneCh)

	for enable := range g.reqCh {
		if enable {
			_, _, _ = procSetThreadExecutionState.Call(esContinuous | esSystemRequired)
		} else {
			_, _, _ = procSetThreadExecutionState.Call(esContinuous)
		}
	}
}
