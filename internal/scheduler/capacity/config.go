// Package capacity provides types and pure functions for the capacity-controlled
// dispatch scheduler. The impure orchestration (dispatch loop, enqueue, epic/convoy
// resolution) stays in cmd but uses types and pure functions from this package.
package capacity

import "time"

// SchedulerConfig configures the capacity scheduler for polecat dispatch.
// This is a town-wide setting (not per-rig) because capacity control is host-wide:
// API rate limits, memory, and CPU are shared resources across all rigs.
//
// Behavior is driven entirely by MaxPolecats:
//   -1 (default): direct dispatch — gt sling works as before, near-zero overhead
//    0:           direct dispatch (same as -1)
//    N > 0:       deferred dispatch — labels/metadata applied, daemon dispatches
type SchedulerConfig struct {
	// MaxPolecats is the max concurrent polecats across ALL rigs.
	// Includes both scheduler-dispatched and directly-slung polecats.
	// nil/absent = default (-1, direct dispatch). 0 = direct dispatch (same as -1).
	// N > 0 = deferred dispatch with capacity control.
	MaxPolecats *int `json:"max_polecats,omitempty"`

	// MaxPolecatsPerRig limits concurrent polecats for any single rig.
	// 0 or nil means no per-rig limit (only the global MaxPolecats applies).
	MaxPolecatsPerRig *int `json:"max_polecats_per_rig,omitempty"`

	// BatchSize is the number of beads to dispatch per heartbeat tick.
	// Limits spawn rate per 3-minute cycle.
	// nil/absent = default (1). Explicit 0 is rejected by config setter.
	BatchSize *int `json:"batch_size,omitempty"`

	// SpawnDelay is the delay between spawns to prevent Dolt lock contention.
	// Default: "0s".
	SpawnDelay string `json:"spawn_delay,omitempty"`

	// PriorityQueue enables priority-aware dispatch ordering.
	// When true, beads with priority "critical" dispatch before "normal".
	// Default: false.
	PriorityQueue bool `json:"priority_queue,omitempty"`

	// WorkHours configures time-based scheduling to defer non-urgent work
	// outside of configured working hours (saves overnight credits).
	WorkHours *WorkHoursConfig `json:"work_hours,omitempty"`

	// Backpressure configures queue depth limits to prevent unbounded queue growth.
	Backpressure *BackpressureConfig `json:"backpressure,omitempty"`
}

// WorkHoursConfig defines a time window during which non-urgent work is dispatched.
// Outside this window, only beads with priority "critical" are dispatched.
type WorkHoursConfig struct {
	// Enabled turns work-hours enforcement on/off. Default: false.
	Enabled bool `json:"enabled,omitempty"`

	// Start is the start of the work window in HH:MM format (24h). Default: "09:00".
	Start string `json:"start,omitempty"`

	// End is the end of the work window in HH:MM format (24h). Default: "18:00".
	End string `json:"end,omitempty"`

	// Timezone is the IANA timezone for work hours. Default: "UTC".
	Timezone string `json:"timezone,omitempty"`

	// AllowUrgentOutsideHours allows critical-priority beads to dispatch
	// outside work hours. Default: true.
	AllowUrgentOutsideHours *bool `json:"allow_urgent_outside_hours,omitempty"`
}

// BackpressureConfig configures queue depth limits.
type BackpressureConfig struct {
	// Enabled turns backpressure enforcement on/off. Default: false.
	Enabled bool `json:"enabled,omitempty"`

	// QueueDepthWarning is the queue depth at which a warning is emitted.
	// Default: 10.
	QueueDepthWarning *int `json:"queue_depth_warning,omitempty"`

	// QueueDepthLimit is the queue depth at which new slings are rejected.
	// Default: 20.
	QueueDepthLimit *int `json:"queue_depth_limit,omitempty"`
}

// DefaultSchedulerConfig returns a SchedulerConfig with sensible defaults.
// MaxPolecats=-1 means direct dispatch (no scheduler overhead).
func DefaultSchedulerConfig() *SchedulerConfig {
	defaultMax := -1
	defaultBatch := 1
	return &SchedulerConfig{
		MaxPolecats: &defaultMax,
		BatchSize:   &defaultBatch,
		SpawnDelay:  "0s",
	}
}

// GetMaxPolecats returns MaxPolecats or the default (-1, direct dispatch) if unset.
func (c *SchedulerConfig) GetMaxPolecats() int {
	if c == nil || c.MaxPolecats == nil {
		return -1
	}
	return *c.MaxPolecats
}

// GetBatchSize returns BatchSize or the default (1) if unset.
func (c *SchedulerConfig) GetBatchSize() int {
	if c == nil || c.BatchSize == nil {
		return 1
	}
	return *c.BatchSize
}

// GetSpawnDelay returns SpawnDelay as a duration, defaulting to 0s.
func (c *SchedulerConfig) GetSpawnDelay() time.Duration {
	if c == nil || c.SpawnDelay == "" {
		return 0
	}
	return ParseDurationOrDefault(c.SpawnDelay, 0)
}

// GetMaxPolecatsPerRig returns MaxPolecatsPerRig or 0 (no limit) if unset.
func (c *SchedulerConfig) GetMaxPolecatsPerRig() int {
	if c == nil || c.MaxPolecatsPerRig == nil {
		return 0
	}
	return *c.MaxPolecatsPerRig
}

// IsDeferred returns true when the scheduler is configured for deferred dispatch
// (max_polecats > 0). Returns false for direct dispatch (-1) and disabled (0).
func (c *SchedulerConfig) IsDeferred() bool {
	return c.GetMaxPolecats() > 0
}

// IsPriorityQueue returns true when priority-aware dispatch ordering is enabled.
func (c *SchedulerConfig) IsPriorityQueue() bool {
	if c == nil {
		return false
	}
	return c.PriorityQueue
}

// GetWorkHours returns the work hours config, never nil.
func (c *SchedulerConfig) GetWorkHours() *WorkHoursConfig {
	if c == nil || c.WorkHours == nil {
		return &WorkHoursConfig{}
	}
	return c.WorkHours
}

// GetBackpressure returns the backpressure config, never nil.
func (c *SchedulerConfig) GetBackpressure() *BackpressureConfig {
	if c == nil || c.Backpressure == nil {
		return &BackpressureConfig{}
	}
	return c.Backpressure
}

// IsWithinWorkHours returns true if the current time is within configured work hours.
// Always returns true when work hours are disabled.
func (c *WorkHoursConfig) IsWithinWorkHours(now time.Time) bool {
	if c == nil || !c.Enabled {
		return true
	}

	loc := time.UTC
	if c.Timezone != "" {
		if l, err := time.LoadLocation(c.Timezone); err == nil {
			loc = l
		}
	}

	localNow := now.In(loc)
	startH, startM := c.parseTime(c.Start, 9, 0)
	endH, endM := c.parseTime(c.End, 18, 0)

	nowMinutes := localNow.Hour()*60 + localNow.Minute()
	startMinutes := startH*60 + startM
	endMinutes := endH*60 + endM

	if startMinutes <= endMinutes {
		return nowMinutes >= startMinutes && nowMinutes < endMinutes
	}
	// Overnight window (e.g., 22:00-06:00)
	return nowMinutes >= startMinutes || nowMinutes < endMinutes
}

// AllowUrgentOutsideHoursV returns whether critical-priority beads can dispatch
// outside work hours. Defaults to true.
func (c *WorkHoursConfig) AllowUrgentOutsideHoursV() bool {
	if c == nil || c.AllowUrgentOutsideHours == nil {
		return true
	}
	return *c.AllowUrgentOutsideHours
}

// parseTime parses "HH:MM" format, returning defaults on parse failure.
func (c *WorkHoursConfig) parseTime(s string, defaultH, defaultM int) (int, int) {
	if s == "" {
		return defaultH, defaultM
	}
	var h, m int
	n, _ := parseHHMM(s)
	if n == 0 {
		return defaultH, defaultM
	}
	h = n / 60
	m = n % 60
	return h, m
}

// parseHHMM parses "HH:MM" and returns total minutes, or 0 on error.
func parseHHMM(s string) (int, error) {
	if len(s) < 4 || len(s) > 5 {
		return 0, nil
	}
	var h, m int
	for i, c := range s {
		if c == ':' {
			continue
		}
		if c < '0' || c > '9' {
			return 0, nil
		}
		_ = i
	}
	// Simple parse
	if len(s) == 5 && s[2] == ':' {
		h = int(s[0]-'0')*10 + int(s[1]-'0')
		m = int(s[3]-'0')*10 + int(s[4]-'0')
	} else if len(s) == 4 && s[1] == ':' {
		h = int(s[0] - '0')
		m = int(s[2]-'0')*10 + int(s[3]-'0')
	} else {
		return 0, nil
	}
	if h > 23 || m > 59 {
		return 0, nil
	}
	return h*60 + m, nil
}

// QueueDepthWarningV returns the queue depth warning threshold, defaulting to 10.
func (c *BackpressureConfig) QueueDepthWarningV() int {
	if c == nil || c.QueueDepthWarning == nil {
		return 10
	}
	return *c.QueueDepthWarning
}

// QueueDepthLimitV returns the queue depth limit, defaulting to 20.
func (c *BackpressureConfig) QueueDepthLimitV() int {
	if c == nil || c.QueueDepthLimit == nil {
		return 20
	}
	return *c.QueueDepthLimit
}

// ParseDurationOrDefault parses a Go duration string, returning fallback on error or empty input.
func ParseDurationOrDefault(s string, fallback time.Duration) time.Duration {
	if s == "" {
		return fallback
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return fallback
	}
	return d
}
