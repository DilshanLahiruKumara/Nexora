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

// PostQueueAction defines an optional OS or daemon action after a queue drains.
type PostQueueAction string

const (
	ActionNone       PostQueueAction = "none"
	ActionExitDaemon PostQueueAction = "exit_daemon"
	ActionSleep      PostQueueAction = "sleep"
	ActionShutdown   PostQueueAction = "shutdown"
)

// DownloadQueue configures a named IDM-style queue with Sun–Sat day-of-week
// scheduling, time windows, concurrency, retries, and post-queue actions.
type DownloadQueue struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Builtin          bool            `json:"builtin"`
	Enabled          bool            `json:"enabled"`
	WindowEnabled    bool            `json:"window_enabled"`
	Days             []int           `json:"days,omitempty"` // 0=Sun..6=Sat; empty=every day
	StartHHMM        string          `json:"start_hhmm"`
	StopHHMM         string          `json:"stop_hhmm"`
	MaxConcurrent    int             `json:"max_concurrent"`
	MaxRetries       int             `json:"max_retries"`
	PeriodicCheckMin int             `json:"periodic_check_min"`
	PostAction       PostQueueAction `json:"post_action"`
}

// BuiltinQueues returns Nexora's default Main and Night queues.
func BuiltinQueues() []DownloadQueue {
	return []DownloadQueue{
		{
			ID:            "main",
			Name:          "Main Queue",
			Builtin:       true,
			Enabled:       true,
			WindowEnabled: false,
			Days:          []int{0, 1, 2, 3, 4, 5, 6},
			StartHHMM:     "00:00",
			StopHHMM:      "23:59",
			MaxConcurrent: 3,
			MaxRetries:    2,
			PostAction:    ActionNone,
		},
		{
			ID:               "night",
			Name:             "Night Queue",
			Builtin:          true,
			Enabled:          true,
			WindowEnabled:    true,
			Days:             []int{0, 1, 2, 3, 4, 5, 6},
			StartHHMM:        "00:00",
			StopHHMM:         "08:00",
			MaxConcurrent:    2,
			MaxRetries:       3,
			PeriodicCheckMin: 5,
			PostAction:       ActionNone,
		},
	}
}

// IsActiveAt reports whether q permits starting queued jobs at now.
func (q DownloadQueue) IsActiveAt(now time.Time) bool {
	if !q.Enabled {
		return false
	}
	if !q.WindowEnabled {
		return true
	}
	if len(q.Days) > 0 {
		today := int(now.Weekday())
		dayAllowed := false
		for _, d := range q.Days {
			if d == today {
				dayAllowed = true
				break
			}
		}
		if !dayAllowed {
			return false
		}
	}
	return (TimeWindow{
		Enabled:   true,
		StartHHMM: q.StartHHMM,
		EndHHMM:   q.StopHHMM,
	}).IsWithinWindow(now)
}

// PowerActionExecutor runs post-queue sleep/shutdown commands only when OptIn
// is explicitly true, with an injectable runner for dry-run unit tests.
type PowerActionExecutor struct {
	OptIn  bool
	Runner func(name string, args ...string) error
}

// Execute triggers action if OptIn is true and action is sleep or shutdown.
func (p PowerActionExecutor) Execute(action PostQueueAction) error {
	if !p.OptIn || action == "" || action == ActionNone || action == ActionExitDaemon {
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
