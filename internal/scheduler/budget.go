package scheduler

// BudgetMode controls how metered / cellular / USB-tether interfaces are
// permitted to participate in multi-interface downloads.
type BudgetMode string

const (
	// BudgetPrimaryOnly uses unlimited interfaces exclusively (metered interfaces
	// never receive leases).
	BudgetPrimaryOnly BudgetMode = "primary_only"

	// BudgetTailRescue uses unlimited interfaces for the bulk of the download and
	// only engages metered interfaces to rescue the final tail (default >= 95%)
	// or stalled/orphaned blocks, strictly capped at MeteredCapBytes.
	BudgetTailRescue BudgetMode = "tail_rescue"

	// BudgetFullAggregate aggregates across all enabled interfaces immediately,
	// respecting each interface's configured data cap.
	BudgetFullAggregate BudgetMode = "full_aggregate"
)

const (
	DefaultTailThresholdPct = 0.95
	DefaultMeteredCapBytes  = 200 * 1024 * 1024 // 200 MiB
)

// BoostBudgetPolicy defines rule-driven data cap policies for metered uplinks.
type BoostBudgetPolicy struct {
	Mode             BudgetMode `json:"mode"`
	TailThresholdPct float64    `json:"tail_threshold_pct"`
	MeteredCapBytes  int64      `json:"metered_cap_bytes"`
	AllowStallRescue bool       `json:"allow_stall_rescue"`
}

// Normalize returns a copy of p with valid defaults applied.
func (p BoostBudgetPolicy) Normalize() BoostBudgetPolicy {
	out := p
	if out.Mode == "" {
		out.Mode = BudgetFullAggregate
	}
	if out.TailThresholdPct <= 0 || out.TailThresholdPct > 1.0 {
		out.TailThresholdPct = DefaultTailThresholdPct
	}
	if out.Mode == BudgetTailRescue && out.MeteredCapBytes <= 0 {
		out.MeteredCapBytes = DefaultMeteredCapBytes
	}
	return out
}

// XRayCell represents a single block or coalesced bin of blocks for the Live
// Per-Interface X-Ray block map in the Desktop UI.
type XRayCell struct {
	Index       int    `json:"index"`
	State       string `json:"state"` // "pending", "active", "done", "stolen"
	IfaceID     string `json:"iface_id,omitempty"`
	StartOffset int64  `json:"start_offset"`
	EndOffset   int64  `json:"end_offset"`
}
