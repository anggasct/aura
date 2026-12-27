package usage

import (
	"strings"
	"time"
)

type WindowBounds struct {
	Day        string
	Month      string
	DayStart   time.Time
	DayReset   time.Time
	MonthStart time.Time
	MonthReset time.Time
}

func ResolveLocation(tz string) *time.Location {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}

func WindowFor(now time.Time, loc *time.Location) WindowBounds {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	y, m, d := local.Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	dayReset := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	monthStart := time.Date(y, m, 1, 0, 0, 0, 0, loc)
	monthReset := time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
	return WindowBounds{
		Day:        local.Format("2006-01-02"),
		Month:      local.Format("2006-01"),
		DayStart:   dayStart.UTC(),
		DayReset:   dayReset.UTC(),
		MonthStart: monthStart.UTC(),
		MonthReset: monthReset.UTC(),
	}
}

const (
	BotScopePrefix            = "bot:"
	BotTestScopePrefix        = "bot-test:"
	DefaultBotUnpricedAnswers = 500
)

func DayWindow(now time.Time, loc *time.Location) string {
	return WindowFor(now, loc).Day
}

func BotScopeKey(botID string, now time.Time, loc *time.Location) string {
	trimmed := strings.TrimSpace(botID)
	if trimmed == "" {
		return ""
	}
	return BotScopePrefix + trimmed + ":" + DayWindow(now, loc)
}

func IsBotScopeKey(scopeKey string) bool {
	trimmed := strings.TrimSpace(scopeKey)
	return strings.HasPrefix(trimmed, BotScopePrefix) || strings.HasPrefix(trimmed, BotTestScopePrefix)
}
