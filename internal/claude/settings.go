// Package claude provides Claude Code configuration management.
//
// Settings are generated from a single base template (settings-base.json)
// with a programmatic overlay for autonomous roles. Autonomous roles
// (polecat, witness, refinery, deacon, boot) get mail injection appended
// to the SessionStart hook because they operate without user prompting.
// Interactive roles (mayor, crew) use the base template as-is, relying on
// UserPromptSubmit for mail injection.
package claude

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/steveyegge/gastown/internal/constants"
)

//go:embed config/settings-base.json
var configFS embed.FS

// RoleType indicates whether a role is autonomous or interactive.
type RoleType string

const (
	// Autonomous roles (polecat, witness, refinery) need mail in SessionStart
	// because they may be triggered externally without user input.
	Autonomous RoleType = "autonomous"

	// Interactive roles (mayor, crew) wait for user input, so UserPromptSubmit
	// handles mail injection.
	Interactive RoleType = "interactive"
)

// mailInjectSuffix is appended to the SessionStart hook command for autonomous roles.
const mailInjectSuffix = " && gt mail check --inject"

// RoleTypeFor returns the RoleType for a given role name.
func RoleTypeFor(role string) RoleType {
	switch role {
	case constants.RolePolecat, constants.RoleWitness, constants.RoleRefinery, constants.RoleDeacon, "boot":
		return Autonomous
	default:
		return Interactive
	}
}

// EnsureSettings ensures .claude/settings.json exists in the given directory.
// Settings are installed in a gastown-managed parent directory and passed to
// Claude Code via --settings flag, keeping customer repos untouched.
func EnsureSettings(workDir string, roleType RoleType) error {
	return EnsureSettingsAt(workDir, roleType, ".claude", "settings.json")
}

// EnsureSettingsAt ensures a settings file exists at a custom directory/file.
// If the file doesn't exist, it generates settings from the base template,
// applying the autonomous overlay (mail injection in SessionStart) when needed.
// If the file already exists, it's left unchanged.
func EnsureSettingsAt(workDir string, roleType RoleType, settingsDir, settingsFile string) error {
	claudeDir := filepath.Join(workDir, settingsDir)
	settingsPath := filepath.Join(claudeDir, settingsFile)

	// If settings already exist, don't overwrite
	if _, err := os.Stat(settingsPath); err == nil {
		return nil
	}

	// Create settings directory if needed
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		return fmt.Errorf("creating settings directory: %w", err)
	}

	// Read base template
	content, err := configFS.ReadFile("config/settings-base.json")
	if err != nil {
		return fmt.Errorf("reading base settings template: %w", err)
	}

	// Apply autonomous overlay: append mail injection to SessionStart hook
	if roleType == Autonomous {
		content, err = applyAutonomousOverlay(content)
		if err != nil {
			return fmt.Errorf("applying autonomous overlay: %w", err)
		}
	}

	// Write settings file
	if err := os.WriteFile(settingsPath, content, 0600); err != nil {
		return fmt.Errorf("writing settings: %w", err)
	}

	return nil
}

// applyAutonomousOverlay modifies the base settings JSON to append
// mail injection to the SessionStart hook command for autonomous roles.
func applyAutonomousOverlay(base []byte) ([]byte, error) {
	var settings map[string]any
	if err := json.Unmarshal(base, &settings); err != nil {
		return nil, fmt.Errorf("parsing base settings: %w", err)
	}

	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("hooks not found in base settings")
	}

	sessionStart, ok := hooks["SessionStart"].([]any)
	if !ok || len(sessionStart) == 0 {
		return nil, fmt.Errorf("SessionStart hook not found in base settings")
	}

	// Append mail injection to the first SessionStart hook's command
	entry, ok := sessionStart[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid SessionStart hook entry")
	}

	innerHooks, ok := entry["hooks"].([]any)
	if !ok || len(innerHooks) == 0 {
		return nil, fmt.Errorf("invalid SessionStart hook structure")
	}

	hook, ok := innerHooks[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid SessionStart hook command entry")
	}

	cmd, ok := hook["command"].(string)
	if !ok {
		return nil, fmt.Errorf("SessionStart hook command is not a string")
	}

	// Only append if not already present
	if !strings.Contains(cmd, "gt mail check --inject") {
		hook["command"] = cmd + mailInjectSuffix
	}

	return json.MarshalIndent(settings, "", "  ")
}

// EnsureSettingsForRole is a convenience function that combines RoleTypeFor and EnsureSettings.
func EnsureSettingsForRole(workDir, role string) error {
	return EnsureSettings(workDir, RoleTypeFor(role))
}

// EnsureSettingsForRoleAt is a convenience function that combines RoleTypeFor and EnsureSettingsAt.
func EnsureSettingsForRoleAt(workDir, role, settingsDir, settingsFile string) error {
	return EnsureSettingsAt(workDir, RoleTypeFor(role), settingsDir, settingsFile)
}
