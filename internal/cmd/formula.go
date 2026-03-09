package cmd

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/beads"
	"github.com/steveyegge/gastown/internal/config"
	"github.com/steveyegge/gastown/internal/formula"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/workspace"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Formula command flags
var (
	formulaListJSON    bool
	formulaShowJSON    bool
	formulaRunPR       int
	formulaRunRig      string
	formulaRunDryRun   bool
	formulaCreateType  string
	formulaExportRig   string
	formulaExportTown  bool
	formulaValidateJSON bool
)

var formulaCmd = &cobra.Command{
	Use:     "formula",
	Aliases: []string{"formulas"},
	GroupID: GroupWork,
	Short:   "Manage workflow formulas",
	RunE:    requireSubcommand,
	Long: `Manage workflow formulas - reusable molecule templates.

Formulas are TOML/JSON files that define workflows with steps, variables,
and composition rules. They can be "poured" to create molecules or "wisped"
for ephemeral patrol cycles.

Commands:
  list      List available formulas from all search paths
  show      Display formula details (steps, variables, composition)
  run       Execute a formula (pour and dispatch)
  create    Create a new formula template
  export    Export a built-in formula for editing
  validate  Validate a custom formula file

Search paths (in order of precedence):
  1. {rig}/.beads/formulas/  (rig-specific overrides)
  2. {town}/.beads/formulas/ (town-level overrides)
  3. Built-in formulas       (compiled defaults)

Examples:
  gt formula list                         # List all formulas with source
  gt formula show shiny                   # Show formula details
  gt formula run shiny --pr=123           # Run formula on PR #123
  gt formula create my-workflow           # Create new formula template
  gt formula export mol-polecat-work      # Export built-in for editing
  gt formula validate path/to/file.toml   # Validate custom formula`,
}

var formulaListCmd = &cobra.Command{
	Use:   "list",
	Short: "List available formulas with source location",
	Long: `List available formulas from all search paths with source indicators.

Shows each formula's name, type, source location, and whether it overrides
a built-in formula. Source indicators:
  [rig]      Rig-specific override ({rig}/.beads/formulas/)
  [town]     Town-level override ({town}/.beads/formulas/)
  [built-in] Compiled default formula

When a formula exists at multiple levels, only the highest-priority
version is shown (rig > town > built-in), with override noted.

Examples:
  gt formula list            # List all formulas with source
  gt formula list --json     # JSON output`,
	RunE: runFormulaList,
}

var formulaShowCmd = &cobra.Command{
	Use:   "show <name>",
	Short: "Display formula details",
	Long: `Display detailed information about a formula.

Shows:
  - Formula metadata (name, type, description)
  - Variables with defaults and constraints
  - Steps with dependencies
  - Composition rules (extends, aspects)

Examples:
  gt formula show shiny
  gt formula show rule-of-five --json`,
	Args: cobra.ExactArgs(1),
	RunE: runFormulaShow,
}

var formulaRunCmd = &cobra.Command{
	Use:   "run [name]",
	Short: "Execute a formula",
	Long: `Execute a formula by pouring it and dispatching work.

This command:
  1. Looks up the formula by name (or uses default from rig config)
  2. Pours it to create a molecule (or uses existing proto)
  3. Dispatches the molecule to available workers

For PR-based workflows, use --pr to specify the GitHub PR number.

If no formula name is provided, uses the default formula configured in
the rig's settings/config.json under workflow.default_formula.

Options:
  --pr=N      Run formula on GitHub PR #N
  --rig=NAME  Target specific rig (default: current or gastown)
  --dry-run   Show what would happen without executing

Examples:
  gt formula run shiny                    # Run formula in current rig
  gt formula run                          # Run default formula from rig config
  gt formula run shiny --pr=123           # Run on PR #123
  gt formula run security-audit --rig=beads  # Run in specific rig
  gt formula run release --dry-run        # Preview execution`,
	Args: cobra.MaximumNArgs(1),
	RunE: runFormulaRun,
}

var formulaCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create a new formula template",
	Long: `Create a new formula template file.

Creates a starter formula file in .beads/formulas/ with the given name.
The template includes common sections that you can customize.

Formula types:
  task      Single-step task formula (default)
  workflow  Multi-step workflow with dependencies
  patrol    Repeating patrol cycle (for wisps)

Examples:
  gt formula create my-task                  # Create task formula
  gt formula create my-workflow --type=workflow
  gt formula create nightly-check --type=patrol`,
	Args: cobra.ExactArgs(1),
	RunE: runFormulaCreate,
}

var formulaExportCmd = &cobra.Command{
	Use:   "export <name>",
	Short: "Export a built-in formula for editing",
	Long: `Export a built-in (compiled) formula to a local directory for editing.

By default, exports to the town-level formulas directory ({town}/.beads/formulas/).
Use --rig to export to a rig-specific directory for per-rig customization.

The exported formula can then be modified. It will take precedence over the
built-in version in the formula resolution order.

Examples:
  gt formula export mol-polecat-work               # Export to town formulas
  gt formula export mol-polecat-work --rig=gastown  # Export to rig formulas
  gt formula export mol-deacon-patrol --town        # Explicit town-level`,
	Args: cobra.ExactArgs(1),
	RunE: runFormulaExport,
}

var formulaValidateCmd = &cobra.Command{
	Use:   "validate <path>",
	Short: "Validate a custom formula file",
	Long: `Validate a formula file for correct syntax and structure.

Checks:
  - TOML/JSON parse validity
  - Required fields (formula name, type)
  - Step/leg ID uniqueness
  - Dependency reference integrity
  - Cycle detection in workflow dependencies

Examples:
  gt formula validate .beads/formulas/my-formula.formula.toml
  gt formula validate custom-workflow.formula.toml --json`,
	Args: cobra.ExactArgs(1),
	RunE: runFormulaValidate,
}

func init() {
	// List flags
	formulaListCmd.Flags().BoolVar(&formulaListJSON, "json", false, "Output as JSON")

	// Show flags
	formulaShowCmd.Flags().BoolVar(&formulaShowJSON, "json", false, "Output as JSON")

	// Run flags
	formulaRunCmd.Flags().IntVar(&formulaRunPR, "pr", 0, "GitHub PR number to run formula on")
	formulaRunCmd.Flags().StringVar(&formulaRunRig, "rig", "", "Target rig (default: current or gastown)")
	formulaRunCmd.Flags().BoolVar(&formulaRunDryRun, "dry-run", false, "Preview execution without running")

	// Create flags
	formulaCreateCmd.Flags().StringVar(&formulaCreateType, "type", "task", "Formula type: task, workflow, or patrol")

	// Export flags
	formulaExportCmd.Flags().StringVar(&formulaExportRig, "rig", "", "Export to rig-specific formulas directory")
	formulaExportCmd.Flags().BoolVar(&formulaExportTown, "town", false, "Export to town-level formulas directory (default)")

	// Validate flags
	formulaValidateCmd.Flags().BoolVar(&formulaValidateJSON, "json", false, "Output as JSON")

	// Add subcommands
	formulaCmd.AddCommand(formulaListCmd)
	formulaCmd.AddCommand(formulaShowCmd)
	formulaCmd.AddCommand(formulaRunCmd)
	formulaCmd.AddCommand(formulaCreateCmd)
	formulaCmd.AddCommand(formulaExportCmd)
	formulaCmd.AddCommand(formulaValidateCmd)

	rootCmd.AddCommand(formulaCmd)
}

// formulaListEntry represents a formula with its source information
type formulaListEntry struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`       // "rig", "town", "built-in"
	Path        string `json:"path"`         // file path (empty for built-in not exported)
	Overrides   string `json:"overrides,omitempty"` // what it overrides (e.g., "built-in")
}

// runFormulaList lists all available formulas with source location
func runFormulaList(cmd *cobra.Command, args []string) error {
	// Collect formulas from all sources, tracking which names we've seen
	seen := make(map[string]*formulaListEntry)
	var entries []*formulaListEntry

	// Helper to add a formula entry (first one wins due to resolution order)
	addEntry := func(name, source, path string) {
		// Strip .formula.toml / .formula.json suffix to get formula name
		formulaName := name
		for _, ext := range []string{".formula.toml", ".formula.json"} {
			formulaName = strings.TrimSuffix(formulaName, ext)
		}
		if _, ok := seen[formulaName]; ok {
			// Already seen at a higher-priority level; note override
			return
		}

		entry := &formulaListEntry{
			Name:   formulaName,
			Source: source,
			Path:   path,
		}

		// Try to parse for type/description
		if path != "" {
			if f, err := formula.ParseFile(path); err == nil {
				entry.Type = string(f.Type)
				entry.Description = f.Description
			}
		}

		seen[formulaName] = entry
		entries = append(entries, entry)
	}

	// Helper to mark overrides
	markOverride := func(name, overriddenSource string) {
		formulaName := name
		for _, ext := range []string{".formula.toml", ".formula.json"} {
			formulaName = strings.TrimSuffix(formulaName, ext)
		}
		if e, ok := seen[formulaName]; ok {
			e.Overrides = overriddenSource
		}
	}

	// Track built-in names for override detection
	builtInNames := make(map[string]bool)

	// 1. Rig-level formulas
	townRoot, townErr := workspace.FindFromCwd()
	if townErr == nil && townRoot != "" {
		rigName, r, rigErr := findCurrentRig(townRoot)
		if rigErr == nil && rigName != "" && r != nil {
			scanFormulasDir(filepath.Join(r.Path, ".beads", "formulas"), "rig", addEntry)
		}
	}

	// 2. Town-level formulas
	if townErr == nil && townRoot != "" {
		scanFormulasDir(filepath.Join(townRoot, ".beads", "formulas"), "town", addEntry)
	}

	// 3. Built-in (embedded) formulas
	embedded, err := formula.ListEmbeddedFormulas()
	if err == nil {
		for filename := range embedded {
			formulaName := strings.TrimSuffix(filename, ".formula.toml")
			formulaName = strings.TrimSuffix(formulaName, ".formula.json")
			builtInNames[formulaName] = true

			if _, ok := seen[formulaName]; !ok {
				entry := &formulaListEntry{
					Name:   formulaName,
					Source: "built-in",
					Path:   "(embedded)",
				}
				// Try to parse embedded content for type/description
				if content, err := formula.GetEmbeddedFormulaContent(filename); err == nil {
					if f, parseErr := formula.Parse(content); parseErr == nil {
						entry.Type = string(f.Type)
						entry.Description = f.Description
					}
				}
				seen[formulaName] = entry
				entries = append(entries, entry)
			}
		}
	}

	// Mark overrides: if a rig/town formula also exists as built-in
	for _, e := range entries {
		if e.Source != "built-in" && builtInNames[e.Name] {
			markOverride(e.Name, "built-in")
		}
	}

	if formulaListJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}

	// Human-readable output
	if len(entries) == 0 {
		fmt.Println("No formulas found.")
		return nil
	}

	// Sort entries by name for consistent output
	sortFormulaEntries(entries)

	// Display with source indicators
	fmt.Printf("%s\n\n", style.Bold.Render("Available Formulas"))
	for _, e := range entries {
		sourceTag := fmt.Sprintf("[%s]", e.Source)
		switch e.Source {
		case "rig":
			sourceTag = style.Bold.Render("[rig]")
		case "town":
			sourceTag = style.Dim.Render("[town]")
		case "built-in":
			sourceTag = style.Dim.Render("[built-in]")
		}

		typePart := ""
		if e.Type != "" {
			typePart = fmt.Sprintf(" (%s)", e.Type)
		}

		overridePart := ""
		if e.Overrides != "" {
			overridePart = fmt.Sprintf(" %s", style.Dim.Render("overrides "+e.Overrides))
		}

		fmt.Printf("  %-12s %s%s%s\n", sourceTag, e.Name, typePart, overridePart)
	}

	fmt.Printf("\n  %s formulas found\n", style.Dim.Render(fmt.Sprintf("%d", len(entries))))
	return nil
}

// scanFormulasDir scans a directory for formula files and calls addEntry for each
func scanFormulasDir(dir, source string, addEntry func(name, source, path string)) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasSuffix(name, ".formula.toml") || strings.HasSuffix(name, ".formula.json") {
			addEntry(name, source, filepath.Join(dir, name))
		}
	}
}

// sortFormulaEntries sorts formula list entries by name
func sortFormulaEntries(entries []*formulaListEntry) {
	for i := 1; i < len(entries); i++ {
		for j := i; j > 0 && entries[j].Name < entries[j-1].Name; j-- {
			entries[j], entries[j-1] = entries[j-1], entries[j]
		}
	}
}

// runFormulaShow delegates to bd formula show
func runFormulaShow(cmd *cobra.Command, args []string) error {
	formulaName := args[0]
	bdArgs := []string{"formula", "show", formulaName}
	if formulaShowJSON {
		bdArgs = append(bdArgs, "--json")
	}

	bdCmd := exec.Command("bd", bdArgs...)
	bdCmd.Stdout = os.Stdout
	bdCmd.Stderr = os.Stderr
	return bdCmd.Run()
}

// runFormulaRun executes a formula by spawning a convoy of polecats.
// For convoy-type formulas, it creates a convoy bead, creates leg beads,
// and slings each leg to a separate polecat with leg-specific prompts.
func runFormulaRun(cmd *cobra.Command, args []string) error {
	// Determine target rig first (needed for default formula lookup)
	targetRig := formulaRunRig
	var rigPath string
	if targetRig == "" {
		// Try to detect from current directory
		townRoot, err := workspace.FindFromCwd()
		if err == nil && townRoot != "" {
			rigName, r, rigErr := findCurrentRig(townRoot)
			if rigErr == nil && rigName != "" {
				targetRig = rigName
				if r != nil {
					rigPath = r.Path
				}
			}
			// If we still don't have a target rig but have townRoot, use gastown
			if targetRig == "" {
				targetRig = "gastown"
				rigPath = filepath.Join(townRoot, "gastown")
			}
		} else {
			// No town root found, fall back to gastown without rigPath
			targetRig = "gastown"
		}
	} else {
		// If rig specified, construct path
		townRoot, err := workspace.FindFromCwd()
		if err == nil && townRoot != "" {
			rigPath = filepath.Join(townRoot, targetRig)
		}
	}

	// Get formula name from args or default
	var formulaName string
	if len(args) > 0 {
		formulaName = args[0]
	} else {
		// Try to get default formula from rig config
		if rigPath != "" {
			formulaName = config.GetDefaultFormula(rigPath)
		}
		if formulaName == "" {
			return fmt.Errorf("no formula specified and no default formula configured\n\nTo set a default formula, add to your rig's settings/config.json:\n  \"workflow\": {\n    \"default_formula\": \"<formula-name>\"\n  }")
		}
		fmt.Printf("%s Using default formula: %s\n", style.Dim.Render("Note:"), formulaName)
	}

	// Find the formula file
	formulaPath, err := findFormulaFile(formulaName)
	if err != nil {
		return fmt.Errorf("finding formula: %w", err)
	}

	// Parse the formula
	f, err := parseFormulaFile(formulaPath)
	if err != nil {
		return fmt.Errorf("parsing formula: %w", err)
	}

	// Handle dry-run mode
	if formulaRunDryRun {
		return dryRunFormula(f, formulaName, targetRig)
	}

	// Currently only convoy formulas are supported for execution
	if f.Type != formula.TypeConvoy {
		fmt.Printf("%s Formula type '%s' not yet supported for execution.\n",
			style.Dim.Render("Note:"), f.Type)
		fmt.Printf("Currently only 'convoy' formulas can be run.\n")
		fmt.Printf("\nTo run '%s' manually:\n", formulaName)
		fmt.Printf("  1. View formula:   gt formula show %s\n", formulaName)
		fmt.Printf("  2. Cook to proto:  bd cook %s\n", formulaName)
		fmt.Printf("  3. Pour molecule:  bd pour %s\n", formulaName)
		fmt.Printf("  4. Sling to rig:   gt sling <mol-id> %s\n", targetRig)
		return nil
	}

	// Execute convoy formula
	return executeConvoyFormula(f, formulaName, targetRig)
}

// dryRunFormula shows what would happen without executing
func dryRunFormula(f *formula.Formula, formulaName, targetRig string) error {
	fmt.Printf("%s Would execute formula:\n", style.Dim.Render("[dry-run]"))
	fmt.Printf("  Formula: %s\n", style.Bold.Render(formulaName))
	fmt.Printf("  Type:    %s\n", f.Type)
	fmt.Printf("  Rig:     %s\n", targetRig)
	if formulaRunPR > 0 {
		fmt.Printf("  PR:      #%d\n", formulaRunPR)
	}

	if f.Type == formula.TypeConvoy && len(f.Legs) > 0 {
		// Generate review ID for dry-run display
		reviewID := generateFormulaShortID()

		// Build target description
		var targetDescription string
		if formulaRunPR > 0 {
			targetDescription = fmt.Sprintf("PR #%d", formulaRunPR)
		} else {
			targetDescription = "local files"
		}

		// Fetch PR info if --pr flag is set
		var prTitle string
		var changedFiles []map[string]interface{}
		if formulaRunPR > 0 {
			prTitle, changedFiles = fetchPRInfo(formulaRunPR)
			if prTitle != "" {
				fmt.Printf("  PR Title: %s\n", prTitle)
			}
			if len(changedFiles) > 0 {
				fmt.Printf("  Changed files: %d\n", len(changedFiles))
			}
		}

		// Show output directory if configured
		var outputDir string
		if f.Output != nil && f.Output.Directory != "" {
			dirCtx := map[string]interface{}{
				"review_id":    reviewID,
				"formula_name": formulaName,
			}
			outputDir = renderTemplateOrDefault(f.Output.Directory, dirCtx, ".reviews/"+reviewID)
			fmt.Printf("\n  Output directory: %s\n", outputDir)
		}

		fmt.Printf("\n  Legs (%d parallel):\n", len(f.Legs))
		for _, leg := range f.Legs {
			// Show rendered output path for each leg
			if f.Output != nil && outputDir != "" {
				legCtx := map[string]interface{}{
					"formula_name":       formulaName,
					"target_description": targetDescription,
					"review_id":          reviewID,
					"pr_number":          formulaRunPR,
					"pr_title":           prTitle,
					"leg": map[string]interface{}{
						"id":          leg.ID,
						"title":       leg.Title,
						"focus":       leg.Focus,
						"description": leg.Description,
					},
					"changed_files": changedFiles,
				}
				legPattern := renderTemplateOrDefault(f.Output.LegPattern, legCtx, leg.ID+"-findings.md")
				outputPath := filepath.Join(outputDir, legPattern)
				fmt.Printf("    • %s: %s\n      → %s\n", leg.ID, leg.Title, outputPath)
			} else {
				fmt.Printf("    • %s: %s\n", leg.ID, leg.Title)
			}
		}
		if f.Synthesis != nil {
			fmt.Printf("\n  Synthesis:\n")
			if f.Output != nil && outputDir != "" {
				synthPath := filepath.Join(outputDir, f.Output.Synthesis)
				fmt.Printf("    • %s\n      → %s\n", f.Synthesis.Title, synthPath)
			} else {
				fmt.Printf("    • %s\n", f.Synthesis.Title)
			}
		}
	}

	return nil
}

// executeConvoyFormula spawns a convoy of polecats to execute a convoy formula
func executeConvoyFormula(f *formula.Formula, formulaName, targetRig string) error {
	fmt.Printf("%s Executing convoy formula: %s\n\n",
		style.Bold.Render("🚚"), formulaName)

	// Get town beads directory for convoy creation
	townRoot, err := workspace.FindFromCwd()
	if err != nil {
		return fmt.Errorf("finding town root: %w", err)
	}
	townBeads := filepath.Join(townRoot, ".beads")

	// Step 1: Create convoy bead
	convoyID := fmt.Sprintf("hq-cv-%s", generateFormulaShortID())
	convoyTitle := fmt.Sprintf("%s: %s", formulaName, f.Description)
	if len(convoyTitle) > 80 {
		convoyTitle = convoyTitle[:77] + "..."
	}

	// Build description with formula context
	description := fmt.Sprintf("Formula convoy: %s\n\nLegs: %d\nRig: %s",
		formulaName, len(f.Legs), targetRig)
	if formulaRunPR > 0 {
		description += fmt.Sprintf("\nPR: #%d", formulaRunPR)
	}

	// Guard against flag-like convoy titles (gt-e0kx5)
	if beads.IsFlagLikeTitle(convoyTitle) {
		return fmt.Errorf("refusing to create formula convoy: title %q looks like a CLI flag", convoyTitle)
	}

	createArgs := []string{
		"create",
		"--type=convoy",
		"--id=" + convoyID,
		"--title=" + convoyTitle,
		"--description=" + description,
	}
	if beads.NeedsForceForID(convoyID) {
		createArgs = append(createArgs, "--force")
	}

	createCmd := exec.Command("bd", createArgs...)
	createCmd.Dir = townBeads
	createCmd.Stderr = os.Stderr
	if err := createCmd.Run(); err != nil {
		return fmt.Errorf("creating convoy bead: %w", err)
	}

	fmt.Printf("%s Created convoy: %s\n", style.Bold.Render("✓"), convoyID)

	// Generate a unique review ID for this convoy run
	reviewID := generateFormulaShortID()

	// Build target description
	var targetDescription string
	if formulaRunPR > 0 {
		targetDescription = fmt.Sprintf("PR #%d", formulaRunPR)
	} else {
		targetDescription = "local files"
	}

	// Fetch PR info if --pr flag is set
	var prTitle string
	var changedFiles []map[string]interface{}
	if formulaRunPR > 0 {
		prTitle, changedFiles = fetchPRInfo(formulaRunPR)
	}

	// Create output directory if configured
	var outputDir string
	if f.Output != nil && f.Output.Directory != "" {
		// Build minimal context for directory rendering
		dirCtx := map[string]interface{}{
			"review_id":    reviewID,
			"formula_name": formulaName,
		}
		outputDir = renderTemplateOrDefault(f.Output.Directory, dirCtx, ".reviews/"+reviewID)

		// Create the directory
		if err := os.MkdirAll(outputDir, 0755); err != nil {
			fmt.Printf("%s Failed to create output directory %s: %v\n",
				style.Dim.Render("Warning:"), outputDir, err)
		} else {
			fmt.Printf("  %s Output directory: %s\n", style.Dim.Render("📁"), outputDir)
		}
	}

	// Step 2: Create leg beads and track them
	legBeads := make(map[string]string) // leg.ID -> bead ID
	for _, leg := range f.Legs {
		legBeadID := fmt.Sprintf("hq-leg-%s", generateFormulaShortID())

		// Build leg description with prompt if available
		legDesc := leg.Description
		if f.Prompts != nil {
			if basePrompt, ok := f.Prompts["base"]; ok {
				// Build template context for this leg
				legCtx := map[string]interface{}{
					"formula_name":       formulaName,
					"target_description": targetDescription,
					"review_id":          reviewID,
					"pr_number":          formulaRunPR,
					"pr_title":           prTitle,
					"leg": map[string]interface{}{
						"id":          leg.ID,
						"title":       leg.Title,
						"focus":       leg.Focus,
						"description": leg.Description,
					},
					"changed_files": changedFiles,
					"files":         []string{}, // TODO: support --files flag
				}

				// Compute output path for this leg
				if f.Output != nil {
					legPattern := renderTemplateOrDefault(f.Output.LegPattern, legCtx, leg.ID+"-findings.md")
					outputPath := filepath.Join(outputDir, legPattern)
					legCtx["output_path"] = outputPath
					legCtx["output"] = map[string]interface{}{
						"directory": outputDir,
						"synthesis": f.Output.Synthesis,
					}
				}

				// Render the base prompt with template context
				renderedPrompt, err := renderTemplate(basePrompt, legCtx)
				if err != nil {
					fmt.Printf("%s Failed to render template for %s: %v\n",
						style.Dim.Render("Warning:"), leg.ID, err)
					renderedPrompt = basePrompt // Fall back to raw template
				}
				legDesc = fmt.Sprintf("%s\n\n---\nBase Prompt:\n%s", leg.Description, renderedPrompt)
			}
		}

		legArgs := []string{
			"create",
			"--type=task",
			"--id=" + legBeadID,
			"--title=" + leg.Title,
			"--description=" + legDesc,
		}
		if beads.NeedsForceForID(legBeadID) {
			legArgs = append(legArgs, "--force")
		}

		if err := BdCmd(legArgs...).
			WithAutoCommit().
			Dir(townBeads).
			Stderr(os.Stderr).
			Run(); err != nil {
			fmt.Printf("%s Failed to create leg bead for %s: %v\n",
				style.Dim.Render("Warning:"), leg.ID, err)
			continue
		}

		// Track the leg with the convoy
		if err := BdCmd("dep", "add", convoyID, legBeadID, "--type=tracks").
			WithAutoCommit().
			Dir(townBeads).
			Run(); err != nil {
			fmt.Printf("%s Failed to track leg %s: %v\n",
				style.Dim.Render("Warning:"), leg.ID, err)
		}

		legBeads[leg.ID] = legBeadID
		fmt.Printf("  %s Created leg: %s (%s)\n", style.Dim.Render("○"), leg.ID, legBeadID)
	}

	// Step 3: Create synthesis bead if defined
	var synthesisBeadID string
	if f.Synthesis != nil {
		synthesisBeadID = fmt.Sprintf("hq-syn-%s", generateFormulaShortID())

		synDesc := f.Synthesis.Description
		if synDesc == "" {
			synDesc = "Synthesize findings from all legs into unified output"
		}

		synArgs := []string{
			"create",
			"--type=task",
			"--id=" + synthesisBeadID,
			"--title=" + f.Synthesis.Title,
			"--description=" + synDesc,
		}
		if beads.NeedsForceForID(synthesisBeadID) {
			synArgs = append(synArgs, "--force")
		}

		if err := BdCmd(synArgs...).
			WithAutoCommit().
			Dir(townBeads).
			Stderr(os.Stderr).
			Run(); err != nil {
			fmt.Printf("%s Failed to create synthesis bead: %v\n",
				style.Dim.Render("Warning:"), err)
		} else {
			// Track synthesis with convoy
			_ = BdCmd("dep", "add", convoyID, synthesisBeadID, "--type=tracks").
				WithAutoCommit().
				Dir(townBeads).
				Run()

			// Add dependencies: synthesis depends on all legs
			for _, legBeadID := range legBeads {
				_ = BdCmd("dep", "add", synthesisBeadID, legBeadID).
					WithAutoCommit().
					Dir(townBeads).
					Run()
			}

			fmt.Printf("  %s Created synthesis: %s\n", style.Dim.Render("★"), synthesisBeadID)
		}
	}

	// Step 4: Sling each leg to a polecat
	fmt.Printf("\n%s Dispatching legs to polecats...\n\n", style.Bold.Render("→"))

	slingCount := 0
	for _, leg := range f.Legs {
		legBeadID, ok := legBeads[leg.ID]
		if !ok {
			continue
		}

		// Build context message for the polecat
		contextMsg := fmt.Sprintf("Convoy leg: %s\nFocus: %s", leg.Title, leg.Focus)

		// Use gt sling with args for leg-specific context
		slingArgs := []string{
			"sling", legBeadID, targetRig,
			"-a", leg.Description,
			"-s", leg.Title,
		}

		slingCmd := exec.Command("gt", slingArgs...)
		slingCmd.Stdout = os.Stdout
		slingCmd.Stderr = os.Stderr

		if err := slingCmd.Run(); err != nil {
			fmt.Printf("%s Failed to sling leg %s: %v\n",
				style.Dim.Render("Warning:"), leg.ID, err)
			// Add comment to bead about failure
			commentArgs := []string{"comment", legBeadID, fmt.Sprintf("Failed to sling: %v", err)}
			commentCmd := exec.Command("bd", commentArgs...)
			commentCmd.Dir = townBeads
			_ = commentCmd.Run()
			continue
		}

		slingCount++
		_ = contextMsg // Used in future for richer context
	}

	// Summary
	fmt.Printf("\n%s Convoy dispatched!\n", style.Bold.Render("✓"))
	fmt.Printf("  Convoy:  %s\n", convoyID)
	fmt.Printf("  Legs:    %d dispatched\n", slingCount)
	if synthesisBeadID != "" {
		fmt.Printf("  Synthesis: %s (blocked until legs complete)\n", synthesisBeadID)
	}
	fmt.Printf("\n  Track progress: gt convoy status %s\n", convoyID)

	return nil
}

// findFormulaFile searches for a formula file by name using the resolution order:
// 1. {rig}/.beads/formulas/ — rig-specific overrides
// 2. {town}/.beads/formulas/ — town-level overrides
// 3. Built-in (embedded) formulas — compiled defaults
func findFormulaFile(name string) (string, error) {
	searchPaths := []string{}

	// 1. Rig-level formulas
	townRoot, townErr := workspace.FindFromCwd()
	if townErr == nil && townRoot != "" {
		_, r, rigErr := findCurrentRig(townRoot)
		if rigErr == nil && r != nil {
			searchPaths = append(searchPaths, filepath.Join(r.Path, ".beads", "formulas"))
		}
	}

	// 2. Town-level formulas
	if townErr == nil && townRoot != "" {
		searchPaths = append(searchPaths, filepath.Join(townRoot, ".beads", "formulas"))
	}

	// Try each path with common extensions
	extensions := []string{".formula.toml", ".formula.json"}
	for _, basePath := range searchPaths {
		for _, ext := range extensions {
			path := filepath.Join(basePath, name+ext)
			if _, err := os.Stat(path); err == nil {
				return path, nil
			}
		}
	}

	// 3. Built-in (embedded) formulas — write to temp file for parsing
	// GetEmbeddedFormulaContent normalizes name (appends .formula.toml if missing)
	if content, err := formula.GetEmbeddedFormulaContent(name); err == nil {
		tmpPath := filepath.Join(os.TempDir(), "gt-formula-"+name+".formula.toml")
		if writeErr := os.WriteFile(tmpPath, content, 0644); writeErr == nil {
			return tmpPath, nil
		}
	}

	return "", fmt.Errorf("formula '%s' not found in search paths (rig, town, or built-in)", name)
}

// parseFormulaFile parses a formula file using the formula package's TOML parser.
func parseFormulaFile(path string) (*formula.Formula, error) {
	return formula.ParseFile(path)
}

// renderTemplate renders a Go text/template with the given context map
func renderTemplate(tmplText string, ctx map[string]interface{}) (string, error) {
	tmpl, err := template.New("prompt").Parse(tmplText)
	if err != nil {
		return "", fmt.Errorf("parsing template: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, ctx); err != nil {
		return "", fmt.Errorf("executing template: %w", err)
	}
	return buf.String(), nil
}

// renderTemplateOrDefault renders a template, returning defaultVal on error
func renderTemplateOrDefault(tmplText string, ctx map[string]interface{}, defaultVal string) string {
	if tmplText == "" {
		return defaultVal
	}
	result, err := renderTemplate(tmplText, ctx)
	if err != nil {
		return defaultVal
	}
	return result
}

// fetchPRInfo fetches PR title and changed files from GitHub using gh CLI
func fetchPRInfo(prNumber int) (string, []map[string]interface{}) {
	var prTitle string
	var changedFiles []map[string]interface{}

	// Get PR title
	titleCmd := exec.Command("gh", "pr", "view", fmt.Sprintf("%d", prNumber), "--json", "title", "--jq", ".title")
	titleOut, err := titleCmd.Output()
	if err == nil {
		prTitle = strings.TrimSpace(string(titleOut))
	}

	// Get changed files with stats
	filesCmd := exec.Command("gh", "pr", "view", fmt.Sprintf("%d", prNumber), "--json", "files", "--jq", ".files[] | \"\\(.path) \\(.additions) \\(.deletions)\"")
	filesOut, err := filesCmd.Output()
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(filesOut)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				additions, err := strconv.Atoi(parts[1])
				if err != nil {
					continue
				}
				deletions, err := strconv.Atoi(parts[2])
				if err != nil {
					continue
				}
				changedFiles = append(changedFiles, map[string]interface{}{
					"path":      parts[0],
					"additions": additions,
					"deletions": deletions,
				})
			}
		}
	}

	return prTitle, changedFiles
}

// generateFormulaShortID generates a short random ID (5 lowercase chars)
func generateFormulaShortID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.EncodeToString(b)[:5])
}

// runFormulaCreate creates a new formula template
func runFormulaCreate(cmd *cobra.Command, args []string) error {
	formulaName := args[0]

	// Find or create formulas directory
	formulasDir := ".beads/formulas"

	// Check if we're in a beads-enabled directory
	if _, err := os.Stat(".beads"); os.IsNotExist(err) {
		// Try user formulas directory
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("cannot find home directory: %w", err)
		}
		formulasDir = filepath.Join(home, ".beads", "formulas")
	}

	// Ensure directory exists
	if err := os.MkdirAll(formulasDir, 0755); err != nil {
		return fmt.Errorf("creating formulas directory: %w", err)
	}

	// Generate filename
	filename := filepath.Join(formulasDir, formulaName+".formula.toml")

	// Check if file already exists
	if _, err := os.Stat(filename); err == nil {
		return fmt.Errorf("formula already exists: %s", filename)
	}

	// Generate template based on type
	var template string
	switch formulaCreateType {
	case "task":
		template = generateTaskTemplate(formulaName)
	case "workflow":
		template = generateWorkflowTemplate(formulaName)
	case "patrol":
		template = generatePatrolTemplate(formulaName)
	default:
		return fmt.Errorf("unknown formula type: %s (use: task, workflow, or patrol)", formulaCreateType)
	}

	// Write the file
	if err := os.WriteFile(filename, []byte(template), 0644); err != nil {
		return fmt.Errorf("writing formula file: %w", err)
	}

	fmt.Printf("%s Created formula: %s\n", style.Bold.Render("✓"), filename)
	fmt.Printf("\nNext steps:\n")
	fmt.Printf("  1. Edit the formula: %s\n", filename)
	fmt.Printf("  2. View it:          gt formula show %s\n", formulaName)
	fmt.Printf("  3. Run it:           gt formula run %s\n", formulaName)

	return nil
}

func generateTaskTemplate(name string) string {
	// Sanitize name for use in template
	title := strings.ReplaceAll(name, "-", " ")
	title = cases.Title(language.English).String(title)

	return fmt.Sprintf(`# Formula: %s
# Type: task
# Created by: gt formula create

description = """%s task.

Add a detailed description here."""
formula = "%s"
version = 1

# Single step task
[[steps]]
id = "do-task"
title = "Execute task"
description = """
Perform the main task work.

**Steps:**
1. Understand the requirements
2. Implement the changes
3. Verify the work
"""

# Variables that can be passed when running the formula
# [vars]
# [vars.issue]
# description = "Issue ID to work on"
# required = true
#
# [vars.target]
# description = "Target branch"
# default = "main"
`, name, title, name)
}

func generateWorkflowTemplate(name string) string {
	title := strings.ReplaceAll(name, "-", " ")
	title = cases.Title(language.English).String(title)

	return fmt.Sprintf(`# Formula: %s
# Type: workflow
# Created by: gt formula create

description = """%s workflow.

A multi-step workflow with dependencies between steps."""
formula = "%s"
version = 1

# Step 1: Setup
[[steps]]
id = "setup"
title = "Setup environment"
description = """
Prepare the environment for the workflow.

**Steps:**
1. Check prerequisites
2. Set up working environment
"""

# Step 2: Implementation (depends on setup)
[[steps]]
id = "implement"
title = "Implement changes"
needs = ["setup"]
description = """
Make the necessary code changes.

**Steps:**
1. Understand requirements
2. Write code
3. Test locally
"""

# Step 3: Test (depends on implementation)
[[steps]]
id = "test"
title = "Run tests"
needs = ["implement"]
description = """
Verify the changes work correctly.

**Steps:**
1. Run unit tests
2. Run integration tests
3. Check for regressions
"""

# Step 4: Complete (depends on tests)
[[steps]]
id = "complete"
title = "Complete workflow"
needs = ["test"]
description = """
Finalize and clean up.

**Steps:**
1. Commit final changes
2. Clean up temporary files
"""

# Variables
[vars]
[vars.issue]
description = "Issue ID to work on"
required = true
`, name, title, name)
}

func generatePatrolTemplate(name string) string {
	title := strings.ReplaceAll(name, "-", " ")
	title = cases.Title(language.English).String(title)

	return fmt.Sprintf(`# Formula: %s
# Type: patrol
# Created by: gt formula create
#
# Patrol formulas are for repeating cycles (wisps).
# They run continuously and are NOT synced to git.

description = """%s patrol.

A patrol formula for periodic checks. Patrol formulas create wisps
(ephemeral molecules) that are NOT synced to git."""
formula = "%s"
version = 1

# The patrol step(s)
[[steps]]
id = "check"
title = "Run patrol check"
description = """
Perform the patrol inspection.

**Check for:**
1. Health indicators
2. Warning signs
3. Items needing attention

**On findings:**
- Log the issue
- Escalate if critical
"""

# Optional: remediation step
# [[steps]]
# id = "remediate"
# title = "Fix issues"
# needs = ["check"]
# description = """
# Fix any issues found during the check.
# """

# Variables (optional)
# [vars]
# [vars.verbose]
# description = "Enable verbose output"
# default = "false"
`, name, title, name)
}

// runFormulaExport exports a built-in formula to a local directory for editing
func runFormulaExport(cmd *cobra.Command, args []string) error {
	formulaName := args[0]

	// Get the embedded formula content
	content, err := formula.GetEmbeddedFormulaContent(formulaName)
	if err != nil {
		return fmt.Errorf("formula '%s' is not a built-in formula: %w", formulaName, err)
	}

	// Determine destination directory
	var destDir string
	townRoot, townErr := workspace.FindFromCwd()

	if formulaExportRig != "" {
		// Export to rig-specific directory
		if townErr != nil {
			return fmt.Errorf("cannot find town root: %w", townErr)
		}
		rigPath := filepath.Join(townRoot, formulaExportRig)
		if _, err := os.Stat(rigPath); os.IsNotExist(err) {
			return fmt.Errorf("rig '%s' not found at %s", formulaExportRig, rigPath)
		}
		destDir = filepath.Join(rigPath, ".beads", "formulas")
	} else {
		// Export to town-level directory (default)
		if townErr != nil {
			return fmt.Errorf("cannot find town root: %w", townErr)
		}
		destDir = filepath.Join(townRoot, ".beads", "formulas")
	}

	// Ensure directory exists
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("creating formulas directory: %w", err)
	}

	// Normalize filename
	filename := formulaName
	if !strings.HasSuffix(filename, ".formula.toml") && !strings.HasSuffix(filename, ".formula.json") {
		filename = filename + ".formula.toml"
	}
	destPath := filepath.Join(destDir, filename)

	// Check if file already exists
	if _, err := os.Stat(destPath); err == nil {
		return fmt.Errorf("formula already exists at %s\nTo re-export, delete the existing file first", destPath)
	}

	// Write the formula
	if err := os.WriteFile(destPath, content, 0644); err != nil {
		return fmt.Errorf("writing formula: %w", err)
	}

	// Display result
	level := "town"
	if formulaExportRig != "" {
		level = fmt.Sprintf("rig:%s", formulaExportRig)
	}
	fmt.Printf("%s Exported built-in formula: %s\n", style.Bold.Render("✓"), formulaName)
	fmt.Printf("  Level:    %s\n", level)
	fmt.Printf("  Path:     %s\n", destPath)
	fmt.Printf("\nThis formula will now override the built-in version.\n")
	fmt.Printf("Edit it to customize: %s\n", destPath)
	fmt.Printf("To revert: delete the file (built-in will be used again)\n")

	return nil
}

// runFormulaValidate validates a formula file for correct syntax and structure
func runFormulaValidate(cmd *cobra.Command, args []string) error {
	formulaPath := args[0]

	// Check file exists
	if _, err := os.Stat(formulaPath); os.IsNotExist(err) {
		return fmt.Errorf("file not found: %s", formulaPath)
	}

	type validationResult struct {
		Path    string   `json:"path"`
		Valid   bool     `json:"valid"`
		Name    string   `json:"name,omitempty"`
		Type    string   `json:"type,omitempty"`
		Version int      `json:"version,omitempty"`
		Errors  []string `json:"errors,omitempty"`
	}

	result := validationResult{
		Path:  formulaPath,
		Valid: true,
	}

	// Step 1: Parse the formula
	f, parseErr := formula.ParseFile(formulaPath)
	if parseErr != nil {
		result.Valid = false
		result.Errors = append(result.Errors, fmt.Sprintf("parse error: %v", parseErr))

		if formulaValidateJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(result)
		}

		fmt.Printf("%s %s\n", style.Bold.Render("✗"), formulaPath)
		fmt.Printf("  Parse error: %v\n", parseErr)
		return fmt.Errorf("formula validation failed")
	}

	result.Name = f.Name
	result.Type = string(f.Type)
	result.Version = f.Version

	// Step 2: Validate structure
	if validateErr := f.Validate(); validateErr != nil {
		result.Valid = false
		result.Errors = append(result.Errors, fmt.Sprintf("validation error: %v", validateErr))
	}

	if formulaValidateJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}

	// Human-readable output
	if result.Valid {
		fmt.Printf("%s %s\n", style.Bold.Render("✓"), formulaPath)
		fmt.Printf("  Name:    %s\n", result.Name)
		fmt.Printf("  Type:    %s\n", result.Type)
		if result.Version > 0 {
			fmt.Printf("  Version: %d\n", result.Version)
		}
		fmt.Println("  Status:  valid")
		return nil
	}

	fmt.Printf("%s %s\n", style.Bold.Render("✗"), formulaPath)
	for _, e := range result.Errors {
		fmt.Printf("  %s\n", e)
	}
	return fmt.Errorf("formula validation failed")
}

// promptYesNo asks the user a yes/no question
func promptYesNo(question string) bool {
	fmt.Printf("%s [y/N]: ", question)
	reader := bufio.NewReader(os.Stdin)
	answer, _ := reader.ReadString('\n')
	answer = strings.TrimSpace(strings.ToLower(answer))
	return answer == "y" || answer == "yes"
}
