package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/session"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/tmux"
	"github.com/steveyegge/gastown/internal/workspace"
)

var agentsIdleJSON bool

var agentsIdleCmd = &cobra.Command{
	Use:   "idle",
	Short: "Show idle polecats and their reactivation cost",
	Long: `Show idle polecats across all rigs with idle duration and estimated
reactivation cost (tokens for re-prime on nudge).

Examples:
  gt agents idle          # Show idle polecats
  gt agents idle --json   # Output as JSON`,
	RunE: runAgentsIdle,
}

func init() {
	agentsIdleCmd.Flags().BoolVar(&agentsIdleJSON, "json", false, "Output as JSON")
	agentsCmd.AddCommand(agentsIdleCmd)
}

// IdlePolecatInfo represents an idle polecat for display.
type IdlePolecatInfo struct {
	Name          string        `json:"name"`
	Rig           string        `json:"rig"`
	SessionName   string        `json:"session_name"`
	HasSession    bool          `json:"has_session"`
	HasWorktree   bool          `json:"has_worktree"`
	IdleDuration  time.Duration `json:"idle_duration_ns"`
	IdleHuman     string        `json:"idle_duration"`
	ReactivateCost string       `json:"reactivate_cost"`
}

func runAgentsIdle(cmd *cobra.Command, args []string) error {
	townRoot, err := workspace.FindFromCwd()
	if err != nil {
		return fmt.Errorf("finding town root: %w", err)
	}

	// Load idle management config for context
	settingsPath := filepath.Join(townRoot, "settings", "config.json")
	ts, _ := config.LoadOrCreateTownSettings(settingsPath)
	var idleCfg *config.IdleManagementConfig
	if ts != nil && ts.Operational != nil && ts.Operational.IdleManagement != nil {
		idleCfg = ts.Operational.IdleManagement
	} else {
		idleCfg = &config.IdleManagementConfig{}
	}

	// Get rigs
	rigsPath := filepath.Join(townRoot, "mayor", "rigs.json")
	rigsConfig, err := config.LoadRigsConfig(rigsPath)
	if err != nil {
		return fmt.Errorf("loading rigs: %w", err)
	}

	t := tmux.NewTmux()
	now := time.Now()

	var idlePolecats []IdlePolecatInfo

	for rigName := range rigsConfig.Rigs {
		polecatsDir := filepath.Join(townRoot, rigName, "polecats")
		entries, err := os.ReadDir(polecatsDir)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			polecatName := entry.Name()
			sessionName := session.PolecatSessionName(session.PrefixFor(rigName), polecatName)

			// Check session existence and activity
			hasSession := false
			var idleDuration time.Duration

			sessionAlive, sErr := t.HasSession(sessionName)
			if sErr == nil && sessionAlive {
				hasSession = true
				activity, aErr := t.GetSessionActivity(sessionName)
				if aErr == nil {
					idleDuration = now.Sub(activity)
				}
			} else {
				// No session — use directory mtime
				info, statErr := os.Stat(filepath.Join(polecatsDir, polecatName))
				if statErr == nil {
					idleDuration = now.Sub(info.ModTime())
				}
			}

			// Check worktree existence
			worktreePath := filepath.Join(polecatsDir, polecatName, rigName)
			hasWorktree := false
			if _, wErr := os.Stat(worktreePath); wErr == nil {
				hasWorktree = true
			}

			// Only include polecats that appear idle (no active session doing work)
			// If session exists and was active very recently, skip
			if hasSession && idleDuration < 1*time.Minute {
				continue
			}

			// Estimate reactivation cost
			reactivateCost := "~3,000 tokens (full prime)"
			if hasSession {
				reactivateCost = "~500 tokens (nudge)"
			} else if hasWorktree {
				reactivateCost = "~3,000 tokens (re-prime, no worktree setup)"
			}

			idlePolecats = append(idlePolecats, IdlePolecatInfo{
				Name:           polecatName,
				Rig:            rigName,
				SessionName:    sessionName,
				HasSession:     hasSession,
				HasWorktree:    hasWorktree,
				IdleDuration:   idleDuration,
				IdleHuman:      formatIdleDuration(idleDuration),
				ReactivateCost: reactivateCost,
			})
		}
	}

	// Sort by idle duration (longest first)
	sort.Slice(idlePolecats, func(i, j int) bool {
		return idlePolecats[i].IdleDuration > idlePolecats[j].IdleDuration
	})

	if agentsIdleJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(idlePolecats)
	}

	if len(idlePolecats) == 0 {
		fmt.Println("No idle polecats found.")
		return nil
	}

	// Print header
	fmt.Printf("%-15s %-15s %-10s %-10s %-12s %s\n",
		"POLECAT", "RIG", "SESSION", "WORKTREE", "IDLE", "REACTIVATION COST")
	fmt.Println(strings.Repeat("─", 85))

	suspendThreshold := idleCfg.AutoSuspendAfterD()
	removeThreshold := idleCfg.AutoRemoveAfterD()

	for _, p := range idlePolecats {
		sessionStatus := style.Dim.Render("dead")
		if p.HasSession {
			sessionStatus = "alive"
		}
		worktreeStatus := style.Dim.Render("none")
		if p.HasWorktree {
			worktreeStatus = "present"
		}

		idleStr := p.IdleHuman
		if p.IdleDuration >= removeThreshold {
			idleStr = style.Error.Render(idleStr)
		} else if p.IdleDuration >= suspendThreshold {
			idleStr = style.Warning.Render(idleStr)
		}

		fmt.Printf("%-15s %-15s %-10s %-10s %-12s %s\n",
			p.Name, p.Rig, sessionStatus, worktreeStatus, idleStr, p.ReactivateCost)
	}

	fmt.Printf("\nSuspend threshold: %v  |  Remove threshold: %v  |  Max idle pool: %d/rig\n",
		suspendThreshold, removeThreshold, idleCfg.MaxIdlePoolV())

	return nil
}

func formatIdleDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}
