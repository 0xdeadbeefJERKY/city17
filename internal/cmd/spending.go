// Package cmd provides CLI commands for the gt tool.
package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/workspace"
)

var (
	spendingJSON      bool
	spendingRemaining bool
	spendingForecast  bool
)

var spendingCmd = &cobra.Command{
	Use:     "spending",
	GroupID: GroupDiag,
	Short:   "Show current spend and budget status",
	Long: `Display real-time spending status against configured limits.

Shows today's total spend, breakdown by role/rig, and budget remaining.
Spending limits are configured in settings/config.json under "spending_limits".

Examples:
  gt spending              # Today's spend and budget status
  gt spending --remaining  # Budget remaining before limits hit
  gt spending --forecast   # Projected daily spend at current burn rate
  gt spending --json       # Machine-readable output`,
	RunE: runSpending,
}

func init() {
	rootCmd.AddCommand(spendingCmd)
	spendingCmd.Flags().BoolVar(&spendingJSON, "json", false, "Output as JSON")
	spendingCmd.Flags().BoolVar(&spendingRemaining, "remaining", false, "Show budget remaining before limits hit")
	spendingCmd.Flags().BoolVar(&spendingForecast, "forecast", false, "Show projected daily spend at current burn rate")
}

// SpendingOutput is the JSON output structure for the spending command.
type SpendingOutput struct {
	TodayUSD      float64            `json:"today_usd"`
	PatrolCostUSD float64            `json:"patrol_cost_usd,omitempty"` // deacon + witness + refinery
	ByRole        map[string]float64 `json:"by_role,omitempty"`
	ByRig         map[string]float64 `json:"by_rig,omitempty"`
	Sessions      int                `json:"sessions"`
	Limits        *SpendingLimits    `json:"limits,omitempty"`
	Remaining     *SpendingRemaining `json:"remaining,omitempty"`
	Forecast      *SpendingForecast  `json:"forecast,omitempty"`
	LimitStatus   string             `json:"limit_status"` // "ok", "warning", "exceeded"
}

// SpendingLimits mirrors the configured limits for output.
type SpendingLimits struct {
	DailyLimitUSD       float64 `json:"daily_limit_usd,omitempty"`
	WeeklyLimitUSD      float64 `json:"weekly_limit_usd,omitempty"`
	PerRigDailyLimitUSD float64 `json:"per_rig_daily_limit_usd,omitempty"`
	ActionOnLimit       string  `json:"action_on_limit,omitempty"`
}

// SpendingRemaining shows budget remaining.
type SpendingRemaining struct {
	DailyRemainingUSD  float64            `json:"daily_remaining_usd,omitempty"`
	WeeklyRemainingUSD float64            `json:"weekly_remaining_usd,omitempty"`
	ByRigRemainingUSD  map[string]float64 `json:"by_rig_remaining_usd,omitempty"`
}

// SpendingForecast shows projected spend.
type SpendingForecast struct {
	BurnRatePerHourUSD  float64 `json:"burn_rate_per_hour_usd"`
	ProjectedDailyUSD   float64 `json:"projected_daily_usd"`
	DailyLimitUSD       float64 `json:"daily_limit_usd,omitempty"`
	ProjectedPctOfLimit float64 `json:"projected_pct_of_limit,omitempty"`
}

func runSpending(cmd *cobra.Command, args []string) error {
	now := time.Now()

	// Load today's cost entries from the log
	entries, err := querySessionCostEntries(now)
	if err != nil {
		return fmt.Errorf("querying costs: %w", err)
	}

	// Calculate totals
	var totalToday float64
	byRole := make(map[string]float64)
	byRig := make(map[string]float64)

	for _, e := range entries {
		totalToday += e.CostUSD
		byRole[e.Role] += e.CostUSD
		if e.Rig != "" {
			byRig[e.Rig] += e.CostUSD
		}
	}

	// Load spending limits from settings
	limitsConfig := loadSpendingLimits()

	// Build output
	output := SpendingOutput{
		TodayUSD:    totalToday,
		ByRole:      byRole,
		ByRig:       byRig,
		Sessions:    len(entries),
		LimitStatus: "ok",
	}

	// Calculate patrol overhead (deacon + witness + refinery)
	patrolRoles := map[string]bool{"deacon": true, "witness": true, "refinery": true}
	var patrolCost float64
	for role, cost := range output.ByRole {
		if patrolRoles[role] {
			patrolCost += cost
		}
	}
	output.PatrolCostUSD = patrolCost

	hasAnyLimit := limitsConfig != nil && (limitsConfig.DailyLimitUSD > 0 || limitsConfig.WeeklyLimitUSD > 0 || limitsConfig.PerRigDailyLimitUSD > 0)
	if hasAnyLimit {
		output.Limits = &SpendingLimits{
			DailyLimitUSD:       limitsConfig.DailyLimitUSD,
			WeeklyLimitUSD:      limitsConfig.WeeklyLimitUSD,
			PerRigDailyLimitUSD: limitsConfig.PerRigDailyLimitUSD,
			ActionOnLimit:       limitsConfig.ActionOnLimit,
		}

		// Check limit status — daily
		warnPct := limitsConfig.WarningThresholdPct
		if warnPct == 0 {
			warnPct = 80
		}
		if limitsConfig.DailyLimitUSD > 0 {
			usedPct := (totalToday / limitsConfig.DailyLimitUSD) * 100
			if usedPct >= 100 {
				output.LimitStatus = "exceeded"
			} else if usedPct >= float64(warnPct) {
				output.LimitStatus = "warning"
			}
		}

		// Check limit status — weekly (only escalate, never downgrade)
		if limitsConfig.WeeklyLimitUSD > 0 && output.LimitStatus != "exceeded" {
			weekTotal, weekErr := GetWeeklySpend()
			if weekErr == nil {
				weekUsedPct := (weekTotal / limitsConfig.WeeklyLimitUSD) * 100
				if weekUsedPct >= 100 {
					output.LimitStatus = "exceeded"
				} else if weekUsedPct >= float64(warnPct) && output.LimitStatus != "warning" {
					output.LimitStatus = "warning"
				}
			}
		}

		// Check limit status — per-rig (only escalate)
		if limitsConfig.PerRigDailyLimitUSD > 0 && output.LimitStatus != "exceeded" {
			for _, rigSpend := range byRig {
				rigUsedPct := (rigSpend / limitsConfig.PerRigDailyLimitUSD) * 100
				if rigUsedPct >= 100 {
					output.LimitStatus = "exceeded"
					break
				} else if rigUsedPct >= float64(warnPct) && output.LimitStatus != "warning" {
					output.LimitStatus = "warning"
				}
			}
		}
	}

	if spendingRemaining && limitsConfig != nil {
		output.Remaining = calculateRemaining(totalToday, byRig, limitsConfig, now)
	}

	if spendingForecast {
		output.Forecast = calculateForecast(totalToday, limitsConfig, now)
	}

	if spendingJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(output)
	}

	return outputSpendingHuman(output, limitsConfig)
}

func calculateRemaining(totalToday float64, byRig map[string]float64, limits *config.SpendingLimitsConfig, now time.Time) *SpendingRemaining {
	remaining := &SpendingRemaining{}

	if limits.DailyLimitUSD > 0 {
		remaining.DailyRemainingUSD = limits.DailyLimitUSD - totalToday
		if remaining.DailyRemainingUSD < 0 {
			remaining.DailyRemainingUSD = 0
		}
	}

	if limits.WeeklyLimitUSD > 0 {
		// Load this week's entries for weekly remaining
		weekTotal := totalToday
		for i := 1; i < 7; i++ {
			dayEntries, _ := querySessionCostEntries(now.AddDate(0, 0, -i))
			for _, e := range dayEntries {
				weekTotal += e.CostUSD
			}
		}
		remaining.WeeklyRemainingUSD = limits.WeeklyLimitUSD - weekTotal
		if remaining.WeeklyRemainingUSD < 0 {
			remaining.WeeklyRemainingUSD = 0
		}
	}

	if limits.PerRigDailyLimitUSD > 0 && len(byRig) > 0 {
		remaining.ByRigRemainingUSD = make(map[string]float64)
		for rig, spent := range byRig {
			rem := limits.PerRigDailyLimitUSD - spent
			if rem < 0 {
				rem = 0
			}
			remaining.ByRigRemainingUSD[rig] = rem
		}
	}

	return remaining
}

func calculateForecast(totalToday float64, limits *config.SpendingLimitsConfig, now time.Time) *SpendingForecast {
	// Calculate burn rate from hours elapsed today
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	hoursElapsed := now.Sub(startOfDay).Hours()
	if hoursElapsed < 0.1 {
		hoursElapsed = 0.1 // Avoid division by zero early in the day
	}

	burnRate := totalToday / hoursElapsed
	projected := burnRate * 24

	forecast := &SpendingForecast{
		BurnRatePerHourUSD: burnRate,
		ProjectedDailyUSD:  projected,
	}

	if limits != nil && limits.DailyLimitUSD > 0 {
		forecast.DailyLimitUSD = limits.DailyLimitUSD
		forecast.ProjectedPctOfLimit = (projected / limits.DailyLimitUSD) * 100
	}

	return forecast
}

func outputSpendingHuman(output SpendingOutput, limits *config.SpendingLimitsConfig) error {
	fmt.Printf("\n%s Spending Status\n\n", style.Bold.Render("$"))

	// Today's total
	statusIcon := style.Success.Render("●")
	if output.LimitStatus == "warning" {
		statusIcon = style.Warning.Render("●")
	} else if output.LimitStatus == "exceeded" {
		statusIcon = style.Error.Render("●")
	}

	todayStr := fmt.Sprintf("$%.2f", output.TodayUSD)
	if limits != nil && limits.DailyLimitUSD > 0 {
		todayStr = fmt.Sprintf("$%.2f / $%.2f", output.TodayUSD, limits.DailyLimitUSD)
	}
	fmt.Printf("  %s Today: %s (%d sessions)\n", statusIcon, style.Bold.Render(todayStr), output.Sessions)

	if output.LimitStatus == "exceeded" {
		action := "pause_autonomous"
		if limits != nil && limits.ActionOnLimit != "" {
			action = limits.ActionOnLimit
		}
		fmt.Printf("    %s\n", style.Error.Render(fmt.Sprintf("LIMIT EXCEEDED — action: %s", action)))
	}

	// By role breakdown
	if len(output.ByRole) > 0 {
		fmt.Printf("\n  %s\n", style.Dim.Render("By Role:"))
		roles := sortedKeys(output.ByRole)
		for _, role := range roles {
			fmt.Printf("    %-12s $%.2f\n", role, output.ByRole[role])
		}
	}

	// Patrol overhead
	if output.PatrolCostUSD > 0 {
		fmt.Printf("\n  %s\n", style.Dim.Render(fmt.Sprintf("Patrol overhead: $%.2f (deacon + witness + refinery)", output.PatrolCostUSD)))
	}

	// By rig breakdown
	if len(output.ByRig) > 0 {
		fmt.Printf("\n  %s\n", style.Dim.Render("By Rig:"))
		rigs := sortedKeys(output.ByRig)
		for _, rig := range rigs {
			rigStr := fmt.Sprintf("$%.2f", output.ByRig[rig])
			if limits != nil && limits.PerRigDailyLimitUSD > 0 {
				rigStr = fmt.Sprintf("$%.2f / $%.2f", output.ByRig[rig], limits.PerRigDailyLimitUSD)
				if output.ByRig[rig] >= limits.PerRigDailyLimitUSD {
					rigStr += " " + style.Error.Render("EXCEEDED")
				}
			}
			fmt.Printf("    %-15s %s\n", rig, rigStr)
		}
	}

	// Remaining
	if output.Remaining != nil {
		fmt.Printf("\n  %s\n", style.Dim.Render("Remaining:"))
		if output.Remaining.DailyRemainingUSD > 0 || (limits != nil && limits.DailyLimitUSD > 0) {
			fmt.Printf("    Daily:  $%.2f\n", output.Remaining.DailyRemainingUSD)
		}
		if output.Remaining.WeeklyRemainingUSD > 0 || (limits != nil && limits.WeeklyLimitUSD > 0) {
			fmt.Printf("    Weekly: $%.2f\n", output.Remaining.WeeklyRemainingUSD)
		}
	}

	// Forecast
	if output.Forecast != nil {
		fmt.Printf("\n  %s\n", style.Dim.Render("Forecast:"))
		fmt.Printf("    Burn rate:  $%.2f/hour\n", output.Forecast.BurnRatePerHourUSD)
		fmt.Printf("    Projected:  $%.2f today\n", output.Forecast.ProjectedDailyUSD)
		if output.Forecast.DailyLimitUSD > 0 {
			pctStr := fmt.Sprintf("%.0f%%", output.Forecast.ProjectedPctOfLimit)
			if output.Forecast.ProjectedPctOfLimit >= 100 {
				pctStr = style.Error.Render(pctStr + " OVER LIMIT")
			} else if output.Forecast.ProjectedPctOfLimit >= 80 {
				pctStr = style.Warning.Render(pctStr)
			}
			fmt.Printf("    Of limit:   %s\n", pctStr)
		}
	}

	// Limits config summary
	if limits == nil || limits.DailyLimitUSD == 0 {
		fmt.Printf("\n  %s\n", style.Dim.Render("No spending limits configured. Set in settings/config.json under \"spending_limits\"."))
	}

	fmt.Println()
	return nil
}

// loadSpendingLimits loads the spending limits from town settings.
func loadSpendingLimits() *config.SpendingLimitsConfig {
	townRoot, err := workspace.FindFromCwd()
	if err != nil {
		return nil
	}
	settings, err := config.LoadOrCreateTownSettings(config.TownSettingsPath(townRoot))
	if err != nil {
		return nil
	}
	return settings.SpendingLimits
}

// CheckSpendingLimits checks if current spending has exceeded configured limits.
// Returns (exceeded bool, status string, err error).
// Checks daily and weekly global limits. For per-rig limits, use CheckRigSpendingLimits.
// This is called by costs record and session lifecycle to enforce limits.
func CheckSpendingLimits() (exceeded bool, status string, err error) {
	limits := loadSpendingLimits()
	if limits == nil {
		return false, "no_limits", nil
	}
	if limits.DailyLimitUSD <= 0 && limits.WeeklyLimitUSD <= 0 {
		return false, "no_limits", nil
	}

	now := time.Now()
	action := limits.ActionOnLimit
	if action == "" {
		action = "pause_autonomous"
	}

	// Load today's costs
	entries, err := querySessionCostEntries(now)
	if err != nil {
		// Fail open — don't block agents on cost query errors
		return false, "error", nil
	}

	var totalToday float64
	for _, e := range entries {
		totalToday += e.CostUSD
	}

	// Check daily limit
	if limits.DailyLimitUSD > 0 && totalToday >= limits.DailyLimitUSD {
		return true, action, nil
	}

	// Check weekly limit
	if limits.WeeklyLimitUSD > 0 {
		weekTotal := totalToday
		for i := 1; i < 7; i++ {
			dayEntries, dayErr := querySessionCostEntries(now.AddDate(0, 0, -i))
			if dayErr != nil {
				// Fail open on individual day query errors
				continue
			}
			for _, e := range dayEntries {
				weekTotal += e.CostUSD
			}
		}
		if weekTotal >= limits.WeeklyLimitUSD {
			return true, action, nil
		}
	}

	// Check warning threshold against daily limit
	if limits.DailyLimitUSD > 0 {
		warnPct := limits.WarningThresholdPct
		if warnPct == 0 {
			warnPct = 80
		}
		usedPct := (totalToday / limits.DailyLimitUSD) * 100
		if usedPct >= float64(warnPct) {
			return false, "warning", nil
		}
	}

	return false, "ok", nil
}

// CheckRigSpendingLimits checks if a specific rig has exceeded its per-rig daily spending limit.
// Returns (exceeded bool, action string, err error).
// This is called before spawning polecat sessions to prevent overspend on a single rig.
func CheckRigSpendingLimits(rigName string) (exceeded bool, action string, err error) {
	if rigName == "" {
		return false, "ok", nil
	}
	limits := loadSpendingLimits()
	if limits == nil || limits.PerRigDailyLimitUSD <= 0 {
		return false, "no_limits", nil
	}

	byRig, err := GetTodaySpendByRig()
	if err != nil {
		// Fail open
		return false, "error", nil
	}

	rigSpend := byRig[rigName]
	if rigSpend >= limits.PerRigDailyLimitUSD {
		act := limits.ActionOnLimit
		if act == "" {
			act = "pause_autonomous"
		}
		return true, act, nil
	}

	return false, "ok", nil
}

// GetWeeklySpend returns the total spend for the current week (last 7 days).
func GetWeeklySpend() (float64, error) {
	now := time.Now()
	var weekTotal float64
	for i := 0; i < 7; i++ {
		entries, err := querySessionCostEntries(now.AddDate(0, 0, -i))
		if err != nil {
			return 0, err
		}
		for _, e := range entries {
			weekTotal += e.CostUSD
		}
	}
	return weekTotal, nil
}

// sortedKeys returns the keys of a map sorted alphabetically.
func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// GetTodaySpend returns the total spend for today from the costs log.
// Used by other packages to check current spend without importing internal details.
func GetTodaySpend() (float64, error) {
	entries, err := querySessionCostEntries(time.Now())
	if err != nil {
		return 0, err
	}
	var total float64
	for _, e := range entries {
		total += e.CostUSD
	}
	return total, nil
}

// GetTodaySpendByRig returns today's spend broken down by rig.
func GetTodaySpendByRig() (map[string]float64, error) {
	entries, err := querySessionCostEntries(time.Now())
	if err != nil {
		return nil, err
	}
	byRig := make(map[string]float64)
	for _, e := range entries {
		if e.Rig != "" {
			byRig[e.Rig] += e.CostUSD
		}
	}
	return byRig, nil
}

// FormatSpendWarning formats a human-readable warning about spending limits.
func FormatSpendWarning(totalToday float64, limits *config.SpendingLimitsConfig) string {
	if limits == nil || limits.DailyLimitUSD <= 0 {
		return ""
	}
	pct := (totalToday / limits.DailyLimitUSD) * 100
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Spending: $%.2f / $%.2f (%.0f%%)", totalToday, limits.DailyLimitUSD, pct))
	if pct >= 100 {
		sb.WriteString(" — LIMIT EXCEEDED")
	} else if pct >= float64(limits.WarningThresholdPct) {
		sb.WriteString(" — WARNING")
	}
	return sb.String()
}
