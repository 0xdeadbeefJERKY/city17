package capacity

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// PendingBead represents a bead that is scheduled and ready for dispatch evaluation.
type PendingBead struct {
	ID          string             // Context bead ID (sling context)
	WorkBeadID  string             // The actual work bead ID
	Title       string
	TargetRig   string
	Description string
	Labels      []string
	Context     *SlingContextFields // Parsed sling params from context bead
}

// Priority constants for bead dispatch ordering.
const (
	// PriorityCritical beads dispatch before normal beads and outside work hours.
	PriorityCritical = "critical"
	// PriorityNormal is the default priority for beads.
	PriorityNormal = "normal"
)

// SlingContextFields holds scheduling parameters stored on a sling context bead.
// JSON-serialized as the context bead's description.
type SlingContextFields struct {
	Version          int    `json:"version"`
	WorkBeadID       string `json:"work_bead_id"`
	TargetRig        string `json:"target_rig"`
	Formula          string `json:"formula,omitempty"`
	Args             string `json:"args,omitempty"`
	Vars             string `json:"vars,omitempty"`
	EnqueuedAt       string `json:"enqueued_at"`
	Merge            string `json:"merge,omitempty"`
	Convoy           string `json:"convoy,omitempty"`
	BaseBranch       string `json:"base_branch,omitempty"`
	NoMerge          bool   `json:"no_merge,omitempty"`
	Account          string `json:"account,omitempty"`
	Agent            string `json:"agent,omitempty"`
	HookRawBead      bool   `json:"hook_raw_bead,omitempty"`
	Owned            bool   `json:"owned,omitempty"`
	Mode             string `json:"mode,omitempty"`
	Priority         string `json:"priority,omitempty"`
	DispatchFailures int    `json:"dispatch_failures,omitempty"`
	LastFailure      string `json:"last_failure,omitempty"`
}

// ParseSlingContextFieldsFromJSON parses sling context fields from a JSON string.
// Returns nil on parse failure.
func ParseSlingContextFieldsFromJSON(jsonStr string) *SlingContextFields {
	var fields SlingContextFields
	if err := json.Unmarshal([]byte(jsonStr), &fields); err != nil {
		return nil
	}
	return &fields
}

// GetPriority returns the bead's priority, defaulting to PriorityNormal.
func (f *SlingContextFields) GetPriority() string {
	if f == nil || f.Priority == "" {
		return PriorityNormal
	}
	return f.Priority
}

// IsCritical returns true if this bead has critical priority.
func (f *SlingContextFields) IsCritical() bool {
	return f.GetPriority() == PriorityCritical
}

// LabelSlingContext is the label used to identify sling context beads.
const LabelSlingContext = "gt:sling-context"

// DispatchPlan is the output of PlanDispatch — what to dispatch and why.
type DispatchPlan struct {
	ToDispatch []PendingBead
	Skipped    int
	Reason     string // "capacity" | "batch" | "ready" | "none"
}

// FailureAction indicates what to do after a dispatch failure.
type FailureAction int

const (
	// FailureRetry means the bead should be retried on the next cycle.
	FailureRetry FailureAction = iota
	// FailureQuarantine means the bead should be marked as permanently failed.
	FailureQuarantine
)

// ReadinessFilter is a function that filters pending beads to those ready for dispatch.
type ReadinessFilter func(pending []PendingBead) []PendingBead

// FailurePolicy is a function that determines what to do after N failures.
type FailurePolicy func(failures int) FailureAction

// AllReady is a ReadinessFilter that passes all beads through (no filtering).
func AllReady(pending []PendingBead) []PendingBead {
	return pending
}

// BlockerAware returns a ReadinessFilter that only passes beads whose WorkBeadID
// appears in the readyIDs set (i.e., beads whose work bead has no unresolved blockers).
func BlockerAware(readyIDs map[string]bool) ReadinessFilter {
	return func(pending []PendingBead) []PendingBead {
		var result []PendingBead
		for _, b := range pending {
			if readyIDs[b.WorkBeadID] {
				result = append(result, b)
			}
		}
		return result
	}
}

// PlanDispatch computes which beads to dispatch given capacity constraints.
// availableCapacity: free slots (positive = that many slots, <= 0 = no capacity).
// batchSize: max beads per cycle.
// ready: beads that passed readiness filtering.
func PlanDispatch(availableCapacity, batchSize int, ready []PendingBead) DispatchPlan {
	if len(ready) == 0 {
		return DispatchPlan{Reason: "none"}
	}

	if availableCapacity <= 0 {
		return DispatchPlan{
			Skipped: len(ready),
			Reason:  "capacity",
		}
	}

	// Dispatch up to the smallest of capacity, batchSize, and readyBeads count
	toDispatch := batchSize
	if availableCapacity < toDispatch {
		toDispatch = availableCapacity
	}
	if len(ready) < toDispatch {
		toDispatch = len(ready)
	}

	reason := "batch"
	if availableCapacity < batchSize && availableCapacity < len(ready) {
		reason = "capacity"
	}
	if len(ready) < batchSize && len(ready) < availableCapacity {
		reason = "ready"
	}

	return DispatchPlan{
		ToDispatch: ready[:toDispatch],
		Skipped:    len(ready) - toDispatch,
		Reason:     reason,
	}
}

// NoRetryPolicy returns a FailurePolicy that always quarantines on first failure.
func NoRetryPolicy() FailurePolicy {
	return func(failures int) FailureAction {
		return FailureQuarantine
	}
}

// CircuitBreakerPolicy returns a FailurePolicy that retries up to maxFailures
// times, then quarantines.
func CircuitBreakerPolicy(maxFailures int) FailurePolicy {
	return func(failures int) FailureAction {
		if failures >= maxFailures {
			return FailureQuarantine
		}
		return FailureRetry
	}
}

// FilterCircuitBroken removes beads that have exceeded the maximum dispatch
// failures threshold. Returns the filtered list and the count of removed beads.
func FilterCircuitBroken(beads []PendingBead, maxFailures int) ([]PendingBead, int) {
	var result []PendingBead
	removed := 0
	for _, b := range beads {
		if b.Context != nil && b.Context.DispatchFailures >= maxFailures {
			removed++
			continue
		}
		result = append(result, b)
	}
	return result, removed
}

// DispatchParams captures what the scheduler needs to tell the dispatcher.
// Mirrors the relevant fields from cmd.SlingParams but is scheduler-owned.
type DispatchParams struct {
	BeadID      string
	FormulaName string
	RigName     string
	Args        string
	Vars        []string
	Merge       string
	BaseBranch  string
	Account     string
	Agent       string
	Mode        string
	NoMerge     bool
	HookRawBead bool
}

// ReconstructFromContext builds DispatchParams from sling context fields.
func ReconstructFromContext(ctx *SlingContextFields) DispatchParams {
	p := DispatchParams{
		BeadID:      ctx.WorkBeadID,
		RigName:     ctx.TargetRig,
		FormulaName: ctx.Formula,
		Args:        ctx.Args,
		Merge:       ctx.Merge,
		BaseBranch:  ctx.BaseBranch,
		Account:     ctx.Account,
		Agent:       ctx.Agent,
		Mode:        ctx.Mode,
		NoMerge:     ctx.NoMerge,
		HookRawBead: ctx.HookRawBead,
	}
	if ctx.Vars != "" {
		p.Vars = splitVars(ctx.Vars)
	}
	return p
}

// splitVars splits a newline-separated vars string into individual key=value pairs.
func splitVars(vars string) []string {
	if vars == "" {
		return nil
	}
	var result []string
	for _, line := range strings.Split(vars, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			result = append(result, line)
		}
	}
	return result
}

// SortByPriority sorts pending beads so critical-priority beads come first,
// then by enqueue time (oldest first) within each priority level.
func SortByPriority(beads []PendingBead) {
	sort.SliceStable(beads, func(i, j int) bool {
		pi := PriorityNormal
		pj := PriorityNormal
		if beads[i].Context != nil {
			pi = beads[i].Context.GetPriority()
		}
		if beads[j].Context != nil {
			pj = beads[j].Context.GetPriority()
		}
		if pi != pj {
			// Critical sorts before normal
			return pi == PriorityCritical
		}
		// Same priority: sort by enqueue time (oldest first)
		if beads[i].Context != nil && beads[j].Context != nil {
			return beads[i].Context.EnqueuedAt < beads[j].Context.EnqueuedAt
		}
		return false
	})
}

// FilterWorkHours filters beads based on work hours configuration.
// When outside work hours, only critical-priority beads pass through
// (if AllowUrgentOutsideHours is true). All beads pass when within work hours.
func FilterWorkHours(beads []PendingBead, workHours *WorkHoursConfig, now time.Time) []PendingBead {
	if workHours == nil || !workHours.Enabled {
		return beads
	}
	if workHours.IsWithinWorkHours(now) {
		return beads
	}
	// Outside work hours — only allow critical if configured
	if !workHours.AllowUrgentOutsideHoursV() {
		return nil
	}
	var result []PendingBead
	for _, b := range beads {
		if b.Context != nil && b.Context.IsCritical() {
			result = append(result, b)
		}
	}
	return result
}

// FilterPerRigCapacity filters beads to respect per-rig capacity limits.
// activePerRig maps rig name → count of active polecats for that rig.
// maxPerRig is the per-rig limit (0 = no limit).
func FilterPerRigCapacity(beads []PendingBead, activePerRig map[string]int, maxPerRig int) []PendingBead {
	if maxPerRig <= 0 {
		return beads
	}
	// Track how many we've "allocated" per rig during this filter pass
	allocated := make(map[string]int)
	var result []PendingBead
	for _, b := range beads {
		rig := b.TargetRig
		current := activePerRig[rig] + allocated[rig]
		if current >= maxPerRig {
			continue
		}
		allocated[rig]++
		result = append(result, b)
	}
	return result
}
