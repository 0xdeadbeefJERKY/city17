// Package cmd provides CLI commands for the gt tool.
// This file implements the gt gates command for managing and running quality gates.
package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/workspace"
)

var (
	gatesJSON    bool
	gatesTimeout int
)

var gatesCmd = &cobra.Command{
	Use:     "gates",
	GroupID: GroupWork,
	Short:   "Quality gate management",
	Long: `Manage and run quality gates for a rig.

Quality gates are organized by stage:
  pre_commit   — run before committing (polecat self-review)
  pre_merge    — run before merging (refinery gates)
  post_merge   — run after merging (e.g., e2e tests)

Gates are configured in the rig's settings/config.json under quality_gates.

Examples:
  gt gates list gastown                  # Show configured gates
  gt gates run gastown pre_commit        # Run pre-commit gates
  gt gates run gastown pre_merge         # Run pre-merge gates`,
}

var gatesListCmd = &cobra.Command{
	Use:   "list <rig>",
	Short: "List configured quality gates",
	Long: `List all quality gates configured for a rig.

Shows gates organized by stage (pre_commit, pre_merge, post_merge)
with timeout and retry settings.

Examples:
  gt gates list gastown
  gt gates list gastown --json`,
	Args: cobra.ExactArgs(1),
	RunE: runGatesList,
}

var gatesRunCmd = &cobra.Command{
	Use:   "run <rig> <stage>",
	Short: "Run quality gates for a stage",
	Long: `Run quality gates for a specific stage.

Valid stages: pre_commit, pre_merge, post_merge

Gates run from the rig's repository directory.
Use --timeout to override the default timeout (seconds).

Examples:
  gt gates run gastown pre_commit
  gt gates run gastown pre_merge --timeout 600
  gt gates run gastown post_merge --json`,
	Args: cobra.ExactArgs(2),
	RunE: runGatesRun,
}

func init() {
	rootCmd.AddCommand(gatesCmd)
	gatesCmd.AddCommand(gatesListCmd)
	gatesCmd.AddCommand(gatesRunCmd)

	gatesListCmd.Flags().BoolVar(&gatesJSON, "json", false, "Output as JSON")
	gatesRunCmd.Flags().BoolVar(&gatesJSON, "json", false, "Output as JSON")
	gatesRunCmd.Flags().IntVar(&gatesTimeout, "timeout", 0, "Override default timeout (seconds)")
}

// GateStageResult holds the result of running all gates in a stage.
type GateStageResult struct {
	Stage    string             `json:"stage"`
	Success  bool               `json:"success"`
	Parallel bool               `json:"parallel"`
	Results  []GateCommandResult `json:"results"`
	Elapsed  string             `json:"elapsed"`
}

// GateCommandResult holds the result of a single gate command execution.
type GateCommandResult struct {
	Command string `json:"command"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Elapsed string `json:"elapsed"`
}

func runGatesList(cmd *cobra.Command, args []string) error {
	rigName := args[0]

	_, r, err := getRig(rigName)
	if err != nil {
		return err
	}

	settingsPath := filepath.Join(r.Path, "settings", "config.json")
	settings, err := config.LoadRigSettings(settingsPath)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			fmt.Println("No quality gates configured.")
			fmt.Printf("Use 'gt rig settings set %s quality_gates.pre_commit [\"cmd\"]' to add gates.\n", rigName)
			return nil
		}
		return fmt.Errorf("loading settings: %w", err)
	}

	qg := settings.QualityGates
	if qg == nil {
		fmt.Println("No quality gates configured.")
		fmt.Printf("Use 'gt rig settings set %s quality_gates.pre_commit [\"cmd\"]' to add gates.\n", rigName)
		return nil
	}

	if gatesJSON {
		data, err := json.MarshalIndent(qg, "", "  ")
		if err != nil {
			return fmt.Errorf("formatting gates: %w", err)
		}
		fmt.Println(string(data))
		return nil
	}

	// Human-readable output
	fmt.Printf("Quality Gates for %s\n\n", style.Bold.Render(rigName))

	printGateStage("pre_commit", qg.PreCommit)
	printGateStage("pre_merge", qg.PreMerge)
	printGateStage("post_merge", qg.PostMerge)

	// Settings
	fmt.Printf("\n%s\n", style.Dim.Render("Settings:"))
	fmt.Printf("  Timeout:     %ds\n", qg.GetTimeoutSeconds())
	fmt.Printf("  Parallel:    %v\n", qg.IsParallel())
	fmt.Printf("  Retry flaky: %v", qg.IsRetryOnFlaky())
	if qg.IsRetryOnFlaky() {
		fmt.Printf(" (%d retries)", qg.GetFlakyRetryCount())
	}
	fmt.Println()

	return nil
}

func printGateStage(stage string, commands []string) {
	if len(commands) == 0 {
		fmt.Printf("  %s: %s\n", style.Bold.Render(stage), style.Dim.Render("(none)"))
		return
	}
	fmt.Printf("  %s:\n", style.Bold.Render(stage))
	for i, cmd := range commands {
		fmt.Printf("    %d. %s\n", i+1, cmd)
	}
}

func runGatesRun(cmd *cobra.Command, args []string) error {
	rigName := args[0]
	stage := args[1]

	// Validate stage
	validStages := []string{"pre_commit", "pre_merge", "post_merge"}
	valid := false
	for _, s := range validStages {
		if stage == s {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("invalid stage %q (valid stages: %s)", stage, strings.Join(validStages, ", "))
	}

	_, r, err := getRig(rigName)
	if err != nil {
		return err
	}

	settingsPath := filepath.Join(r.Path, "settings", "config.json")
	settings, err := config.LoadRigSettings(settingsPath)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return fmt.Errorf("no quality gates configured for rig %q", rigName)
		}
		return fmt.Errorf("loading settings: %w", err)
	}

	qg := settings.QualityGates
	if qg == nil {
		return fmt.Errorf("no quality gates configured for rig %q", rigName)
	}

	// Get commands for the stage
	var commands []string
	switch stage {
	case "pre_commit":
		commands = qg.PreCommit
	case "pre_merge":
		commands = qg.PreMerge
	case "post_merge":
		commands = qg.PostMerge
	}

	if len(commands) == 0 {
		fmt.Printf("No %s gates configured.\n", stage)
		return nil
	}

	// Determine work directory — use rig's local repo path
	workDir := r.Path
	if r.LocalRepo != "" {
		workDir = r.LocalRepo
	}

	// Determine timeout
	timeoutSecs := qg.GetTimeoutSeconds()
	if gatesTimeout > 0 {
		timeoutSecs = gatesTimeout
	}

	parallel := qg.IsParallel()
	retryOnFlaky := qg.IsRetryOnFlaky()
	retryCount := qg.GetFlakyRetryCount()

	result := executeGateStage(stage, commands, workDir, timeoutSecs, parallel, retryOnFlaky, retryCount)

	if gatesJSON {
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("formatting result: %w", err)
		}
		fmt.Println(string(data))
		if !result.Success {
			os.Exit(1)
		}
		return nil
	}

	// Human-readable output
	for _, r := range result.Results {
		if r.Success {
			fmt.Printf("  %s %s %s\n",
				style.Success.Render("✓"),
				r.Command,
				style.Dim.Render("("+r.Elapsed+")"))
		} else {
			fmt.Printf("  %s %s %s\n",
				style.Error.Render("✗"),
				r.Command,
				style.Dim.Render("("+r.Elapsed+")"))
			if r.Error != "" {
				fmt.Printf("    %s\n", style.Error.Render(r.Error))
			}
		}
	}

	fmt.Println()
	if result.Success {
		fmt.Printf("%s All %s gates passed (%s)\n", style.Success.Render("✓"), stage, result.Elapsed)
	} else {
		fmt.Printf("%s %s gates failed (%s)\n", style.Error.Render("✗"), stage, result.Elapsed)
		os.Exit(1)
	}

	return nil
}

// executeGateStage runs all gate commands for a stage and returns the result.
func executeGateStage(stage string, commands []string, workDir string, timeoutSecs int, parallel bool, retryOnFlaky bool, retryCount int) GateStageResult {
	start := time.Now()
	result := GateStageResult{
		Stage:    stage,
		Parallel: parallel,
		Results:  make([]GateCommandResult, len(commands)),
	}

	timeout := time.Duration(timeoutSecs) * time.Second
	ctx := context.Background()

	if parallel {
		var wg sync.WaitGroup
		for i, command := range commands {
			wg.Add(1)
			go func(idx int, cmd string) {
				defer wg.Done()
				result.Results[idx] = runGateCommand(ctx, cmd, workDir, timeout, retryOnFlaky, retryCount)
			}(i, command)
		}
		wg.Wait()
	} else {
		for i, command := range commands {
			result.Results[i] = runGateCommand(ctx, command, workDir, timeout, retryOnFlaky, retryCount)
			if !result.Results[i].Success {
				// Sequential: stop on first failure
				result.Results = result.Results[:i+1]
				break
			}
		}
	}

	elapsed := time.Since(start)
	result.Elapsed = elapsed.Truncate(time.Millisecond).String()

	// Check overall success
	result.Success = true
	for _, r := range result.Results {
		if !r.Success {
			result.Success = false
			break
		}
	}

	return result
}

// runGateCommand executes a single gate command with timeout and optional retry.
func runGateCommand(ctx context.Context, command string, workDir string, timeout time.Duration, retryOnFlaky bool, retryCount int) GateCommandResult {
	cmdResult := executeOneGateCommand(ctx, command, workDir, timeout)

	if !cmdResult.Success && retryOnFlaky {
		for i := 0; i < retryCount; i++ {
			retryResult := executeOneGateCommand(ctx, command, workDir, timeout)
			if retryResult.Success {
				return retryResult
			}
			cmdResult = retryResult
		}
	}

	return cmdResult
}

// executeOneGateCommand runs a single gate command once.
func executeOneGateCommand(ctx context.Context, command string, workDir string, timeout time.Duration) GateCommandResult {
	start := time.Now()

	gateCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		gateCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(gateCtx, "sh", "-c", command) //nolint:gosec // G204: Gate commands are from trusted rig config
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	elapsed := time.Since(start)

	if err == nil {
		return GateCommandResult{
			Command: command,
			Success: true,
			Elapsed: elapsed.Truncate(time.Millisecond).String(),
		}
	}

	errMsg := fmt.Sprintf("%v", err)
	if gateCtx.Err() == context.DeadlineExceeded {
		errMsg = fmt.Sprintf("timed out after %v", timeout)
	}
	if stderrStr := strings.TrimSpace(stderr.String()); stderrStr != "" {
		if len(stderrStr) > 500 {
			stderrStr = stderrStr[:500] + "..."
		}
		errMsg = fmt.Sprintf("%s: %s", errMsg, stderrStr)
	}

	return GateCommandResult{
		Command: command,
		Success: false,
		Error:   errMsg,
		Elapsed: elapsed.Truncate(time.Millisecond).String(),
	}
}

// LoadQualityGatesForRig loads quality gates configuration for a rig.
// Returns nil if no quality gates are configured.
func LoadQualityGatesForRig(rigPath string) *config.QualityGatesConfig {
	settingsPath := filepath.Join(rigPath, "settings", "config.json")
	settings, err := config.LoadRigSettings(settingsPath)
	if err != nil {
		return nil
	}
	return settings.QualityGates
}

// LoadQualityGatesFromCwd loads quality gates by detecting the rig from cwd.
// Returns nil if not in a rig or no gates configured.
func LoadQualityGatesFromCwd() *config.QualityGatesConfig {
	townRoot, err := workspace.FindFromCwd()
	if err != nil {
		return nil
	}

	// Try to find rig from cwd
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}

	// Check if cwd is inside a rig directory
	rigsDir := filepath.Join(townRoot, "rigs")
	if !strings.HasPrefix(cwd, rigsDir) {
		return nil
	}

	// Extract rig name from path
	rel, err := filepath.Rel(rigsDir, cwd)
	if err != nil {
		return nil
	}
	parts := strings.SplitN(rel, string(filepath.Separator), 2)
	if len(parts) == 0 {
		return nil
	}

	rigPath := filepath.Join(rigsDir, parts[0])
	return LoadQualityGatesForRig(rigPath)
}

// GatesToRefinery converts quality_gates.pre_merge commands into refinery-compatible
// gate config entries. This bridges the first-class quality gates config with the
// existing refinery gate execution system.
func GatesToRefinery(qg *config.QualityGatesConfig) (map[string]*GateEntry, bool) {
	if qg == nil || len(qg.PreMerge) == 0 {
		return nil, false
	}

	gates := make(map[string]*GateEntry, len(qg.PreMerge))
	timeout := time.Duration(qg.GetTimeoutSeconds()) * time.Second

	for i, cmd := range qg.PreMerge {
		name := fmt.Sprintf("gate-%d", i+1)
		// Try to derive a name from the command
		parts := strings.Fields(cmd)
		if len(parts) > 0 {
			// Use last meaningful part as name
			for _, p := range parts {
				if !strings.HasPrefix(p, "-") && p != "run" && p != "npm" && p != "go" && p != "make" {
					name = p
					break
				}
			}
		}
		gates[name] = &GateEntry{
			Cmd:     cmd,
			Timeout: timeout,
		}
	}

	return gates, qg.IsParallel()
}

// GateEntry represents a gate command with timeout for refinery integration.
type GateEntry struct {
	Cmd     string
	Timeout time.Duration
}

// SortedGateNames returns sorted gate names for deterministic ordering.
func SortedGateNames(gates map[string]*GateEntry) []string {
	names := make([]string, 0, len(gates))
	for name := range gates {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
