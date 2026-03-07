// Package cmd provides CLI commands for the gt tool.
package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/constants"
	"github.com/steveyegge/gastown/internal/session"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/tmux"
)

var (
	killswitchAll   bool
	killswitchThaw  bool
	killswitchForce bool
)

var killswitchCmd = &cobra.Command{
	Use:     "killswitch",
	GroupID: GroupAgents,
	Short:   "Emergency shutdown of autonomous agents",
	Long: `Kill all autonomous agents (polecats, witness, refinery, deacon) immediately.

This is an emergency control for when agents are misbehaving or spending
limits have been reached. Non-autonomous agents (mayor, crew) are preserved
by default.

Examples:
  gt killswitch          # Kill autonomous agents only (polecat, witness, refinery, deacon)
  gt killswitch --all    # Kill everything except mayor
  gt killswitch --force  # Kill everything including mayor
  gt killswitch --thaw   # Show status (no agents are restarted — use gt deacon/witness/etc.)`,
	RunE: runKillswitch,
}

func init() {
	rootCmd.AddCommand(killswitchCmd)
	killswitchCmd.Flags().BoolVar(&killswitchAll, "all", false, "Kill all agents except mayor")
	killswitchCmd.Flags().BoolVar(&killswitchForce, "force", false, "Kill everything including mayor")
	killswitchCmd.Flags().BoolVar(&killswitchThaw, "thaw", false, "Show current agent status (informational)")
}

// autonomousRoles are roles that operate without human guidance.
var autonomousRoles = map[string]bool{
	constants.RolePolecat:  true,
	constants.RoleWitness:  true,
	constants.RoleRefinery: true,
	constants.RoleDeacon:   true,
	"boot":                 true,
}

func runKillswitch(cmd *cobra.Command, args []string) error {
	t := tmux.NewTmux()

	if killswitchThaw {
		return showAgentStatus(t)
	}

	sessions, err := t.ListSessions()
	if err != nil {
		return fmt.Errorf("listing sessions: %w", err)
	}

	var toKill []string
	var preserved []string

	for _, sess := range sessions {
		if !session.IsKnownSession(sess) {
			continue
		}

		identity, err := session.ParseSessionName(sess)
		if err != nil {
			continue
		}

		role := string(identity.Role)

		if killswitchForce {
			// Kill everything
			toKill = append(toKill, sess)
		} else if killswitchAll {
			// Kill everything except mayor
			if role == constants.RoleMayor {
				preserved = append(preserved, sess)
			} else {
				toKill = append(toKill, sess)
			}
		} else {
			// Default: kill autonomous only
			if autonomousRoles[role] {
				toKill = append(toKill, sess)
			} else {
				preserved = append(preserved, sess)
			}
		}
	}

	if len(toKill) == 0 {
		fmt.Println(style.Dim.Render("No matching agents found to kill."))
		return nil
	}

	// Kill sessions
	killed := 0
	var errors []string
	for _, sess := range toKill {
		if err := t.KillSessionWithProcesses(sess); err != nil {
			errors = append(errors, fmt.Sprintf("%s: %v", sess, err))
		} else {
			killed++
			fmt.Printf("  %s %s\n", style.Error.Render("✗"), sess)
		}
	}

	fmt.Printf("\n%s Killed %d agent(s)\n", style.Bold.Render("Killswitch:"), killed)

	if len(preserved) > 0 {
		fmt.Printf("  Preserved: %s\n", strings.Join(preserved, ", "))
	}

	if len(errors) > 0 {
		fmt.Fprintf(os.Stderr, "\n  Errors:\n")
		for _, e := range errors {
			fmt.Fprintf(os.Stderr, "    %s\n", e)
		}
	}

	return nil
}

func showAgentStatus(t *tmux.Tmux) error {
	sessions, err := t.ListSessions()
	if err != nil {
		return fmt.Errorf("listing sessions: %w", err)
	}

	fmt.Printf("\n%s Agent Status\n\n", style.Bold.Render("Agent"))

	type agentInfo struct {
		session string
		role    string
		auto    bool
		alive   bool
	}

	var agents []agentInfo
	for _, sess := range sessions {
		if !session.IsKnownSession(sess) {
			continue
		}

		identity, err := session.ParseSessionName(sess)
		if err != nil {
			continue
		}

		role := string(identity.Role)
		agents = append(agents, agentInfo{
			session: sess,
			role:    role,
			auto:    autonomousRoles[role],
			alive:   t.IsAgentRunning(sess),
		})
	}

	if len(agents) == 0 {
		fmt.Println(style.Dim.Render("  No Gas Town agents running."))
		fmt.Println()
		return nil
	}

	fmt.Printf("  %-25s %-12s %-12s %s\n", "Session", "Role", "Type", "Status")
	fmt.Printf("  %s\n", strings.Repeat("─", 60))

	for _, a := range agents {
		typeStr := "interactive"
		if a.auto {
			typeStr = "autonomous"
		}

		statusStr := style.Success.Render("running")
		if !a.alive {
			statusStr = style.Dim.Render("idle")
		}

		fmt.Printf("  %-25s %-12s %-12s %s\n", a.session, a.role, typeStr, statusStr)
	}

	fmt.Println()

	// Show spending status
	exceeded, status, _ := CheckSpendingLimits()
	if exceeded {
		fmt.Printf("  %s Spending limit %s\n\n", style.Error.Render("●"), style.Error.Render("EXCEEDED — "+status))
	} else if status == "warning" {
		total, _ := GetTodaySpend()
		fmt.Printf("  %s Spending warning: $%.2f today\n\n", style.Warning.Render("●"), total)
	} else if status == "ok" {
		total, _ := GetTodaySpend()
		fmt.Printf("  %s Spending: $%.2f today\n\n", style.Success.Render("●"), total)
	}

	return nil
}
