package site

import (
	"encoding/json"
	"strings"
	"time"

	"xlyra/server/internal/oauth"
)

type QuotaWindow struct {
	Remaining float64
	ResetAt   time.Time
	Length    time.Duration
}

func QuotaWindowsFromUsage(raw []byte) []QuotaWindow {
	var payload map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	windows := []QuotaWindow{}
	for _, name := range []string{"five_hour", "weekly"} {
		window, ok := payload[name].(map[string]any)
		if !ok {
			continue
		}
		remaining, resetAt, ok := oauth.QuotaWindowRemaining(window)
		if !ok {
			continue
		}
		seconds, _ := window["limit_window_seconds"].(float64)
		length := time.Duration(seconds) * time.Second
		if length <= 0 {
			length = quotaWindowLength(name)
		}
		windows = append(windows, QuotaWindow{Remaining: remaining / 100, ResetAt: resetAt, Length: length})
	}
	for _, entry := range entriesFromUsage(raw) {
		if entry.Unlimited || entry.Remaining == nil {
			continue
		}
		var remaining float64
		switch {
		case entry.Limit != nil && *entry.Limit > 0:
			remaining = *entry.Remaining / *entry.Limit
		case strings.EqualFold(strings.TrimSpace(entry.Unit), "percent"):
			remaining = *entry.Remaining / 100
		default:
			continue
		}
		window := QuotaWindow{Remaining: remaining, Length: quotaWindowLength(entry.Label + " " + entry.Name)}
		if entry.ResetAt != nil {
			window.ResetAt, _ = time.Parse(time.RFC3339Nano, strings.TrimSpace(*entry.ResetAt))
		}
		windows = append(windows, window)
	}
	if status, _ := payload["quota_status"].(string); status == "ok" && payload["unit"] == "percent" {
		if remaining, ok := payload["remaining"].(float64); ok {
			period, _ := payload["period_type"].(string)
			window := QuotaWindow{Remaining: remaining / 100, Length: quotaWindowLength(period)}
			if end, ok := payload["period_end"].(string); ok {
				window.ResetAt, _ = time.Parse(time.RFC3339Nano, strings.TrimSpace(end))
			}
			windows = append(windows, window)
		}
	}
	return windows
}

func quotaWindowLength(name string) time.Duration {
	name = strings.ToLower(name)
	switch {
	case strings.Contains(name, "month"):
		return 30 * 24 * time.Hour
	case strings.Contains(name, "week"), strings.Contains(name, "seven_day"):
		return 7 * 24 * time.Hour
	case strings.Contains(name, "daily"):
		return 24 * time.Hour
	}
	return 0
}
