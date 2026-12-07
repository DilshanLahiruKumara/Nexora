package queue

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// TimeWindow defines a daily start/end HH:MM schedule window.
type TimeWindow struct {
	Enabled   bool   `json:"enabled"`
	StartHHMM string `json:"start_hhmm"` // e.g. "00:00"
	EndHHMM   string `json:"end_hhmm"`   // e.g. "08:00"
}

// IsWithinWindow reports whether now falls inside [StartHHMM, EndHHMM).
// When Enabled is false, it always returns true. Handles midnight-wrapping
// windows such as 23:00-06:00.
func (w TimeWindow) IsWithinWindow(now time.Time) bool {
	if !w.Enabled {
		return true
	}
	startMin, ok1 := parseHHMM(w.StartHHMM)
	endMin, ok2 := parseHHMM(w.EndHHMM)
	if !ok1 || !ok2 || startMin == endMin {
		return true
	}

	curMin := now.Hour()*60 + now.Minute()
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	// Wraps past midnight (e.g. 23:00 to 06:00).
	return curMin >= startMin || curMin < endMin
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// PostQueueAction defines an optional OS power action after the queue drains.
type PostQueueAction string

const (
	ActionNone     PostQueueAction = "none"
	ActionSleep    PostQueueAction = "sleep"
	ActionShutdown PostQueueAction = "shutdown"
)

// PowerActionExecutor runs post-queue sleep/shutdown commands only when OptIn
// is explicitly true, with an injectable runner for dry-run unit tests.
type PowerActionExecutor struct {
	OptIn  bool
	Runner func(name string, args ...string) error
}

// Execute triggers action if OptIn is true and action is sleep or shutdown.
func (p PowerActionExecutor) Execute(action PostQueueAction) error {
	if !p.OptIn || action == "" || action == ActionNone {
		return nil
	}
	run := p.Runner
	if run == nil {
		run = func(name string, args ...string) error {
			return exec.Command(name, args...).Run()
		}
	}

	switch action {
	case ActionSleep:
		return run("rundll32.exe", "powrprof.dll,SetSuspendState", "0,1,0")
	case ActionShutdown:
		return run("shutdown", "/s", "/t", "60")
	default:
		return fmt.Errorf("unknown post-queue action %q", action)
	}
}
