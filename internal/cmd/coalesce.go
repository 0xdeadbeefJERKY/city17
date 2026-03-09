package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/steveyegge/gastown/internal/beads"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/git"
	"github.com/steveyegge/gastown/internal/style"
)

// CoalesceQueueEntry represents a single queued task in a coalesce queue.
type CoalesceQueueEntry struct {
	BeadID      string `json:"bead_id"`
	FormulaName string `json:"formula_name,omitempty"`
	Args        string `json:"args,omitempty"`
	Merge       string `json:"merge,omitempty"`
	BaseBranch  string `json:"base_branch,omitempty"`
	NoConvoy    bool   `json:"no_convoy,omitempty"`
	NoMerge     bool   `json:"no_merge,omitempty"`
	Mode        string `json:"mode,omitempty"`
}

// CoalesceQueue represents the queue of tasks waiting to be processed by a polecat.
type CoalesceQueue struct {
	PolecatName string               `json:"polecat_name"`
	RigName     string               `json:"rig_name"`
	CreatedAt   time.Time            `json:"created_at"`
	Entries     []CoalesceQueueEntry `json:"entries"`
}

// coalesceQueuePath returns the path to a polecat's coalesce queue file.
func coalesceQueuePath(townRoot, rigName, polecatName string) string {
	return filepath.Join(townRoot, rigName, "polecats", polecatName, "coalesce-queue.json")
}

// WriteCoalesceQueue writes a coalesce queue for a polecat.
func WriteCoalesceQueue(townRoot, rigName, polecatName string, entries []CoalesceQueueEntry) error {
	queue := CoalesceQueue{
		PolecatName: polecatName,
		RigName:     rigName,
		CreatedAt:   time.Now(),
		Entries:     entries,
	}
	data, err := json.MarshalIndent(queue, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal coalesce queue: %w", err)
	}
	qPath := coalesceQueuePath(townRoot, rigName, polecatName)
	return os.WriteFile(qPath, data, 0644)
}

// ReadCoalesceQueue reads a polecat's coalesce queue. Returns nil if no queue exists.
func ReadCoalesceQueue(townRoot, rigName, polecatName string) (*CoalesceQueue, error) {
	qPath := coalesceQueuePath(townRoot, rigName, polecatName)
	data, err := os.ReadFile(qPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read coalesce queue: %w", err)
	}
	var queue CoalesceQueue
	if err := json.Unmarshal(data, &queue); err != nil {
		return nil, fmt.Errorf("unmarshal coalesce queue: %w", err)
	}
	return &queue, nil
}

// PopCoalesceQueue removes and returns the first entry from the queue.
// Returns nil if the queue is empty or doesn't exist. Removes the queue file
// when the last entry is popped.
func PopCoalesceQueue(townRoot, rigName, polecatName string) (*CoalesceQueueEntry, error) {
	queue, err := ReadCoalesceQueue(townRoot, rigName, polecatName)
	if err != nil {
		return nil, err
	}
	if queue == nil || len(queue.Entries) == 0 {
		return nil, nil
	}

	entry := queue.Entries[0]
	queue.Entries = queue.Entries[1:]

	qPath := coalesceQueuePath(townRoot, rigName, polecatName)
	if len(queue.Entries) == 0 {
		// Remove queue file when empty
		os.Remove(qPath)
	} else {
		// Write updated queue
		data, err := json.MarshalIndent(queue, "", "  ")
		if err != nil {
			return &entry, fmt.Errorf("marshal updated queue: %w", err)
		}
		if err := os.WriteFile(qPath, data, 0644); err != nil {
			return &entry, fmt.Errorf("write updated queue: %w", err)
		}
	}

	return &entry, nil
}

// RemoveCoalesceQueue removes a polecat's coalesce queue file.
func RemoveCoalesceQueue(townRoot, rigName, polecatName string) {
	qPath := coalesceQueuePath(townRoot, rigName, polecatName)
	os.Remove(qPath)
}

// CoalesceQueueSize returns the number of remaining entries in a polecat's queue.
func CoalesceQueueSize(townRoot, rigName, polecatName string) int {
	queue, err := ReadCoalesceQueue(townRoot, rigName, polecatName)
	if err != nil || queue == nil {
		return 0
	}
	return len(queue.Entries)
}

// runCoalescedBatchSling spawns a single polecat for the first bead and queues
// the remaining beads for sequential processing by that same polecat.
func runCoalescedBatchSling(beadIDs []string, rigName string, townBeadsDir string) error {
	townRoot := filepath.Dir(townBeadsDir)

	// Load coalescing config for max tasks limit
	opConfig := config.LoadOperationalConfig(townRoot)
	coalConfig := opConfig.GetCoalescingConfig()
	maxTasks := coalConfig.MaxTasksPerSessionV()

	if len(beadIDs) > maxTasks {
		return fmt.Errorf("too many beads for coalescing (%d > max %d)\n\n"+
			"  Options:\n"+
			"    1. Increase max_tasks_per_session in settings/config.json\n"+
			"    2. Split into multiple batches:\n"+
			"         gt sling --coalesce %s\n"+
			"         gt sling --coalesce %s\n"+
			"    3. Use regular batch sling (one polecat per bead):\n"+
			"         gt sling %s %s\n",
			len(beadIDs), maxTasks,
			joinFirst(beadIDs, maxTasks, rigName),
			joinRest(beadIDs, maxTasks, rigName),
			joinAll(beadIDs), rigName)
	}

	fmt.Printf("%s Coalesced batch: %d beads → 1 polecat session on '%s'\n",
		style.Bold.Render("🔗"), len(beadIDs), rigName)

	// Dispatch the first bead normally via executeSling
	firstBeadID := beadIDs[0]
	formulaName := resolveFormula(slingFormula, slingHookRawBead)

	// Pre-cook formula for all beads
	formulaCooked := false
	if formulaName != "" {
		workDir := beads.ResolveHookDir(townRoot, firstBeadID, "")
		if err := CookFormula(formulaName, workDir, townRoot); err != nil {
			fmt.Printf("  %s Could not pre-cook formula %s: %v\n", style.Dim.Render("Warning:"), formulaName, err)
		} else {
			formulaCooked = true
		}
	}

	var slingMode string
	if slingRalph {
		slingMode = "ralph"
	}

	fmt.Printf("\n[1/%d] Slinging %s (active)...\n", len(beadIDs), firstBeadID)

	params := SlingParams{
		BeadID:           firstBeadID,
		FormulaName:      formulaName,
		RigName:          rigName,
		Args:             slingArgs,
		Vars:             slingVars,
		Merge:            slingMerge,
		BaseBranch:       slingBaseBranch,
		Account:          slingAccount,
		Agent:            slingAgent,
		NoConvoy:         slingNoConvoy,
		Owned:            slingOwned,
		NoMerge:          slingNoMerge,
		Force:            slingForce,
		HookRawBead:      slingHookRawBead,
		NoBoot:           slingNoBoot,
		Mode:             slingMode,
		SkipCook:         formulaCooked,
		FormulaFailFatal: true,
		CallerContext:    "coalesced-sling",
		TownRoot:         townRoot,
		BeadsDir:         townBeadsDir,
	}

	result, err := executeSling(params)
	if err != nil {
		errMsg := ""
		if result != nil {
			errMsg = result.ErrMsg
		}
		if errMsg == "" {
			errMsg = err.Error()
		}
		return fmt.Errorf("coalesced sling failed on first bead %s: %s", firstBeadID, errMsg)
	}

	// Queue remaining beads for sequential processing
	if len(beadIDs) > 1 {
		queueEntries := make([]CoalesceQueueEntry, 0, len(beadIDs)-1)
		for i := 1; i < len(beadIDs); i++ {
			fmt.Printf("[%d/%d] Queued %s for sequential processing\n", i+1, len(beadIDs), beadIDs[i])
			queueEntries = append(queueEntries, CoalesceQueueEntry{
				BeadID:      beadIDs[i],
				FormulaName: formulaName,
				Args:        slingArgs,
				Merge:       slingMerge,
				BaseBranch:  slingBaseBranch,
				NoConvoy:    slingNoConvoy,
				NoMerge:     slingNoMerge,
				Mode:        slingMode,
			})
		}

		if err := WriteCoalesceQueue(townRoot, rigName, result.PolecatName, queueEntries); err != nil {
			fmt.Printf("  %s Could not write coalesce queue: %v\n", style.Warning.Render("Warning:"), err)
			fmt.Printf("  Remaining beads will need to be slung individually.\n")
		} else {
			fmt.Printf("\n%s Coalesce queue written: %d beads queued for %s\n",
				style.Bold.Render("✓"), len(queueEntries), result.PolecatName)
		}
	}

	if !slingNoBoot {
		wakeRigAgents(rigName)
	}

	fmt.Printf("\n%s Coalesced sling complete: 1 active + %d queued\n",
		style.Bold.Render("📊"), len(beadIDs)-1)
	fmt.Printf("  Polecat %s will process queued beads sequentially after each 'gt done'.\n",
		result.PolecatName)

	return nil
}

// joinFirst returns the first N bead IDs joined with the rig name.
func joinFirst(beadIDs []string, n int, rigName string) string {
	if n > len(beadIDs) {
		n = len(beadIDs)
	}
	parts := make([]string, 0, n+1)
	parts = append(parts, beadIDs[:n]...)
	parts = append(parts, rigName)
	return strings.Join(parts, " ")
}

// joinRest returns bead IDs after index N joined with the rig name.
func joinRest(beadIDs []string, n int, rigName string) string {
	if n >= len(beadIDs) {
		return rigName
	}
	parts := make([]string, 0, len(beadIDs)-n+1)
	parts = append(parts, beadIDs[n:]...)
	parts = append(parts, rigName)
	return strings.Join(parts, " ")
}

// joinAll returns all bead IDs joined.
func joinAll(beadIDs []string) string {
	return strings.Join(beadIDs, " ")
}

// handleCoalesceQueueOnDone checks for a coalesce queue after gt done completes.
// If there are queued beads, it dispatches the next one to the same polecat.
// Returns true if a queued bead was dispatched (polecat should NOT transition to idle).
func handleCoalesceQueueOnDone(cwd, townRoot, rigName, polecatName string) bool {
	entry, err := PopCoalesceQueue(townRoot, rigName, polecatName)
	if err != nil {
		style.PrintWarning("could not read coalesce queue: %v", err)
		return false
	}
	if entry == nil {
		return false
	}

	remaining := CoalesceQueueSize(townRoot, rigName, polecatName)
	fmt.Printf("\n%s Coalesce queue: dispatching next bead %s (%d remaining)\n",
		style.Bold.Render("🔗"), entry.BeadID, remaining)

	// Apply cooldown between tasks
	opConfig := config.LoadOperationalConfig(townRoot)
	cooldown := opConfig.GetCoalescingConfig().CooldownBetweenTasksD()
	if cooldown > 0 {
		fmt.Printf("  Cooldown: %s before next task...\n", cooldown)
		time.Sleep(cooldown)
	}

	// Resolve agent bead ID for this polecat
	agentID := fmt.Sprintf("%s/polecats/%s", rigName, polecatName)
	agentBeadID := resolveAgentBeadID(agentID, townRoot)
	if agentBeadID == "" {
		style.PrintWarning("could not resolve agent bead for %s, skipping coalesce dispatch", agentID)
		return false
	}

	// Use rig path for bd commands
	rigBeadsPath := filepath.Join(townRoot, rigName)
	bd := beads.New(rigBeadsPath)

	// Verify bead exists and is dispatchable
	info, err := getBeadInfo(entry.BeadID)
	if err != nil {
		style.PrintWarning("could not get bead info for %s: %v, skipping", entry.BeadID, err)
		return false
	}
	if info.Status == "closed" || info.Status == "tombstone" {
		fmt.Printf("  %s Bead %s is already %s, skipping\n", style.Dim.Render("○"), entry.BeadID, info.Status)
		// Try the next one recursively
		return handleCoalesceQueueOnDone(cwd, townRoot, rigName, polecatName)
	}

	// Cook formula if needed
	formulaCooked := false
	if entry.FormulaName != "" {
		hookDir := beads.ResolveHookDir(townRoot, entry.BeadID, cwd)
		if err := CookFormula(entry.FormulaName, hookDir, townRoot); err != nil {
			fmt.Printf("  %s Could not cook formula %s: %v\n", style.Dim.Render("Warning:"), entry.FormulaName, err)
		} else {
			formulaCooked = true
		}
	}

	// Instantiate formula on bead
	beadToHook := entry.BeadID
	attachedMoleculeID := ""
	if entry.FormulaName != "" && formulaCooked {
		rigCmdVars := loadRigCommandVars(townRoot, rigName)
		formulaResult, err := InstantiateFormulaOnBead(entry.FormulaName, entry.BeadID, info.Title, cwd, townRoot, true, rigCmdVars)
		if err != nil {
			fmt.Printf("  %s Could not apply formula: %v (hooking raw bead)\n", style.Dim.Render("Warning:"), err)
		} else {
			fmt.Printf("  %s Formula %s applied\n", style.Bold.Render("✓"), entry.FormulaName)
			beadToHook = formulaResult.BeadToHook
			attachedMoleculeID = formulaResult.WispRootID
		}
	}

	// Auto-convoy
	if !entry.NoConvoy {
		existingConvoy := isTrackedByConvoy(entry.BeadID)
		if existingConvoy == "" {
			convoyID, convoyErr := createAutoConvoy(entry.BeadID, info.Title, false, entry.Merge)
			if convoyErr != nil {
				fmt.Printf("  %s Could not create auto-convoy: %v\n", style.Dim.Render("Warning:"), convoyErr)
			} else {
				fmt.Printf("  %s Created convoy %s\n", style.Bold.Render("→"), convoyID)
			}
		}
	}

	// Hook bead to polecat
	hookDir := beads.ResolveHookDir(townRoot, beadToHook, cwd)
	if err := hookBeadWithRetry(beadToHook, agentID, hookDir); err != nil {
		style.PrintWarning("could not hook bead %s: %v", beadToHook, err)
		return false
	}
	fmt.Printf("  %s Work attached: %s\n", style.Bold.Render("✓"), beadToHook)

	// Update agent hook_bead state
	townBeadsDir := filepath.Join(townRoot, ".beads")
	updateAgentHookBead(agentID, beadToHook, cwd, townBeadsDir)

	// Write hook-ready signal for the new task (P4.1)
	writeHookReadySignal(cwd, beadToHook)

	// Store fields in bead
	fieldUpdates := beadFieldUpdates{
		Dispatcher:       "coalesce-queue",
		Args:             entry.Args,
		AttachedMolecule: attachedMoleculeID,
		AttachedFormula:  entry.FormulaName,
		NoMerge:          entry.NoMerge,
		Mode:             entry.Mode,
	}
	if err := storeFieldsInBead(beadToHook, fieldUpdates); err != nil {
		fmt.Printf("  %s Could not store fields in bead: %v\n", style.Dim.Render("Warning:"), err)
	}

	// Set agent state back to working
	if _, err := bd.Run("agent", "state", agentBeadID, "working"); err != nil {
		fmt.Printf("  %s Could not set agent state to working: %v\n", style.Dim.Render("Warning:"), err)
	}

	// Create a new branch for this task
	g := git.NewGit(cwd)
	defaultBranch := g.DefaultBranch()
	branchBase := entry.BaseBranch
	if branchBase == "" {
		branchBase = defaultBranch
	}
	newBranch := fmt.Sprintf("polecat/%s-%s", polecatName, entry.BeadID)
	if err := g.CheckoutNewBranch(newBranch, "origin/"+branchBase); err != nil {
		style.PrintWarning("could not create branch %s: %v", newBranch, err)
	} else {
		fmt.Printf("  %s Created branch %s\n", style.Bold.Render("✓"), newBranch)
	}

	fmt.Printf("\n%s Next coalesced task ready — continue working on %s\n",
		style.Bold.Render("→"), entry.BeadID)

	return true
}

// resolveAgentBeadID resolves the agent bead ID from an agent path like "gastown/polecats/Toast".
func resolveAgentBeadID(agentID, townRoot string) string {
	parts := strings.Split(agentID, "/")
	if len(parts) < 3 {
		return ""
	}
	rigName := parts[0]
	polecatName := parts[2]
	expectedID := fmt.Sprintf("gt-%s-polecat-%s", rigName, polecatName)

	// Verify it exists
	rigBeadsPath := filepath.Join(townRoot, rigName)
	bd := beads.New(rigBeadsPath)
	if _, err := bd.Show(expectedID); err != nil {
		return ""
	}
	return expectedID
}
