package queue

import "github.com/nexora-dl/nexora/internal/scheduler"

// Recipe is a reusable 1-click download preset combining Boost Budget,
// Polite Mode, concurrency, scheduling, and auto-categorization.
type Recipe struct {
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	Description      string               `json:"description"`
	Builtin          bool                 `json:"builtin"`
	BudgetMode       scheduler.BudgetMode `json:"budget_mode"`
	TailThresholdPct float64              `json:"tail_threshold_pct"`
	MeteredCapBytes  int64                `json:"metered_cap_bytes"`
	MeteredLimitBps  int64                `json:"metered_limit_bps"`
	PoliteMode       bool                 `json:"polite_mode"`
	MaxConnsPerIface int                  `json:"max_conns_per_iface"`
	ScheduledOnly    bool                 `json:"scheduled_only"`
	ScheduleStart    string               `json:"schedule_start,omitempty"`
	ScheduleEnd      string               `json:"schedule_end,omitempty"`
	AutoCategorize   bool                 `json:"auto_categorize"`
}

// BuiltinRecipes returns Nexora's 4 built-in 1-click download recipes.
func BuiltinRecipes() []Recipe {
	return []Recipe{
		{
			ID:               "max-speed",
			Name:             "Max Speed Aggregate",
			Description:      "Aggregate all distinct-IP interfaces immediately with adaptive AIMD concurrency.",
			Builtin:          true,
			BudgetMode:       scheduler.BudgetFullAggregate,
			TailThresholdPct: 0.95,
			MeteredCapBytes:  0,
			PoliteMode:       false,
			MaxConnsPerIface: 16,
			AutoCategorize:   true,
		},
		{
			ID:               "mobile-saver",
			Name:             "Mobile Data Saver",
			Description:      "Use primary unlimited link first; engage metered tether only for final 5% tail (150 MiB cap, 2 MB/s limit).",
			Builtin:          true,
			BudgetMode:       scheduler.BudgetTailRescue,
			TailThresholdPct: 0.95,
			MeteredCapBytes:  150 * 1024 * 1024,
			MeteredLimitBps:  2 * 1000 * 1000,
			PoliteMode:       false,
			MaxConnsPerIface: 6,
			AutoCategorize:   true,
		},
		{
			ID:               "gaming-safe",
			Name:             "Gaming / Call Safe",
			Description:      "Primary link only with Polite Mode gateway RTT monitoring to keep latency spikes low.",
			Builtin:          true,
			BudgetMode:       scheduler.BudgetPrimaryOnly,
			TailThresholdPct: 0.95,
			PoliteMode:       true,
			MaxConnsPerIface: 4,
			AutoCategorize:   true,
		},
		{
			ID:               "night-unlimited",
			Name:             "Night Unlimited",
			Description:      "Schedule downloads for the 00:00-08:00 window at full multi-interface speed with auto-categorization.",
			Builtin:          true,
			BudgetMode:       scheduler.BudgetFullAggregate,
			TailThresholdPct: 0.95,
			PoliteMode:       false,
			MaxConnsPerIface: 16,
			ScheduledOnly:    true,
			ScheduleStart:    "00:00",
			ScheduleEnd:      "08:00",
			AutoCategorize:   true,
		},
	}
}
