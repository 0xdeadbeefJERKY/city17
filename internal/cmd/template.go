package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steveyegge/gastown/internal/style"
	"github.com/steveyegge/gastown/internal/templates"
	"github.com/steveyegge/gastown/internal/workspace"
)

// Template command flags
var (
	templateListJSON  bool
	templateExportRig string
	templateDiffJSON  bool
)

var templateCmd = &cobra.Command{
	Use:     "template",
	Aliases: []string{"templates"},
	GroupID: GroupWork,
	Short:   "Manage role templates",
	RunE:    requireSubcommand,
	Long: `Manage role templates - agent context injected during priming.

Role templates define the instructions and context each agent role receives
when a session starts. They are Go text/template files (.md.tmpl) with access
to template variables like {{.RigName}}, {{.TownName}}, {{.Polecat}}, etc.

Commands:
  list      List available templates from all search paths
  export    Export a built-in template for editing
  diff      Show differences between custom and built-in template

Template resolution order (highest priority first):
  1. {rig}/templates/roles/   (rig-specific overrides)
  2. {town}/templates/roles/  (town-level overrides)
  3. Built-in templates       (compiled defaults)

Template variables available:
  {{.Role}}          Role name (mayor, polecat, witness, etc.)
  {{.RigName}}       Rig name (e.g., "greenplace")
  {{.TownRoot}}      Town root path
  {{.TownName}}      Town identifier for session names
  {{.WorkDir}}       Current working directory
  {{.DefaultBranch}} Default branch (e.g., "main")
  {{.Polecat}}       Polecat name (for polecat/crew roles)
  {{.MayorSession}}  Mayor session name
  {{.DeaconSession}} Deacon session name
  {{ cmd }}          CLI command name (default: "gt")

Examples:
  gt template list                          # List all templates with source
  gt template export polecat                # Export polecat template to town
  gt template export witness --rig=gastown  # Export to rig-specific dir
  gt template diff polecat                  # Diff custom vs built-in`,
}

var templateListCmd = &cobra.Command{
	Use:   "list",
	Short: "List available role templates with source location",
	Long: `List available role templates from all search paths with source indicators.

Source indicators:
  [rig]      Rig-specific override ({rig}/templates/roles/)
  [town]     Town-level override ({town}/templates/roles/)
  [built-in] Compiled default template

Examples:
  gt template list            # List all templates with source
  gt template list --json     # JSON output`,
	RunE: runTemplateList,
}

var templateExportCmd = &cobra.Command{
	Use:   "export <role>",
	Short: "Export a built-in role template for editing",
	Long: `Export a built-in (compiled) role template to a local directory for editing.

By default, exports to the town-level templates directory ({town}/templates/roles/).
Use --rig to export to a rig-specific directory for per-rig customization.

The exported template will take precedence over the built-in version during
priming (gt prime).

Available roles: mayor, witness, refinery, polecat, crew, deacon, boot, dog

Examples:
  gt template export polecat                # Export to town templates
  gt template export polecat --rig=gastown  # Export to rig templates`,
	Args: cobra.ExactArgs(1),
	RunE: runTemplateExport,
}

var templateDiffCmd = &cobra.Command{
	Use:   "diff <role>",
	Short: "Show differences between custom and built-in template",
	Long: `Show the differences between a custom (rig or town) role template
and the corresponding built-in template.

If no custom template exists, reports that the built-in is in use.

Examples:
  gt template diff polecat          # Diff custom vs built-in
  gt template diff witness --json   # JSON output with paths`,
	Args: cobra.ExactArgs(1),
	RunE: runTemplateDiff,
}

func init() {
	templateListCmd.Flags().BoolVar(&templateListJSON, "json", false, "Output as JSON")
	templateExportCmd.Flags().StringVar(&templateExportRig, "rig", "", "Export to rig-specific templates directory")
	templateDiffCmd.Flags().BoolVar(&templateDiffJSON, "json", false, "Output as JSON")

	templateCmd.AddCommand(templateListCmd)
	templateCmd.AddCommand(templateExportCmd)
	templateCmd.AddCommand(templateDiffCmd)

	rootCmd.AddCommand(templateCmd)
}

// templateListEntry represents a template with its source information
type templateListEntry struct {
	Name      string `json:"name"`
	Source    string `json:"source"`              // "rig", "town", "built-in"
	Path      string `json:"path"`               // file path (or "(embedded)" for built-in)
	Overrides string `json:"overrides,omitempty"` // what it overrides (e.g., "built-in")
}

func runTemplateList(cmd *cobra.Command, args []string) error {
	seen := make(map[string]*templateListEntry)
	var entries []*templateListEntry

	builtInNames := make(map[string]bool)
	townRoot, townErr := workspace.FindFromCwd()

	// 1. Rig-level templates
	if townErr == nil && townRoot != "" {
		rigName, r, rigErr := findCurrentRig(townRoot)
		if rigErr == nil && rigName != "" && r != nil {
			scanTemplatesDir(filepath.Join(r.Path, "templates", "roles"), "rig", seen, &entries)
		}
	}

	// 2. Town-level templates
	if townErr == nil && townRoot != "" {
		scanTemplatesDir(filepath.Join(townRoot, "templates", "roles"), "town", seen, &entries)
	}

	// 3. Built-in (embedded) templates
	embedded, err := templates.ListEmbeddedRoleTemplates()
	if err == nil {
		for filename := range embedded {
			roleName := strings.TrimSuffix(filename, ".md.tmpl")
			builtInNames[roleName] = true

			if _, ok := seen[roleName]; !ok {
				entry := &templateListEntry{
					Name:   roleName,
					Source: "built-in",
					Path:   "(embedded)",
				}
				seen[roleName] = entry
				entries = append(entries, entry)
			}
		}
	}

	// Mark overrides
	for _, e := range entries {
		if e.Source != "built-in" && builtInNames[e.Name] {
			e.Overrides = "built-in"
		}
	}

	if templateListJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}

	if len(entries) == 0 {
		fmt.Println("No role templates found.")
		return nil
	}

	// Sort by name
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	fmt.Printf("%s\n\n", style.Bold.Render("Available Role Templates"))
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

		overridePart := ""
		if e.Overrides != "" {
			overridePart = fmt.Sprintf(" %s", style.Dim.Render("overrides "+e.Overrides))
		}

		fmt.Printf("  %-12s %s%s\n", sourceTag, e.Name, overridePart)
	}
	fmt.Printf("\n  %s templates found\n", style.Dim.Render(fmt.Sprintf("%d", len(entries))))
	return nil
}

// scanTemplatesDir scans a directory for role template files
func scanTemplatesDir(dir string, source string, seen map[string]*templateListEntry, entries *[]*templateListEntry) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if !strings.HasSuffix(name, ".md.tmpl") {
			continue
		}
		roleName := strings.TrimSuffix(name, ".md.tmpl")
		if _, ok := seen[roleName]; ok {
			continue // Already seen at higher-priority level
		}
		entry := &templateListEntry{
			Name:   roleName,
			Source: source,
			Path:   filepath.Join(dir, name),
		}
		seen[roleName] = entry
		*entries = append(*entries, entry)
	}
}

func runTemplateExport(cmd *cobra.Command, args []string) error {
	roleName := args[0]

	// Get the embedded template content
	content, err := templates.GetEmbeddedRoleTemplateContent(roleName)
	if err != nil {
		return fmt.Errorf("'%s' is not a built-in role template: %w", roleName, err)
	}

	// Determine destination directory
	townRoot, townErr := workspace.FindFromCwd()
	if townErr != nil {
		return fmt.Errorf("cannot find town root: %w", townErr)
	}

	var destDir string
	if templateExportRig != "" {
		rigPath := filepath.Join(townRoot, templateExportRig)
		if _, err := os.Stat(rigPath); os.IsNotExist(err) {
			return fmt.Errorf("rig '%s' not found at %s", templateExportRig, rigPath)
		}
		destDir = filepath.Join(rigPath, "templates", "roles")
	} else {
		destDir = filepath.Join(townRoot, "templates", "roles")
	}

	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("creating templates directory: %w", err)
	}

	filename := roleName + ".md.tmpl"
	destPath := filepath.Join(destDir, filename)

	if _, err := os.Stat(destPath); err == nil {
		return fmt.Errorf("template already exists at %s\nTo re-export, delete the existing file first", destPath)
	}

	if err := os.WriteFile(destPath, content, 0644); err != nil {
		return fmt.Errorf("writing template: %w", err)
	}

	level := "town"
	if templateExportRig != "" {
		level = fmt.Sprintf("rig:%s", templateExportRig)
	}
	fmt.Printf("%s Exported built-in template: %s\n", style.Bold.Render("✓"), roleName)
	fmt.Printf("  Level:    %s\n", level)
	fmt.Printf("  Path:     %s\n", destPath)
	fmt.Printf("\nThis template will now override the built-in version during priming.\n")
	fmt.Printf("Edit it to customize: %s\n", destPath)
	fmt.Printf("To revert: delete the file (built-in will be used again)\n")
	fmt.Printf("\nAvailable template variables: {{.Role}}, {{.RigName}}, {{.TownRoot}},\n")
	fmt.Printf("  {{.TownName}}, {{.WorkDir}}, {{.DefaultBranch}}, {{.Polecat}},\n")
	fmt.Printf("  {{.MayorSession}}, {{.DeaconSession}}, {{ cmd }}\n")

	return nil
}

func runTemplateDiff(cmd *cobra.Command, args []string) error {
	roleName := args[0]

	// Get built-in content
	builtInContent, err := templates.GetEmbeddedRoleTemplateContent(roleName)
	if err != nil {
		return fmt.Errorf("'%s' is not a built-in role template: %w", roleName, err)
	}

	// Find custom template
	townRoot, townErr := workspace.FindFromCwd()
	if townErr != nil {
		return fmt.Errorf("cannot find town root: %w", townErr)
	}

	templateFile := roleName + ".md.tmpl"
	var customPath string
	var customSource string

	// Check rig-level first
	rigName, r, rigErr := findCurrentRig(townRoot)
	if rigErr == nil && rigName != "" && r != nil {
		rigPath := filepath.Join(r.Path, "templates", "roles", templateFile)
		if _, err := os.Stat(rigPath); err == nil {
			customPath = rigPath
			customSource = "rig"
		}
	}

	// Then town-level
	if customPath == "" {
		townPath := filepath.Join(townRoot, "templates", "roles", templateFile)
		if _, err := os.Stat(townPath); err == nil {
			customPath = townPath
			customSource = "town"
		}
	}

	type diffResult struct {
		Role        string `json:"role"`
		CustomPath  string `json:"custom_path,omitempty"`
		CustomSource string `json:"custom_source,omitempty"`
		BuiltInHash string `json:"built_in_hash"`
		CustomHash  string `json:"custom_hash,omitempty"`
		Identical   bool   `json:"identical"`
		UsingBuiltIn bool  `json:"using_built_in"`
	}

	builtInHash := sha256.Sum256(builtInContent)
	result := diffResult{
		Role:        roleName,
		BuiltInHash: hex.EncodeToString(builtInHash[:]),
	}

	if customPath == "" {
		result.UsingBuiltIn = true
		if templateDiffJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(result)
		}
		fmt.Printf("Template '%s': using built-in (no custom override found)\n", roleName)
		fmt.Printf("\nTo customize, export it: gt template export %s\n", roleName)
		return nil
	}

	customContent, err := os.ReadFile(customPath)
	if err != nil {
		return fmt.Errorf("reading custom template: %w", err)
	}

	customHash := sha256.Sum256(customContent)
	result.CustomPath = customPath
	result.CustomSource = customSource
	result.CustomHash = hex.EncodeToString(customHash[:])
	result.Identical = result.BuiltInHash == result.CustomHash

	if templateDiffJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}

	fmt.Printf("Template '%s':\n", roleName)
	fmt.Printf("  Source:   %s (%s)\n", customSource, customPath)
	fmt.Printf("  Built-in: %s\n", result.BuiltInHash[:12]+"...")
	fmt.Printf("  Custom:   %s\n", result.CustomHash[:12]+"...")

	if result.Identical {
		fmt.Printf("\n  %s Templates are identical (no modifications)\n", style.Dim.Render("="))
	} else {
		fmt.Printf("\n  %s Templates differ\n", style.Bold.Render("≠"))
		fmt.Printf("  Built-in: %d bytes\n", len(builtInContent))
		fmt.Printf("  Custom:   %d bytes\n", len(customContent))
		fmt.Printf("\n  To view full diff, compare the files manually.\n")
		fmt.Printf("  To revert: delete %s\n", customPath)
	}

	return nil
}
