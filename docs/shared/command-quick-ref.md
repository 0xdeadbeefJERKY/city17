# Command Quick-Reference (All Agents)

## Communication

| Command | Purpose | Notes |
|---------|---------|-------|
| `gt nudge <target> "msg"` | Send ephemeral message | Free, no Dolt commit |
| `gt mail send <addr> -s "Subj" -m "Body"` | Send persistent mail | Creates Dolt commit |
| `gt mail send <addr> -s "Subj" --stdin` | Send multi-line mail | Use heredoc for body |
| `gt mail inbox` | Check your inbox | |
| `gt mail read <id>` | Read a specific message | |
| `gt escalate "desc" -s HIGH` | Escalate a blocker | Preferred over mail |

## Session Management

| Command | Purpose | Notes |
|---------|---------|-------|
| `gt prime` | Load full context | Run after compaction/clear/new session |
| `gt hook` | Check your hooked work | Primary work source |
| `gt handoff -s "Subj" -m "Body"` | Cycle to fresh session | Preserves hook and mol |
| `gt done` | Signal work complete | Polecats only -- pushes branch, submits MR |

## Beads (Issue Tracking)

| Command | Purpose | Notes |
|---------|---------|-------|
| `bd show <id>` | View issue details | Prefix-based routing |
| `bd create "title"` | File new issue | Use `--rig` for cross-rig |
| `bd close <id>` | Close issue | |
| `bd list --status=in_progress` | List active work | |
| `bd update <id> --notes "..."` | Persist findings | Session survival |

## Rig Lifecycle

| Command | Purpose | Notes |
|---------|---------|-------|
| `gt rig park/unpark <rig>` | Temporary pause | Daemon skips parked rigs |
| `gt rig dock/undock <rig>` | Persistent disable | Survives daemon restarts |
| `gt rig stop/start <rig>` | Immediate stop/start | Witness + refinery |
| `gt rig restart/reboot <rig>` | Stop then start | |

## Common Mistakes

| Want to... | Correct | Wrong |
|------------|---------|-------|
| Message another agent | `gt nudge <target> "msg"` | ~~tmux send-keys~~ (unreliable) |
| Create issues | `bd create "title"` | ~~gt issue create~~ (not a command) |
| Signal work complete | `gt done` | ~~bd close <root-issue>~~ (Refinery closes it) |
| Kill stuck polecat | `gt polecat nuke <rig>/<name>` | ~~gt polecat kill~~ (not a command) |
