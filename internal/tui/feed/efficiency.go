package feed

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// EfficiencyData holds aggregated cost/efficiency metrics for the efficiency panel.
type EfficiencyData struct {
	// From forecast
	BurnRatePerHour float64
	TodaySpend      float64
	DailyLimit      float64
	ProjectedDaily  float64
	Status          string // "on_pace", "warning", "over_limit"

	// From live snapshot
	ActivePolecats int
	IdlePolecats   int
	TotalSessions  int

	// From analyze (today)
	CacheHitRate float64
	AvgSession   float64
	Sessions     int

	// Refinery stats from live snapshot
	RefineryQueued int

	FetchedAt time.Time
}

// efficiencyUpdateMsg is sent when efficiency data is refreshed.
type efficiencyUpdateMsg struct {
	data *EfficiencyData
}

// fetchEfficiency returns a command that fetches efficiency metrics.
func (m *Model) fetchEfficiency() func() EfficiencyData {
	return func() EfficiencyData {
		data := EfficiencyData{FetchedAt: time.Now()}

		// Read live cost snapshot from file (same approach as loadLiveCosts)
		data.loadFromLiveSnapshot()

		// Shell out to gt costs forecast --json for burn rate
		data.loadFromForecast()

		// Shell out to gt costs analyze --json --days 1 for cache hit rate
		data.loadFromAnalyze()

		return data
	}
}

// loadFromLiveSnapshot reads costs-live.json for session counts.
func (d *EfficiencyData) loadFromLiveSnapshot() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}

	dataDir := os.Getenv("GT_HOME")
	if dataDir != "" {
		dataDir = filepath.Join(dataDir, ".gt")
	} else {
		dataDir = filepath.Join(home, ".gt")
	}

	livePath := filepath.Join(dataDir, "costs-live.json")
	data, err := os.ReadFile(livePath)
	if err != nil {
		return
	}

	var snapshot struct {
		Timestamp time.Time `json:"timestamp"`
		Sessions  []struct {
			Session string  `json:"session"`
			Role    string  `json:"role"`
			CostUSD float64 `json:"cost_usd"`
			Running bool    `json:"running"`
		} `json:"sessions"`
		TotalLive  float64 `json:"total_live_usd"`
		TotalToday float64 `json:"total_today_usd"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return
	}

	// Skip if stale (>60s)
	if time.Since(snapshot.Timestamp) > 60*time.Second {
		return
	}

	for _, s := range snapshot.Sessions {
		d.TotalSessions++
		switch s.Role {
		case "polecat":
			if s.Running {
				d.ActivePolecats++
			} else {
				d.IdlePolecats++
			}
		case "refinery":
			// Count refinery sessions
		}
	}
}

// loadFromForecast shells out to gt costs forecast --json.
func (d *EfficiencyData) loadFromForecast() {
	out, err := exec.Command("gt", "costs", "forecast", "--json").Output()
	if err != nil {
		return
	}

	var forecast struct {
		BurnRatePerHourUSD float64 `json:"burn_rate_per_hour_usd"`
		TodaySoFarUSD      float64 `json:"today_so_far_usd"`
		ProjectedDailyUSD  float64 `json:"projected_daily_usd"`
		DailyLimitUSD      float64 `json:"daily_limit_usd"`
		Status             string  `json:"status"`
		Sessions           int     `json:"sessions"`
		ActiveSessions     int     `json:"active_sessions"`
	}
	if err := json.Unmarshal(out, &forecast); err != nil {
		return
	}

	d.BurnRatePerHour = forecast.BurnRatePerHourUSD
	d.TodaySpend = forecast.TodaySoFarUSD
	d.ProjectedDaily = forecast.ProjectedDailyUSD
	d.DailyLimit = forecast.DailyLimitUSD
	d.Status = forecast.Status
	d.Sessions = forecast.Sessions
	if forecast.ActiveSessions > 0 {
		d.ActivePolecats = forecast.ActiveSessions
	}
}

// loadFromAnalyze shells out to gt costs analyze --json --days 1.
func (d *EfficiencyData) loadFromAnalyze() {
	out, err := exec.Command("gt", "costs", "analyze", "--json", "--days", "1").Output()
	if err != nil {
		return
	}

	var analysis struct {
		TotalCost   float64 `json:"total_cost_usd"`
		Sessions    int     `json:"sessions"`
		TotalTokens struct {
			CacheHitRate float64 `json:"cache_hit_rate"`
		} `json:"total_tokens"`
	}
	if err := json.Unmarshal(out, &analysis); err != nil {
		return
	}

	d.CacheHitRate = analysis.TotalTokens.CacheHitRate
	if analysis.Sessions > 0 {
		d.AvgSession = analysis.TotalCost / float64(analysis.Sessions)
		d.Sessions = analysis.Sessions
	}
}

// renderEfficiencyPanel renders the efficiency panel box.
func (m *Model) renderEfficiencyPanel() string {
	content := m.renderEfficiencyContent()
	return EfficiencyPanelStyle.Width(m.width - 2).Render(content)
}

// renderEfficiencyContent renders the inner content of the efficiency panel.
func (m *Model) renderEfficiencyContent() string {
	title := EfficiencyWarnStyle.Render("EFFICIENCY")

	if m.efficiencyData == nil {
		return title + "  " + EfficiencyLabelStyle.Render("Loading...")
	}

	d := m.efficiencyData
	var parts []string

	// Burn rate
	burnStr := fmt.Sprintf("$%.2f/hr", d.BurnRatePerHour)
	parts = append(parts, EfficiencyLabelStyle.Render("Burn Rate: ")+EfficiencyValueStyle.Render(burnStr))

	// Today's spend vs limit
	todayStr := fmt.Sprintf("$%.2f", d.TodaySpend)
	if d.DailyLimit > 0 {
		todayStr = fmt.Sprintf("$%.2f/$%.2f", d.TodaySpend, d.DailyLimit)
	}
	spendStyle := EfficiencyValueStyle
	if d.Status == "warning" {
		spendStyle = EfficiencyWarnStyle
	} else if d.Status == "over_limit" {
		spendStyle = lipgloss.NewStyle().Foreground(colorError).Bold(true)
	}
	parts = append(parts, EfficiencyLabelStyle.Render("Today: ")+spendStyle.Render(todayStr))

	// Cache hit rate
	if d.CacheHitRate > 0 {
		cacheStr := fmt.Sprintf("%.0f%%", d.CacheHitRate*100)
		cacheStyle := EfficiencyGoodStyle
		if d.CacheHitRate < 0.5 {
			cacheStyle = EfficiencyWarnStyle
		}
		parts = append(parts, EfficiencyLabelStyle.Render("Cache Hit: ")+cacheStyle.Render(cacheStr))
	}

	// Avg session cost
	if d.AvgSession > 0 {
		avgStr := fmt.Sprintf("$%.2f", d.AvgSession)
		parts = append(parts, EfficiencyLabelStyle.Render("Avg Session: ")+EfficiencyValueStyle.Render(avgStr))
	}

	// Polecats
	if d.ActivePolecats > 0 || d.IdlePolecats > 0 {
		pcStr := fmt.Sprintf("%d active", d.ActivePolecats)
		if d.IdlePolecats > 0 {
			pcStr += fmt.Sprintf(", %d idle", d.IdlePolecats)
		}
		parts = append(parts, EfficiencyLabelStyle.Render("Polecats: ")+EfficiencyValueStyle.Render(pcStr))
	}

	// Build single-line or multi-line based on width
	sep := "  "
	line := title + "  " + strings.Join(parts, sep)

	// If too wide, try two lines
	if len(line) > m.width-4 && len(parts) > 2 {
		mid := len(parts) / 2
		line1 := title + "  " + strings.Join(parts[:mid], sep)
		line2 := strings.Repeat(" ", len("EFFICIENCY")+2) + strings.Join(parts[mid:], sep)
		return line1 + "\n" + line2
	}

	return line
}
