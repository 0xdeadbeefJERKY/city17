// Package cmd provides CLI commands for the gt tool.
// This file implements the gt config rig commands for viewing and managing
// per-rig configuration overrides that take precedence over town-level settings.
package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/style"
)

var configRigJSON bool

var configRigCmd = &cobra.Command{
	Use:   "rig",
	Short: "Manage per-rig configuration overrides",
	Long: `Manage per-rig configuration overrides.

Per-rig overrides take precedence over town-level settings, allowing
different configuration for different projects.

Key per-rig overrides:
  cost_tier              Cost tier (standard/economy/budget)
  max_polecats           Max concurrent polecats for this rig
  spending_limits        Per-rig spending limits
  operational            Operational threshold overrides

Use 'gt config rig show <rig>' to see effective (merged) settings.
Use 'gt rig settings show <rig>' to see raw rig-only settings.

Examples:
  gt config rig show gastown                        # Show effective merged config
  gt config rig set gastown cost_tier budget         # Use budget tier for this rig
  gt config rig set gastown max_polecats 2           # Limit to 2 polecats
  gt config rig set gastown spending_limits.daily_limit_usd 10
  gt config rig unset gastown cost_tier              # Remove rig override`,
	RunE: requireSubcommand,
}

var configRigShowCmd = &cobra.Command{
	Use:   "show <rig>",
	Short: "Show effective configuration for a rig",
	Long: `Show the effective (merged) configuration for a rig.

Displays the result of merging town-level settings with any per-rig
overrides. Fields overridden at the rig level are marked with (*).

Example:
  gt config rig show gastown
  gt config rig show gastown --json`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigRigShow,
}

var configRigSetCmd = &cobra.Command{
	Use:   "set <rig> <key-path> <value>",
	Short: "Set a per-rig configuration override",
	Long: `Set a per-rig configuration override using dot notation.

The value type is automatically inferred:
- "true"/"false" → boolean
- Numbers → number
- Valid JSON → parsed as JSON
- Otherwise → string

Supported override keys:
  cost_tier                              Cost tier preset
  max_polecats                           Max concurrent polecats
  spending_limits.daily_limit_usd        Daily spending limit
  spending_limits.warning_threshold_pct  Warning threshold percentage
  spending_limits.action_on_limit        Action on limit breach
  operational.<subsystem>.<field>        Operational threshold overrides

Examples:
  gt config rig set gastown cost_tier budget
  gt config rig set gastown max_polecats 2
  gt config rig set gastown spending_limits.daily_limit_usd 10.00
  gt config rig set gastown operational.session.gupp_violation_timeout 45m`,
	Args: cobra.ExactArgs(3),
	RunE: runConfigRigSet,
}

var configRigUnsetCmd = &cobra.Command{
	Use:   "unset <rig> <key-path>",
	Short: "Remove a per-rig configuration override",
	Long: `Remove a per-rig configuration override.

This removes the rig-level override, causing the rig to fall back
to the town-level setting for this key.

Examples:
  gt config rig unset gastown cost_tier
  gt config rig unset gastown max_polecats
  gt config rig unset gastown spending_limits`,
	Args: cobra.ExactArgs(2),
	RunE: runConfigRigUnset,
}

func init() {
	configRigShowCmd.Flags().BoolVar(&configRigJSON, "json", false, "Output as JSON")

	configRigCmd.AddCommand(configRigShowCmd)
	configRigCmd.AddCommand(configRigSetCmd)
	configRigCmd.AddCommand(configRigUnsetCmd)

	configCmd.AddCommand(configRigCmd)
}

func runConfigRigShow(cmd *cobra.Command, args []string) error {
	rigName := args[0]

	townRoot, r, err := getRig(rigName)
	if err != nil {
		return err
	}

	// Get merged settings
	merged := config.MergeSettingsForRig(townRoot, r.Path)

	if configRigJSON {
		data, err := json.MarshalIndent(merged, "", "  ")
		if err != nil {
			return fmt.Errorf("formatting settings: %w", err)
		}
		fmt.Println(string(data))
		return nil
	}

	// Load rig settings to identify overridden fields
	rigSettingsPath := filepath.Join(r.Path, "settings", "config.json")
	rigSettings, err := config.LoadRigSettings(rigSettingsPath)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return fmt.Errorf("loading rig settings: %w", err)
	}

	fmt.Printf("%s Effective configuration for rig %s\n\n",
		style.Info.Render("ℹ"), style.Bold.Render(rigName))

	// Show key override fields with source indicators
	printConfigField("cost_tier", merged.CostTier, rigSettings != nil && rigSettings.CostTier != "")

	maxPolecats := "default"
	rigOverride := false
	if merged.Scheduler != nil && merged.Scheduler.MaxPolecats != nil {
		maxPolecats = fmt.Sprintf("%d", *merged.Scheduler.MaxPolecats)
	}
	if rigSettings != nil && rigSettings.MaxPolecats != nil {
		rigOverride = true
	}
	printConfigField("max_polecats", maxPolecats, rigOverride)

	// Spending limits
	if merged.SpendingLimits != nil {
		sl := merged.SpendingLimits
		rigSL := rigSettings != nil && rigSettings.SpendingLimits != nil
		printConfigField("spending_limits.daily_limit_usd",
			fmt.Sprintf("$%.2f", sl.DailyLimitUSD),
			false) // town-level
		printConfigField("spending_limits.per_rig_daily_limit_usd",
			fmt.Sprintf("$%.2f", sl.PerRigDailyLimitUSD),
			rigSL && rigSettings.SpendingLimits.DailyLimitUSD > 0)
		printConfigField("spending_limits.warning_threshold_pct",
			fmt.Sprintf("%d%%", sl.WarningThresholdPct),
			rigSL && rigSettings.SpendingLimits.WarningThresholdPct > 0)
		printConfigField("spending_limits.action_on_limit",
			sl.ActionOnLimit,
			rigSL && rigSettings.SpendingLimits.ActionOnLimit != "")
	}

	// Operational overrides summary
	if rigSettings != nil && rigSettings.Operational != nil {
		fmt.Printf("\n  %s\n", style.Dim.Render("Operational overrides:"))
		op := rigSettings.Operational
		if op.Session != nil {
			fmt.Printf("    session: %s\n", style.Warning.Render("overridden (*)"))
		}
		if op.Nudge != nil {
			fmt.Printf("    nudge: %s\n", style.Warning.Render("overridden (*)"))
		}
		if op.Polecat != nil {
			fmt.Printf("    polecat: %s\n", style.Warning.Render("overridden (*)"))
		}
		if op.Dolt != nil {
			fmt.Printf("    dolt: %s\n", style.Warning.Render("overridden (*)"))
		}
		if op.IdleManagement != nil {
			fmt.Printf("    idle_management: %s\n", style.Warning.Render("overridden (*)"))
		}
		if op.Coalescing != nil {
			fmt.Printf("    coalescing: %s\n", style.Warning.Render("overridden (*)"))
		}
	}

	fmt.Printf("\n  %s (*) = overridden at rig level\n", style.Dim.Render("Legend:"))
	return nil
}

func runConfigRigSet(cmd *cobra.Command, args []string) error {
	rigName := args[0]
	keyPath := args[1]
	valueStr := args[2]

	_, r, err := getRig(rigName)
	if err != nil {
		return err
	}

	// Validate the key is an override-able field
	if err := validateRigOverrideKey(keyPath); err != nil {
		return err
	}

	settingsPath := filepath.Join(r.Path, "settings", "config.json")

	// Load or create rig settings
	settings, err := config.LoadRigSettings(settingsPath)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			settings = config.NewRigSettings()
		} else {
			return fmt.Errorf("loading settings: %w", err)
		}
	}

	// Parse the value
	value := parseValue(valueStr)

	// Set the value using dot notation
	if err := setNestedValue(settings, keyPath, value); err != nil {
		return fmt.Errorf("setting %s: %w", keyPath, err)
	}

	// Save the settings
	if err := config.SaveRigSettings(settingsPath, settings); err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}

	fmt.Printf("%s Set rig override %s=%v for %s\n",
		style.Success.Render("✓"), keyPath, formatValueForDisplay(value), rigName)
	return nil
}

func runConfigRigUnset(cmd *cobra.Command, args []string) error {
	rigName := args[0]
	keyPath := args[1]

	_, r, err := getRig(rigName)
	if err != nil {
		return err
	}

	settingsPath := filepath.Join(r.Path, "settings", "config.json")

	// Load existing settings
	settings, err := config.LoadRigSettings(settingsPath)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return fmt.Errorf("no rig settings found for %s", rigName)
		}
		return fmt.Errorf("loading settings: %w", err)
	}

	// Unset the value
	if err := unsetNestedValue(settings, keyPath); err != nil {
		return fmt.Errorf("unsetting %s: %w", keyPath, err)
	}

	// Save the settings
	if err := config.SaveRigSettings(settingsPath, settings); err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}

	fmt.Printf("%s Removed rig override %s from %s (will use town setting)\n",
		style.Success.Render("✓"), keyPath, rigName)
	return nil
}

// printConfigField prints a configuration field with source indicator.
func printConfigField(key, value string, rigOverride bool) {
	if value == "" {
		value = "(not set)"
	}
	source := ""
	if rigOverride {
		source = style.Warning.Render(" (*)")
	}
	fmt.Printf("  %-45s %s%s\n", style.Dim.Render(key+":"), value, source)
}

// validateRigOverrideKey checks that the key path is a valid per-rig override field.
func validateRigOverrideKey(keyPath string) error {
	// Valid top-level override keys
	validPrefixes := []string{
		"cost_tier",
		"max_polecats",
		"spending_limits",
		"operational",
		// Also allow existing rig settings keys
		"agent",
		"role_agents",
		"worker_agents",
		"merge_queue",
		"theme",
		"namepool",
		"crew",
		"workflow",
		"quality_gates",
	}

	parts := strings.Split(keyPath, ".")
	topKey := parts[0]

	for _, prefix := range validPrefixes {
		if topKey == prefix {
			return nil
		}
	}

	return fmt.Errorf("unknown rig override key %q (valid keys: %s)",
		keyPath, strings.Join(validPrefixes, ", "))
}
