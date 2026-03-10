package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoleTypeFor(t *testing.T) {
	tests := []struct {
		role   string
		expect RoleType
	}{
		{"polecat", Autonomous},
		{"witness", Autonomous},
		{"refinery", Autonomous},
		{"deacon", Autonomous},
		{"boot", Autonomous},
		{"mayor", Interactive},
		{"crew", Interactive},
		{"unknown", Interactive},
		{"", Interactive},
	}
	for _, tt := range tests {
		t.Run(tt.role, func(t *testing.T) {
			got := RoleTypeFor(tt.role)
			if got != tt.expect {
				t.Errorf("RoleTypeFor(%q) = %q, want %q", tt.role, got, tt.expect)
			}
		})
	}
}

func TestEnsureSettingsAt_CreatesFile(t *testing.T) {
	dir := t.TempDir()

	err := EnsureSettingsAt(dir, Interactive, ".claude", "settings.json")
	if err != nil {
		t.Fatalf("EnsureSettingsAt failed: %v", err)
	}

	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	info, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatalf("settings file not created: %v", err)
	}
	if info.Size() == 0 {
		t.Error("settings file is empty")
	}
}

func TestEnsureSettingsAt_DoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	claudeDir := filepath.Join(dir, ".claude")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}

	err := EnsureSettingsAt(dir, Interactive, ".claude", "settings.json")
	if err != nil {
		t.Fatalf("EnsureSettingsAt failed: %v", err)
	}

	content, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "custom" {
		t.Errorf("settings file was overwritten; got %q, want %q", string(content), "custom")
	}
}

func TestEnsureSettingsAt_Autonomous(t *testing.T) {
	dir := t.TempDir()

	err := EnsureSettingsAt(dir, Autonomous, ".claude", "settings.json")
	if err != nil {
		t.Fatalf("EnsureSettingsAt failed: %v", err)
	}

	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	content, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("failed to read settings: %v", err)
	}
	if len(content) == 0 {
		t.Error("autonomous settings file is empty")
	}

	// Autonomous settings must have mail injection in SessionStart
	s := string(content)
	if !strings.Contains(s, "gt mail check --inject") {
		t.Error("autonomous settings missing 'gt mail check --inject' in SessionStart hook")
	}

	// Verify mail injection is in SessionStart, not just anywhere
	if !strings.Contains(s, "gt prime --hook && gt mail check --inject") {
		t.Error("autonomous SessionStart hook should have 'gt prime --hook && gt mail check --inject'")
	}
}

func TestEnsureSettingsAt_Interactive_NoMailInSessionStart(t *testing.T) {
	dir := t.TempDir()

	err := EnsureSettingsAt(dir, Interactive, ".claude", "settings.json")
	if err != nil {
		t.Fatalf("EnsureSettingsAt failed: %v", err)
	}

	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	content, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("failed to read settings: %v", err)
	}

	// Interactive settings should NOT have mail injection in SessionStart
	// (mail is handled via UserPromptSubmit instead)
	s := string(content)
	if strings.Contains(s, "gt prime --hook && gt mail check --inject") {
		t.Error("interactive SessionStart hook should NOT have mail injection appended")
	}

	// But should still have gt prime --hook in SessionStart
	if !strings.Contains(s, "gt prime --hook") {
		t.Error("interactive settings missing 'gt prime --hook' in SessionStart hook")
	}

	// And should have mail check in UserPromptSubmit
	if !strings.Contains(s, "gt mail check --inject") {
		t.Error("interactive settings missing 'gt mail check --inject' in UserPromptSubmit hook")
	}
}

func TestEnsureSettingsAt_CustomDir(t *testing.T) {
	dir := t.TempDir()

	err := EnsureSettingsAt(dir, Interactive, "my-settings", "config.json")
	if err != nil {
		t.Fatalf("EnsureSettingsAt failed: %v", err)
	}

	settingsPath := filepath.Join(dir, "my-settings", "config.json")
	if _, err := os.Stat(settingsPath); err != nil {
		t.Fatalf("settings file not created at custom path: %v", err)
	}
}

func TestEnsureSettings(t *testing.T) {
	dir := t.TempDir()

	err := EnsureSettings(dir, Interactive)
	if err != nil {
		t.Fatalf("EnsureSettings failed: %v", err)
	}

	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	if _, err := os.Stat(settingsPath); err != nil {
		t.Fatalf("settings file not created: %v", err)
	}
}

func TestEnsureSettingsForRole(t *testing.T) {
	dir := t.TempDir()

	err := EnsureSettingsForRole(dir, "polecat")
	if err != nil {
		t.Fatalf("EnsureSettingsForRole failed: %v", err)
	}

	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	if _, err := os.Stat(settingsPath); err != nil {
		t.Fatalf("settings file not created: %v", err)
	}
}

func TestApplyAutonomousOverlay(t *testing.T) {
	// Read the base template directly
	base, err := configFS.ReadFile("config/settings-base.json")
	if err != nil {
		t.Fatalf("failed to read base template: %v", err)
	}

	result, err := applyAutonomousOverlay(base)
	if err != nil {
		t.Fatalf("applyAutonomousOverlay failed: %v", err)
	}

	s := string(result)

	// Should have mail injection appended to SessionStart
	if !strings.Contains(s, "gt prime --hook && gt mail check --inject") {
		t.Error("overlay should append mail injection to SessionStart hook")
	}

	// Should still have all other hooks
	for _, expected := range []string{
		"gt tap guard pr-workflow",
		"gt costs record",
		"PreCompact",
		"UserPromptSubmit",
	} {
		if !strings.Contains(s, expected) {
			t.Errorf("overlay result missing expected content: %s", expected)
		}
	}
}

func TestApplyAutonomousOverlay_Idempotent(t *testing.T) {
	base, err := configFS.ReadFile("config/settings-base.json")
	if err != nil {
		t.Fatalf("failed to read base template: %v", err)
	}

	// Apply overlay twice
	result1, err := applyAutonomousOverlay(base)
	if err != nil {
		t.Fatalf("first applyAutonomousOverlay failed: %v", err)
	}

	result2, err := applyAutonomousOverlay(result1)
	if err != nil {
		t.Fatalf("second applyAutonomousOverlay failed: %v", err)
	}

	// Should only have one instance of mail injection
	count := strings.Count(string(result2), "gt mail check --inject")
	// UserPromptSubmit also has it, so expect exactly 2 (SessionStart + UserPromptSubmit)
	if count != 2 {
		t.Errorf("expected 2 occurrences of 'gt mail check --inject' (SessionStart + UserPromptSubmit), got %d", count)
	}
}
