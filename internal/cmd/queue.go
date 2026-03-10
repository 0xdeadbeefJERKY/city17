package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/beads"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/scheduler/capacity"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/workspace"
)

var (
	queueJSON bool
)

var queueCmd = &cobra.Command{
	Use:     "queue",
	GroupID: GroupWork,
	Short:   "View and manage the dispatch queue",
	Long: `View and manage the scheduler dispatch queue.

Shows all scheduled beads with priority, wait time, and rig target.
Provides queue health metrics including depth warnings and work-hours status.

Subcommands:
  gt queue              # Show queue contents and health
  gt queue promote <id> # Promote a bead to critical priority
  gt queue demote <id>  # Demote a bead to normal priority

Related:
  gt scheduler status   # Full scheduler state
  gt scheduler list     # Detailed bead listing
  gt scheduler clear    # Remove beads from scheduler`,
	RunE: runQueue,
}

var queuePromoteCmd = &cobra.Command{
	Use:   "promote <bead-id>",
	Short: "Promote a bead to critical priority",
	Long: `Promote a scheduled bead to critical priority.

Critical-priority beads dispatch before normal beads and can bypass
work-hours restrictions.`,
	Args: cobra.ExactArgs(1),
	RunE: runQueuePromote,
}

var queueDemoteCmd = &cobra.Command{
	Use:   "demote <bead-id>",
	Short: "Demote a bead to normal priority",
	Args:  cobra.ExactArgs(1),
	RunE:  runQueueDemote,
}

func init() {
	queueCmd.Flags().BoolVar(&queueJSON, "json", false, "Output as JSON")

	queueCmd.AddCommand(queuePromoteCmd)
	queueCmd.AddCommand(queueDemoteCmd)

	rootCmd.AddCommand(queueCmd)
}

// queueEntry holds queue display info.
type queueEntry struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	TargetRig string `json:"target_rig"`
	Priority  string `json:"priority"`
	WaitTime  string `json:"wait_time"`
	Blocked   bool   `json:"blocked,omitempty"`
}

// queueHealth holds queue health metrics.
type queueHealth struct {
	Depth          int    `json:"depth"`
	DepthLimit     int    `json:"depth_limit,omitempty"`
	DepthWarning   int    `json:"depth_warning,omitempty"`
	Status         string `json:"status"` // ok, warning, full
	WorkHoursMode  string `json:"work_hours_mode,omitempty"`
	PriorityQueue  bool   `json:"priority_queue"`
	CriticalCount  int    `json:"critical_count"`
	NormalCount    int    `json:"normal_count"`
	BlockedCount   int    `json:"blocked_count"`
	ActivePolecats int    `json:"active_polecats"`
}

// queueOutput is the JSON output structure.
type queueOutput struct {
	Health  queueHealth  `json:"health"`
	Entries []queueEntry `json:"entries"`
}

func runQueue(_ *cobra.Command, _ []string) error {
	townRoot, err := workspace.FindFromCwdOrError()
	if err != nil {
		return err
	}

	// Load scheduler config
	settingsPath := config.TownSettingsPath(townRoot)
	settings, err := config.LoadOrCreateTownSettings(settingsPath)
	if err != nil {
		return fmt.Errorf("loading town settings: %w", err)
	}

	schedulerCfg := settings.Scheduler
	if schedulerCfg == nil {
		schedulerCfg = capacity.DefaultSchedulerConfig()
	}

	if !schedulerCfg.IsDeferred() {
		fmt.Println("Scheduler is in direct dispatch mode (no queue).")
		fmt.Println("Enable deferred dispatch with: gt config set scheduler.max_polecats <N>")
		return nil
	}

	// Get scheduled beads
	scheduled, err := listScheduledBeads(townRoot)
	if err != nil {
		return fmt.Errorf("listing scheduled beads: %w", err)
	}

	// Get all sling contexts for wait time calculation
	allContexts, _ := listAllSlingContexts(townRoot)
	waitTimes := make(map[string]string)
	for _, ctx := range allContexts {
		fields := capacity.ParseSlingContextFieldsFromJSON(ctx.Description)
		if fields != nil && fields.EnqueuedAt != "" {
			if t, err := time.Parse(time.RFC3339, fields.EnqueuedAt); err == nil {
				waitTimes[fields.WorkBeadID] = formatWaitTime(time.Since(t))
			}
		}
	}

	// Build entries
	entries := make([]queueEntry, 0, len(scheduled))
	criticalCount := 0
	normalCount := 0
	blockedCount := 0

	for _, b := range scheduled {
		pri := b.Priority
		if pri == "" {
			pri = capacity.PriorityNormal
		}
		if pri == capacity.PriorityCritical {
			criticalCount++
		} else {
			normalCount++
		}
		if b.Blocked {
			blockedCount++
		}

		wt := waitTimes[b.ID]
		if wt == "" {
			wt = "unknown"
		}

		entries = append(entries, queueEntry{
			ID:        b.ID,
			Title:     b.Title,
			TargetRig: b.TargetRig,
			Priority:  pri,
			WaitTime:  wt,
			Blocked:   b.Blocked,
		})
	}

	// Sort: critical first, then by wait time (longest first)
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Priority != entries[j].Priority {
			return entries[i].Priority == capacity.PriorityCritical
		}
		return false // preserve existing order
	})

	// Build health
	bp := schedulerCfg.GetBackpressure()
	wh := schedulerCfg.GetWorkHours()

	depthLimit := 0
	depthWarning := 0
	healthStatus := "ok"
	if bp.Enabled {
		depthLimit = bp.QueueDepthLimitV()
		depthWarning = bp.QueueDepthWarningV()
		if len(scheduled) >= depthLimit {
			healthStatus = "full"
		} else if len(scheduled) >= depthWarning {
			healthStatus = "warning"
		}
	}

	workHoursMode := "disabled"
	if wh.Enabled {
		if wh.IsWithinWorkHours(time.Now()) {
			workHoursMode = "active"
		} else {
			workHoursMode = "outside"
		}
	}

	health := queueHealth{
		Depth:          len(scheduled),
		DepthLimit:     depthLimit,
		DepthWarning:   depthWarning,
		Status:         healthStatus,
		WorkHoursMode:  workHoursMode,
		PriorityQueue:  schedulerCfg.IsPriorityQueue(),
		CriticalCount:  criticalCount,
		NormalCount:    normalCount,
		BlockedCount:   blockedCount,
		ActivePolecats: countActivePolecats(),
	}

	if queueJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(queueOutput{Health: health, Entries: entries})
	}

	// Human output
	fmt.Printf("%s\n\n", style.Bold.Render("Dispatch Queue"))

	// Health summary
	statusStr := "ok"
	switch healthStatus {
	case "warning":
		statusStr = style.Warning.Render("WARNING")
	case "full":
		statusStr = style.Warning.Render("FULL")
	}
	fmt.Printf("  Depth:     %d", len(scheduled))
	if depthLimit > 0 {
		fmt.Printf("/%d", depthLimit)
	}
	fmt.Printf(" (%s)\n", statusStr)
	fmt.Printf("  Active:    %d polecats\n", health.ActivePolecats)

	if criticalCount > 0 {
		fmt.Printf("  Priority:  %d critical, %d normal\n", criticalCount, normalCount)
	}
	if blockedCount > 0 {
		fmt.Printf("  Blocked:   %d\n", blockedCount)
	}

	if wh.Enabled {
		whStr := "within hours"
		if workHoursMode == "outside" {
			whStr = style.Warning.Render("outside hours") + " (critical only)"
		}
		fmt.Printf("  Work hours: %s\n", whStr)
	}

	if schedulerCfg.IsPriorityQueue() {
		fmt.Printf("  Ordering:  priority-aware\n")
	}

	fmt.Println()

	if len(entries) == 0 {
		fmt.Println("  Queue is empty.")
		return nil
	}

	// Group by rig
	byRig := make(map[string][]queueEntry)
	var rigOrder []string
	for _, e := range entries {
		if _, seen := byRig[e.TargetRig]; !seen {
			rigOrder = append(rigOrder, e.TargetRig)
		}
		byRig[e.TargetRig] = append(byRig[e.TargetRig], e)
	}

	for _, rig := range rigOrder {
		beads := byRig[rig]
		fmt.Printf("  %s (%d):\n", style.Bold.Render(rig), len(beads))
		for _, b := range beads {
			indicator := "○"
			if b.Blocked {
				indicator = "⏸"
			}
			priTag := ""
			if b.Priority == capacity.PriorityCritical {
				priTag = " " + style.Warning.Render("[critical]")
			}
			fmt.Printf("    %s %s: %s%s  (%s)\n", indicator, b.ID, b.Title, priTag, style.Dim.Render(b.WaitTime))
		}
		fmt.Println()
	}

	return nil
}

func runQueuePromote(_ *cobra.Command, args []string) error {
	return setBeadPriority(args[0], capacity.PriorityCritical)
}

func runQueueDemote(_ *cobra.Command, args []string) error {
	return setBeadPriority(args[0], capacity.PriorityNormal)
}

// setBeadPriority changes the priority of a scheduled bead's sling context.
func setBeadPriority(beadID, priority string) error {
	townRoot, err := workspace.FindFromCwdOrError()
	if err != nil {
		return err
	}

	allContexts, err := listAllSlingContexts(townRoot)
	if err != nil {
		return fmt.Errorf("listing sling contexts: %w", err)
	}

	for _, ctx := range allContexts {
		fields := capacity.ParseSlingContextFieldsFromJSON(ctx.Description)
		if fields == nil || fields.WorkBeadID != beadID {
			continue
		}

		oldPri := fields.GetPriority()
		if oldPri == priority {
			fmt.Printf("%s %s is already %s priority\n", style.Dim.Render("○"), beadID, priority)
			return nil
		}

		fields.Priority = priority

		townBeads := newTownBeads(townRoot)
		if err := townBeads.UpdateSlingContextFields(ctx.ID, fields); err != nil {
			return fmt.Errorf("updating sling context: %w", err)
		}

		verb := "Promoted"
		if priority == capacity.PriorityNormal {
			verb = "Demoted"
		}
		fmt.Printf("%s %s %s to %s priority\n", style.Bold.Render("✓"), verb, beadID, priority)
		return nil
	}

	return fmt.Errorf("bead %s not found in scheduler queue", beadID)
}

// newTownBeads creates a beads instance for the town root.
func newTownBeads(townRoot string) *beads.Beads {
	return beads.NewWithBeadsDir(townRoot, filepath.Join(townRoot, ".beads"))
}

// formatWaitTime formats a duration into a human-readable wait time.
func formatWaitTime(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m > 0 {
			return fmt.Sprintf("%dh%dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
