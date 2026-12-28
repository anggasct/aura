package wallclock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	MinCheckInterval      = 15 * time.Minute
	maxCheckTimesPerDay   = 12
	maxCheckOnceAheadYear = 5
	maxCheckScanDays      = 4000
)

var allowedCheckIntervalMinutes = map[int]bool{
	15:   true,
	30:   true,
	60:   true,
	120:  true,
	180:  true,
	240:  true,
	360:  true,
	480:  true,
	720:  true,
	1440: true,
}

var canonicalCheckDaysOrder = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

var checkWeekdayParseMap = map[string]string{
	"mon": "mon", "monday": "mon", "senin": "mon",
	"tue": "tue", "tuesday": "tue", "selasa": "tue",
	"wed": "wed", "wednesday": "wed", "rabu": "wed",
	"thu": "thu", "thursday": "thu", "kamis": "thu",
	"fri": "fri", "friday": "fri", "jumat": "fri",
	"sat": "sat", "saturday": "sat", "sabtu": "sat",
	"sun": "sun", "sunday": "sun", "minggu": "sun",
}

var checkDayToWeekday = map[string]time.Weekday{
	"sun": time.Sunday,
	"mon": time.Monday,
	"tue": time.Tuesday,
	"wed": time.Wednesday,
	"thu": time.Thursday,
	"fri": time.Friday,
	"sat": time.Saturday,
}

var checkDayLabel = map[string]string{
	"mon": "Monday",
	"tue": "Tuesday",
	"wed": "Wednesday",
	"thu": "Thursday",
	"fri": "Friday",
	"sat": "Saturday",
	"sun": "Sunday",
}

type CheckWhen struct {
	Kind         string   `json:"kind"`
	Date         string   `json:"date,omitempty"`
	Time         string   `json:"time,omitempty"`
	FireAtUTC    string   `json:"fire_at_utc,omitempty"`
	InMinutes    int      `json:"in_minutes,omitempty"`
	Times        []string `json:"times,omitempty"`
	Days         []string `json:"days,omitempty"`
	Day          string   `json:"day,omitempty"`
	EveryMinutes int      `json:"every_minutes,omitempty"`
	From         string   `json:"from,omitempty"`
	To           string   `json:"to,omitempty"`
}

func parseCheckWhen(raw string) (CheckWhen, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return CheckWhen{}, errors.New("when specification must not be empty")
	}
	var w CheckWhen
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return CheckWhen{}, fmt.Errorf("invalid when specification JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return CheckWhen{}, errors.New("when specification must contain a single JSON object")
	}
	return w, nil
}

func validateCheckTimes(times []string) ([]string, time.Duration, error) {
	if len(times) == 0 || len(times) > maxCheckTimesPerDay {
		return nil, 0, fmt.Errorf("times must contain between 1 and %d entries", maxCheckTimesPerDay)
	}
	type slot struct {
		mins int
		text string
	}
	slots := make([]slot, 0, len(times))
	for _, raw := range times {
		t := strings.TrimSpace(raw)
		h, m, ok := ParseHourMinute(t)
		if !ok {
			return nil, 0, fmt.Errorf("time %q must be 24-hour HH:MM", raw)
		}
		slots = append(slots, slot{mins: h*60 + m, text: fmt.Sprintf("%02d:%02d", h, m)})
	}
	slices.SortFunc(slots, func(a, b slot) int { return a.mins - b.mins })
	dedup := make([]slot, 0, len(slots))
	for _, s := range slots {
		if len(dedup) > 0 && dedup[len(dedup)-1].mins == s.mins {
			continue
		}
		dedup = append(dedup, s)
	}
	minGapMins := 24 * 60
	for i := 1; i < len(dedup); i++ {
		gap := dedup[i].mins - dedup[i-1].mins
		if gap < int(MinCheckInterval/time.Minute) {
			return nil, 0, errors.New("times must be at least 15 minutes apart")
		}
		if gap < minGapMins {
			minGapMins = gap
		}
	}
	if len(dedup) > 1 {
		wrap := 24*60 - dedup[len(dedup)-1].mins + dedup[0].mins
		if wrap < int(MinCheckInterval/time.Minute) {
			return nil, 0, errors.New("times must be at least 15 minutes apart across midnight")
		}
		if wrap < minGapMins {
			minGapMins = wrap
		}
	}
	out := make([]string, len(dedup))
	for i, s := range dedup {
		out[i] = s.text
	}
	return out, time.Duration(minGapMins) * time.Minute, nil
}

func validateCheckDays(days []string) ([]string, error) {
	if len(days) == 0 {
		return nil, errors.New("days must not be empty")
	}
	seen := make(map[string]bool, len(days))
	for _, raw := range days {
		norm, ok := checkWeekdayParseMap[strings.ToLower(strings.TrimSpace(raw))]
		if !ok {
			return nil, fmt.Errorf("unknown weekday %q", raw)
		}
		seen[norm] = true
	}
	out := make([]string, 0, len(seen))
	for _, d := range canonicalCheckDaysOrder {
		if seen[d] {
			out = append(out, d)
		}
	}
	return out, nil
}

func minWeeklyDayGapDays(days []string) int {
	if len(days) <= 1 {
		return 7
	}
	indices := make([]int, 0, len(days))
	for _, d := range days {
		idx := slices.Index(canonicalCheckDaysOrder, d)
		if idx >= 0 {
			indices = append(indices, idx)
		}
	}
	slices.Sort(indices)
	best := 7
	for i := 1; i < len(indices); i++ {
		if g := indices[i] - indices[i-1]; g < best {
			best = g
		}
	}
	if wrap := 7 - indices[len(indices)-1] + indices[0]; wrap < best {
		best = wrap
	}
	return best
}

func ValidateCheckCadenceJSON(raw string, now time.Time, loc *time.Location) (string, time.Duration, error) {
	if loc == nil {
		loc = time.UTC
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	w, err := parseCheckWhen(raw)
	if err != nil {
		return "", 0, err
	}
	var canonical CheckWhen
	var minInterval time.Duration
	switch strings.ToLower(strings.TrimSpace(w.Kind)) {
	case "once":
		var fireAt time.Time
		switch {
		case w.InMinutes != 0:
			if w.Date != "" || w.Time != "" || w.FireAtUTC != "" {
				return "", 0, errors.New("in_minutes cannot be combined with explicit date, time, or fire_at_utc")
			}
			if w.InMinutes < 15 || w.InMinutes > 525600 {
				return "", 0, errors.New("once check cadence in_minutes must be between 15 and 525600")
			}
			fireAt = now.UTC().Add(time.Duration(w.InMinutes) * time.Minute)
			canonical = CheckWhen{Kind: "once", FireAtUTC: fireAt.Format(time.RFC3339)}
		case strings.TrimSpace(w.FireAtUTC) != "":
			if w.Date != "" || w.Time != "" {
				return "", 0, errors.New("fire_at_utc cannot be combined with date or time")
			}
			parsed, perr := time.Parse(time.RFC3339, strings.TrimSpace(w.FireAtUTC))
			if perr != nil {
				parsed, perr = time.Parse(time.RFC3339Nano, strings.TrimSpace(w.FireAtUTC))
				if perr != nil {
					return "", 0, errors.New("fire_at_utc must be RFC3339")
				}
			}
			fireAt = parsed.UTC()
			canonical = CheckWhen{Kind: "once", FireAtUTC: fireAt.Format(time.RFC3339)}
		default:
			if len(w.Date) != 10 || w.Date[4] != '-' || w.Date[7] != '-' {
				return "", 0, errors.New("once check cadence requires YYYY-MM-DD date and HH:MM time or fire_at_utc")
			}
			parsedDate, derr := time.Parse("2006-01-02", w.Date)
			if derr != nil || parsedDate.Format("2006-01-02") != w.Date {
				return "", 0, fmt.Errorf("invalid date %q", w.Date)
			}
			h, m, ok := ParseHourMinute(strings.TrimSpace(w.Time))
			if !ok {
				return "", 0, fmt.Errorf("time %q must be 24-hour HH:MM", w.Time)
			}
			fireAt = ResolveLocalInstant(loc, parsedDate.Year(), parsedDate.Month(), parsedDate.Day(), h, m).UTC()
			canonical = CheckWhen{Kind: "once", Date: w.Date, Time: fmt.Sprintf("%02d:%02d", h, m)}
		}
		if fireAt.After(now.UTC().AddDate(maxCheckOnceAheadYear, 0, 0)) {
			return "", 0, errors.New("once check cadence exceeds 5 years ahead")
		}
		minInterval = 365 * 24 * time.Hour
	case "daily":
		times, gap, terr := validateCheckTimes(w.Times)
		if terr != nil {
			return "", 0, terr
		}
		canonical = CheckWhen{Kind: "daily", Times: times}
		minInterval = gap
	case "weekly":
		days, derr := validateCheckDays(w.Days)
		if derr != nil {
			return "", 0, derr
		}
		times, dayGap, terr := validateCheckTimes(w.Times)
		if terr != nil {
			return "", 0, terr
		}
		canonical = CheckWhen{Kind: "weekly", Days: days, Times: times}
		if len(times) > 1 {
			minInterval = dayGap
		} else {
			minInterval = time.Duration(minWeeklyDayGapDays(days)) * 24 * time.Hour
		}
	case "monthly":
		dayStr := strings.ToLower(strings.TrimSpace(w.Day))
		if dayStr != "last" {
			n, cerr := strconv.Atoi(dayStr)
			if cerr != nil || n < 1 || n > 28 {
				return "", 0, errors.New("monthly day must be 1 to 28 or last")
			}
			dayStr = strconv.Itoa(n)
		}
		times, dayGap, terr := validateCheckTimes(w.Times)
		if terr != nil {
			return "", 0, terr
		}
		canonical = CheckWhen{Kind: "monthly", Day: dayStr, Times: times}
		if len(times) > 1 {
			minInterval = dayGap
		} else {
			minInterval = 28 * 24 * time.Hour
		}
	case "interval":
		if !allowedCheckIntervalMinutes[w.EveryMinutes] {
			return "", 0, errors.New("every_minutes must be one of 15, 30, 60, 120, 180, 240, 360, 480, 720, 1440")
		}
		canonical = CheckWhen{Kind: "interval", EveryMinutes: w.EveryMinutes}
		if len(w.Days) > 0 {
			days, derr := validateCheckDays(w.Days)
			if derr != nil {
				return "", 0, derr
			}
			canonical.Days = days
		}
		from := strings.TrimSpace(w.From)
		to := strings.TrimSpace(w.To)
		if (from == "") != (to == "") {
			return "", 0, errors.New("interval from and to must both be set or both be empty")
		}
		if from != "" {
			fh, fm, ok := ParseHourMinute(from)
			if !ok {
				return "", 0, fmt.Errorf("interval from %q must be 24-hour HH:MM", w.From)
			}
			th, tm, ok := ParseHourMinute(to)
			if !ok {
				return "", 0, fmt.Errorf("interval to %q must be 24-hour HH:MM", w.To)
			}
			canonical.From = fmt.Sprintf("%02d:%02d", fh, fm)
			canonical.To = fmt.Sprintf("%02d:%02d", th, tm)
		}
		minInterval = time.Duration(w.EveryMinutes) * time.Minute
	default:
		return "", 0, fmt.Errorf("unsupported check cadence kind %q", w.Kind)
	}
	if minInterval < MinCheckInterval {
		return "", 0, errors.New("check cadence interval must be at least 15 minutes")
	}
	encoded, merr := json.Marshal(canonical)
	if merr != nil {
		return "", 0, merr
	}
	return string(encoded), minInterval, nil
}

func MinIntervalFromWhenJSON(raw string) (time.Duration, error) {
	_, minInterval, err := ValidateCheckCadenceJSON(raw, time.Now().UTC(), time.UTC)
	return minInterval, err
}

func MinIntervalFromScheduleExpr(expr string) (time.Duration, bool) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return 0, false
	}
	if strings.HasPrefix(trimmed, "daily@") || (len(trimmed) == 5 && trimmed[2] == ':') {
		return 24 * time.Hour, true
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

func NextCheckFire(raw string, loc *time.Location, after time.Time) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	w, err := parseCheckWhen(raw)
	if err != nil {
		return time.Time{}, err
	}
	afterUTC := after.UTC()
	switch strings.ToLower(strings.TrimSpace(w.Kind)) {
	case "once":
		var fire time.Time
		if strings.TrimSpace(w.FireAtUTC) != "" {
			parsed, perr := time.Parse(time.RFC3339, strings.TrimSpace(w.FireAtUTC))
			if perr != nil {
				parsed, perr = time.Parse(time.RFC3339Nano, strings.TrimSpace(w.FireAtUTC))
				if perr != nil {
					return time.Time{}, perr
				}
			}
			fire = parsed.UTC()
		} else {
			parsedDate, derr := time.Parse("2006-01-02", w.Date)
			if derr != nil {
				return time.Time{}, derr
			}
			h, m, ok := ParseHourMinute(w.Time)
			if !ok {
				return time.Time{}, errors.New("invalid once time")
			}
			fire = ResolveLocalInstant(loc, parsedDate.Year(), parsedDate.Month(), parsedDate.Day(), h, m).UTC()
		}
		if fire.After(afterUTC) {
			return fire, nil
		}
		return time.Time{}, nil
	case "daily":
		return nextCheckTimesFire(w.Times, nil, 0, false, loc, afterUTC), nil
	case "weekly":
		return nextCheckTimesFire(w.Times, w.Days, 0, false, loc, afterUTC), nil
	case "monthly":
		if strings.EqualFold(w.Day, "last") {
			return nextCheckTimesFire(w.Times, nil, 0, true, loc, afterUTC), nil
		}
		dayNum, cerr := strconv.Atoi(w.Day)
		if cerr != nil {
			return time.Time{}, cerr
		}
		return nextCheckTimesFire(w.Times, nil, dayNum, false, loc, afterUTC), nil
	case "interval":
		return nextCheckIntervalFire(&w, loc, afterUTC), nil
	default:
		return time.Time{}, fmt.Errorf("unsupported check cadence kind %q", w.Kind)
	}
}

func checkDayAllowed(wd time.Weekday, days []string) bool {
	if len(days) == 0 {
		return true
	}
	for _, d := range days {
		if checkDayToWeekday[d] == wd {
			return true
		}
	}
	return false
}

func nextCheckTimesFire(times, days []string, monthDay int, monthLast bool, loc *time.Location, afterUTC time.Time) time.Time {
	localAfter := afterUTC.In(loc)
	startYear, startMonth, startDay := localAfter.Date()
	for offset := range maxCheckScanDays {
		cur := time.Date(startYear, startMonth, startDay+offset, 0, 0, 0, 0, loc)
		y, mo, d := cur.Date()
		if len(days) > 0 && !checkDayAllowed(cur.Weekday(), days) {
			continue
		}
		if monthLast {
			last := time.Date(y, mo+1, 0, 0, 0, 0, 0, time.UTC).Day()
			if d != last {
				continue
			}
		} else if monthDay > 0 && d != monthDay {
			continue
		}
		var best time.Time
		for _, tStr := range times {
			h, m, ok := ParseHourMinute(tStr)
			if !ok {
				continue
			}
			inst := ResolveLocalInstant(loc, y, mo, d, h, m).UTC()
			if inst.After(afterUTC) && (best.IsZero() || inst.Before(best)) {
				best = inst
			}
		}
		if !best.IsZero() {
			return best
		}
	}
	return time.Time{}
}

func nextCheckIntervalFire(w *CheckWhen, loc *time.Location, afterUTC time.Time) time.Time {
	stepMins := w.EveryMinutes
	if stepMins <= 0 {
		return time.Time{}
	}
	localAfter := afterUTC.In(loc)
	startYear, startMonth, startDay := localAfter.Date()
	hasWindow := w.From != "" && w.To != ""
	var fromMins, toMins int
	if hasWindow {
		fh, fm, ok1 := ParseHourMinute(w.From)
		th, tm, ok2 := ParseHourMinute(w.To)
		if !ok1 || !ok2 {
			return time.Time{}
		}
		fromMins = fh*60 + fm
		toMins = th*60 + tm
	}
	var best time.Time
	for offset := -1; offset < maxCheckScanDays; offset++ {
		cur := time.Date(startYear, startMonth, startDay+offset, 0, 0, 0, 0, loc)
		y, mo, d := cur.Date()
		if len(w.Days) > 0 && !checkDayAllowed(cur.Weekday(), w.Days) {
			continue
		}
		if !hasWindow {
			for m := 0; m < 24*60; m += stepMins {
				inst := ResolveLocalInstant(loc, y, mo, d, m/60, m%60).UTC()
				if inst.After(afterUTC) && (best.IsZero() || inst.Before(best)) {
					best = inst
				}
			}
		} else {
			span := toMins - fromMins
			if toMins < fromMins {
				span = (24*60 - fromMins) + toMins
			}
			for delta := 0; delta <= span; delta += stepMins {
				total := fromMins + delta
				dayShift := total / (24 * 60)
				rem := total % (24 * 60)
				target := time.Date(y, mo, d+dayShift, 0, 0, 0, 0, loc)
				ty, tmo, td := target.Date()
				inst := ResolveLocalInstant(loc, ty, tmo, td, rem/60, rem%60).UTC()
				if inst.After(afterUTC) && (best.IsZero() || inst.Before(best)) {
					best = inst
				}
			}
		}
		if !best.IsZero() && offset >= 1 {
			return best
		}
	}
	return best
}

func IsCadenceDue(raw string, loc *time.Location, lastFired, createdAt, now time.Time) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	base := lastFired
	if base.IsZero() {
		base = createdAt
	}
	if base.IsZero() {
		base = now.Add(-time.Second)
	}
	next, err := NextCheckFire(raw, loc, base)
	if err != nil || next.IsZero() {
		return false
	}
	return !now.UTC().Before(next)
}

func FormatCheckCadence(raw string, loc *time.Location, now time.Time) string {
	w, err := parseCheckWhen(raw)
	if err != nil {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	switch strings.ToLower(strings.TrimSpace(w.Kind)) {
	case "once":
		next, nerr := NextCheckFire(raw, loc, now.Add(-365*24*time.Hour))
		if nerr == nil && !next.IsZero() {
			return next.In(loc).Format("Monday 2 January at 15:04")
		}
		return "Once"
	case "daily":
		return "Every day at " + strings.Join(w.Times, ", ")
	case "weekly":
		dayNames := make([]string, 0, len(w.Days))
		for _, d := range w.Days {
			if lbl, ok := checkDayLabel[d]; ok {
				dayNames = append(dayNames, lbl)
			}
		}
		return "Every " + strings.Join(dayNames, ", ") + " at " + strings.Join(w.Times, ", ")
	case "monthly":
		dayLabel := w.Day
		if dayLabel == "last" {
			dayLabel = "last day"
		}
		return "Every " + dayLabel + " of the month at " + strings.Join(w.Times, ", ")
	case "interval":
		var base string
		switch w.EveryMinutes {
		case 60:
			base = "Every hour"
		case 1440:
			base = "Every day"
		default:
			if w.EveryMinutes%60 == 0 {
				base = fmt.Sprintf("Every %d hours", w.EveryMinutes/60)
			} else {
				base = fmt.Sprintf("Every %d minutes", w.EveryMinutes)
			}
		}
		if w.From != "" && w.To != "" {
			base += fmt.Sprintf(", from %s to %s", w.From, w.To)
		}
		return base
	default:
		return ""
	}
}
