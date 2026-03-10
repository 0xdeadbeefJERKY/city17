# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Gas Town (`gt`) is a multi-agent orchestration system for Claude Code instances. It coordinates multiple AI agents working across git repositories using tmux sessions, persistent messaging, and git-backed state. Fork of [Gastown](https://github.com/steveyegge/gastown).

- **Language:** Go 1.25.6
- **Module:** `github.com/steveyegge/gastown`
- **Binary:** `gt`

## Build & Test Commands

```bash
make build                # Build gt binary (includes ldflags for version info)
make install              # Build + install to ~/.local/bin/gt + restart daemon
make test                 # go test ./...
make clean                # Remove built binary

# Skip freshness check against origin/main
SKIP_UPDATE_CHECK=1 make install

# Run a single package's tests
go test ./internal/polecat/...

# Run a specific test
go test ./internal/polecat/... -run TestStartSession

# Lint (must match CI)
golangci-lint run --timeout=5m

# CI also runs with race detector
go test -race -short ./...

# Integration tests (require Dolt + bd)
go test -tags=integration -timeout=15m ./internal/cmd/...

# E2E tests (Docker-based)
make test-e2e-container
```

Do **not** use `go install` — always use `make install` which places the binary at `~/.local/bin/gt`. `make install` also auto-restarts the daemon so it picks up the new binary.

On macOS, the build auto-detects Homebrew's icu4c for CGo flags. If builds fail with ICU errors, ensure `brew install icu4c`.

## Architecture

### Entry Point

`cmd/gt/main.go` → `internal/cmd/root.go` (Cobra CLI framework)

### Agent Roles

Five autonomous roles, each with a manager in `internal/<role>/manager.go`:

| Role | Level | Session Name | Purpose |
|------|-------|-------------|---------|
| **Mayor** | Town | `hq-mayor` | AI coordinator, spawns agents, creates convoys |
| **Polecat** | Rig | `<rig>-polecat-<name>` | Worker agent, executes formula-driven workflows |
| **Witness** | Rig | `<rig>-witness` | Monitors workers, nudges slow agents, escalates |
| **Deacon** | Town | `hq-deacon` | Patrol cycle watchdog, health checks every 1-5 min |
| **Refinery** | Town | `hq-refinery` | Merge queue gatekeeper with bisection algorithm |

Additional roles: **Crew** (human workspace), **Dog** (maintenance).

### Key Subsystems

- **Sessions** (`internal/session/lifecycle.go`): Unified tmux session startup via `session.StartSession()`
- **Config** (`internal/config/types.go`): Three-tier hierarchy — TownSettings (global) → MayorConfig (town) → RigSettings (per-project)
- **Agent Presets** (`internal/config/agents.go`): Registry of supported runtimes (claude, gemini, codex, cursor, etc.)
- **Beads** (`internal/beads/`): Git-backed issue tracking. Bead IDs use `prefix-5chars` format (e.g., `gt-abc12`)
- **Mail** (`internal/mail/`): Persistent messaging between agents via Dolt commits
- **Hooks** (`internal/hooks/`): Manages `.claude/settings.json` for agent sessions
- **Formulas** (`internal/formula/`): TOML-based workflow definitions with DAG execution
- **Convoys** (`internal/convoy/`): Work tracking units bundling multiple beads
- **Templates** (`templates/`): Role context injected into agent sessions (polecat ~3000 tokens, witness ~2100 tokens)
- **TUI** (`internal/tui/`): Terminal UI using Charmbracelet (bubbletea/lipgloss)

### Transport vs. Cognition

Go code handles **transport** only: tmux, mail delivery, hooks, nudges, file transport, observability primitives. All reasoning and decision-making lives in AI agents via molecule formulas and role templates.

Before adding Go code, ask: *"Am I adding transport or cognition?"* If cognition, it should be a molecule step or formula instruction instead. Don't hardcode thresholds or heuristics in Go — expose data and let agents reason. See CONTRIBUTING.md for ZFC and Bitter Lesson Alignment principles.

## Code Conventions

- Standard Go conventions (`gofmt`, `go vet`)
- Linters: errcheck, gosec, misspell, unconvert, unparam (see `.golangci.yml`)
- Error wrapping: `fmt.Errorf("context: %w", err)` with package-level sentinel errors
- Subprocess execution: use `internal/util/` helpers (`ExecWithOutput`, `ExecRun`) — never shell-interpolated strings
- Terminal output styling via `internal/style/` (Lipgloss); stderr for warnings, stdout for data
- Commit messages: present tense, first line under 72 chars, reference bead IDs when applicable
- Branch naming: `fix/*`, `feat/*`, `refactor/*`, `docs/*` — never PR from `main`
