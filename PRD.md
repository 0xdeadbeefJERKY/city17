# City17: Gastown Evolution PRD

## Executive Summary

City17 is a fork of Steve Yegge's [Gastown](https://github.com/steveyegge/gastown) — a multi-agent orchestration system that coordinates Claude Code instances via tmux sessions, a git-backed issue tracker (beads/Dolt), and a mail-based inter-agent communication protocol. The system manages autonomous worker agents ("polecats"), a merge queue processor ("refinery"), monitoring agents ("witness", "deacon"), and a coordinator ("mayor").

This PRD defines a prioritized roadmap to evolve City17 across four axes:
1. **Cost Efficiency** — reduce API credit burn (the most urgent concern)
2. **Observability** — real-time visibility into spend, throughput, and agent health
3. **User Control & Customization** — give operators fine-grained knobs
4. **Architectural Efficiency** — reduce systemic waste in the orchestration layer

---

## Current State Analysis

### How Credits Are Consumed

City17 does **not** make direct Anthropic API calls. All LLM interaction is delegated to Claude Code instances running in tmux panes. The Go CLI (`gt`) manages lifecycle, context injection, and coordination. Credits are consumed indirectly through:

| Vector | Mechanism | Frequency | Relative Cost |
|--------|-----------|-----------|--------------|
| **Role template injection** | `gt prime` injects 2,100–3,000 tokens of role instructions per session start | Every session start, handoff, compaction | HIGH |
| **Patrol cycles** | Deacon, Witness, Refinery run continuous patrol molecules with 10–28 steps each | Every 1–5 minutes (backoff) | HIGH |
| **Polecat work sessions** | Full 7-step molecule per work item (load→branch→implement→review→build→commit→submit) | Per issue | MEDIUM |
| **Handoff/compaction** | Context window fills → `gt handoff --cycle` → fresh session with full re-prime | Per context window fill | MEDIUM |
| **Refinery gate runs** | Quality gates on merge batches; O(log N) bisection on failure | Per merge batch | MEDIUM |
| **Mail injection** | `gt mail check --inject` on every UserPromptSubmit (autonomous roles) | Every agent turn | LOW |
| **Beads/Dolt operations** | Database queries for state, hooks, agent beads (not LLM calls but add latency) | Continuous | NEGLIGIBLE |

### Current Cost Controls

| Control | Status | Notes |
|---------|--------|-------|
| Cost tiers (standard/economy/budget) | Exists | Maps roles to model tiers. Budget uses haiku for patrols, sonnet for workers |
| Per-session cost recording | Exists | `gt costs record` on Stop hook → `~/.gt/costs.jsonl` |
| Daily cost digests | Exists | `gt costs digest` aggregates into beads |
| Quota rotation | Exists | Swaps keychain tokens when rate-limited |
| Spending limits | **Missing** | No hard caps on daily/weekly/per-rig spend |
| Real-time cost dashboard | **Missing** | Costs only visible post-hoc via `gt costs` |
| Per-task cost attribution | **Partial** | work_item field in cost entries, but no aggregation by convoy/epic |
| Model pricing table | Hardcoded | `costs.go:222-238` — not user-configurable |

### Current Observability

| Capability | Status | Notes |
|------------|--------|-------|
| Activity feed TUI | Exists | `gt feed` with vim-like navigation, multi-source events |
| Problems view | Exists | `gt feed -p` detects stuck agents (GUPP violations) |
| Web dashboard | Exists | `gt dashboard` with htmx auto-refresh |
| OpenTelemetry | Exists (opt-in) | `GT_OTEL_METRICS_URL` / `GT_OTEL_LOGS_URL` env vars |
| Agent state tracking | Exists | Working/Idle/Stalled/Zombie states via beads |
| Respawn circuit breaker | Exists | `DefaultMaxBeadRespawns = 3` prevents spawn storms |
| Token-level analytics | **Missing** | No breakdown of input/output/cache tokens per agent or task |
| Cost-per-convoy view | **Missing** | No aggregation of costs by work batch |
| Predictive cost alerts | **Missing** | No "on pace to spend $X today" warnings |
| Model usage breakdown | **Missing** | No visibility into which model each agent uses |

### Current Customization

| Capability | Status | Notes |
|------------|--------|-------|
| Custom agent presets | Exists | `gt config agent set` for custom runtimes |
| Per-role agent selection | Exists | `RoleAgents` map in settings |
| Operational thresholds | Exists | 50+ tunable timeouts in `settings/config.json` |
| Formula/molecule definitions | **Fixed** | TOML formulas versioned in codebase, not user-editable |
| Per-rig configuration | **Missing** | All rigs share town-level settings |
| Quality gate customization | **Partial** | setup/typecheck/test/lint/build commands configurable per formula, not per rig |
| Scheduling policies | **Partial** | `scheduler.max_polecats` exists but no sophisticated policies |
| Template customization | **Missing** | Role templates are baked into the binary |

---

## Proposed Changes — Prioritized

### P0: Cost Guardrails (Critical — prevents runaway billing)

#### P0.1: Spending Limits and Kill Switch ✅ COMPLETED

**Problem**: There is no mechanism to cap spending. A misconfigured patrol loop or spawn storm can burn through credits unbounded.

**Solution**: Add hierarchical spending limits with automatic enforcement.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. Add to `TownSettings` (settings/config.json):
```json
{
  "spending_limits": {
    "daily_limit_usd": 50.00,
    "weekly_limit_usd": 200.00,
    "per_rig_daily_limit_usd": 25.00,
    "per_convoy_limit_usd": 10.00,
    "warning_threshold_pct": 80,
    "action_on_limit": "pause_autonomous"
  }
}
```

2. Modify `gt costs record` (Stop hook) to check accumulated spend against limits:
   - On warning threshold: inject warning into mayor's mail
   - On limit breach: `action_on_limit` options:
     - `pause_autonomous` — kill all autonomous agents (polecats, witness, refinery, deacon), keep mayor/crew alive
     - `pause_all` — kill everything except mayor
     - `warn_only` — log + mail to mayor, don't stop agents
     - `kill_all` — full shutdown

3. Add `gt spending` command for real-time spend queries:
   - `gt spending` — today's total, breakdown by role/rig
   - `gt spending --remaining` — budget remaining before limits hit
   - `gt spending --forecast` — projected daily spend at current burn rate

4. Add `gt killswitch` command for emergency shutdowns:
   - `gt killswitch` — immediately kill all autonomous agents
   - `gt killswitch --all` — kill everything
   - `gt killswitch --thaw` — restart agents after limit increase

**Files to modify**:
- `internal/config/types.go` — add `SpendingLimits` struct
- `internal/cmd/costs.go` — add limit checking in `runCostsRecord()`
- New: `internal/cmd/spending.go` — spending queries
- New: `internal/cmd/killswitch.go` — emergency controls
- `internal/session/lifecycle.go` — check limits before spawning

**Effort**: Medium (2-3 days)

**Delivered**:
- `SpendingLimitsConfig` struct in `internal/config/types.go` with daily/weekly/per-rig/per-convoy limits, warning threshold, and action-on-limit
- `gt spending` command (`internal/cmd/spending.go`) with `--remaining`, `--forecast`, `--json` flags
- `gt killswitch` command (`internal/cmd/killswitch.go`) with `--all`, `--force`, `--thaw` flags
- Limit checking in `runCostsRecord()` via `checkAndEnforceSpendingLimits()` — automatically enforces limits on every session end
- Pre-spawn limit checking in `polecat_spawn.go:StartSession()` — blocks new polecat sessions when limits exceeded
- Helper functions: `CheckSpendingLimits()`, `CheckRigSpendingLimits()`, `GetTodaySpend()`, `GetWeeklySpend()`, `GetTodaySpendByRig()`

---

#### P0.2: Real-Time Cost Accumulator ✅ COMPLETED

**Problem**: Costs are only recorded at session end (Stop hook). A long-running session's spend is invisible until it terminates.

**Solution**: Periodic in-flight cost sampling.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. Add a `PreCompact` hook enhancement: alongside `gt prime --hook`, run `gt costs snapshot` which:
   - Reads the current session's transcript
   - Computes running cost
   - Writes to an in-memory or file-based accumulator (`~/.gt/costs-live.json`)
   - Checks against spending limits

2. Add `gt costs live` command:
   - Scans all active tmux sessions
   - For each, reads transcript and computes current spend
   - Displays real-time table:
     ```
     AGENT          RIG        MODEL       SESSION $   TODAY $
     polecat/Toast  gastown    sonnet-4    $0.42       $3.18
     witness        gastown    haiku-3.5   $0.08       $1.24
     refinery       gastown    sonnet-4    $0.15       $2.76
     deacon         —          haiku-3.5   $0.03       $0.89
     TOTAL                                 $0.68       $8.07
     ```

3. Feed integration: add cost column to `gt feed` agent tree panel

**Files modified**:
- `internal/cmd/costs.go` — add `live` and `snapshot` subcommands, `LiveCostEntry`/`LiveCostSnapshot` types, `collectLiveCosts()`, exported `ReadLiveCostSnapshot()`/`CollectLiveCosts()`
- `internal/tui/feed/model.go` — add `SessionName`/`SessionCost` fields to Agent, `loadLiveCosts()` reads `costs-live.json`
- `internal/tui/feed/view.go` — add cost display in `renderAgent()`
- `internal/web/api.go` — add `/api/costs/live` GET endpoint with `handleCostsLive()`

**Delivered**:
- `gt costs snapshot` command — writes atomic `costs-live.json` snapshot for hook integration
- `gt costs live` command — enhanced display with MODEL, SESSION $, TODAY $ columns, spending limit budget line, `--json` flag
- `LiveCostEntry`/`LiveCostSnapshot` types for structured cost data with model info
- `collectLiveCosts()` core function: scans tmux sessions, extracts cost+model from transcripts, queries today's logged spend
- `extractCostAndModelFromWorkDir()` — extends existing cost extraction to also return model name
- `shortenModelName()` — compact model display (e.g., "opus-4.5", "sonnet-4", "haiku-3.5")
- `ReadLiveCostSnapshot()`/`CollectLiveCosts()` exported for web API and feed TUI
- `/api/costs/live` GET endpoint in web dashboard
- Cost column in `gt feed` agent tree panel (reads `costs-live.json`, displays per-agent cost)

**Effort**: Medium (2-3 days)

---

#### P0.3: Configurable Model Pricing Table ✅ COMPLETED

**Problem**: Model pricing is hardcoded in `costs.go:222-238`. Users on different plans, using custom models, or after Anthropic price changes must modify source code.

**Solution**: Move pricing to configuration.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. Add `model_pricing` to `TownSettings`:
```json
{
  "model_pricing": {
    "claude-opus-4-5-20251101": { "input": 15.0, "output": 75.0 },
    "claude-sonnet-4-20250514": { "input": 3.0, "output": 15.0 },
    "claude-3-5-haiku-20241022": { "input": 1.0, "output": 5.0 }
  }
}
```

2. Fall back to hardcoded defaults when config is missing
3. Add `gt config pricing` command to view/update pricing

**Files modified**:
- `internal/config/types.go` — add `ModelPricingEntry` struct and `ModelPricing` map to `TownSettings`
- `internal/cmd/costs.go` — refactored `modelPricing` to `defaultModelPricing` with `getModelPricing()` that merges user config over defaults; `calculateCost()` now uses merged pricing
- `internal/cmd/config.go` — add `gt config pricing` command with view, set, and `--reset` modes

**Delivered**:
- `ModelPricingEntry` struct in `internal/config/types.go` with input/output/cache_read/cache_create per-million-token pricing
- `getModelPricing()` in `internal/cmd/costs.go` — merges user config over compiled-in defaults; auto-calculates cache pricing when not specified
- `gt config pricing` command — shows effective pricing table with source indicators (default vs config *)
- `gt config pricing <model> <input> <output>` — sets per-model pricing with auto-calculated cache rates
- `gt config pricing --reset` — removes all user overrides

**Effort**: Low (half day)

---

### P1: Observability (High — enables informed decisions)

#### P1.1: Token-Level Analytics ✅ COMPLETED

**Problem**: The system tracks total cost but not token breakdown by category (input/output/cache-read/cache-create). Users can't tell if prompt caching is working or if templates are too large.

**Solution**: Enhance cost recording with token-level detail.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. Extend `CostEntry` struct to include token breakdown:
```go
type CostEntry struct {
    // ... existing fields ...
    InputTokens              int     `json:"input_tokens"`
    OutputTokens             int     `json:"output_tokens"`
    CacheReadInputTokens     int     `json:"cache_read_input_tokens"`
    CacheCreationInputTokens int     `json:"cache_creation_input_tokens"`
    CacheHitRate             float64 `json:"cache_hit_rate"`
    Model                    string  `json:"model"`
}
```

2. Add `gt costs analyze` command:
   - Shows cache hit rate per agent role
   - Identifies roles with low cache utilization
   - Shows input/output token ratio (high output ratio = expensive generation)
   - Compares roles against cost tier expectations

3. Dashboard widget: token breakdown pie chart per role

**Files modified**:
- `internal/cmd/costs.go` — extended `CostEntry` and `CostLogEntry` with token fields, added `extractUsageFromWorkDir()`, added `analyze` subcommand with `CostAnalysis`/`TokenSummary`/`RoleAnalysis`/`ModelAnalysis` types, exported `AnalyzeCosts()`
- `internal/web/api.go` — added `/api/costs/analyze` GET endpoint with `?days=N` and `?week=true` query params

**Delivered**:
- Token fields (Model, InputTokens, OutputTokens, CacheReadInputTokens, CacheCreationInputTokens, CacheHitRate) on both `CostEntry` and `CostLogEntry`
- `extractUsageFromWorkDir()` — returns full `*TokenUsage` from transcript (refactored from `extractCostFromWorkDir`)
- `runCostsRecord()` now writes token-level detail to `costs.jsonl` on every session end
- `gt costs analyze` command with `--week`, `--days N`, `--json` flags
- Per-role analysis: sessions, cost, cache hit rate, input:output ratio, models used
- Per-model analysis: sessions, cost, cache hit rate, roles using it
- Automated insights: low cache utilization warnings, high output ratio alerts, cache effectiveness feedback
- `/api/costs/analyze` GET endpoint for web dashboard integration

**Effort**: Medium (1-2 days)

---

#### P1.2: Cost-Per-Convoy Attribution ✅ COMPLETED

**Problem**: You can see total spend by role/rig but not how much a specific feature or bug fix cost.

**Solution**: Link cost entries to convoys for work-level attribution.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. When `gt costs record` runs, resolve the session's active convoy (from hooked bead → convoy association)
2. Add `convoy_id` field to `CostEntry`
3. Add `gt convoy costs <id>` command showing:
   ```
   CONVOY: gt-cv-a1b2c — "Implement auth system"
   STATUS: in_progress (3/5 beads closed)

   COST BREAKDOWN:
   Bead        Agent          Sessions  Cost
   gt-a1b2c    polecat/Toast  3         $2.14
   gt-d3e4f    polecat/Shadow 2         $1.88
   gt-g5h6i    (unstarted)    —         —
   TOTAL                      5         $4.02
   ```

4. Add convoy cost to `gt convoy status` output

**Files modified**:
- `internal/cmd/costs.go` — added `ConvoyID` field to `CostEntry` and `CostLogEntry`, added `resolveConvoyIDFromBead()` for automatic convoy resolution on cost recording, added `ConvoyCosts()` and `ConvoyCostsByConvoy()` exported functions, added `ConvoyCostEntry`/`ConvoyCostSummary` types
- `internal/cmd/convoy.go` — added `gt convoy costs` subcommand with `--days` and `--json` flags, added cost line to `gt convoy status` output
- `internal/web/api.go` — added `/api/costs/convoy` GET endpoint with `?id=<convoy-id>&days=N` query params

**Delivered**:
- `ConvoyID` field on both `CostEntry` and `CostLogEntry` structs (backward compatible — empty for old entries)
- `resolveConvoyIDFromBead()` — automatic convoy resolution from bead attachment fields during cost recording
- `runCostsRecord()` now resolves and writes `convoy_id` to `costs.jsonl` on every session end when a work item is present
- `gt convoy costs <id>` command with `--days N` (default 30), `--json` flags — shows per-bead cost breakdown with agent, sessions, and cost
- `ConvoyCosts(convoyID, days)` exported function for programmatic access
- `ConvoyCostsByConvoy(days)` exported function — aggregates costs across all convoys
- Cost line added to `gt convoy status` output: "Cost: $X.XX (N sessions)"
- `/api/costs/convoy` GET endpoint for web dashboard integration
- `querySessionCostEntries()` propagates `ConvoyID` field

**Effort**: Medium (1-2 days)

---

#### P1.3: Predictive Spend Alerts ✅ COMPLETED

**Problem**: Operators discover overspend after the fact.

**Solution**: Proactive alerts based on burn rate.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. Add burn-rate calculation to `gt costs live`:
   - Sample cost accumulation over last 15 minutes
   - Extrapolate daily total
   - Compare against daily limit

2. When projected spend exceeds `warning_threshold_pct`:
   - Send mail to mayor: "Projected daily spend: $47.20 (94% of $50 limit)"
   - Log to events feed
   - Optionally send OS notification via `notify-send` or macOS `osascript`

3. Add `gt costs forecast` command showing:
   ```
   Current burn rate: $3.42/hour
   Today so far: $18.76
   Projected today: $41.04
   Daily limit: $50.00
   Status: ON PACE (82% of limit)
   ```

**Files modified**:
- `internal/cmd/costs.go` — added `forecast` subcommand, `CostForecast` type, `BuildCostForecast()` exported function, predictive alert system (`checkPredictiveAlerts`, `ForecastAlertState`, `sendOSNotification`), alert deduplication via state file
- `internal/web/api.go` — added `/api/costs/forecast` GET endpoint

**Delivered**:
- `gt costs forecast` command with `--json` flag — shows burn rate, today's spend (logged + active sessions), projected daily total, limit comparison, and status
- `CostForecast` type with burn rate, projected daily, limit percentage, active session cost, and status (on_pace/warning/over_limit)
- `BuildCostForecast()` exported function — calculates burn rate from logged + live session costs, includes active session spend
- `checkPredictiveAlerts()` — called on every `gt costs snapshot` (hook-driven), evaluates forecast against warning threshold
- Alert deduplication via `forecast-alert-state.json` — prevents duplicate alerts within a day, re-alerts only on 10+ percentage point escalation
- Mail to mayor on warning/over-limit — includes projected spend, burn rate, today's actual spend, and recommended action
- OS desktop notification via `notify-send` (Linux) or `osascript` (macOS) — best-effort, non-blocking
- `/api/costs/forecast` GET endpoint for web dashboard integration

**Effort**: Medium (1-2 days)

---

#### P1.4: Enhanced Feed Dashboard ✅ COMPLETED

**Problem**: The feed TUI is powerful but lacks cost visibility and model-level detail.

**Solution**: Augment the feed with cost and efficiency metrics.

**Status**: Implemented 2026-03-07. All components delivered:

**Implementation**:

1. Add "efficiency panel" to feed TUI (toggle with `e` key):
   ```
   ┌─ EFFICIENCY ──────────────────────────────────┐
   │ Burn Rate: $3.42/hr  Today: $18.76/$50.00     │
   │ Cache Hit: 73%  Avg Session: $0.34             │
   │ Polecats: 3 active, 2 idle (consider scaling)  │
   │ Refinery: 2 MRs queued, batch size 3/5         │
   └────────────────────────────────────────────────┘
   ```

2. Add cost annotations to event stream:
   - `✓ gt-abc12 closed by Toast ($0.42, 3 sessions)`
   - `⚙ Refinery batch: 4 MRs, gates passed ($0.18)`
   - `🔥 GUPP violation: Shadow hooked 45m ($1.12 wasted?)`

3. Add `--cost-mode` flag to `gt feed` for cost-focused view

**Files modified**:
- New: `internal/tui/feed/efficiency.go` — `EfficiencyData` type, data fetching (live snapshot + `gt costs forecast --json` + `gt costs analyze --json`), efficiency panel rendering
- `internal/tui/feed/model.go` — `showEfficiency`, `efficiencyData`, `costMode` fields, `SetCostMode()`, `toggleEfficiency()`, `fetchEfficiencyData()`, `efficiencyRefreshTick()`, `efficiencyUpdateMsg` handling, `CostUSD` field on `Event` struct, cost annotation in `addEventLocked()`
- `internal/tui/feed/view.go` — efficiency panel in activity view layout, cost annotations on events via `extractCostAnnotation()`, 'e' key hint in status bar
- `internal/tui/feed/keys.go` — `ToggleEfficiency` key binding ('e')
- `internal/tui/feed/styles.go` — `EfficiencyPanelStyle`, `EfficiencyLabelStyle`, `EfficiencyValueStyle`, `EfficiencyWarnStyle`, `EfficiencyGoodStyle`
- `internal/cmd/feed.go` — `--cost-mode` flag, `SetCostMode()` call in `runFeedTUI()`

**Delivered**:
- Efficiency panel toggled with 'e' key — shows burn rate, today's spend vs daily limit, cache hit rate, avg session cost, active/idle polecats
- Data fetched from `costs-live.json` (file), `gt costs forecast --json` (shell), `gt costs analyze --json --days 1` (shell) — no circular imports
- Auto-refreshes every 15 seconds while visible
- Responsive layout: single-line or two-line based on terminal width
- Cost annotations on event stream: completed/merged events show `($X.XX)`, failed events show `($X.XX wasted?)`, handoff events show `($X.XX)`
- Cost data populated from agent tree's live session costs
- `--cost-mode` flag starts feed with efficiency panel visible
- Status/warning/over_limit visual indicators using Ayu theme colors

**Effort**: Medium (2-3 days)

---

### P2: Cost Efficiency Optimizations (High — directly reduces spend)

#### P2.1: Template Deduplication and Compression ✅ COMPLETED

**Problem**: Role templates contain significant redundancy. ~1,200-1,500 tokens wasted per session startup from repeated content across templates.

**Current template sizes**:
- Polecat: ~3,000 tokens (8,892 bytes) — "run `gt done`" repeated 7+ times
- Witness: ~2,100 tokens (6,278 bytes) — overlapping Dolt health, command reference
- Town root: ~920 tokens (2,742 bytes) — duplicated Dolt guidance

**Solution**: Extract shared content into referenced documents and trim redundancy.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Create shared reference documents:
   - `docs/shared/dolt-health.md` — single source for Dolt operational awareness (saves ~400 bytes across 3 templates)
   - `docs/shared/command-quick-ref.md` — unified command reference (saves ~400 bytes across 2 templates)

2. Deduplicate within templates:
   - Polecat: consolidate 7 "run `gt done`" mentions to 2 (saves ~200 bytes)
   - Witness: merge redundant "don't auto-nuke" warnings (saves ~150 bytes)

3. Conditional template sections:
   - Only inject Dolt health guidance when Dolt is the active store
   - Only inject refinery-related guidance to roles that interact with refinery

**Estimated savings**: ~1,200-1,500 tokens per session × N sessions/day = significant over time

**Files modified**:
- `templates/polecat-CLAUDE.md` — 8,892 → 5,095 bytes (-43%): removed Capability Ledger, redundant "gt done" mentions, Communication Hygiene section, Gas Town is a Village section; added references to shared docs
- `templates/witness-CLAUDE.md` — 6,278 → 4,607 bytes (-27%): removed Capability Ledger, redundant Communication Hygiene section; added references to shared docs
- `internal/templates/roles/polecat.md.tmpl` — 16,204 → 13,499 bytes (-17%): removed redundant "gt done" instructions, Capability Ledger, Communication Hygiene, Village section, emoji headers
- `internal/templates/roles/witness.md.tmpl` — 11,687 → 10,054 bytes (-14%): removed Capability Ledger, Communication Hygiene detail section, emoji headers
- `internal/templates/townroot/claude.md` — 2,742 → 1,116 bytes (-59%): condensed inline Dolt section to reference `docs/shared/dolt-health.md`, kept critical inline summary
- `internal/templates/townroot.go` — bumped `TownRootCLAUDEmdVersion` to 2
- New: `docs/shared/dolt-health.md` — single source for Dolt health protocol (all agents)
- New: `docs/shared/command-quick-ref.md` — unified command reference (all agents)

**Delivered**:
- ~11,400 bytes total savings across all templates (~3,800 tokens estimated)
- Shared reference documents for Dolt health and command quick-reference
- Templates reference shared docs instead of duplicating content
- Polecat "run gt done" mentions consolidated from 7+ to 3
- Removed non-essential sections: Capability Ledger, Gas Town is a Village, redundant Communication Hygiene
- Townroot Dolt section condensed from 65 lines to 17 lines with shared doc reference
- Emoji headers removed for token efficiency

**Effort**: Low (1 day)

---

#### P2.2: Intelligent Patrol Frequency Scaling ✅ COMPLETED

**Problem**: Patrol agents (deacon, witness, refinery) run on fixed or slowly-backing-off intervals regardless of workload. An idle town with no active polecats still runs full patrol cycles consuming credits.

**Current behavior** (from mol-deacon-patrol):
- Heartbeat every cycle
- 60s-5m backoff between patrol loops
- Full 28-step patrol molecule regardless of activity

**Solution**: Activity-proportional patrol scaling.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Add `patrol_scaling` to TownSettings:
```json
{
  "patrol_scaling": {
    "mode": "adaptive",
    "idle_interval_minutes": 15,
    "active_interval_minutes": 1,
    "idle_threshold_minutes": 30,
    "max_interval_minutes": 60,
    "patrol_budget_usd_per_hour": 1.00
  }
}
```

2. Modify daemon heartbeat to check activity level:
   - If no polecats active and no queued work: use `idle_interval`
   - If polecats active: use `active_interval`
   - Transitional interval when recently active (within idle threshold)
   - Caps at `max_interval_minutes`

3. Add "patrol cost" tracking:
   - Each patrol cycle costs ~$0.02-0.10 depending on model
   - Track patrol-only costs separately from work costs
   - Show in `gt spending` output as "Patrol overhead"

4. Add `gt patrol pause` / `gt patrol resume` / `gt patrol status` for manual control

**Files modified**:
- `internal/config/types.go` — added `PatrolScalingConfig` struct with Mode, IdleIntervalMinutes, ActiveIntervalMinutes, IdleThresholdMinutes, MaxIntervalMinutes, PatrolBudgetUSDPerHour; added `PatrolScaling` field to `OperationalConfig`
- `internal/config/operational.go` — added patrol scaling defaults (DefaultPatrolScalingMode, DefaultPatrolIdleIntervalMinutes, etc.), added 8 accessor methods (GetPatrolScalingConfig, ModeV, IdleIntervalD, ActiveIntervalD, IdleThresholdD, MaxIntervalD, PatrolBudgetV, IsAdaptive)
- `internal/daemon/daemon.go` — added `lastPolecatActivity` and `patrolScaling` fields to Daemon struct, added `patrolScalingState` type, added `computePatrolInterval()` method with activity-aware scaling, modified timer reset in Run() loop to use computed interval
- `internal/cmd/patrol.go` — added `gt patrol pause [role]`, `gt patrol resume [role]`, `gt patrol status` subcommands with patrol config manipulation via `daemon.LoadPatrolConfig`/`SavePatrolConfig`
- `internal/cmd/spending.go` — added `PatrolCostUSD` field to SpendingOutput, patrol overhead calculation (deacon + witness + refinery costs), display line in human output

**Delivered**:
- `PatrolScalingConfig` struct in `internal/config/types.go` with 6 configurable fields
- 8 nil-safe accessor methods in `internal/config/operational.go` following existing patterns
- Activity-aware daemon heartbeat interval via `computePatrolInterval()` — counts active polecat tmux sessions, scales interval from 1min (active) to 15min (idle) with transitional midpoint
- State-change logging: logs patrol scaling decisions only when mode or polecat count changes
- `gt patrol pause [role]` — disables patrol agents in `mayor/daemon.json`
- `gt patrol resume [role]` — enables patrol agents in `mayor/daemon.json`
- `gt patrol status` — shows enabled/disabled state and scaling configuration
- Patrol cost tracking in `gt spending` output — aggregates deacon + witness + refinery costs as "Patrol overhead"
- `patrol_cost_usd` field in `gt spending --json` output for programmatic access

**Effort**: Medium (2-3 days)

---

#### P2.3: Idle Agent Auto-Suspension ✅ COMPLETED

**Problem**: Idle polecats keep their tmux sessions alive. While they don't consume API credits when idle, they consume system resources and—more importantly—get re-primed on any nudge, which costs tokens.

**Solution**: Auto-suspend idle agents after a configurable timeout.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Add to TownSettings (operational config):
```json
{
  "idle_management": {
    "auto_suspend_after": "30m",
    "auto_remove_after": "4h",
    "max_idle_pool": 4,
    "preserve_sandbox": true,
    "exclude_roles": ["mayor", "crew"]
  }
}
```

2. Daemon heartbeat checks idle polecats (mirroring dog idle management pattern):
   - Phase 1: If idle > `auto_suspend_after` and no hooked work: kill tmux session (preserves worktree)
   - Phase 2: If idle > `auto_remove_after` and pool oversized: remove worktree
   - Suspended polecats are instantly reusable (cheaper than fresh spawn)

3. `gt agents idle` command shows idle agents with reactivation cost estimates

**Files modified**:
- `internal/config/types.go` — added `IdleManagementConfig` struct with AutoSuspendAfter, AutoRemoveAfter, MaxIdlePool, PreserveSandbox, ExcludeRoles fields; added `IdleManagement` field to `OperationalConfig`
- `internal/config/operational.go` — added idle management defaults (DefaultIdleAutoSuspendAfter=30m, DefaultIdleAutoRemoveAfter=4h, DefaultIdleMaxIdlePool=4, DefaultIdlePreserveSandbox=true), added 6 accessor methods (GetIdleManagementConfig, AutoSuspendAfterD, AutoRemoveAfterD, MaxIdlePoolV, PreserveSandboxV, ExcludeRolesV)
- `internal/daemon/handler.go` — added `handleIdlePolecats()` and `reapIdlePolecatsForRig()` methods mirroring dog idle management pattern; added imports for beads, session, os
- `internal/daemon/daemon.go` — integrated `handleIdlePolecats()` into heartbeat as step 6.6
- New: `internal/cmd/agents_idle.go` — `gt agents idle` command with `--json` flag

**Delivered**:
- `IdleManagementConfig` struct in `internal/config/types.go` with 5 configurable fields
- 6 nil-safe accessor methods in `internal/config/operational.go` following existing patterns
- Two-phase idle polecat cleanup in daemon heartbeat via `handleIdlePolecats()`:
  - Phase 1: Kills tmux sessions for polecats idle beyond auto_suspend_after with no hooked work (worktree preserved)
  - Phase 2: Removes worktrees for long-idle polecats when pool exceeds max_idle_pool
- Activity detection via `tmux.GetSessionActivity()` for live sessions, directory mtime for dead sessions
- Hooked-work guard: never suspends polecats with active hook_bead assignments
- `gt agents idle` command showing per-polecat idle duration, session/worktree status, and estimated reactivation cost (~500 tokens for nudge, ~3000 tokens for full re-prime)
- `--json` flag for programmatic access

**Effort**: Low-Medium (1-2 days)

---

#### P2.4: Smart Context Handoff ✅ COMPLETED

**Problem**: When context fills and `gt handoff --cycle` runs, the new session receives a full re-prime (~3,000 tokens for polecats). The handoff state itself is another ~500-1,000 tokens of mail. Combined, this is ~4,000 tokens every time context fills.

**Solution**: Tiered context injection based on handoff reason.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Distinguish handoff types:
   - **Compaction handoff**: Claude Code triggered PreCompact → minimal re-prime (skip sections agent already knows)
   - **Voluntary handoff**: Agent called `gt handoff --cycle` → medium re-prime (refresh state, skip unchanging role docs)
   - **Cold start**: Fresh session → full prime

2. Add `gt prime --compact` mode (already partially exists):
   - Skip role template (already in compressed memory)
   - Skip Dolt health guidance (already known)
   - Only inject: current hook state, mail, molecule progress

3. Track "sessions since cold start" to determine when full re-prime is needed vs. incremental

**Estimated savings**: 1,500-2,000 tokens per handoff × multiple handoffs per work item

**Files modified**:
- `internal/config/types.go` — added `HandoffConfig` struct with `FullPrimeEveryN` and `VoluntarySkipSections` fields; added `Handoff` field to `OperationalConfig`
- `internal/config/operational.go` — added `DefaultHandoffFullPrimeEveryN = 10` constant, added 4 accessor methods (`GetHandoffConfig`, `FullPrimeEveryNV`, `VoluntarySkipSectionsV`, `ShouldSkipSection`)
- `internal/cmd/prime.go` — added three-tier routing in `runPrime()` (compact → voluntary → cold start), added `isVoluntaryHandoff()`, `loadHandoffConfig()`, `runPrimeVoluntaryHandoff()` functions, added `config` import
- `internal/cmd/prime_session.go` — added session counter functions (`sessionCounterPath`, `readSessionCounter`, `incrementSessionCounter`, `resetSessionCounter`) using `.runtime/session-count` file
- `internal/cmd/prime_output.go` — added `outputBriefRoleReminder()` function with compact role summaries (~200-300 tokens vs ~3000 for full template)

**Delivered**:
- Three-tier context injection: compact (minimal), voluntary (medium), cold start (full)
- `isVoluntaryHandoff()` detects "context-cycle" and "idle" handoff reasons from marker
- `runPrimeVoluntaryHandoff()` — medium-weight prime: brief role reminder + session metadata + handoff content + autonomous directive + molecule/checkpoint + mail injection (no full template, no CONTEXT.md)
- `outputBriefRoleReminder()` — compact role summaries for all 8 roles (~200-300 tokens)
- Session counter in `.runtime/session-count` tracks consecutive handoffs since last cold start
- Full prime forced every N handoffs (default 10) to refresh agent understanding
- Cold start resets counter; voluntary/compact handoffs increment it
- `HandoffConfig` struct with `full_prime_every_n` and `voluntary_skip_sections` configuration
- Nil-safe accessor methods with sensible defaults

**Effort**: Low-Medium (1-2 days)

---

#### P2.5: Batch Work Coalescing ✅ COMPLETED

**Problem**: When multiple beads are slung to the same rig, each spawns a separate polecat with full setup overhead (session creation, prime, branch setup). For small tasks, the overhead can exceed the work.

**Solution**: Allow coalescing multiple small tasks into a single polecat session.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Add `--coalesce` flag to `gt sling`:
   - Groups tasks for the same rig into a single polecat session
   - First bead dispatched immediately via `executeSling()`
   - Remaining beads queued in polecat's `coalesce-queue.json`
   - After each `gt done`, next bead auto-dispatched from queue

2. Add to TownSettings (operational config):
```json
{
  "coalescing": {
    "enabled": true,
    "max_tasks_per_session": 5,
    "eligible_sizes": ["small"],
    "cooldown_between_tasks": "10s"
  }
}
```

3. Auto-dispatch on `gt done`:
   - After work completion, check coalesce queue before idle transition
   - If queued beads exist: cook formula, hook bead, create branch, set state to working
   - If queue empty: normal idle transition
   - Skipped beads (closed/tombstone) auto-advanced
   - Configurable cooldown between tasks (default 10s)

**Estimated savings**: For batches of 5 small tasks: ~12,000 tokens saved (4 avoided session setups × 3,000 tokens each)

**Files modified**:
- `internal/config/types.go` — added `CoalescingConfig` struct with Enabled, MaxTasksPerSession, EligibleSizes, CooldownBetweenTasks fields; added `Coalescing` field to `OperationalConfig`
- `internal/config/operational.go` — added coalescing defaults (DefaultCoalescingEnabled=true, DefaultCoalescingMaxTasksPerSession=5, DefaultCoalescingCooldownBetween=10s), added 5 accessor methods (GetCoalescingConfig, EnabledV, MaxTasksPerSessionV, EligibleSizesV, CooldownBetweenTasksD)
- New: `internal/cmd/coalesce.go` — `CoalesceQueueEntry`/`CoalesceQueue` types, queue CRUD (WriteCoalesceQueue, ReadCoalesceQueue, PopCoalesceQueue, RemoveCoalesceQueue, CoalesceQueueSize), `runCoalescedBatchSling()` dispatch function, `handleCoalesceQueueOnDone()` auto-dispatch on completion
- `internal/cmd/sling.go` — added `--coalesce` flag, routing to `runCoalescedBatchSling()` in batch detection paths, updated help text
- `internal/cmd/done.go` — integrated coalesce queue check after `updateAgentStateOnDone()`, dispatches next queued bead instead of transitioning to idle

**Delivered**:
- `CoalescingConfig` struct in `internal/config/types.go` with 4 configurable fields
- 5 nil-safe accessor methods in `internal/config/operational.go` following existing patterns
- File-based coalesce queue at `polecats/<name>/coalesce-queue.json` with atomic pop semantics
- `runCoalescedBatchSling()` — spawns one polecat for first bead, queues remaining with formula/args/merge metadata
- `handleCoalesceQueueOnDone()` — called in `gt done` after work completion, auto-hooks next bead with formula instantiation, convoy creation, branch creation, agent state update
- Recursive skip for closed/tombstone beads in queue
- Configurable cooldown between coalesced tasks (default 10s)
- `--coalesce` flag on `gt sling` with help text and usage examples
- Pre-cook formula once for all coalesced beads (batch optimization)
- Max tasks limit enforcement with actionable error messages

**Effort**: High (3-5 days)

---

### P3: User Control & Customization (Medium — improves operator experience)

#### P3.1: Per-Rig Configuration Overrides ✅ COMPLETED

**Problem**: All rigs share town-level settings. A rig with a large test suite needs different timeouts and cost tiers than a rig with fast unit tests.

**Solution**: Per-rig settings overrides.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Support `{rig}/settings/config.json` with same schema as town settings
2. Merge strategy: rig settings override town settings (deep merge)
3. Add `gt config rig <rig> set <key> <value>` command
4. Key per-rig overrides:
   - `cost_tier`: Use budget tier for low-priority rigs
   - `max_polecats`: Limit concurrency per rig
   - `spending_limits.daily_limit_usd`: Different budgets per project
   - `operational.*`: Per-rig operational threshold overrides

**Files modified**:
- `internal/config/types.go` — added `RigSpendingLimitsConfig` struct, added `CostTier`, `MaxPolecats`, `SpendingLimits`, `Operational` fields to `RigSettings`
- `internal/config/loader.go` — added `MergeSettingsForRig()` and `mergeOperationalConfig()` functions for deep merging rig overrides over town settings
- `internal/config/operational.go` — added `LoadOperationalConfigForRig()` function
- New: `internal/cmd/config_rig.go` — `gt config rig show/set/unset` commands
- `internal/cmd/rig_settings.go` — updated valid keys list with new override fields

**Delivered**:
- `RigSpendingLimitsConfig` struct with `daily_limit_usd`, `warning_threshold_pct`, `action_on_limit` fields
- Four new `RigSettings` fields: `CostTier` (string), `MaxPolecats` (*int), `SpendingLimits` (*RigSpendingLimitsConfig), `Operational` (*OperationalConfig)
- `MergeSettingsForRig(townRoot, rigPath)` — loads both configs and returns merged TownSettings with rig overrides applied
- `mergeOperationalConfig(town, rig)` — sub-config level deep merge for all 12 operational subsystems (session, nudge, daemon, deacon, polecat, dolt, mail, web, patrol_scaling, idle_management, handoff, coalescing)
- `LoadOperationalConfigForRig(townRoot, rigPath)` — convenience function for rig-aware operational config loading
- `gt config rig show <rig>` — displays effective merged config with (*) indicators for rig overrides, `--json` flag for JSON output
- `gt config rig set <rig> <key> <value>` — sets per-rig override with key validation and dot notation support
- `gt config rig unset <rig> <key>` — removes rig override, falls back to town setting
- `validateRigOverrideKey()` — validates override keys against allowed set (cost_tier, max_polecats, spending_limits, operational, plus existing rig settings keys)
- Updated valid keys list in `rig_settings.go` to include new fields

**Effort**: Medium (2-3 days)

---

#### P3.2: Custom Quality Gates ✅ COMPLETED

**Problem**: Quality gates (test, lint, build) are defined in formula TOML files and not easily customizable per-rig. Users must modify formulas or rely on setup_command/test_command fields.

**Solution**: First-class quality gate configuration.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Add to per-rig settings:
```json
{
  "quality_gates": {
    "pre_commit": ["npm run lint", "npm run typecheck"],
    "pre_merge": ["npm run test -- --coverage", "npm run build"],
    "post_merge": ["npm run e2e"],
    "timeout_seconds": 300,
    "retry_on_flaky": true,
    "flaky_retry_count": 1
  }
}
```

2. Refinery reads gate config from rig settings instead of hardcoded formula steps
3. Polecats use `pre_commit` gates for self-review step
4. Add `gt gates run <gate-name>` for manual gate execution
5. Gate results tracked in beads for cost attribution

**Files modified**:
- `internal/config/types.go` — added `QualityGatesConfig` struct with PreCommit, PreMerge, PostMerge, TimeoutSeconds, RetryOnFlaky, FlakyRetryCount, Parallel fields; added `QualityGates` field to `RigSettings`
- `internal/refinery/engineer.go` — added `loadQualityGatesFromSettings()` to bridge quality_gates config with existing gate execution system; called when no explicit merge_queue.gates are configured
- New: `internal/cmd/gates.go` — `gt gates list <rig>`, `gt gates run <rig> <stage>` commands with `--json` and `--timeout` flags
- `internal/cmd/rig_settings.go` — added `quality_gates` to valid keys list
- `internal/cmd/config_rig.go` — added `quality_gates` to valid rig override keys

**Delivered**:
- `QualityGatesConfig` struct in `internal/config/types.go` with 7 fields (pre_commit, pre_merge, post_merge, timeout_seconds, retry_on_flaky, flaky_retry_count, parallel)
- 4 nil-safe accessor methods: `IsRetryOnFlaky()`, `IsParallel()`, `GetFlakyRetryCount()`, `GetTimeoutSeconds()`
- `QualityGates` field on `RigSettings` for per-rig quality gate configuration
- `gt gates list <rig>` — displays gates organized by stage with settings summary, `--json` flag
- `gt gates run <rig> <stage>` — executes gate commands with parallel/sequential modes, per-gate timeout, flaky retry support, `--json` and `--timeout` flags
- Refinery integration via `loadQualityGatesFromSettings()` — automatically converts `quality_gates.pre_merge` commands into refinery-compatible gates when no explicit `merge_queue.gates` are configured
- `executeGateStage()` core function for running gate commands with context timeout, parallel/sequential execution, and retry logic
- `LoadQualityGatesForRig()` and `LoadQualityGatesFromCwd()` exported helper functions
- `GatesToRefinery()` bridge function for converting quality_gates to refinery gate format
- Updated valid keys in `rig_settings.go` and `config_rig.go` for `quality_gates` prefix

**Effort**: Medium (2-3 days)

---

#### P3.3: User-Editable Molecule Templates ✅ COMPLETED

**Problem**: Molecule formulas (TOML files) are versioned in the codebase and compiled into the binary. Users can't customize patrol behavior, work steps, or add custom steps without modifying source.

**Solution**: User-overridable formula search path.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Formula resolution order:
   - `{rig}/.beads/formulas/` — rig-specific overrides
   - `{town}/.beads/formulas/` — town-level overrides
   - Built-in formulas — compiled defaults

2. Add `gt formula list` — show all formulas with source location
3. Add `gt formula export <name>` — export built-in formula to town/rig for editing
4. Add `gt formula validate <path>` — validate custom formula syntax

5. Example use case: User modifies `mol-polecat-work` to add a "security review" step:
```toml
[[steps]]
id = "security-review"
title = "Security Review"
description = "Run SAST tools and check for OWASP top 10"
needs = ["implement"]
```

**Files modified**:
- `internal/formula/embed.go` — added `ListEmbeddedFormulas()` exported function for listing all embedded formula names with hashes
- `internal/cmd/formula.go` — rewrote `findFormulaFile()` with 3-tier resolution (rig → town → built-in), rewrote `runFormulaList()` with native source-location display, added `runFormulaExport()` and `runFormulaValidate()` functions, added `formulaExportCmd` and `formulaValidateCmd` cobra commands

**Delivered**:
- Three-tier formula resolution: rig-specific (`{rig}/.beads/formulas/`) → town-level (`{town}/.beads/formulas/`) → built-in (embedded in binary)
- `gt formula list` rewritten natively (no longer delegates to `bd`) — shows source indicators `[rig]`, `[town]`, `[built-in]` for each formula, override detection, type/description, `--json` flag
- `gt formula export <name>` — exports built-in formula to town or rig directory for editing, `--rig=NAME` for rig-specific, `--town` for explicit town-level
- `gt formula validate <path>` — validates TOML parse, required fields, ID uniqueness, dependency reference integrity, cycle detection, `--json` flag
- `formulaListEntry` type for structured formula listing with source, path, and override info
- `scanFormulasDir()` helper for scanning formula directories
- `sortFormulaEntries()` for consistent alphabetical output
- Built-in fallback in `findFormulaFile()` — writes embedded formula to temp file for parsing when not overridden locally

**Effort**: Medium (2-3 days)

---

#### P3.4: Scheduling Policies ✅ COMPLETED

**Problem**: `scheduler.max_polecats` is the only scheduling control. No support for priority queues, time-based scheduling, or resource-aware dispatch.

**Solution**: Configurable scheduling policies.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Add to TownSettings:
```json
{
  "scheduler": {
    "max_polecats": 4,
    "max_polecats_per_rig": 2,
    "priority_queue": true,
    "work_hours": {
      "enabled": false,
      "start": "09:00",
      "end": "18:00",
      "timezone": "America/Los_Angeles",
      "allow_urgent_outside_hours": true
    },
    "backpressure": {
      "enabled": true,
      "queue_depth_warning": 10,
      "queue_depth_limit": 20
    }
  }
}
```

2. Priority queue: beads with `priority: critical` dispatch before `priority: normal`
3. Work hours: non-urgent work deferred outside hours (saves overnight credits)
4. Backpressure: when queue exceeds limit, reject new slings with warning
5. Add `gt queue` command to view/manage dispatch queue

**Files modified**:
- `internal/scheduler/capacity/config.go` — added `MaxPolecatsPerRig`, `PriorityQueue`, `WorkHours`, `Backpressure` fields to `SchedulerConfig`; added `WorkHoursConfig` and `BackpressureConfig` types; added accessor methods (`GetMaxPolecatsPerRig`, `IsPriorityQueue`, `GetWorkHours`, `GetBackpressure`, `IsWithinWorkHours`, `AllowUrgentOutsideHoursV`, `QueueDepthWarningV`, `QueueDepthLimitV`)
- `internal/scheduler/capacity/pipeline.go` — added `Priority` field to `SlingContextFields`; added `PriorityCritical`/`PriorityNormal` constants; added `GetPriority()`, `IsCritical()`, `ParseSlingContextFieldsFromJSON()` methods; added `SortByPriority()`, `FilterWorkHours()`, `FilterPerRigCapacity()` pipeline functions
- `internal/cmd/capacity_dispatch.go` — integrated priority sorting, work-hours filtering, and per-rig capacity filtering into `dispatchScheduledWork()` dispatch pipeline
- `internal/cmd/sling.go` — added `--priority` flag for dispatch priority (normal/critical)
- `internal/cmd/sling_schedule.go` — added `Priority` field to `ScheduleOptions`; added `checkBackpressure()` function enforcing queue depth limits; propagated priority through all `scheduleBead()` call sites
- `internal/cmd/scheduler.go` — added `Priority` field to `scheduledBeadInfo`; added `countActivePolecatsPerRig()` for per-rig capacity tracking; updated list display with priority indicators; updated command help with new config options
- `internal/cmd/config.go` — added config get/set support for all new scheduler keys (`scheduler.max_polecats_per_rig`, `scheduler.priority_queue`, `scheduler.work_hours.*`, `scheduler.backpressure.*`)
- New: `internal/cmd/queue.go` — `gt queue` command with `--json` flag, `gt queue promote <id>`, `gt queue demote <id>` subcommands

**Delivered**:
- `WorkHoursConfig` struct with Enabled, Start (HH:MM), End (HH:MM), Timezone (IANA), AllowUrgentOutsideHours fields
- `BackpressureConfig` struct with Enabled, QueueDepthWarning (default: 10), QueueDepthLimit (default: 20) fields
- `MaxPolecatsPerRig` field on SchedulerConfig (0 = no per-rig limit)
- `PriorityQueue` field on SchedulerConfig for priority-aware dispatch ordering
- Priority field on SlingContextFields — "critical" dispatches before "normal"
- `SortByPriority()` — stable sort with critical-first, then by enqueue time
- `FilterWorkHours()` — outside work hours, only critical-priority beads pass
- `FilterPerRigCapacity()` — enforces per-rig concurrent polecat limits
- `checkBackpressure()` — rejects new slings when queue depth exceeds limit (critical bypasses)
- `--priority` flag on `gt sling` (normal/critical)
- `gt queue` command showing queue depth, health status, work-hours mode, priority breakdown
- `gt queue promote <id>` — promotes bead to critical priority
- `gt queue demote <id>` — demotes bead to normal priority
- `countActivePolecatsPerRig()` — per-rig polecat count via tmux session parsing
- Config get/set for 10 new scheduler keys via `gt config set/get`
- Nil-safe accessor methods with sensible defaults throughout

**Effort**: High (3-5 days)

---

#### P3.5: Role Template Customization ✅ COMPLETED

**Problem**: Role templates (polecat-CLAUDE.md, witness-CLAUDE.md) are compiled into the binary. Users can't adjust agent instructions without rebuilding.

**Solution**: User-overridable template search path (same pattern as P3.3).

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Template resolution order:
   - `{rig}/templates/roles/` — rig-specific
   - `{town}/templates/roles/` — town-level
   - Built-in templates

2. Add `gt template export <role>` — export built-in template for editing
3. Add `gt template diff <role>` — show differences from built-in
4. Template variables available: `{{.Role}}`, `{{.RigName}}`, `{{.TownName}}`, `{{.WorkDir}}`, `{{.DefaultBranch}}`, `{{.Polecat}}`, `{{.MayorSession}}`, `{{.DeaconSession}}`, `{{ cmd }}`

**Files modified**:
- `internal/templates/templates.go` — added `ListEmbeddedRoleTemplates()`, `GetEmbeddedRoleTemplateContent()`, `NewFromFile()` functions
- `internal/cmd/prime_output.go` — added `resolveRoleTemplate()` with 3-tier search (rig → town → built-in), refactored `outputPrimeContext()` to use it
- New: `internal/cmd/template.go` — `gt template list`, `gt template export <role>`, `gt template diff <role>` commands

**Delivered**:
- Three-tier template resolution: rig-specific (`{rig}/templates/roles/`) → town-level (`{town}/templates/roles/`) → built-in (embedded in binary)
- `ListEmbeddedRoleTemplates()` — returns map of template filename → SHA256 hash for all embedded role templates
- `GetEmbeddedRoleTemplateContent(name)` — returns raw content of an embedded role template
- `NewFromFile(roleName, filePath)` — creates Templates instance with a custom file overriding a specific role template
- `resolveRoleTemplate()` in prime_output.go — 3-tier resolution that checks rig, town, then built-in template paths
- `gt template list` — shows all templates with source indicators `[rig]`, `[town]`, `[built-in]`, override detection, `--json` flag
- `gt template export <role>` — exports built-in template to town or rig directory for editing, `--rig=NAME` for rig-specific
- `gt template diff <role>` — compares custom vs built-in template by hash, shows size comparison, `--json` flag
- `templateListEntry` type for structured template listing with source, path, and override info
- `scanTemplatesDir()` helper for scanning template directories

**Effort**: Low-Medium (1-2 days)

---

### P4: Architectural Efficiency (Medium — reduces systemic waste)

#### P4.1: Prime Hook Propagation Race Fix ✅ COMPLETED

**Problem**: In `prime.go:454-472`, polecats retry 3 times with 2-second delays waiting for hook bead propagation. This adds 4-6 seconds of latency to every polecat session start and occasionally fails.

**Solution**: Replace polling with event-driven hook detection.

**Status**: Implemented 2026-03-08. Combined Option B + Option C delivered:

**Implementation**:

1. Option A — Dolt notification: Use Dolt's `CALL dolt_log()` to check for recent writes
2. Option B — File-based signal: Write a `.hook-ready` file in polecat sandbox when `gt sling` completes assignment, `gt prime` checks file instead of polling Dolt
3. Option C — Reduce retry delay: Use exponential backoff starting at 200ms (200ms, 400ms, 800ms, 1600ms = 3s total vs current 6s)

**Recommended**: Option B (simplest, most reliable). Option C as immediate quick win.

**Files modified**:
- `internal/cmd/sling_helpers.go` — added `hookReadyPath()`, `writeHookReadySignal()`, `removeHookReadySignal()` helper functions
- `internal/cmd/sling.go` — writes `.hook-ready` signal after `hookBeadWithRetry()` succeeds; removes signal on rollback
- `internal/cmd/prime.go` — `findAgentWork()` checks `.hook-ready` file first via `findWorkFromHookReadySignal()`, falls back to Dolt with exponential backoff (200ms, 400ms, 800ms)
- `internal/cmd/done.go` — removes `.hook-ready` signal after `ClearHookBead()`
- `internal/cmd/unsling.go` — removes `.hook-ready` signal after `ClearHookBead()`
- `internal/cmd/coalesce.go` — writes `.hook-ready` signal for next coalesced task
- `.gitignore` — added `.hook-ready` to ignored files

**Delivered**:
- `.hook-ready` signal file written by `gt sling` after hook assignment — contains bead ID, provides instant hook detection via filesystem (synchronous, no Dolt propagation delay)
- `findWorkFromHookReadySignal()` in prime.go — reads `.hook-ready`, looks up bead directly by ID, verifies status is hooked/in_progress
- Exponential backoff fallback: 200ms, 400ms, 800ms (total ~1.4s worst-case vs previous 4-6s) when signal file is missing
- Signal cleanup in `gt done`, `gt unsling`, and sling rollback — prevents stale signals
- Signal written for coalesced tasks in `handleCoalesceQueueOnDone()`
- `.hook-ready` added to `.gitignore`

**Effort**: Low (half day)

---

#### P4.2: Pool Reconciliation Optimization ✅ COMPLETED

**Problem**: `polecat/manager.go:reconcilePoolInternal()` scans the full polecats directory and all active tmux sessions on every name allocation. O(n) for n polecats.

**Solution**: Cache pool state with invalidation.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Maintain in-memory pool state (already partially exists via `pending` markers)
2. Invalidate on spawn/remove events only (not on every query)
3. Add `--force-reconcile` flag for manual cache bust
4. For batch slings, reconcile once before the batch, not per-allocation

**Files modified**:
- `internal/polecat/manager.go` — added pool state cache with TTL + dirty flag, replaced N `HasSession()` subprocess calls with single `GetSessionSet()` call, replaced `m.List()` (expensive beads lookups) with direct `os.ReadDir` for name-only scanning, added `ForceReconcile()`, `InvalidatePoolCache()`, `PreBatchReconcile()` exported methods
- `internal/cmd/polecat.go` — added `--force-reconcile` flag to `gt polecat list`

**Delivered**:
- Pool reconciliation cache with 30-second TTL (`poolCacheTTL`) and dirty flag invalidation
- `lastReconcileTime` and `poolCacheDirty` fields on Manager struct for cache state tracking
- Cache invalidation in `AddWithOptions()` (after directory creation) and `RemoveWithOptions()` (after name release)
- `GetSessionSet()` replaces N individual `HasSession()` subprocess calls with a single `ListSessions()` call + O(1) map lookups — reduces subprocess overhead from O(pool_size) to O(1) per reconciliation
- Direct `os.ReadDir` scan replaces `m.List()` in reconciliation — avoids expensive per-polecat `loadFromBeads()` calls when only directory names are needed
- `ForceReconcile()` — bypasses cache for manual reconciliation (used by `--force-reconcile` flag)
- `InvalidatePoolCache()` — marks cache dirty for programmatic invalidation
- `PreBatchReconcile()` — forces fresh reconciliation before batch operations, sets cache for subsequent allocations within the TTL window
- `--force-reconcile` flag on `gt polecat list` for manual cache bust

**Effort**: Low-Medium (1 day)

---

#### P4.3: Dolt Manifest Contention Mitigation ✅ COMPLETED

**Problem**: Batch slinging with concurrent polecat spawns causes Dolt "read-only" errors from manifest contention. Currently mitigated via `BD_DOLT_AUTO_COMMIT=off` which is a blunt instrument.

**Solution**: Serialized write queue for Dolt operations during batch spawning.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Add a Dolt write serializer for batch operations:
   - Queue writes during batch sling
   - Execute sequentially with configurable concurrency (1-3)
   - Retry individual failures without blocking batch

2. Add to Operational config:
```json
{
  "dolt": {
    "max_concurrent_writes": 2,
    "write_queue_timeout_seconds": 30
  }
}
```

**Files modified**:
- `internal/config/types.go` — added `MaxConcurrentWrites` and `WriteQueueTimeoutSeconds` fields to `DoltThresholds` struct
- `internal/config/operational.go` — added `DefaultDoltMaxConcurrentWrites = 2` and `DefaultDoltWriteQueueTimeout = 30s` constants; added `MaxConcurrentWritesV()` and `WriteQueueTimeoutD()` nil-safe accessor methods
- New: `internal/polecat/writequeue.go` — `DoltWriteQueue` type with semaphore-based concurrency limiting, `Acquire`/`Execute`/`ExecuteWithRetry` methods, `NewDoltWriteQueueFromConfig` factory
- `internal/polecat/manager.go` — added `writeQueue *DoltWriteQueue` field to Manager struct with `SetWriteQueue()`/`GetWriteQueue()` methods; modified `createAgentBeadWithRetry()` and `SetAgentStateWithRetry()` to route writes through queue when active
- `internal/cmd/sling_batch.go` — added `batchWriteQueue` package-level variable; creates `DoltWriteQueue` from config before batch loop, clears via defer
- `internal/cmd/polecat_spawn.go` — injects `batchWriteQueue` into polecat Manager during `SpawnPolecatForSling()` when active

**Delivered**:
- `DoltWriteQueue` type with counting semaphore for configurable concurrent write limiting (default 2)
- Timeout-based acquisition prevents indefinite blocking (default 30s)
- `Execute()` convenience method for single write operations with automatic release
- `ExecuteWithRetry()` method with exponential backoff for manifest contention errors, re-acquires semaphore between retries
- `NewDoltWriteQueueFromConfig()` factory loads settings from operational config via workspace resolution
- `Stats()` method for diagnostics (pending, active, capacity)
- Transparent integration: single-spawn operations bypass queue (writeQueue == nil), batch spawns serialize through it
- `BD_DOLT_AUTO_COMMIT=off` retained as complementary mitigation; write queue provides additional serialization layer
- Two new `DoltThresholds` config fields with nil-safe accessors following existing patterns

**Effort**: Medium (2-3 days)

---

#### P4.4: Merge Settings Unification ✅ COMPLETED

**Problem**: Interactive and autonomous Claude settings files are 95% identical. The only difference is SessionStart hook (autonomous adds `gt mail check --inject`). This means maintenance burden and divergence risk.

**Solution**: Single base config with role-type overlay.

**Status**: Implemented 2026-03-08. All components delivered:

**Implementation**:

1. Create `settings-base.json` with all shared hooks
2. Role-type overlay applied at install time:
   - Autonomous: append `gt mail check --inject` to SessionStart
   - Interactive: use base SessionStart as-is
3. Reduce from 2 files to 1 base + programmatic overlay

**Files modified**:
- `internal/claude/config/settings-base.json` — new single base config (replaces `settings-autonomous.json` and `settings-interactive.json`)
- `internal/claude/settings.go` — reads base template, applies autonomous overlay via `applyAutonomousOverlay()` which programmatically appends mail injection to SessionStart hook; updated embed directive from `config/*.json` to `config/settings-base.json`
- `internal/claude/settings_test.go` — updated with tests for autonomous overlay (mail injection present), interactive baseline (no mail injection in SessionStart), overlay idempotency
- `docs/agent-provider-integration.md` — updated references from `settings-autonomous.json` to `settings-base.json`
- `internal/pi/gastown-hooks.js` — updated comment reference
- `internal/omp/gastown-hook.ts` — updated comment reference

**Delivered**:
- Single `settings-base.json` replaces two near-identical files (`settings-autonomous.json` and `settings-interactive.json`)
- `applyAutonomousOverlay()` function — parses base JSON, appends `&& gt mail check --inject` to SessionStart hook command, returns re-serialized JSON
- Overlay is idempotent (checks for existing mail injection before appending)
- `runtime.go` unchanged — overlay is applied in `EnsureSettingsAt()` before writing, no runtime changes needed
- All existing public API preserved: `EnsureSettings()`, `EnsureSettingsAt()`, `EnsureSettingsForRole()`, `EnsureSettingsForRoleAt()`
- Doctor check (`claude_settings_check.go`) unaffected — validates content patterns, not filenames

**Effort**: Low (half day)

---

## Implementation Roadmap

### Phase 1: Cost Safety Net (Week 1-2)
| Item | Priority | Effort | Impact |
|------|----------|--------|--------|
| P0.1 Spending Limits & Kill Switch | P0 | 2-3 days | Prevents runaway billing |
| P0.2 Real-Time Cost Accumulator | P0 | 2-3 days | Live visibility into spend |
| P0.3 Configurable Model Pricing | P0 | 0.5 days | Accuracy for non-standard plans |
| P2.1 Template Deduplication | P2 | 1 day | ~1,500 tokens/session saved |
| P4.4 Settings Unification | P4 | 0.5 days | Maintenance improvement |

**Phase 1 Total**: ~7-8 days
**Expected savings**: 10-20% cost reduction from template optimization + prevents all runaway scenarios

### Phase 2: Observability & Efficiency (Week 3-4)
| Item | Priority | Effort | Impact |
|------|----------|--------|--------|
| P1.1 Token-Level Analytics | P1 | 1-2 days | Cache optimization insights |
| P1.2 Cost-Per-Convoy Attribution | P1 | 1-2 days | Work-level cost visibility |
| P1.3 Predictive Spend Alerts | P1 | 1-2 days | Proactive cost management |
| P2.2 Intelligent Patrol Scaling | P2 | 2-3 days | 30-60% patrol cost reduction |
| P2.3 Idle Agent Auto-Suspension | P2 | 1-2 days | Reduces wasted re-primes |
| P2.4 Smart Context Handoff | P2 | 1-2 days | ~2,000 tokens/handoff saved |

**Phase 2 Total**: ~8-12 days
**Expected savings**: Additional 20-40% cost reduction from patrol scaling + handoff optimization

### Phase 3: Customization & Control (Week 5-7)
| Item | Priority | Effort | Impact |
|------|----------|--------|--------|
| P1.4 Enhanced Feed Dashboard | P1 | 2-3 days | Unified cost + activity view |
| P3.1 Per-Rig Configuration | P3 | 2-3 days | Granular control |
| P3.2 Custom Quality Gates | P3 | 2-3 days | Per-project gates |
| P3.3 User-Editable Molecules | P3 | 2-3 days | Workflow customization |
| P3.4 Scheduling Policies | P3 | 3-5 days | Work-hours, priorities |
| P3.5 Role Template Customization | P3 | 1-2 days | Agent behavior tuning |

**Phase 3 Total**: ~13-19 days

### Phase 4: Architectural Hardening (Week 8)
| Item | Priority | Effort | Impact |
|------|----------|--------|--------|
| P4.1 Prime Hook Race Fix | P4 | 0.5 days | 4-6s latency eliminated |
| P4.2 Pool Reconciliation Cache | P4 | 1 day | O(1) name allocation |
| P4.3 Dolt Contention Mitigation | P4 | 2-3 days | Reliable batch spawning |
| P2.5 Batch Work Coalescing | P2 | 3-5 days | Major savings for small tasks |

**Phase 4 Total**: ~7-10 days

---

## Success Metrics

| Metric | Current Baseline | Phase 1 Target | Phase 2 Target | Phase 4 Target |
|--------|-----------------|----------------|----------------|----------------|
| Daily spend visibility | Post-hoc only | Real-time | Predictive | Predictive + attributed |
| Spending limit enforcement | None | Hard limits | Smart limits | Budget-aware scheduling |
| Tokens per session startup | ~3,000 | ~2,000 | ~1,500 | ~1,500 |
| Patrol cost (idle town) | ~$2-5/hour | ~$2-5/hour | ~$0.50-1/hour | ~$0.25-0.50/hour |
| Patrol cost (active town) | ~$2-5/hour | ~$2-5/hour | ~$2-5/hour | ~$2-5/hour |
| Handoff token overhead | ~4,000 | ~3,000 | ~2,000 | ~2,000 |
| Session start latency | 4-6s (hook race) | 4-6s | 4-6s | <1s |
| User-configurable knobs | ~50 | ~55 | ~70 | ~85 |
| Per-rig configuration | None | None | Partial | Full |

---

## Risks and Mitigations

| Risk | Likelihood | Impact | Mitigation |
|------|-----------|--------|------------|
| Kill switch accidentally triggered by false cost reading | Medium | High — stops all work | Add confirmation prompt; `warn_only` as default action; require `--force` for `kill_all` |
| Template reduction breaks agent behavior | Low | Medium | A/B test with subset of agents; keep full templates as fallback |
| Patrol scaling too aggressive — misses stuck agents | Medium | Medium | Minimum patrol frequency floor; stuck-agent detection as separate high-priority check |
| Per-rig config complexity explosion | Low | Low | Sensible defaults; `gt config validate` command |
| Dolt write queue adds latency to batch spawns | Low | Low | Configurable concurrency; bypass for single-sling operations |

---

## Dependencies

- **Beads SDK**: Token-level analytics (P1.1) requires transcript parsing — already implemented, needs extension
- **Claude Code hooks**: Spending limit enforcement (P0.1) relies on Stop hook reliability
- **Dolt server**: Cost recording requires Dolt availability — should fail open (record to file, sync later)
- **tmux**: All session management depends on tmux — existing dependency, no new risk

---

## Non-Goals

- **Direct Anthropic API integration**: City17's architecture delegates all LLM calls to Claude Code. This PRD does not propose bypassing Claude Code for direct API access.
- **Multi-provider cost normalization**: While City17 supports multiple agent runtimes (Gemini, Codex, etc.), this PRD focuses on Claude cost optimization. Other providers can follow the same patterns later.
- **Automatic model selection**: Choosing the optimal model per-task (e.g., haiku for simple fixes, opus for complex architecture) is a future consideration. This PRD provides the configuration knobs; model selection intelligence is a separate effort.
- **UI redesign**: The web dashboard and feed TUI improvements are incremental. A full dashboard redesign is out of scope.
