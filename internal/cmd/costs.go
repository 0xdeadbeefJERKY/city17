// Package cmd provides CLI commands for the gt tool.
package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/beads"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/constants"
	"github.com/steveyegge/gastown/internal/session"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/tmux"
	"github.com/steveyegge/gastown/internal/workspace"
)

var (
	costsJSON    bool
	costsToday   bool
	costsWeek    bool
	costsByRole  bool
	costsByRig   bool
	costsVerbose bool

	// Record subcommand flags
	recordSession  string
	recordWorkItem string

	// Digest subcommand flags
	digestYesterday bool
	digestDate      string
	digestDryRun    bool

	// Migrate subcommand flags
	migrateDryRun bool

	// Analyze subcommand flags
	analyzeWeek bool
	analyzeDays int

	// Forecast subcommand flags
	forecastJSON bool
)

var costsCmd = &cobra.Command{
	Use:     "costs",
	GroupID: GroupDiag,
	Short:   "Show costs for running Claude sessions",
	Long: `Display costs for Claude Code sessions in Gas Town.

Costs are calculated from Claude Code transcript files at ~/.claude/projects/
by summing token usage from assistant messages and applying model-specific pricing.

Examples:
  gt costs              # Live costs from running sessions
  gt costs --today      # Today's costs from log file (not yet digested)
  gt costs --week       # This week's costs from digest beads + today's log
  gt costs --by-role    # Breakdown by role (polecat, witness, etc.)
  gt costs --by-rig     # Breakdown by rig
  gt costs --json       # Output as JSON
  gt costs -v           # Show debug output for failures

Subcommands:
  gt costs record       # Record session cost to local log file (Stop hook)
  gt costs digest       # Aggregate log entries into daily digest bead (Deacon patrol)
  gt costs forecast     # Projected daily spend at current burn rate
  gt costs analyze      # Token usage and cache efficiency analysis`,
	RunE: runCosts,
}

var costsRecordCmd = &cobra.Command{
	Use:   "record",
	Short: "Record session cost to local log file (called by Stop hook)",
	Long: `Record the final cost of a session to a local log file.

This command is intended to be called from a Claude Code Stop hook.
It reads token usage from the Claude Code transcript file (~/.claude/projects/...)
and calculates the cost based on model pricing, then appends it to
~/.gt/costs.jsonl. This is a simple append operation that never fails
due to database availability.

Session costs are aggregated daily by 'gt costs digest' into a single
permanent "Cost Report YYYY-MM-DD" bead for audit purposes.

Examples:
  gt costs record --session gt-gastown-toast
  gt costs record --session gt-gastown-toast --work-item gt-abc123`,
	RunE: runCostsRecord,
}

var costsDigestCmd = &cobra.Command{
	Use:   "digest",
	Short: "Aggregate session cost log entries into a daily digest bead",
	Long: `Aggregate session cost log entries into a permanent daily digest.

This command is intended to be run by Deacon patrol (daily) or manually.
It reads entries from ~/.gt/costs.jsonl for a target date, creates a single
aggregate "Cost Report YYYY-MM-DD" bead, then removes the source entries.

The resulting digest bead is permanent (synced via git) and provides
an audit trail without log-in-database pollution.

Examples:
  gt costs digest --yesterday   # Digest yesterday's costs (default for patrol)
  gt costs digest --date 2026-01-07  # Digest a specific date
  gt costs digest --yesterday --dry-run  # Preview without changes`,
	RunE: runCostsDigest,
}

var costsMigrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Migrate legacy session.ended beads to the new log-file architecture",
	Long: `Migrate legacy session.ended event beads to the new cost tracking system.

This command handles the transition from the old architecture (where each
session.ended event was a permanent bead) to the new log-file-based system.

The migration:
1. Finds all open session.ended event beads (should be none if auto-close worked)
2. Closes them with reason "migrated to log-file architecture"

Legacy beads remain in the database for historical queries but won't interfere
with the new log-file-based cost tracking.

Examples:
  gt costs migrate            # Migrate legacy beads
  gt costs migrate --dry-run  # Preview what would be migrated`,
	RunE: runCostsMigrate,
}

var costsSnapshotCmd = &cobra.Command{
	Use:   "snapshot",
	Short: "Snapshot current session costs to live cost file (called by hooks)",
	RunE:  runCostsSnapshot,
}

var costsLiveCmd = &cobra.Command{
	Use:   "live",
	Short: "Show real-time costs from all running sessions with model and daily totals",
	RunE:  runCostsLive,
}

func init() {
	rootCmd.AddCommand(costsCmd)
	costsCmd.Flags().BoolVar(&costsJSON, "json", false, "Output as JSON")
	costsCmd.Flags().BoolVar(&costsToday, "today", false, "Show today's total from session events")
	costsCmd.Flags().BoolVar(&costsWeek, "week", false, "Show this week's total from session events")
	costsCmd.Flags().BoolVar(&costsByRole, "by-role", false, "Show breakdown by role")
	costsCmd.Flags().BoolVar(&costsByRig, "by-rig", false, "Show breakdown by rig")
	costsCmd.Flags().BoolVarP(&costsVerbose, "verbose", "v", false, "Show debug output for failures")

	// Add record subcommand
	costsCmd.AddCommand(costsRecordCmd)
	costsRecordCmd.Flags().StringVar(&recordSession, "session", "", "Tmux session name to record")
	costsRecordCmd.Flags().StringVar(&recordWorkItem, "work-item", "", "Work item ID (bead) for attribution")

	// Add digest subcommand
	costsCmd.AddCommand(costsDigestCmd)
	costsDigestCmd.Flags().BoolVar(&digestYesterday, "yesterday", false, "Digest yesterday's costs (default for patrol)")
	costsDigestCmd.Flags().StringVar(&digestDate, "date", "", "Digest a specific date (YYYY-MM-DD)")
	costsDigestCmd.Flags().BoolVar(&digestDryRun, "dry-run", false, "Preview what would be done without making changes")

	// Add migrate subcommand
	costsCmd.AddCommand(costsMigrateCmd)
	costsMigrateCmd.Flags().BoolVar(&migrateDryRun, "dry-run", false, "Preview what would be migrated without making changes")

	// Add snapshot subcommand
	costsCmd.AddCommand(costsSnapshotCmd)

	// Add live subcommand
	costsCmd.AddCommand(costsLiveCmd)
	costsLiveCmd.Flags().BoolVar(&costsJSON, "json", false, "Output as JSON")

	// Add analyze subcommand
	costsCmd.AddCommand(costsAnalyzeCmd)
	costsAnalyzeCmd.Flags().BoolVar(&costsJSON, "json", false, "Output as JSON")
	costsAnalyzeCmd.Flags().BoolVar(&analyzeWeek, "week", false, "Analyze this week's costs (last 7 days)")
	costsAnalyzeCmd.Flags().IntVar(&analyzeDays, "days", 1, "Number of days to analyze")

	// Add forecast subcommand
	costsCmd.AddCommand(costsForecastCmd)
	costsForecastCmd.Flags().BoolVar(&forecastJSON, "json", false, "Output as JSON")
}

// SessionCost represents cost info for a single session.
type SessionCost struct {
	Session string  `json:"session"`
	Role    string  `json:"role"`
	Rig     string  `json:"rig,omitempty"`
	Worker  string  `json:"worker,omitempty"`
	Cost    float64 `json:"cost_usd"`
	Running bool    `json:"running"`
}

// LiveCostEntry represents a snapshot of a running session's cost.
type LiveCostEntry struct {
	Session   string    `json:"session"`
	Role      string    `json:"role"`
	Rig       string    `json:"rig,omitempty"`
	Worker    string    `json:"worker,omitempty"`
	Model     string    `json:"model,omitempty"`
	CostUSD   float64   `json:"cost_usd"`
	Running   bool      `json:"running"`
	Timestamp time.Time `json:"timestamp"`
}

// LiveCostSnapshot represents a point-in-time cost snapshot of all running sessions.
type LiveCostSnapshot struct {
	Timestamp  time.Time       `json:"timestamp"`
	Sessions   []LiveCostEntry `json:"sessions"`
	TotalLive  float64         `json:"total_live_usd"`
	TotalToday float64         `json:"total_today_usd"`
}

// CostEntry is a ledger entry for historical cost tracking.
type CostEntry struct {
	SessionID                string    `json:"session_id"`
	Role                     string    `json:"role"`
	Rig                      string    `json:"rig,omitempty"`
	Worker                   string    `json:"worker,omitempty"`
	CostUSD                  float64   `json:"cost_usd"`
	StartedAt                time.Time `json:"started_at"`
	EndedAt                  time.Time `json:"ended_at"`
	WorkItem                 string    `json:"work_item,omitempty"`
	ConvoyID                 string    `json:"convoy_id,omitempty"`
	Model                    string    `json:"model,omitempty"`
	InputTokens              int       `json:"input_tokens,omitempty"`
	OutputTokens             int       `json:"output_tokens,omitempty"`
	CacheReadInputTokens     int       `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens int       `json:"cache_creation_input_tokens,omitempty"`
	CacheHitRate             float64   `json:"cache_hit_rate,omitempty"`
}

// CostsOutput is the JSON output structure.
type CostsOutput struct {
	Sessions []SessionCost      `json:"sessions,omitempty"`
	Total    float64            `json:"total_usd"`
	ByRole   map[string]float64 `json:"by_role,omitempty"`
	ByRig    map[string]float64 `json:"by_rig,omitempty"`
	Period   string             `json:"period,omitempty"`
}

// costRegex matches cost patterns like "$1.23" or "$12.34"
var costRegex = regexp.MustCompile(`\$(\d+\.\d{2})`)

// TranscriptMessage represents a message from a Claude Code transcript file.
type TranscriptMessage struct {
	Type      string                 `json:"type"`
	SessionID string                 `json:"sessionId"`
	CWD       string                 `json:"cwd"`
	Message   *TranscriptMessageBody `json:"message,omitempty"`
}

// TranscriptMessageBody contains the message content and usage info.
type TranscriptMessageBody struct {
	Model string          `json:"model"`
	Role  string          `json:"role"`
	Usage *TranscriptUsage `json:"usage,omitempty"`
}

// TranscriptUsage contains token usage information.
type TranscriptUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

// TokenUsage aggregates token usage across a session.
type TokenUsage struct {
	Model                    string
	InputTokens              int
	CacheCreationInputTokens int
	CacheReadInputTokens     int
	OutputTokens             int
}

// modelPricingEntry holds per-million-token pricing for cost calculation.
type modelPricingEntry struct {
	InputPerMillion       float64
	OutputPerMillion      float64
	CacheReadPerMillion   float64 // 90% discount on input price
	CacheCreatePerMillion float64 // 25% premium on input price
}

// defaultModelPricing is the compiled-in pricing table (as of Jan 2025).
// See: https://www.anthropic.com/pricing
var defaultModelPricing = map[string]modelPricingEntry{
	// Claude Opus 4.5
	"claude-opus-4-5-20251101": {15.0, 75.0, 1.5, 18.75},
	// Claude Sonnet 4
	"claude-sonnet-4-20250514": {3.0, 15.0, 0.3, 3.75},
	// Claude Haiku 3.5
	"claude-3-5-haiku-20241022": {1.0, 5.0, 0.1, 1.25},
	// Fallback for unknown models (use Sonnet pricing)
	"default": {3.0, 15.0, 0.3, 3.75},
}

// getModelPricing returns the effective pricing table, merging user config over defaults.
func getModelPricing() map[string]modelPricingEntry {
	// Start with a copy of defaults
	effective := make(map[string]modelPricingEntry, len(defaultModelPricing))
	for k, v := range defaultModelPricing {
		effective[k] = v
	}

	// Try to load user overrides from town settings
	townRoot, err := workspace.FindFromCwd()
	if err != nil {
		return effective
	}
	settings, err := config.LoadOrCreateTownSettings(config.TownSettingsPath(townRoot))
	if err != nil || settings.ModelPricing == nil {
		return effective
	}

	// Merge user pricing over defaults
	for model, entry := range settings.ModelPricing {
		p := modelPricingEntry{
			InputPerMillion:  entry.InputPerMillion,
			OutputPerMillion: entry.OutputPerMillion,
		}
		// Auto-calculate cache pricing if not specified
		if entry.CacheReadPerMillion > 0 {
			p.CacheReadPerMillion = entry.CacheReadPerMillion
		} else {
			p.CacheReadPerMillion = entry.InputPerMillion * 0.1 // 90% discount
		}
		if entry.CacheCreatePerMillion > 0 {
			p.CacheCreatePerMillion = entry.CacheCreatePerMillion
		} else {
			p.CacheCreatePerMillion = entry.InputPerMillion * 1.25 // 25% premium
		}
		effective[model] = p
	}

	return effective
}

func runCosts(cmd *cobra.Command, args []string) error {
	// If querying ledger, use ledger functions
	if costsToday || costsWeek || costsByRole || costsByRig {
		return runCostsFromLedger()
	}

	// Default: show live costs from running sessions
	return runLiveCosts()
}

func runLiveCosts() error {
	t := tmux.NewTmux()

	// Get all tmux sessions
	sessions, err := t.ListSessions()
	if err != nil {
		return fmt.Errorf("listing sessions: %w", err)
	}

	var costs []SessionCost
	var total float64

	for _, sess := range sessions {
		// Only process Gas Town sessions
		if !session.IsKnownSession(sess) {
			continue
		}

		// Parse session name to get role/rig/worker
		role, rig, worker := parseSessionName(sess)

		// Get working directory of the session
		workDir, err := getTmuxSessionWorkDir(sess)
		if err != nil {
			if costsVerbose {
				fmt.Fprintf(os.Stderr, "[costs] could not get workdir for %s: %v\n", sess, err)
			}
			continue
		}

		// Extract cost from Claude transcript
		cost, err := extractCostFromWorkDir(workDir)
		if err != nil {
			if costsVerbose {
				fmt.Fprintf(os.Stderr, "[costs] could not extract cost for %s: %v\n", sess, err)
			}
			// Still include the session with zero cost
			cost = 0.0
		}

		// Check if an agent appears to be running
		running := t.IsAgentRunning(sess)

		costs = append(costs, SessionCost{
			Session: sess,
			Role:    role,
			Rig:     rig,
			Worker:  worker,
			Cost:    cost,
			Running: running,
		})
		total += cost
	}

	// Sort by session name
	sort.Slice(costs, func(i, j int) bool {
		return costs[i].Session < costs[j].Session
	})

	if costsJSON {
		return outputCostsJSON(CostsOutput{
			Sessions: costs,
			Total:    total,
		})
	}

	return outputCostsHuman(costs, total)
}

func runCostsFromLedger() error {
	now := time.Now()
	var entries []CostEntry
	var err error

	if costsToday {
		// For today: query ephemeral wisps (not yet digested)
		// This gives real-time view of today's costs
		entries, err = querySessionCostEntries(now)
		if err != nil {
			return fmt.Errorf("querying session cost wisps: %w", err)
		}
	} else if costsWeek {
		// For week: query digest beads (costs.digest events)
		// These are the aggregated daily reports
		entries, err = queryDigestBeads(7)
		if err != nil {
			return fmt.Errorf("querying digest beads: %w", err)
		}

		// Also include today's wisps (not yet digested)
		todayEntries, _ := querySessionCostEntries(now)
		entries = append(entries, todayEntries...)
	} else if costsByRole || costsByRig {
		// When using --by-role or --by-rig without time filter, default to today
		// (querying all historical events would be expensive and likely empty)
		entries, err = querySessionCostEntries(now)
		if err != nil {
			return fmt.Errorf("querying session cost entries: %w", err)
		}
	} else {
		// No time filter and no breakdown flags: query both digests and legacy session.ended events
		// (for backwards compatibility during migration)
		entries = querySessionEvents()
	}

	if len(entries) == 0 {
		fmt.Println(style.Dim.Render("No cost data found. Costs are recorded when sessions end."))
		return nil
	}

	// Calculate totals
	var total float64
	byRole := make(map[string]float64)
	byRig := make(map[string]float64)

	for _, entry := range entries {
		total += entry.CostUSD
		byRole[entry.Role] += entry.CostUSD
		if entry.Rig != "" {
			byRig[entry.Rig] += entry.CostUSD
		}
	}

	// Build output
	output := CostsOutput{
		Total: total,
	}

	if costsByRole {
		output.ByRole = byRole
	}
	if costsByRig {
		output.ByRig = byRig
	}

	// Set period label
	if costsToday {
		output.Period = "today"
	} else if costsWeek {
		output.Period = "this week"
	}

	if costsJSON {
		return outputCostsJSON(output)
	}

	return outputLedgerHuman(output, entries)
}

// SessionEvent represents a session.ended event from beads.
type SessionEvent struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	EventKind string    `json:"event_kind"`
	Actor     string    `json:"actor"`
	Target    string    `json:"target"`
	Payload   string    `json:"payload"`
}

// SessionPayload represents the JSON payload of a session event.
type SessionPayload struct {
	CostUSD   float64 `json:"cost_usd"`
	SessionID string  `json:"session_id"`
	Role      string  `json:"role"`
	Rig       string  `json:"rig"`
	Worker    string  `json:"worker"`
	EndedAt   string  `json:"ended_at"`
}

// EventListItem represents an event from bd list (minimal fields).
type EventListItem struct {
	ID string `json:"id"`
}

// querySessionEvents queries beads for session.ended events and converts them to CostEntry.
// It queries both town-level beads and all rig-level beads to find all session events.
// Errors from individual locations are logged (if verbose) but don't fail the query.
func querySessionEvents() []CostEntry {
	// Discover town root for cwd-based bd discovery
	townRoot, err := workspace.FindFromCwdOrError()
	if err != nil {
		// Not in a Gas Town workspace - return empty list
		return nil
	}

	// Collect all beads locations to query
	beadsLocations := []string{townRoot}

	// Load rigs to find all rig beads locations
	rigsConfigPath := filepath.Join(townRoot, constants.DirMayor, constants.FileRigsJSON)
	rigsConfig, err := config.LoadRigsConfig(rigsConfigPath)
	if err == nil && rigsConfig != nil {
		for rigName := range rigsConfig.Rigs {
			rigPath := filepath.Join(townRoot, rigName)
			// Verify rig has a beads database
			rigBeadsPath := filepath.Join(rigPath, constants.DirBeads)
			if _, statErr := os.Stat(rigBeadsPath); statErr == nil {
				beadsLocations = append(beadsLocations, rigPath)
			}
		}
	}

	// Query each beads location and merge results
	var allEntries []CostEntry
	seenIDs := make(map[string]bool)

	for _, location := range beadsLocations {
		entries, err := querySessionEventsFromLocation(location)
		if err != nil {
			// Log but continue with other locations
			if costsVerbose {
				fmt.Fprintf(os.Stderr, "[costs] query from %s failed: %v\n", location, err)
			}
			continue
		}

		// Deduplicate by event ID (use SessionID as key)
		for _, entry := range entries {
			key := entry.SessionID + entry.EndedAt.String()
			if !seenIDs[key] {
				seenIDs[key] = true
				allEntries = append(allEntries, entry)
			}
		}
	}

	return allEntries
}

// querySessionEventsFromLocation queries a single beads location for session.ended events.
func querySessionEventsFromLocation(location string) ([]CostEntry, error) {
	// Step 1: Get list of event IDs
	listArgs := []string{
		"list",
		"--type=event",
		"--all",
		"--limit=0",
		"--json",
	}

	listCmd := exec.Command("bd", listArgs...)
	listCmd.Dir = location
	listOutput, err := listCmd.Output()
	if err != nil {
		// If bd fails (e.g., no beads database), return empty list
		return nil, nil
	}

	var listItems []EventListItem
	if err := json.Unmarshal(listOutput, &listItems); err != nil {
		return nil, fmt.Errorf("parsing event list: %w", err)
	}

	if len(listItems) == 0 {
		return nil, nil
	}

	// Step 2: Get full details for all events using bd show
	// (bd list doesn't include event_kind, actor, payload)
	showArgs := []string{"show", "--json"}
	for _, item := range listItems {
		showArgs = append(showArgs, item.ID)
	}

	showCmd := exec.Command("bd", showArgs...)
	showCmd.Dir = location
	showOutput, err := showCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("showing events: %w", err)
	}

	var events []SessionEvent
	if err := json.Unmarshal(showOutput, &events); err != nil {
		return nil, fmt.Errorf("parsing event details: %w", err)
	}

	var entries []CostEntry
	for _, event := range events {
		// Filter for session.ended events only
		if event.EventKind != "session.ended" {
			continue
		}

		// Parse payload
		var payload SessionPayload
		if event.Payload != "" {
			if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
				continue // Skip malformed payloads
			}
		}

		// Parse ended_at from payload, fall back to created_at
		endedAt := event.CreatedAt
		if payload.EndedAt != "" {
			if parsed, err := time.Parse(time.RFC3339, payload.EndedAt); err == nil {
				endedAt = parsed
			}
		}

		entries = append(entries, CostEntry{
			SessionID: payload.SessionID,
			Role:      payload.Role,
			Rig:       payload.Rig,
			Worker:    payload.Worker,
			CostUSD:   payload.CostUSD,
			EndedAt:   endedAt,
			WorkItem:  event.Target,
		})
	}

	return entries, nil
}

// queryDigestBeads queries costs.digest events from the past N days and extracts session entries.
func queryDigestBeads(days int) ([]CostEntry, error) {
	// Get list of event IDs
	listArgs := []string{
		"list",
		"--type=event",
		"--all",
		"--limit=0",
		"--json",
	}

	listCmd := exec.Command("bd", listArgs...)
	listOutput, err := listCmd.Output()
	if err != nil {
		return nil, nil
	}

	var listItems []EventListItem
	if err := json.Unmarshal(listOutput, &listItems); err != nil {
		return nil, fmt.Errorf("parsing event list: %w", err)
	}

	if len(listItems) == 0 {
		return nil, nil
	}

	// Get full details for all events
	showArgs := []string{"show", "--json"}
	for _, item := range listItems {
		showArgs = append(showArgs, item.ID)
	}

	showCmd := exec.Command("bd", showArgs...)
	showOutput, err := showCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("showing events: %w", err)
	}

	var events []SessionEvent
	if err := json.Unmarshal(showOutput, &events); err != nil {
		return nil, fmt.Errorf("parsing event details: %w", err)
	}

	// Calculate date range
	now := time.Now()
	cutoff := now.AddDate(0, 0, -days)

	var entries []CostEntry
	for _, event := range events {
		// Filter for costs.digest events only
		if event.EventKind != "costs.digest" {
			continue
		}

		// Parse the digest payload
		var digest CostDigest
		if event.Payload != "" {
			if err := json.Unmarshal([]byte(event.Payload), &digest); err != nil {
				continue
			}
		}

		// Check date is within range
		digestDate, err := time.Parse("2006-01-02", digest.Date)
		if err != nil {
			continue
		}
		if digestDate.Before(cutoff) {
			continue
		}

		// If the digest has per-session data (old format), use it directly.
		// Otherwise, synthesize entries from the aggregate ByRole data.
		if len(digest.Sessions) > 0 {
			entries = append(entries, digest.Sessions...)
		} else {
			for role, cost := range digest.ByRole {
				entries = append(entries, CostEntry{
					SessionID: fmt.Sprintf("digest-%s-%s", digest.Date, role),
					Role:      role,
					CostUSD:   cost,
					EndedAt:   digestDate,
				})
			}
		}
	}

	return entries, nil
}

// parseSessionName extracts role, rig, and worker from a session name.
// Delegates to session.ParseSessionName for correct handling of hyphenated rig names.
func parseSessionName(sess string) (role, rig, worker string) {
	identity, err := session.ParseSessionName(sess)
	if err != nil {
		return "unknown", "", strings.TrimPrefix(sess, constants.SessionPrefix)
	}

	switch identity.Role {
	case session.RoleMayor:
		return constants.RoleMayor, "", "mayor"
	case session.RoleDeacon:
		return constants.RoleDeacon, "", "deacon"
	case session.RoleWitness:
		return constants.RoleWitness, identity.Rig, ""
	case session.RoleRefinery:
		return constants.RoleRefinery, identity.Rig, ""
	case session.RoleCrew:
		return constants.RoleCrew, identity.Rig, identity.Name
	case session.RolePolecat:
		return constants.RolePolecat, identity.Rig, identity.Name
	default:
		return "unknown", identity.Rig, identity.Name
	}
}

// extractCost finds the most recent cost value in pane content.
// DEPRECATED: Claude Code no longer displays cost in a scrapable format.
// This is kept for backwards compatibility but always returns 0.0.
// Use extractCostFromTranscript instead.
func extractCost(content string) float64 {
	matches := costRegex.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return 0.0
	}

	// Get the last (most recent) match
	lastMatch := matches[len(matches)-1]
	if len(lastMatch) < 2 {
		return 0.0
	}

	var cost float64
	_, _ = fmt.Sscanf(lastMatch[1], "%f", &cost)
	return cost
}

// getClaudeProjectDir returns the Claude Code project directory for a working directory.
// Claude Code stores transcripts in ~/.claude/projects/<path-with-dashes-instead-of-slashes>/
func getClaudeProjectDir(workDir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	// Convert path to Claude's directory naming: replace / with -
	// Keep leading slash - it becomes a leading dash in Claude's encoding
	projectName := strings.ReplaceAll(workDir, "/", "-")
	return filepath.Join(home, ".claude", "projects", projectName), nil
}

// findLatestTranscript finds the most recently modified .jsonl file in a directory.
func findLatestTranscript(projectDir string) (string, error) {
	var latestPath string
	var latestTime time.Time

	err := filepath.WalkDir(projectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != projectDir {
			return fs.SkipDir // Don't recurse into subdirectories
		}
		if !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			info, err := d.Info()
			if err != nil {
				return nil // Skip files we can't stat
			}
			if info.ModTime().After(latestTime) {
				latestTime = info.ModTime()
				latestPath = path
			}
		}
		return nil
	})

	if err != nil {
		return "", err
	}
	if latestPath == "" {
		return "", fmt.Errorf("no transcript files found in %s", projectDir)
	}
	return latestPath, nil
}

// parseTranscriptUsage reads a transcript file and sums token usage from assistant messages.
func parseTranscriptUsage(transcriptPath string) (*TokenUsage, error) {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	usage := &TokenUsage{}
	scanner := bufio.NewScanner(file)
	// Increase buffer for potentially large JSON lines
	buf := make([]byte, 0, 256*1024)
	scanner.Buffer(buf, 1024*1024)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var msg TranscriptMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue // Skip malformed lines
		}

		// Only process assistant messages with usage info
		if msg.Type != "assistant" || msg.Message == nil || msg.Message.Usage == nil {
			continue
		}

		// Capture the model (use first one found, they should all be the same)
		if usage.Model == "" && msg.Message.Model != "" {
			usage.Model = msg.Message.Model
		}

		// Sum token usage
		u := msg.Message.Usage
		usage.InputTokens += u.InputTokens
		usage.CacheCreationInputTokens += u.CacheCreationInputTokens
		usage.CacheReadInputTokens += u.CacheReadInputTokens
		usage.OutputTokens += u.OutputTokens
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return usage, nil
}

// calculateCost converts token usage to USD cost based on model pricing.
func calculateCost(usage *TokenUsage) float64 {
	if usage == nil {
		return 0.0
	}

	// Look up pricing for the model (user config merged over defaults)
	pricingTable := getModelPricing()
	pricing, ok := pricingTable[usage.Model]
	if !ok {
		pricing = pricingTable["default"]
	}

	// Calculate cost (prices are per million tokens)
	inputCost := float64(usage.InputTokens) / 1_000_000 * pricing.InputPerMillion
	cacheReadCost := float64(usage.CacheReadInputTokens) / 1_000_000 * pricing.CacheReadPerMillion
	cacheCreateCost := float64(usage.CacheCreationInputTokens) / 1_000_000 * pricing.CacheCreatePerMillion
	outputCost := float64(usage.OutputTokens) / 1_000_000 * pricing.OutputPerMillion

	return inputCost + cacheReadCost + cacheCreateCost + outputCost
}

// extractUsageFromWorkDir extracts token usage from Claude Code transcript for a working directory.
// This reads the most recent transcript file and sums all token usage.
func extractUsageFromWorkDir(workDir string) (*TokenUsage, error) {
	projectDir, err := getClaudeProjectDir(workDir)
	if err != nil {
		return nil, fmt.Errorf("getting project dir: %w", err)
	}

	transcriptPath, err := findLatestTranscript(projectDir)
	if err != nil {
		return nil, fmt.Errorf("finding transcript: %w", err)
	}

	usage, err := parseTranscriptUsage(transcriptPath)
	if err != nil {
		return nil, fmt.Errorf("parsing transcript: %w", err)
	}

	return usage, nil
}

// extractCostFromWorkDir extracts cost from Claude Code transcript for a working directory.
// This reads the most recent transcript file and sums all token usage.
func extractCostFromWorkDir(workDir string) (float64, error) {
	usage, err := extractUsageFromWorkDir(workDir)
	if err != nil {
		return 0, err
	}
	return calculateCost(usage), nil
}

// getTmuxSessionWorkDir gets the current working directory of a tmux session.
func getTmuxSessionWorkDir(session string) (string, error) {
	cmd := tmux.BuildCommand("display-message", "-t", session, "-p", "#{pane_current_path}")
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func outputCostsJSON(output CostsOutput) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(output)
}

func outputCostsHuman(costs []SessionCost, total float64) error {
	if len(costs) == 0 {
		fmt.Println(style.Dim.Render("No Gas Town sessions found"))
		return nil
	}

	fmt.Printf("\n%s Live Session Costs\n\n", style.Bold.Render("💰"))

	// Print table header
	fmt.Printf("%-25s %-10s %-15s %10s %8s\n",
		"Session", "Role", "Rig/Worker", "Cost", "Status")
	fmt.Println(strings.Repeat("─", 75))

	// Print each session
	for _, c := range costs {
		statusIcon := style.Success.Render("●")
		if !c.Running {
			statusIcon = style.Dim.Render("○")
		}

		rigWorker := c.Rig
		if c.Worker != "" && c.Worker != c.Rig {
			if rigWorker != "" {
				rigWorker += "/" + c.Worker
			} else {
				rigWorker = c.Worker
			}
		}

		fmt.Printf("%-25s %-10s %-15s %10s %8s\n",
			c.Session,
			c.Role,
			rigWorker,
			fmt.Sprintf("$%.2f", c.Cost),
			statusIcon)
	}

	// Print total
	fmt.Println(strings.Repeat("─", 75))
	fmt.Printf("%s %s\n", style.Bold.Render("Total:"), fmt.Sprintf("$%.2f", total))

	return nil
}

func outputLedgerHuman(output CostsOutput, entries []CostEntry) error {
	periodStr := ""
	if output.Period != "" {
		periodStr = fmt.Sprintf(" (%s)", output.Period)
	}

	fmt.Printf("\n%s Cost Summary%s\n\n", style.Bold.Render("📊"), periodStr)

	// Total
	fmt.Printf("%s $%.2f\n", style.Bold.Render("Total:"), output.Total)

	// By role breakdown
	if output.ByRole != nil && len(output.ByRole) > 0 {
		fmt.Printf("\n%s\n", style.Bold.Render("By Role:"))
		for role, cost := range output.ByRole {
			icon := constants.RoleEmoji(role)
			fmt.Printf("  %s %-12s $%.2f\n", icon, role, cost)
		}
	}

	// By rig breakdown
	if output.ByRig != nil && len(output.ByRig) > 0 {
		fmt.Printf("\n%s\n", style.Bold.Render("By Rig:"))
		for rig, cost := range output.ByRig {
			fmt.Printf("  %-15s $%.2f\n", rig, cost)
		}
	}

	// Session count
	fmt.Printf("\n%s %d sessions\n", style.Dim.Render("Entries:"), len(entries))

	return nil
}

// CostLogEntry represents a single entry in the costs.jsonl log file.
type CostLogEntry struct {
	SessionID                string    `json:"session_id"`
	Role                     string    `json:"role"`
	Rig                      string    `json:"rig,omitempty"`
	Worker                   string    `json:"worker,omitempty"`
	CostUSD                  float64   `json:"cost_usd"`
	EndedAt                  time.Time `json:"ended_at"`
	WorkItem                 string    `json:"work_item,omitempty"`
	ConvoyID                 string    `json:"convoy_id,omitempty"`
	Model                    string    `json:"model,omitempty"`
	InputTokens              int       `json:"input_tokens,omitempty"`
	OutputTokens             int       `json:"output_tokens,omitempty"`
	CacheReadInputTokens     int       `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens int       `json:"cache_creation_input_tokens,omitempty"`
	CacheHitRate             float64   `json:"cache_hit_rate,omitempty"`
}

// getCostsLogPath returns the path to the costs log file.
// Location: $GT_HOME/.gt/costs.jsonl when GT_HOME is set, otherwise ~/.gt/.
func getCostsLogPath() string {
	return filepath.Join(gtDataDir(), "costs.jsonl")
}

// runCostsRecord captures the final cost from a session and appends it to a local log file.
// This is called by the Claude Code Stop hook. It's designed to never fail due to
// database availability - it's a simple file append operation.
func runCostsRecord(cmd *cobra.Command, args []string) error {
	// Get session from flag or try to detect from environment
	session := recordSession
	if session == "" {
		session = os.Getenv("GT_SESSION")
	}
	if session == "" {
		// Derive session name from GT_* environment variables
		session = deriveSessionName()
	}
	if session == "" {
		// Try to detect current tmux session (works when running inside tmux)
		session = detectCurrentTmuxSession()
	}
	if session == "" {
		// Not a Gas Town session (e.g., Claude Code launched outside gt agent system).
		// Exit silently — no costs to record.
		if costsVerbose {
			fmt.Fprintf(os.Stderr, "[costs] no session context found, skipping costs record\n")
		}
		return nil
	}

	// Get working directory from environment or tmux session
	workDir := os.Getenv("GT_CWD")
	if workDir == "" {
		// Try to get from tmux session
		var err error
		workDir, err = getTmuxSessionWorkDir(session)
		if err != nil {
			if costsVerbose {
				fmt.Fprintf(os.Stderr, "[costs] could not get workdir for %s: %v\n", session, err)
			}
		}
	}

	// Extract cost and token usage from Claude transcript
	var cost float64
	var usage *TokenUsage
	if workDir != "" {
		var err error
		usage, err = extractUsageFromWorkDir(workDir)
		if err != nil {
			if costsVerbose {
				fmt.Fprintf(os.Stderr, "[costs] could not extract usage from transcript: %v\n", err)
			}
		}
		if usage != nil {
			cost = calculateCost(usage)
		}
	}

	// Parse session name
	role, rig, worker := parseSessionName(session)

	// Build log entry with token-level detail
	entry := CostLogEntry{
		SessionID: session,
		Role:      role,
		Rig:       rig,
		Worker:    worker,
		CostUSD:   cost,
		EndedAt:   time.Now(),
		WorkItem:  recordWorkItem,
	}

	// Resolve convoy ID from work item's bead attachment fields
	if recordWorkItem != "" && entry.ConvoyID == "" {
		entry.ConvoyID = resolveConvoyIDFromBead(recordWorkItem)
	}

	if usage != nil {
		entry.Model = usage.Model
		entry.InputTokens = usage.InputTokens
		entry.OutputTokens = usage.OutputTokens
		entry.CacheReadInputTokens = usage.CacheReadInputTokens
		entry.CacheCreationInputTokens = usage.CacheCreationInputTokens
		totalInput := usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
		if totalInput > 0 {
			entry.CacheHitRate = float64(usage.CacheReadInputTokens) / float64(totalInput)
		}
	}

	// Marshal to JSON
	entryJSON, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshaling cost entry: %w", err)
	}

	// Append to log file
	logPath := getCostsLogPath()

	// Ensure directory exists
	logDir := filepath.Dir(logPath)
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return fmt.Errorf("creating log directory: %w", err)
	}

	// Open file for append (create if doesn't exist).
	// O_APPEND writes are atomic on POSIX for writes < PIPE_BUF (~4KB).
	// A JSON log entry is ~200 bytes, so concurrent appends are safe.
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("opening costs log: %w", err)
	}
	defer f.Close()

	// Write entry with newline
	if _, err := f.Write(append(entryJSON, '\n')); err != nil {
		return fmt.Errorf("writing to costs log: %w", err)
	}

	// Output confirmation (silent if cost is zero and no work item)
	if cost > 0 || recordWorkItem != "" {
		fmt.Printf("%s Recorded $%.2f for %s", style.Success.Render("✓"), cost, session)
		if recordWorkItem != "" {
			fmt.Printf(" (work: %s)", recordWorkItem)
		}
		fmt.Println()
	}

	// Check spending limits after recording
	checkAndEnforceSpendingLimits()

	return nil
}

// checkAndEnforceSpendingLimits checks if spending limits have been exceeded
// and takes the configured action. Called after each cost record.
func checkAndEnforceSpendingLimits() {
	exceeded, action, err := CheckSpendingLimits()
	if err != nil || !exceeded {
		return
	}

	total, _ := GetTodaySpend()
	switch action {
	case "warn_only":
		fmt.Fprintf(os.Stderr, "\n%s Spending limit exceeded (today: $%.2f)\n",
			style.Warning.Render("⚠ WARNING:"), total)
	case "pause_autonomous":
		fmt.Fprintf(os.Stderr, "\n%s Spending limit exceeded (today: $%.2f) — killing autonomous agents\n",
			style.Error.Render("⛔ LIMIT:"), total)
		enforceKillswitch(false, false)
	case "pause_all":
		fmt.Fprintf(os.Stderr, "\n%s Spending limit exceeded (today: $%.2f) — killing all agents except mayor\n",
			style.Error.Render("⛔ LIMIT:"), total)
		enforceKillswitch(true, false)
	case "kill_all":
		fmt.Fprintf(os.Stderr, "\n%s Spending limit exceeded (today: $%.2f) — killing all agents\n",
			style.Error.Render("⛔ LIMIT:"), total)
		enforceKillswitch(false, true)
	}
}

// enforceKillswitch kills agents based on the configured action.
// This is the programmatic equivalent of `gt killswitch`.
func enforceKillswitch(killAll, killForce bool) {
	t := tmux.NewTmux()
	sessions, err := t.ListSessions()
	if err != nil {
		fmt.Fprintf(os.Stderr, "  killswitch: failed to list sessions: %v\n", err)
		return
	}

	killed := 0
	for _, sess := range sessions {
		if !session.IsKnownSession(sess) {
			continue
		}

		identity, parseErr := session.ParseSessionName(sess)
		if parseErr != nil {
			continue
		}

		role := string(identity.Role)

		if killForce {
			// Kill everything
		} else if killAll {
			if role == constants.RoleMayor {
				continue // Preserve mayor
			}
		} else {
			// Default: autonomous only
			if !autonomousRoles[role] {
				continue
			}
		}

		if err := t.KillSessionWithProcesses(sess); err != nil {
			fmt.Fprintf(os.Stderr, "  killswitch: failed to kill %s: %v\n", sess, err)
		} else {
			killed++
			fmt.Fprintf(os.Stderr, "  killed: %s (%s)\n", sess, role)
		}
	}
	if killed > 0 {
		fmt.Fprintf(os.Stderr, "  killswitch: killed %d agent(s)\n", killed)
	}
}

// resolveConvoyIDFromBead looks up a bead's attachment fields to find its convoy ID.
// This is a best-effort lookup — if the bead can't be read, we silently skip.
func resolveConvoyIDFromBead(beadID string) string {
	if beadID == "" {
		return ""
	}

	// Run bd show to get bead details
	cmd := exec.Command("bd", "show", beadID, "--json")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}

	var items []struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(out, &items); err != nil || len(items) == 0 {
		return ""
	}

	// Parse attachment fields from description
	issue := &beads.Issue{Description: items[0].Description}
	fields := beads.ParseAttachmentFields(issue)
	if fields == nil {
		return ""
	}
	return fields.ConvoyID
}

// deriveSessionName derives the tmux session name from GT_* environment variables.
// Uses session.* helpers for canonical naming. Parses GT_ROLE via parseRoleString
// so compound forms (e.g. "gastown/witness") resolve to their canonical session names.
func deriveSessionName() string {
	role := os.Getenv("GT_ROLE")
	rig := os.Getenv("GT_RIG")
	polecat := os.Getenv("GT_POLECAT")
	crew := os.Getenv("GT_CREW")

	// Parse GT_ROLE once to handle both bare and compound forms.
	parsedRole, _, parsedName := parseRoleString(role)

	// Polecat: {prefix}-{polecat}
	// Gate on GT_ROLE: coordinators may have stale GT_POLECAT from spawning polecats.
	if polecat != "" && rig != "" {
		if role == "" || parsedRole == RolePolecat {
			return session.PolecatSessionName(session.PrefixFor(rig), polecat)
		}
	}

	// Crew: {prefix}-crew-{crew} (from GT_CREW or parsed compound role)
	if parsedRole == RoleCrew && parsedName != "" && rig != "" {
		return session.CrewSessionName(session.PrefixFor(rig), parsedName)
	}
	if crew != "" && rig != "" {
		return session.CrewSessionName(session.PrefixFor(rig), crew)
	}

	// Town-level roles (mayor, deacon)
	if parsedRole == RoleMayor {
		return session.MayorSessionName()
	}
	if parsedRole == RoleDeacon {
		return session.DeaconSessionName()
	}

	// Rig-based roles (witness, refinery): {prefix}-{role}
	if rig != "" {
		prefix := session.PrefixFor(rig)
		switch parsedRole {
		case RoleWitness:
			return session.WitnessSessionName(prefix)
		case RoleRefinery:
			return session.RefinerySessionName(prefix)
		}
	}

	return ""
}

// detectCurrentTmuxSession returns the current tmux session name if running inside tmux.
// Uses `tmux display-message -p '#S'` which prints the session name.
// Note: TMUX_PANE may not be inherited when Claude Code runs bash commands,
// so we return "" as a safe fallback.
func detectCurrentTmuxSession() string {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return ""
	}
	cmd := tmux.BuildCommand("display-message", "-t", pane, "-p", "#S")
	output, err := cmd.Output()
	if err != nil {
		return ""
	}

	session := strings.TrimSpace(string(output))
	// Only return if it looks like a Gas Town session
	// Accept both gt- (rig sessions) and hq- (town-level sessions like hq-mayor)
	if strings.HasPrefix(session, constants.SessionPrefix) || strings.HasPrefix(session, constants.HQSessionPrefix) {
		return session
	}
	return ""
}

// CostDigest represents the aggregated daily cost report.
type CostDigest struct {
	Date         string             `json:"date"`
	TotalUSD     float64            `json:"total_usd"`
	SessionCount int                `json:"session_count"`
	Sessions     []CostEntry        `json:"sessions,omitempty"`
	ByRole       map[string]float64 `json:"by_role"`
	ByRig        map[string]float64 `json:"by_rig,omitempty"`
}

// CostDigestPayload is the compact payload stored in the bead.
// It excludes per-session details to avoid exceeding Dolt column size limits.
type CostDigestPayload struct {
	Date         string             `json:"date"`
	TotalUSD     float64            `json:"total_usd"`
	SessionCount int                `json:"session_count"`
	ByRole       map[string]float64 `json:"by_role"`
	ByRig        map[string]float64 `json:"by_rig,omitempty"`
}

// runCostsDigest aggregates session cost entries into a daily digest bead.
func runCostsDigest(cmd *cobra.Command, args []string) error {
	// Determine target date
	var targetDate time.Time

	if digestDate != "" {
		parsed, err := time.Parse("2006-01-02", digestDate)
		if err != nil {
			return fmt.Errorf("invalid date format (use YYYY-MM-DD): %w", err)
		}
		targetDate = parsed
	} else if digestYesterday {
		targetDate = time.Now().AddDate(0, 0, -1)
	} else {
		return fmt.Errorf("specify --yesterday or --date YYYY-MM-DD")
	}

	dateStr := targetDate.Format("2006-01-02")

	// Query session cost entries for target date
	costEntries, err := querySessionCostEntries(targetDate)
	if err != nil {
		return fmt.Errorf("querying session cost entries: %w", err)
	}

	if len(costEntries) == 0 {
		fmt.Printf("%s No session cost entries found for %s\n", style.Dim.Render("○"), dateStr)
		return nil
	}

	// Build digest
	digest := CostDigest{
		Date:     dateStr,
		Sessions: costEntries,
		ByRole:   make(map[string]float64),
		ByRig:    make(map[string]float64),
	}

	for _, e := range costEntries {
		digest.TotalUSD += e.CostUSD
		digest.SessionCount++
		digest.ByRole[e.Role] += e.CostUSD
		if e.Rig != "" {
			digest.ByRig[e.Rig] += e.CostUSD
		}
	}

	if digestDryRun {
		fmt.Printf("%s [DRY RUN] Would create Cost Report %s:\n", style.Bold.Render("📊"), dateStr)
		fmt.Printf("  Total: $%.2f\n", digest.TotalUSD)
		fmt.Printf("  Sessions: %d\n", digest.SessionCount)
		fmt.Printf("  By Role:\n")
		for role, cost := range digest.ByRole {
			fmt.Printf("    %s: $%.2f\n", role, cost)
		}
		if len(digest.ByRig) > 0 {
			fmt.Printf("  By Rig:\n")
			for rig, cost := range digest.ByRig {
				fmt.Printf("    %s: $%.2f\n", rig, cost)
			}
		}
		return nil
	}

	// Create permanent digest bead
	digestID, err := createCostDigestBead(digest)
	if err != nil {
		return fmt.Errorf("creating digest bead: %w", err)
	}

	// Delete source entries from log file
	deletedCount, deleteErr := deleteSessionCostEntries(targetDate)
	if deleteErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to delete some source entries: %v\n", deleteErr)
	}

	fmt.Printf("%s Created Cost Report %s (bead: %s)\n", style.Success.Render("✓"), dateStr, digestID)
	fmt.Printf("  Total: $%.2f from %d sessions\n", digest.TotalUSD, digest.SessionCount)
	if deletedCount > 0 {
		fmt.Printf("  Removed %d entries from costs log\n", deletedCount)
	}

	return nil
}

// querySessionCostEntries reads session cost entries from the local log file for a target date.
func querySessionCostEntries(targetDate time.Time) ([]CostEntry, error) {
	logPath := getCostsLogPath()

	// Read log file
	data, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // No log file yet
		}
		return nil, fmt.Errorf("reading costs log: %w", err)
	}

	targetDay := targetDate.Format("2006-01-02")
	var entries []CostEntry

	// Parse each line as a CostLogEntry
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var logEntry CostLogEntry
		if err := json.Unmarshal([]byte(line), &logEntry); err != nil {
			if costsVerbose {
				fmt.Fprintf(os.Stderr, "[costs] failed to parse log entry: %v\n", err)
			}
			continue
		}

		// Filter by target date
		if logEntry.EndedAt.Format("2006-01-02") != targetDay {
			continue
		}

		entries = append(entries, CostEntry{
			SessionID:                logEntry.SessionID,
			Role:                     logEntry.Role,
			Rig:                      logEntry.Rig,
			Worker:                   logEntry.Worker,
			CostUSD:                  logEntry.CostUSD,
			EndedAt:                  logEntry.EndedAt,
			WorkItem:                 logEntry.WorkItem,
			ConvoyID:                 logEntry.ConvoyID,
			Model:                    logEntry.Model,
			InputTokens:              logEntry.InputTokens,
			OutputTokens:             logEntry.OutputTokens,
			CacheReadInputTokens:     logEntry.CacheReadInputTokens,
			CacheCreationInputTokens: logEntry.CacheCreationInputTokens,
			CacheHitRate:             logEntry.CacheHitRate,
		})
	}

	return entries, nil
}

// createCostDigestBead creates a permanent bead for the daily cost digest.
func createCostDigestBead(digest CostDigest) (string, error) {
	// Build description with aggregate data
	var desc strings.Builder
	desc.WriteString(fmt.Sprintf("Daily cost aggregate for %s.\n\n", digest.Date))
	desc.WriteString(fmt.Sprintf("**Total:** $%.2f from %d sessions\n\n", digest.TotalUSD, digest.SessionCount))

	if len(digest.ByRole) > 0 {
		desc.WriteString("## By Role\n")
		roles := make([]string, 0, len(digest.ByRole))
		for role := range digest.ByRole {
			roles = append(roles, role)
		}
		sort.Strings(roles)
		for _, role := range roles {
			icon := constants.RoleEmoji(role)
			desc.WriteString(fmt.Sprintf("- %s %s: $%.2f\n", icon, role, digest.ByRole[role]))
		}
		desc.WriteString("\n")
	}

	if len(digest.ByRig) > 0 {
		desc.WriteString("## By Rig\n")
		rigs := make([]string, 0, len(digest.ByRig))
		for rig := range digest.ByRig {
			rigs = append(rigs, rig)
		}
		sort.Strings(rigs)
		for _, rig := range rigs {
			desc.WriteString(fmt.Sprintf("- %s: $%.2f\n", rig, digest.ByRig[rig]))
		}
		desc.WriteString("\n")
	}

	// Build compact payload (aggregate only, no per-session details).
	// Per-session details can be thousands of records and exceed Dolt column limits.
	compactPayload := CostDigestPayload{
		Date:         digest.Date,
		TotalUSD:     digest.TotalUSD,
		SessionCount: digest.SessionCount,
		ByRole:       digest.ByRole,
		ByRig:        digest.ByRig,
	}
	payloadJSON, err := json.Marshal(compactPayload)
	if err != nil {
		return "", fmt.Errorf("marshaling digest payload: %w", err)
	}

	// Create the digest bead (NOT ephemeral - this is permanent)
	title := fmt.Sprintf("Cost Report %s", digest.Date)
	bdArgs := []string{
		"create",
		"--type=event",
		"--title=" + title,
		"--event-category=costs.digest",
		"--event-payload=" + string(payloadJSON),
		"--description=" + desc.String(),
		"--silent",
	}

	bdCmd := exec.Command("bd", bdArgs...)
	output, err := bdCmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("creating digest bead: %w\nOutput: %s", err, string(output))
	}

	digestID := strings.TrimSpace(string(output))

	// Auto-close the digest (it's an audit record, not work)
	closeCmd := exec.Command("bd", "close", digestID, "--reason=daily cost digest")
	_ = closeCmd.Run() // Best effort

	return digestID, nil
}

// deleteSessionCostEntries removes entries for a target date from the costs log file.
// It rewrites the file without the entries for that date.
func deleteSessionCostEntries(targetDate time.Time) (int, error) {
	logPath := getCostsLogPath()

	// Read log file
	data, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil // No log file
		}
		return 0, fmt.Errorf("reading costs log: %w", err)
	}

	targetDay := targetDate.Format("2006-01-02")
	var keepLines []string
	deletedCount := 0

	// Filter out entries for target date
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var logEntry CostLogEntry
		if err := json.Unmarshal([]byte(line), &logEntry); err != nil {
			// Keep unparseable lines (shouldn't happen but be safe)
			keepLines = append(keepLines, line)
			continue
		}

		// Remove entries from target date
		if logEntry.EndedAt.Format("2006-01-02") == targetDay {
			deletedCount++
			continue
		}

		keepLines = append(keepLines, line)
	}

	if deletedCount == 0 {
		return 0, nil
	}

	// Rewrite file without deleted entries
	newContent := strings.Join(keepLines, "\n")
	if len(keepLines) > 0 {
		newContent += "\n"
	}

	if err := os.WriteFile(logPath, []byte(newContent), 0644); err != nil {
		return 0, fmt.Errorf("rewriting costs log: %w", err)
	}

	return deletedCount, nil
}

// runCostsMigrate migrates legacy session.ended beads to the new architecture.
func runCostsMigrate(cmd *cobra.Command, args []string) error {
	// Query all session.ended events (both open and closed)
	listArgs := []string{
		"list",
		"--type=event",
		"--all",
		"--limit=0",
		"--json",
	}

	listCmd := exec.Command("bd", listArgs...)
	listOutput, err := listCmd.Output()
	if err != nil {
		fmt.Println(style.Dim.Render("No events found or bd command failed"))
		return nil
	}

	var listItems []EventListItem
	if err := json.Unmarshal(listOutput, &listItems); err != nil {
		return fmt.Errorf("parsing event list: %w", err)
	}

	if len(listItems) == 0 {
		fmt.Println(style.Dim.Render("No events found"))
		return nil
	}

	// Get full details for all events
	showArgs := []string{"show", "--json"}
	for _, item := range listItems {
		showArgs = append(showArgs, item.ID)
	}

	showCmd := exec.Command("bd", showArgs...)
	showOutput, err := showCmd.Output()
	if err != nil {
		return fmt.Errorf("showing events: %w", err)
	}

	var events []SessionEvent
	if err := json.Unmarshal(showOutput, &events); err != nil {
		return fmt.Errorf("parsing event details: %w", err)
	}

	// Find open session.ended events
	var openEvents []SessionEvent
	var closedCount int
	for _, event := range events {
		if event.EventKind != "session.ended" {
			continue
		}
		if event.Status == "closed" {
			closedCount++
			continue
		}
		openEvents = append(openEvents, event)
	}

	fmt.Printf("%s Legacy session.ended beads:\n", style.Bold.Render("📊"))
	fmt.Printf("  Closed: %d (no action needed)\n", closedCount)
	fmt.Printf("  Open:   %d (will be closed)\n", len(openEvents))

	if len(openEvents) == 0 {
		fmt.Println(style.Success.Render("\n✓ No migration needed - all session.ended events are already closed"))
		return nil
	}

	if migrateDryRun {
		fmt.Printf("\n%s Would close %d open session.ended events\n", style.Bold.Render("[DRY RUN]"), len(openEvents))
		for _, event := range openEvents {
			fmt.Printf("  - %s: %s\n", event.ID, event.Title)
		}
		return nil
	}

	// Close all open session.ended events
	closedMigrated := 0
	for _, event := range openEvents {
		closeCmd := exec.Command("bd", "close", event.ID, "--reason=migrated to log-file architecture")
		if err := closeCmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not close %s: %v\n", event.ID, err)
			continue
		}
		closedMigrated++
	}

	fmt.Printf("\n%s Migrated %d session.ended events (closed)\n", style.Success.Render("✓"), closedMigrated)
	fmt.Println(style.Dim.Render("Legacy beads preserved for historical queries."))
	fmt.Println(style.Dim.Render("New session costs will use ~/.gt/costs.jsonl + daily digests."))

	return nil
}

// --- Live cost snapshot and live display ---

// getLiveCostsPath returns the path to the live costs snapshot file.
func getLiveCostsPath() string {
	return filepath.Join(gtDataDir(), "costs-live.json")
}

// extractCostAndModelFromWorkDir extracts cost and model from Claude Code transcript for a working directory.
func extractCostAndModelFromWorkDir(workDir string) (float64, string, error) {
	projectDir, err := getClaudeProjectDir(workDir)
	if err != nil {
		return 0, "", fmt.Errorf("getting project dir: %w", err)
	}

	transcriptPath, err := findLatestTranscript(projectDir)
	if err != nil {
		return 0, "", fmt.Errorf("finding transcript: %w", err)
	}

	usage, err := parseTranscriptUsage(transcriptPath)
	if err != nil {
		return 0, "", fmt.Errorf("parsing transcript: %w", err)
	}

	return calculateCost(usage), usage.Model, nil
}

// collectLiveCosts gathers real-time cost data from all running sessions.
func collectLiveCosts() (*LiveCostSnapshot, error) {
	t := tmux.NewTmux()
	sessions, err := t.ListSessions()
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}

	var entries []LiveCostEntry
	var totalLive float64

	for _, sess := range sessions {
		if !session.IsKnownSession(sess) {
			continue
		}

		role, rig, worker := parseSessionName(sess)

		workDir, err := getTmuxSessionWorkDir(sess)
		if err != nil {
			continue
		}

		cost, model, err := extractCostAndModelFromWorkDir(workDir)
		if err != nil {
			cost = 0.0
			model = ""
		}

		running := t.IsAgentRunning(sess)

		entries = append(entries, LiveCostEntry{
			Session:   sess,
			Role:      role,
			Rig:       rig,
			Worker:    worker,
			Model:     model,
			CostUSD:   cost,
			Running:   running,
			Timestamp: time.Now(),
		})
		totalLive += cost
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Session < entries[j].Session
	})

	// Get today's logged spend
	todayEntries, _ := querySessionCostEntries(time.Now())
	var totalToday float64
	for _, e := range todayEntries {
		totalToday += e.CostUSD
	}

	return &LiveCostSnapshot{
		Timestamp:  time.Now(),
		Sessions:   entries,
		TotalLive:  totalLive,
		TotalToday: totalToday,
	}, nil
}

// runCostsSnapshot captures current session costs and writes them to costs-live.json.
func runCostsSnapshot(cmd *cobra.Command, args []string) error {
	// Reuse the existing live session scanning logic
	snapshot, err := collectLiveCosts()
	if err != nil {
		return err
	}

	// Write to costs-live.json
	livePath := getLiveCostsPath()
	// Ensure directory exists
	if err := os.MkdirAll(filepath.Dir(livePath), 0755); err != nil {
		return fmt.Errorf("creating live costs directory: %w", err)
	}

	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling live costs: %w", err)
	}

	// Atomic write via temp file
	tmpPath := livePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("writing live costs: %w", err)
	}
	if err := os.Rename(tmpPath, livePath); err != nil {
		return fmt.Errorf("renaming live costs: %w", err)
	}

	// Check predictive spend alerts on each snapshot
	checkPredictiveAlerts()

	return nil
}

// runCostsLive shows real-time costs with model and daily totals.
func runCostsLive(cmd *cobra.Command, args []string) error {
	snapshot, err := collectLiveCosts()
	if err != nil {
		return err
	}

	if costsJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(snapshot)
	}

	return outputLiveCostsHuman(snapshot)
}

func outputLiveCostsHuman(snapshot *LiveCostSnapshot) error {
	if len(snapshot.Sessions) == 0 {
		fmt.Println(style.Dim.Render("No Gas Town sessions found"))
		return nil
	}

	fmt.Printf("\n%s Live Session Costs\n\n", style.Bold.Render("$"))

	// Build today's costs by session for the TODAY column
	todayBySession := make(map[string]float64)
	todayEntries, _ := querySessionCostEntries(time.Now())
	for _, e := range todayEntries {
		todayBySession[e.SessionID] += e.CostUSD
	}

	// Header
	fmt.Printf("%-22s %-10s %-15s %-25s %10s %10s\n",
		"AGENT", "ROLE", "RIG", "MODEL", "SESSION $", "TODAY $")
	fmt.Println(strings.Repeat("-", 95))

	for _, c := range snapshot.Sessions {
		statusIcon := style.Success.Render("*")
		if !c.Running {
			statusIcon = style.Dim.Render("o")
		}

		rigWorker := c.Rig
		if c.Worker != "" && c.Worker != c.Rig {
			if rigWorker != "" {
				rigWorker += "/" + c.Worker
			} else {
				rigWorker = c.Worker
			}
		}

		// Shorten model name for display
		model := shortenModelName(c.Model)

		// Today's total for this session (from log)
		todayStr := ""
		sessionToday := todayBySession[c.Session]
		if sessionToday > 0 {
			todayStr = fmt.Sprintf("$%.2f", sessionToday)
		}

		fmt.Printf("%s %-20s %-10s %-15s %-25s %10s %10s\n",
			statusIcon,
			c.Session,
			c.Role,
			rigWorker,
			model,
			fmt.Sprintf("$%.2f", c.CostUSD),
			todayStr)
	}

	fmt.Println(strings.Repeat("-", 95))
	fmt.Printf("%-22s %-10s %-15s %-25s %10s %10s\n",
		style.Bold.Render("TOTAL"), "", "", "",
		style.Bold.Render(fmt.Sprintf("$%.2f", snapshot.TotalLive)),
		style.Bold.Render(fmt.Sprintf("$%.2f", snapshot.TotalToday)))

	// Show spending limit status
	limits := loadSpendingLimits()
	if limits != nil && limits.DailyLimitUSD > 0 {
		combined := snapshot.TotalLive + snapshot.TotalToday
		pct := (combined / limits.DailyLimitUSD) * 100
		statusIcon := style.Success.Render("*")
		if pct >= 100 {
			statusIcon = style.Error.Render("!")
		} else if pct >= float64(limits.WarningThresholdPct) {
			statusIcon = style.Warning.Render("!")
		}
		fmt.Printf("\n  %s Budget: $%.2f / $%.2f (%.0f%%)\n",
			statusIcon, combined, limits.DailyLimitUSD, pct)
	}

	fmt.Println()
	return nil
}

// shortenModelName returns a compact display name for a model.
func shortenModelName(model string) string {
	replacements := map[string]string{
		"claude-opus-4-5-20251101":  "opus-4.5",
		"claude-sonnet-4-20250514":  "sonnet-4",
		"claude-3-5-haiku-20241022": "haiku-3.5",
	}
	if short, ok := replacements[model]; ok {
		return short
	}
	if model == "" {
		return "-"
	}
	// Truncate long model names
	if len(model) > 25 {
		return model[:22] + "..."
	}
	return model
}

// ReadLiveCostSnapshot reads the latest live cost snapshot from disk.
// Returns nil if the file doesn't exist or is stale (>60s old).
func ReadLiveCostSnapshot() *LiveCostSnapshot {
	livePath := getLiveCostsPath()
	data, err := os.ReadFile(livePath)
	if err != nil {
		return nil
	}

	var snapshot LiveCostSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil
	}

	// Consider stale if older than 60 seconds
	if time.Since(snapshot.Timestamp) > 60*time.Second {
		return nil
	}

	return &snapshot
}

// CollectLiveCosts gathers real-time cost data from all running sessions.
// This is exported for use by the web API.
func CollectLiveCosts() (*LiveCostSnapshot, error) {
	return collectLiveCosts()
}

// --- gt costs analyze ---

var costsAnalyzeCmd = &cobra.Command{
	Use:   "analyze",
	Short: "Analyze token usage and cache efficiency",
	Long: `Analyze token-level cost data to identify optimization opportunities.

Shows cache hit rate per role, input/output token ratios, model usage breakdown,
and identifies roles with low cache utilization.

Examples:
  gt costs analyze              # Analyze today's costs
  gt costs analyze --week       # Analyze last 7 days
  gt costs analyze --days 3     # Analyze last 3 days
  gt costs analyze --json       # Output as JSON`,
	RunE: runCostsAnalyze,
}

// CostAnalysis is the top-level analysis result.
type CostAnalysis struct {
	Period      string              `json:"period"`
	TotalCost   float64             `json:"total_cost_usd"`
	Sessions    int                 `json:"sessions"`
	TotalTokens TokenSummary        `json:"total_tokens"`
	ByRole      map[string]*RoleAnalysis  `json:"by_role"`
	ByModel     map[string]*ModelAnalysis `json:"by_model"`
	Insights    []string            `json:"insights"`
}

// TokenSummary aggregates token counts.
type TokenSummary struct {
	Input              int     `json:"input"`
	Output             int     `json:"output"`
	CacheRead          int     `json:"cache_read"`
	CacheCreation      int     `json:"cache_creation"`
	Total              int     `json:"total"`
	CacheHitRate       float64 `json:"cache_hit_rate"`
	InputOutputRatio   float64 `json:"input_output_ratio"`
}

// RoleAnalysis holds per-role analytics.
type RoleAnalysis struct {
	Role         string       `json:"role"`
	Sessions     int          `json:"sessions"`
	TotalCost    float64      `json:"total_cost_usd"`
	AvgCost      float64      `json:"avg_cost_usd"`
	Tokens       TokenSummary `json:"tokens"`
	Models       []string     `json:"models"`
}

// ModelAnalysis holds per-model analytics.
type ModelAnalysis struct {
	Model        string       `json:"model"`
	Sessions     int          `json:"sessions"`
	TotalCost    float64      `json:"total_cost_usd"`
	Tokens       TokenSummary `json:"tokens"`
	Roles        []string     `json:"roles"`
}

func runCostsAnalyze(cmd *cobra.Command, args []string) error {
	days := analyzeDays
	if analyzeWeek {
		days = 7
	}

	// Collect entries across the requested days
	var allEntries []CostEntry
	now := time.Now()
	for i := 0; i < days; i++ {
		entries, err := querySessionCostEntries(now.AddDate(0, 0, -i))
		if err != nil {
			return fmt.Errorf("querying costs for day %d: %w", i, err)
		}
		allEntries = append(allEntries, entries...)
	}

	if len(allEntries) == 0 {
		fmt.Println(style.Dim.Render("No cost data found for the requested period"))
		return nil
	}

	analysis := buildCostAnalysis(allEntries, days)

	if costsJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(analysis)
	}

	printCostAnalysis(analysis)
	return nil
}

func buildCostAnalysis(entries []CostEntry, days int) *CostAnalysis {
	analysis := &CostAnalysis{
		ByRole:  make(map[string]*RoleAnalysis),
		ByModel: make(map[string]*ModelAnalysis),
	}

	if days == 1 {
		analysis.Period = "today"
	} else {
		analysis.Period = fmt.Sprintf("last %d days", days)
	}

	analysis.Sessions = len(entries)

	// Aggregate
	var totalInput, totalOutput, totalCacheRead, totalCacheCreate int
	roleModels := make(map[string]map[string]bool) // role -> set of models
	modelRoles := make(map[string]map[string]bool)  // model -> set of roles

	for _, e := range entries {
		analysis.TotalCost += e.CostUSD

		totalInput += e.InputTokens
		totalOutput += e.OutputTokens
		totalCacheRead += e.CacheReadInputTokens
		totalCacheCreate += e.CacheCreationInputTokens

		// Per-role aggregation
		role := e.Role
		if role == "" {
			role = "unknown"
		}
		ra, ok := analysis.ByRole[role]
		if !ok {
			ra = &RoleAnalysis{Role: role}
			analysis.ByRole[role] = ra
			roleModels[role] = make(map[string]bool)
		}
		ra.Sessions++
		ra.TotalCost += e.CostUSD
		ra.Tokens.Input += e.InputTokens
		ra.Tokens.Output += e.OutputTokens
		ra.Tokens.CacheRead += e.CacheReadInputTokens
		ra.Tokens.CacheCreation += e.CacheCreationInputTokens
		if e.Model != "" {
			roleModels[role][e.Model] = true
		}

		// Per-model aggregation
		model := e.Model
		if model == "" {
			model = "unknown"
		}
		ma, ok := analysis.ByModel[model]
		if !ok {
			ma = &ModelAnalysis{Model: model}
			analysis.ByModel[model] = ma
			modelRoles[model] = make(map[string]bool)
		}
		ma.Sessions++
		ma.TotalCost += e.CostUSD
		ma.Tokens.Input += e.InputTokens
		ma.Tokens.Output += e.OutputTokens
		ma.Tokens.CacheRead += e.CacheReadInputTokens
		ma.Tokens.CacheCreation += e.CacheCreationInputTokens
		if e.Role != "" {
			modelRoles[model][e.Role] = true
		}
	}

	// Compute totals
	totalAll := totalInput + totalOutput + totalCacheRead + totalCacheCreate
	analysis.TotalTokens = TokenSummary{
		Input:         totalInput,
		Output:        totalOutput,
		CacheRead:     totalCacheRead,
		CacheCreation: totalCacheCreate,
		Total:         totalAll,
	}
	totalInputAll := totalInput + totalCacheRead + totalCacheCreate
	if totalInputAll > 0 {
		analysis.TotalTokens.CacheHitRate = float64(totalCacheRead) / float64(totalInputAll)
	}
	if totalOutput > 0 {
		analysis.TotalTokens.InputOutputRatio = float64(totalInputAll) / float64(totalOutput)
	}

	// Finalize per-role
	for role, ra := range analysis.ByRole {
		if ra.Sessions > 0 {
			ra.AvgCost = ra.TotalCost / float64(ra.Sessions)
		}
		roleInputAll := ra.Tokens.Input + ra.Tokens.CacheRead + ra.Tokens.CacheCreation
		ra.Tokens.Total = roleInputAll + ra.Tokens.Output
		if roleInputAll > 0 {
			ra.Tokens.CacheHitRate = float64(ra.Tokens.CacheRead) / float64(roleInputAll)
		}
		if ra.Tokens.Output > 0 {
			ra.Tokens.InputOutputRatio = float64(roleInputAll) / float64(ra.Tokens.Output)
		}
		for m := range roleModels[role] {
			ra.Models = append(ra.Models, shortenModelName(m))
		}
		sort.Strings(ra.Models)
	}

	// Finalize per-model
	for model, ma := range analysis.ByModel {
		modelInputAll := ma.Tokens.Input + ma.Tokens.CacheRead + ma.Tokens.CacheCreation
		ma.Tokens.Total = modelInputAll + ma.Tokens.Output
		if modelInputAll > 0 {
			ma.Tokens.CacheHitRate = float64(ma.Tokens.CacheRead) / float64(modelInputAll)
		}
		if ma.Tokens.Output > 0 {
			ma.Tokens.InputOutputRatio = float64(modelInputAll) / float64(ma.Tokens.Output)
		}
		for r := range modelRoles[model] {
			ma.Roles = append(ma.Roles, r)
		}
		sort.Strings(ma.Roles)
	}

	// Generate insights
	analysis.Insights = generateCostInsights(analysis)

	return analysis
}

func generateCostInsights(a *CostAnalysis) []string {
	var insights []string

	// Check overall cache hit rate
	if a.TotalTokens.CacheHitRate < 0.5 && a.TotalTokens.Total > 0 {
		insights = append(insights, fmt.Sprintf(
			"Low overall cache hit rate (%.0f%%). Prompt caching may not be effective — check template stability.",
			a.TotalTokens.CacheHitRate*100))
	} else if a.TotalTokens.CacheHitRate >= 0.8 {
		insights = append(insights, fmt.Sprintf(
			"Good cache hit rate (%.0f%%). Prompt caching is working well.",
			a.TotalTokens.CacheHitRate*100))
	}

	// Identify roles with low cache utilization
	for _, ra := range a.ByRole {
		if ra.Tokens.Total == 0 {
			continue
		}
		if ra.Tokens.CacheHitRate < 0.3 && ra.Sessions >= 3 {
			insights = append(insights, fmt.Sprintf(
				"Role '%s' has low cache hit rate (%.0f%% across %d sessions). Consider stabilizing its prompt template.",
				ra.Role, ra.Tokens.CacheHitRate*100, ra.Sessions))
		}
	}

	// High output ratio = expensive generation
	for _, ra := range a.ByRole {
		if ra.Tokens.Total == 0 || ra.Tokens.Output == 0 {
			continue
		}
		if ra.Tokens.InputOutputRatio < 2.0 && ra.Sessions >= 2 {
			insights = append(insights, fmt.Sprintf(
				"Role '%s' has high output ratio (%.1f:1 input:output). Output tokens are 5x more expensive — review if generation is excessive.",
				ra.Role, ra.Tokens.InputOutputRatio))
		}
	}

	// Check if no token data is available
	if a.TotalTokens.Total == 0 && a.Sessions > 0 {
		insights = append(insights, "No token-level data available. Token analytics require sessions recorded after this feature was enabled.")
	}

	return insights
}

func printCostAnalysis(a *CostAnalysis) {
	fmt.Printf("\n%s Cost Analysis (%s)\n\n", style.Bold.Render("📊"), a.Period)

	// Summary
	fmt.Printf("  Total: %s across %d sessions\n",
		style.Bold.Render(fmt.Sprintf("$%.2f", a.TotalCost)), a.Sessions)

	if a.TotalTokens.Total > 0 {
		fmt.Printf("  Tokens: %s total (cache hit rate: %s)\n",
			formatTokenCount(a.TotalTokens.Total),
			formatPct(a.TotalTokens.CacheHitRate))
		fmt.Printf("  Breakdown: %s input, %s output, %s cache-read, %s cache-create\n",
			formatTokenCount(a.TotalTokens.Input),
			formatTokenCount(a.TotalTokens.Output),
			formatTokenCount(a.TotalTokens.CacheRead),
			formatTokenCount(a.TotalTokens.CacheCreation))
	}

	// By Role
	fmt.Printf("\n%s\n", style.Bold.Render("By Role:"))
	fmt.Printf("  %-15s %8s %8s %10s %10s %10s\n",
		"ROLE", "SESSIONS", "COST", "CACHE HIT", "IN:OUT", "MODEL")
	fmt.Printf("  %s\n", strings.Repeat("─", 70))

	roles := make([]string, 0, len(a.ByRole))
	for role := range a.ByRole {
		roles = append(roles, role)
	}
	sort.Strings(roles)

	for _, role := range roles {
		ra := a.ByRole[role]
		models := strings.Join(ra.Models, ",")
		if models == "" {
			models = "-"
		}
		cacheStr := "-"
		ioStr := "-"
		if ra.Tokens.Total > 0 {
			cacheStr = formatPct(ra.Tokens.CacheHitRate)
			ioStr = fmt.Sprintf("%.1f:1", ra.Tokens.InputOutputRatio)
		}
		fmt.Printf("  %-15s %8d %7s %10s %10s %10s\n",
			role, ra.Sessions, fmt.Sprintf("$%.2f", ra.TotalCost),
			cacheStr, ioStr, models)
	}

	// By Model
	fmt.Printf("\n%s\n", style.Bold.Render("By Model:"))
	fmt.Printf("  %-15s %8s %8s %10s %s\n",
		"MODEL", "SESSIONS", "COST", "CACHE HIT", "ROLES")
	fmt.Printf("  %s\n", strings.Repeat("─", 60))

	models := make([]string, 0, len(a.ByModel))
	for model := range a.ByModel {
		models = append(models, model)
	}
	sort.Strings(models)

	for _, model := range models {
		ma := a.ByModel[model]
		cacheStr := "-"
		if ma.Tokens.Total > 0 {
			cacheStr = formatPct(ma.Tokens.CacheHitRate)
		}
		rolesStr := strings.Join(ma.Roles, ", ")
		fmt.Printf("  %-15s %8d %7s %10s %s\n",
			shortenModelName(model), ma.Sessions,
			fmt.Sprintf("$%.2f", ma.TotalCost), cacheStr, rolesStr)
	}

	// Insights
	if len(a.Insights) > 0 {
		fmt.Printf("\n%s\n", style.Bold.Render("Insights:"))
		for _, insight := range a.Insights {
			fmt.Printf("  • %s\n", insight)
		}
	}

	fmt.Println()
}

func formatTokenCount(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

func formatPct(rate float64) string {
	return fmt.Sprintf("%.0f%%", rate*100)
}

// AnalyzeCosts builds a cost analysis for the given number of days.
// Exported for use by the web API.
func AnalyzeCosts(days int) (*CostAnalysis, error) {
	var allEntries []CostEntry
	now := time.Now()
	for i := 0; i < days; i++ {
		entries, err := querySessionCostEntries(now.AddDate(0, 0, -i))
		if err != nil {
			return nil, fmt.Errorf("querying costs for day %d: %w", i, err)
		}
		allEntries = append(allEntries, entries...)
	}
	return buildCostAnalysis(allEntries, days), nil
}

// ConvoyCostEntry represents cost attribution for a single bead within a convoy.
type ConvoyCostEntry struct {
	BeadID   string  `json:"bead_id"`
	Agent    string  `json:"agent,omitempty"`
	Sessions int     `json:"sessions"`
	CostUSD  float64 `json:"cost_usd"`
}

// ConvoyCostSummary represents the total cost breakdown for a convoy.
type ConvoyCostSummary struct {
	ConvoyID   string            `json:"convoy_id"`
	Title      string            `json:"title,omitempty"`
	Status     string            `json:"status,omitempty"`
	TotalCost  float64           `json:"total_cost_usd"`
	Sessions   int               `json:"sessions"`
	ByBead     []ConvoyCostEntry `json:"by_bead"`
}

// ConvoyCosts calculates cost attribution for a specific convoy.
// Exported for use by the web API.
func ConvoyCosts(convoyID string, days int) (*ConvoyCostSummary, error) {
	// Collect cost entries across the date range
	var allEntries []CostEntry
	now := time.Now()
	for i := 0; i < days; i++ {
		entries, err := querySessionCostEntries(now.AddDate(0, 0, -i))
		if err != nil {
			continue
		}
		allEntries = append(allEntries, entries...)
	}

	// Filter entries that belong to this convoy (by convoy_id or work_item)
	beadCosts := make(map[string]*ConvoyCostEntry)
	totalCost := 0.0
	totalSessions := 0

	for _, e := range allEntries {
		if e.ConvoyID != convoyID {
			continue
		}
		beadID := e.WorkItem
		if beadID == "" {
			beadID = "(unknown)"
		}
		if _, ok := beadCosts[beadID]; !ok {
			beadCosts[beadID] = &ConvoyCostEntry{
				BeadID: beadID,
			}
		}
		bc := beadCosts[beadID]
		bc.Sessions++
		bc.CostUSD += e.CostUSD
		if bc.Agent == "" && e.Worker != "" {
			bc.Agent = e.Worker
		} else if bc.Agent == "" && e.Role != "" {
			bc.Agent = e.Role
		}
		totalCost += e.CostUSD
		totalSessions++
	}

	// Build sorted bead list
	beadList := make([]ConvoyCostEntry, 0, len(beadCosts))
	for _, bc := range beadCosts {
		beadList = append(beadList, *bc)
	}
	sort.Slice(beadList, func(i, j int) bool {
		return beadList[i].CostUSD > beadList[j].CostUSD
	})

	return &ConvoyCostSummary{
		ConvoyID:  convoyID,
		TotalCost: totalCost,
		Sessions:  totalSessions,
		ByBead:    beadList,
	}, nil
}

// --- gt costs forecast ---

var costsForecastCmd = &cobra.Command{
	Use:   "forecast",
	Short: "Show projected daily spend based on current burn rate",
	Long: `Forecast daily spending based on the current burn rate.

Calculates burn rate from today's spend and hours elapsed, then projects
the daily total. Compares against configured spending limits and shows
whether you are on pace to hit the limit.

Examples:
  gt costs forecast         # Show forecast
  gt costs forecast --json  # Machine-readable output`,
	RunE: runCostsForecast,
}

// CostForecast is the JSON output structure for the forecast command.
type CostForecast struct {
	BurnRatePerHourUSD  float64 `json:"burn_rate_per_hour_usd"`
	TodaySoFarUSD       float64 `json:"today_so_far_usd"`
	ProjectedDailyUSD   float64 `json:"projected_daily_usd"`
	DailyLimitUSD       float64 `json:"daily_limit_usd,omitempty"`
	ProjectedPctOfLimit float64 `json:"projected_pct_of_limit,omitempty"`
	Status              string  `json:"status"` // "on_pace", "warning", "over_limit"
	HoursElapsed        float64 `json:"hours_elapsed"`
	Sessions            int     `json:"sessions"`
	ActiveSessions      int     `json:"active_sessions,omitempty"`
	ActiveSessionCost   float64 `json:"active_session_cost_usd,omitempty"`
}

func runCostsForecast(cmd *cobra.Command, args []string) error {
	forecast, err := BuildCostForecast()
	if err != nil {
		return err
	}

	if forecastJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(forecast)
	}

	return outputForecastHuman(forecast)
}

// BuildCostForecast calculates the current burn rate and projected daily spend.
// Exported for use by the web API and predictive alerts.
func BuildCostForecast() (*CostForecast, error) {
	now := time.Now()

	// Get today's logged costs
	entries, err := querySessionCostEntries(now)
	if err != nil {
		return nil, fmt.Errorf("querying costs: %w", err)
	}

	var totalToday float64
	for _, e := range entries {
		totalToday += e.CostUSD
	}

	// Calculate hours elapsed since start of day
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	hoursElapsed := now.Sub(startOfDay).Hours()
	if hoursElapsed < 0.1 {
		hoursElapsed = 0.1 // Avoid division by zero early in the day
	}

	// Include live session costs (not yet recorded)
	var activeSessionCost float64
	var activeSessions int
	snapshot, liveErr := collectLiveCosts()
	if liveErr == nil && snapshot != nil {
		activeSessionCost = snapshot.TotalLive
		activeSessions = len(snapshot.Sessions)
	}

	// Total effective spend = logged + live
	effectiveTotal := totalToday + activeSessionCost

	// Calculate burn rate and projection
	burnRate := effectiveTotal / hoursElapsed
	projected := burnRate * 24

	forecast := &CostForecast{
		BurnRatePerHourUSD: burnRate,
		TodaySoFarUSD:      effectiveTotal,
		ProjectedDailyUSD:  projected,
		Status:             "on_pace",
		HoursElapsed:       hoursElapsed,
		Sessions:           len(entries),
		ActiveSessions:     activeSessions,
		ActiveSessionCost:  activeSessionCost,
	}

	// Compare against limits
	limits := loadSpendingLimits()
	if limits != nil && limits.DailyLimitUSD > 0 {
		forecast.DailyLimitUSD = limits.DailyLimitUSD
		forecast.ProjectedPctOfLimit = (projected / limits.DailyLimitUSD) * 100

		warnPct := float64(limits.WarningThresholdPct)
		if warnPct == 0 {
			warnPct = 80
		}
		if forecast.ProjectedPctOfLimit >= 100 {
			forecast.Status = "over_limit"
		} else if forecast.ProjectedPctOfLimit >= warnPct {
			forecast.Status = "warning"
		}
	}

	return forecast, nil
}

func outputForecastHuman(f *CostForecast) error {
	fmt.Printf("\n%s Spend Forecast\n\n", style.Bold.Render("$"))

	fmt.Printf("  Current burn rate:  %s/hour\n", style.Bold.Render(fmt.Sprintf("$%.2f", f.BurnRatePerHourUSD)))
	fmt.Printf("  Today so far:       $%.2f", f.TodaySoFarUSD)
	if f.ActiveSessions > 0 {
		fmt.Printf(" (%d logged + $%.2f in %d active sessions)", f.Sessions, f.ActiveSessionCost, f.ActiveSessions)
	}
	fmt.Println()
	fmt.Printf("  Projected today:    %s\n", style.Bold.Render(fmt.Sprintf("$%.2f", f.ProjectedDailyUSD)))

	if f.DailyLimitUSD > 0 {
		fmt.Printf("  Daily limit:        $%.2f\n", f.DailyLimitUSD)

		pctStr := fmt.Sprintf("%.0f%%", f.ProjectedPctOfLimit)
		switch f.Status {
		case "over_limit":
			pctStr = style.Error.Render(pctStr + " OVER LIMIT")
		case "warning":
			pctStr = style.Warning.Render(pctStr)
		default:
			pctStr = style.Success.Render(pctStr)
		}
		fmt.Printf("  Status:             %s of limit\n", pctStr)
	} else {
		fmt.Printf("  %s\n", style.Dim.Render("No daily limit configured."))
	}

	fmt.Printf("\n  %s (%.1f hours elapsed today)\n", style.Dim.Render("Based on"), f.HoursElapsed)
	fmt.Println()
	return nil
}

// --- Predictive spend alerts ---

// getForecastAlertPath returns the path to the forecast alert state file.
// This file tracks the last alert sent to prevent duplicate alerts within a day.
func getForecastAlertPath() string {
	return filepath.Join(gtDataDir(), "forecast-alert-state.json")
}

// ForecastAlertState tracks the last predictive alert to avoid duplicates.
type ForecastAlertState struct {
	Date          string  `json:"date"`           // YYYY-MM-DD of last alert
	LastAlertPct  float64 `json:"last_alert_pct"` // Projected % when last alert fired
	AlertCount    int     `json:"alert_count"`    // Number of alerts sent today
}

// checkPredictiveAlerts evaluates the current forecast and sends alerts if needed.
// Called from runCostsSnapshot (hook-driven) to proactively warn about overspend.
func checkPredictiveAlerts() {
	limits := loadSpendingLimits()
	if limits == nil || limits.DailyLimitUSD <= 0 {
		return
	}

	warnPct := float64(limits.WarningThresholdPct)
	if warnPct == 0 {
		warnPct = 80
	}

	// Build forecast
	forecast, err := BuildCostForecast()
	if err != nil || forecast == nil {
		return
	}

	// Only alert if projected spend crosses warning threshold
	if forecast.ProjectedPctOfLimit < warnPct {
		return
	}

	// Check if we already sent an alert at this level today
	today := time.Now().Format("2006-01-02")
	state := loadForecastAlertState()

	if state.Date == today {
		// Already alerted today — only re-alert if the situation escalated significantly
		// (crossed from warning to over_limit, or pct jumped by 10+ points)
		if forecast.ProjectedPctOfLimit-state.LastAlertPct < 10 {
			return
		}
	}

	// Send alert mail to mayor
	townRoot, err := workspace.FindFromCwd()
	if err != nil {
		return
	}

	var subject, body string
	if forecast.ProjectedPctOfLimit >= 100 {
		subject = fmt.Sprintf("ALERT: Projected spend $%.2f EXCEEDS daily limit $%.2f", forecast.ProjectedDailyUSD, forecast.DailyLimitUSD)
		body = fmt.Sprintf(
			"Projected daily spend: $%.2f (%.0f%% of $%.2f limit)\n"+
				"Current burn rate: $%.2f/hour\n"+
				"Today so far: $%.2f\n"+
				"Hours elapsed: %.1f\n\n"+
				"Action: Consider pausing non-essential work or increasing the daily limit.",
			forecast.ProjectedDailyUSD, forecast.ProjectedPctOfLimit, forecast.DailyLimitUSD,
			forecast.BurnRatePerHourUSD,
			forecast.TodaySoFarUSD,
			forecast.HoursElapsed,
		)
	} else {
		subject = fmt.Sprintf("Spend warning: projected $%.2f (%.0f%% of $%.2f limit)", forecast.ProjectedDailyUSD, forecast.ProjectedPctOfLimit, forecast.DailyLimitUSD)
		body = fmt.Sprintf(
			"Projected daily spend: $%.2f (%.0f%% of $%.2f limit)\n"+
				"Current burn rate: $%.2f/hour\n"+
				"Today so far: $%.2f\n"+
				"Hours elapsed: %.1f\n\n"+
				"This is a predictive warning — actual spend may differ as workload changes.",
			forecast.ProjectedDailyUSD, forecast.ProjectedPctOfLimit, forecast.DailyLimitUSD,
			forecast.BurnRatePerHourUSD,
			forecast.TodaySoFarUSD,
			forecast.HoursElapsed,
		)
	}

	// Send mail to mayor (best-effort)
	sendMail(townRoot, "mayor/", subject, body)

	// Send OS notification (best-effort)
	sendOSNotification(subject)

	// Update alert state
	saveForecastAlertState(ForecastAlertState{
		Date:         today,
		LastAlertPct: forecast.ProjectedPctOfLimit,
		AlertCount:   state.AlertCount + 1,
	})
}

// loadForecastAlertState reads the alert state file.
func loadForecastAlertState() ForecastAlertState {
	data, err := os.ReadFile(getForecastAlertPath())
	if err != nil {
		return ForecastAlertState{}
	}
	var state ForecastAlertState
	if err := json.Unmarshal(data, &state); err != nil {
		return ForecastAlertState{}
	}
	return state
}

// saveForecastAlertState writes the alert state file.
func saveForecastAlertState(state ForecastAlertState) {
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	dir := filepath.Dir(getForecastAlertPath())
	_ = os.MkdirAll(dir, 0755)
	_ = os.WriteFile(getForecastAlertPath(), data, 0644)
}

// sendOSNotification sends a desktop notification via notify-send (Linux) or osascript (macOS).
func sendOSNotification(message string) {
	// Try notify-send (Linux)
	cmd := exec.Command("notify-send", "--urgency=critical", "Gas Town Spending Alert", message)
	if cmd.Run() == nil {
		return
	}
	// Try osascript (macOS)
	script := fmt.Sprintf(`display notification %q with title "Gas Town Spending Alert" sound name "Basso"`, message)
	cmd = exec.Command("osascript", "-e", script)
	_ = cmd.Run() // Best effort
}

// ConvoyCostsByConvoy aggregates costs across all convoys for the given date range.
// Exported for use by the web API.
func ConvoyCostsByConvoy(days int) ([]ConvoyCostSummary, error) {
	var allEntries []CostEntry
	now := time.Now()
	for i := 0; i < days; i++ {
		entries, err := querySessionCostEntries(now.AddDate(0, 0, -i))
		if err != nil {
			continue
		}
		allEntries = append(allEntries, entries...)
	}

	// Group by convoy ID
	convoyMap := make(map[string]*ConvoyCostSummary)
	for _, e := range allEntries {
		if e.ConvoyID == "" {
			continue
		}
		if _, ok := convoyMap[e.ConvoyID]; !ok {
			convoyMap[e.ConvoyID] = &ConvoyCostSummary{
				ConvoyID: e.ConvoyID,
				ByBead:   []ConvoyCostEntry{},
			}
		}
		cs := convoyMap[e.ConvoyID]
		cs.TotalCost += e.CostUSD
		cs.Sessions++
	}

	result := make([]ConvoyCostSummary, 0, len(convoyMap))
	for _, cs := range convoyMap {
		result = append(result, *cs)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].TotalCost > result[j].TotalCost
	})

	return result, nil
}
