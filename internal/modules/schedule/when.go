package schedule

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/wallclock"
)

const (
	WhenOnce     = "once"
	WhenDaily    = "daily"
	WhenWeekly   = "weekly"
	WhenMonthly  = "monthly"
	WhenInterval = "interval"
	WhenCron     = "cron"
)

const (
	maxTimesPerDay    = 12
	minTimeGapMinutes = 15
	maxInMinutes      = 525600
	maxOnceAheadYears = 5
	maxWhenScanDays   = 4000
	ambiguousMinHour  = 7
	ambiguousMaxHour  = 22
	longIntervalMin   = 12 * time.Hour
)

var ErrNoNextFire = errors.New("schedule has no further fires")

var allowedIntervalMinutes = map[int]bool{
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

var canonicalDaysOrder = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

var weekdayParseMap = map[string]string{
	"mon": "mon", "monday": "mon", "senin": "mon",
	"tue": "tue", "tuesday": "tue", "selasa": "tue",
	"wed": "wed", "wednesday": "wed", "rabu": "wed",
	"thu": "thu", "thursday": "thu", "kamis": "thu",
	"fri": "fri", "friday": "fri", "jumat": "fri",
	"sat": "sat", "saturday": "sat", "sabtu": "sat",
	"sun": "sun", "sunday": "sun", "minggu": "sun",
}

var canonicalDayToWeekday = map[string]time.Weekday{
	"sun": time.Sunday,
	"mon": time.Monday,
	"tue": time.Tuesday,
	"wed": time.Wednesday,
	"thu": time.Thursday,
	"fri": time.Friday,
	"sat": time.Saturday,
}

var canonicalDayLabel = map[string]string{
	"mon": "Monday",
	"tue": "Tuesday",
	"wed": "Wednesday",
	"thu": "Thursday",
	"fri": "Friday",
	"sat": "Saturday",
	"sun": "Sunday",
}

var canonicalDayCron = map[string]string{
	"sun": "0",
	"mon": "1",
	"tue": "2",
	"wed": "3",
	"thu": "4",
	"fri": "5",
	"sat": "6",
}

type When struct {
	Kind string `json:"kind"`

	Date            string `json:"date,omitempty"`
	Time            string `json:"time,omitempty"`
	FireAtUTC       string `json:"fire_at_utc,omitempty"`
	InMinutes       int    `json:"in_minutes,omitempty"`
	DayOfMonth      int    `json:"day_of_month,omitempty"`
	Month           int    `json:"month,omitempty"`
	Hour12Ambiguous int    `json:"hour_12_ambiguous,omitempty"`
	DayOnly         bool   `json:"day_only,omitempty"`

	Times []string `json:"times,omitempty"`
	Days  []string `json:"days,omitempty"`
	Day   string   `json:"day,omitempty"`

	EveryMinutes int    `json:"every_minutes,omitempty"`
	From         string `json:"from,omitempty"`
	To           string `json:"to,omitempty"`

	Expr string `json:"expr,omitempty"`
}

func (w *When) IsOnce() bool {
	return w != nil && w.Kind == WhenOnce
}

func ParseWhenJSON(raw string) (When, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return When{}, Errorf(ErrorCodeInvalidArgument, "when specification must not be empty")
	}
	var w When
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return When{}, Errorf(ErrorCodeInvalidArgument, "when specification is not valid JSON: %v", err)
	}
	return w, nil
}

func EncodeWhenJSON(w *When) (string, error) {
	if w == nil {
		return "", Errorf(ErrorCodeInvalidArgument, "when specification must not be nil")
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return "", Errorf(ErrorCodeInvalidArgument, "encode when specification: %v", err)
	}
	return string(raw), nil
}

func WhenDigest(whenJSON string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(whenJSON)))
	return hex.EncodeToString(sum[:8])
}

func WhenFromCron(expr string) When {
	return When{Kind: WhenCron, Expr: strings.TrimSpace(expr)}
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func maxPossibleDaysInMonth(month int) int {
	switch time.Month(month) {
	case time.February:
		return 29
	case time.April, time.June, time.September, time.November:
		return 30
	default:
		return 31
	}
}

func parseStrictDate(raw string) (year int, month time.Month, day int, ok bool) {
	if len(raw) != 10 || raw[4] != '-' || raw[7] != '-' {
		return 0, 0, 0, false
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil || parsed.Format("2006-01-02") != raw {
		return 0, 0, 0, false
	}
	return parsed.Year(), parsed.Month(), parsed.Day(), true
}

func validateTimes(times []string) ([]string, error) {
	if len(times) == 0 || len(times) > maxTimesPerDay {
		return nil, Errorf(ErrorCodeInvalidArgument, "times must contain between 1 and %d entries", maxTimesPerDay)
	}
	type slot struct {
		mins int
		text string
	}
	slots := make([]slot, 0, len(times))
	for _, raw := range times {
		t := strings.TrimSpace(raw)
		h, m, ok := wallclock.ParseHourMinute(t)
		if !ok {
			return nil, Errorf(ErrorCodeInvalidArgument, "time %q must be 24-hour HH:MM", raw)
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
	for i := 1; i < len(dedup); i++ {
		if dedup[i].mins-dedup[i-1].mins < minTimeGapMinutes {
			return nil, Errorf(ErrorCodeInvalidArgument, "times must be at least %d minutes apart", minTimeGapMinutes)
		}
	}
	if len(dedup) > 1 {
		wrapGap := (24*60 - dedup[len(dedup)-1].mins) + dedup[0].mins
		if wrapGap < minTimeGapMinutes {
			return nil, Errorf(ErrorCodeInvalidArgument, "times must be at least %d minutes apart across midnight", minTimeGapMinutes)
		}
	}
	out := make([]string, len(dedup))
	for i, s := range dedup {
		out[i] = s.text
	}
	return out, nil
}

func validateDays(days []string, required bool) ([]string, error) {
	if len(days) == 0 {
		if required {
			return nil, Errorf(ErrorCodeInvalidArgument, "weekly schedule requires at least one day")
		}
		return nil, nil
	}
	seen := make(map[string]bool, len(days))
	for _, raw := range days {
		key, ok := weekdayParseMap[strings.ToLower(strings.TrimSpace(raw))]
		if !ok {
			return nil, Errorf(ErrorCodeInvalidArgument, "unknown weekday %q", raw)
		}
		seen[key] = true
	}
	out := make([]string, 0, len(seen))
	for _, d := range canonicalDaysOrder {
		if seen[d] {
			out = append(out, d)
		}
	}
	return out, nil
}

func ambiguousHourCandidates(hour12 int) []int {
	h1 := hour12 % 12
	h2 := h1 + 12
	var out []int
	if h1 >= ambiguousMinHour && h1 <= ambiguousMaxHour {
		out = append(out, h1)
	}
	if h2 >= ambiguousMinHour && h2 <= ambiguousMaxHour {
		out = append(out, h2)
	}
	return out
}

func resolveOnceWhen(raw *When, loc *time.Location, now time.Time, dayReminderTime string) (When, bool, error) {
	nowUTC := now.UTC()
	hasExplicitFields := raw.Date != "" || raw.Time != "" || raw.DayOfMonth != 0 || raw.Month != 0 || raw.Hour12Ambiguous != 0 || raw.DayOnly

	if raw.InMinutes != 0 {
		if hasExplicitFields || raw.FireAtUTC != "" {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "in_minutes cannot be combined with explicit date, time, or fire_at_utc")
		}
		if raw.InMinutes < 1 || raw.InMinutes > maxInMinutes {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "in_minutes must be between 1 and %d", maxInMinutes)
		}
		fireAt := nowUTC.Truncate(time.Second).Add(time.Duration(raw.InMinutes) * time.Minute)
		return When{Kind: WhenOnce, FireAtUTC: fireAt.Format(time.RFC3339)}, true, nil
	}

	if raw.FireAtUTC != "" {
		if hasExplicitFields {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "fire_at_utc cannot be combined with date or time fields")
		}
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(raw.FireAtUTC))
		if err != nil {
			parsed, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(raw.FireAtUTC))
			if err != nil {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "fire_at_utc must be RFC3339")
			}
		}
		fireAt := parsed.UTC().Truncate(time.Second)
		if !fireAt.After(nowUTC) {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "once time must be in the future")
		}
		if fireAt.After(nowUTC.AddDate(maxOnceAheadYears, 0, 0)) {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "once time must be within %d years", maxOnceAheadYears)
		}
		return When{Kind: WhenOnce, FireAtUTC: fireAt.Format(time.RFC3339)}, true, nil
	}

	if raw.Time != "" && raw.Hour12Ambiguous != 0 {
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "time and hour_12_ambiguous cannot both be set")
	}
	if raw.Date != "" && (raw.DayOfMonth != 0 || raw.Month != 0) {
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "date cannot be combined with day_of_month or month")
	}
	if raw.Month != 0 && raw.DayOfMonth == 0 {
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "month requires day_of_month")
	}

	defH, defM, ok := wallclock.ParseHourMinute(dayReminderTime)
	if !ok {
		defH, defM = 8, 0
	}

	hasTime := false
	explicitH, explicitM := 0, 0
	var ambigHours []int
	ring := true

	switch {
	case raw.Time != "":
		h, m, valid := wallclock.ParseHourMinute(strings.TrimSpace(raw.Time))
		if !valid {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "time %q must be 24-hour HH:MM", raw.Time)
		}
		hasTime = true
		explicitH, explicitM = h, m
	case raw.Hour12Ambiguous != 0:
		if raw.Hour12Ambiguous < 1 || raw.Hour12Ambiguous > 12 {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "hour_12_ambiguous must be between 1 and 12")
		}
		hasTime = true
		ambigHours = ambiguousHourCandidates(raw.Hour12Ambiguous)
	default:
		ring = false
	}

	localNow := nowUTC.In(loc)
	nowY, nowM, nowD := localNow.Date()
	maxInstant := nowUTC.AddDate(maxOnceAheadYears, 0, 0)

	resolveOnDate := func(y int, m time.Month, d int, allowTodayFallback bool) (When, bool, error) {
		isToday := y == nowY && m == nowM && d == nowD
		if !hasTime {
			if isToday {
				defInst := wallclock.ResolveLocalInstant(loc, y, m, d, defH, defM)
				if defInst.After(nowUTC) {
					return When{
						Kind: WhenOnce,
						Date: fmt.Sprintf("%04d-%02d-%02d", y, m, d),
						Time: fmt.Sprintf("%02d:%02d", defH, defM),
					}, true, nil
				}
				if allowTodayFallback {
					plus1h := nowUTC.Truncate(time.Second).Add(time.Hour)
					return When{Kind: WhenOnce, FireAtUTC: plus1h.Format(time.RFC3339)}, true, nil
				}
				return When{}, false, nil
			}
			inst := wallclock.ResolveLocalInstant(loc, y, m, d, defH, defM)
			if !inst.After(nowUTC) {
				return When{}, false, nil
			}
			if inst.After(maxInstant) {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "once time must be within %d years", maxOnceAheadYears)
			}
			return When{
				Kind: WhenOnce,
				Date: fmt.Sprintf("%04d-%02d-%02d", y, m, d),
				Time: fmt.Sprintf("%02d:%02d", defH, defM),
			}, true, nil
		}
		if len(ambigHours) > 0 {
			for _, h := range ambigHours {
				inst := wallclock.ResolveLocalInstant(loc, y, m, d, h, 0)
				if inst.After(nowUTC) {
					if inst.After(maxInstant) {
						return When{}, false, Errorf(ErrorCodeInvalidArgument, "once time must be within %d years", maxOnceAheadYears)
					}
					return When{
						Kind: WhenOnce,
						Date: fmt.Sprintf("%04d-%02d-%02d", y, m, d),
						Time: fmt.Sprintf("%02d:00", h),
					}, true, nil
				}
			}
			return When{}, false, nil
		}
		inst := wallclock.ResolveLocalInstant(loc, y, m, d, explicitH, explicitM)
		if !inst.After(nowUTC) {
			return When{}, false, nil
		}
		if inst.After(maxInstant) {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "once time must be within %d years", maxOnceAheadYears)
		}
		return When{
			Kind: WhenOnce,
			Date: fmt.Sprintf("%04d-%02d-%02d", y, m, d),
			Time: fmt.Sprintf("%02d:%02d", explicitH, explicitM),
		}, true, nil
	}

	if raw.Date != "" {
		y, m, d, valid := parseStrictDate(strings.TrimSpace(raw.Date))
		if !valid {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "date %q is not a valid calendar date", raw.Date)
		}
		resolved, ok, err := resolveOnDate(y, m, d, true)
		if err != nil {
			return When{}, false, err
		}
		if !ok {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "once date and time must be in the future")
		}
		return resolved, ring, nil
	}

	if raw.DayOfMonth != 0 {
		if raw.DayOfMonth < 1 || raw.DayOfMonth > 31 {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "day_of_month must be between 1 and 31")
		}
		if raw.Month != 0 {
			if raw.Month < 1 || raw.Month > 12 {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "month must be between 1 and 12")
			}
			if raw.DayOfMonth > maxPossibleDaysInMonth(raw.Month) {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "day %d does not exist in month %d", raw.DayOfMonth, raw.Month)
			}
			targetMonth := time.Month(raw.Month)
			for offsetYear := range 9 {
				y := nowY + offsetYear
				if raw.DayOfMonth > daysInMonth(y, targetMonth) {
					continue
				}
				resolved, ok, err := resolveOnDate(y, targetMonth, raw.DayOfMonth, false)
				if err != nil {
					return When{}, false, err
				}
				if ok {
					return resolved, ring, nil
				}
			}
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "no valid future date for %d/%d", raw.DayOfMonth, raw.Month)
		}
		for monthOffset := range 16 {
			first := time.Date(nowY, nowM, 1, 12, 0, 0, 0, loc).AddDate(0, monthOffset, 0)
			y, m, _ := first.Date()
			if raw.DayOfMonth > daysInMonth(y, m) {
				continue
			}
			resolved, ok, err := resolveOnDate(y, m, raw.DayOfMonth, false)
			if err != nil {
				return When{}, false, err
			}
			if ok {
				return resolved, ring, nil
			}
		}
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "no valid future date for day %d", raw.DayOfMonth)
	}

	if !hasTime {
		if raw.DayOnly {
			resolved, ok, err := resolveOnDate(nowY, nowM, nowD, true)
			if err != nil {
				return When{}, false, err
			}
			if ok {
				return resolved, false, nil
			}
		}
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "once requires date/time, in_minutes, fire_at_utc, or a partial date")
	}

	if resolved, ok, err := resolveOnDate(nowY, nowM, nowD, false); err != nil {
		return When{}, false, err
	} else if ok {
		return resolved, ring, nil
	}
	tomorrow := time.Date(nowY, nowM, nowD, 12, 0, 0, 0, loc).AddDate(0, 0, 1)
	ty, tm, td := tomorrow.Date()
	resolved, ok, err := resolveOnDate(ty, tm, td, false)
	if err != nil {
		return When{}, false, err
	}
	if !ok {
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "unable to resolve time")
	}
	return resolved, ring, nil
}

func ResolveWhen(raw *When, loc *time.Location, now time.Time, dayReminderTime string) (When, bool, error) {
	if raw == nil {
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "when specification must not be nil")
	}
	if loc == nil {
		loc = time.UTC
	}
	kind := strings.ToLower(strings.TrimSpace(raw.Kind))
	switch kind {
	case WhenOnce:
		return resolveOnceWhen(raw, loc, now, dayReminderTime)
	case WhenDaily:
		times, err := validateTimes(raw.Times)
		if err != nil {
			return When{}, false, err
		}
		return When{Kind: WhenDaily, Times: times}, true, nil
	case WhenWeekly:
		days, err := validateDays(raw.Days, true)
		if err != nil {
			return When{}, false, err
		}
		times, err := validateTimes(raw.Times)
		if err != nil {
			return When{}, false, err
		}
		return When{Kind: WhenWeekly, Days: days, Times: times}, true, nil
	case WhenMonthly:
		dayStr := strings.ToLower(strings.TrimSpace(raw.Day))
		if dayStr != "last" {
			n, err := strconv.Atoi(dayStr)
			if err != nil || n < 1 || n > 28 {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "monthly day must be 1 to 28 or last")
			}
			dayStr = strconv.Itoa(n)
		}
		times, err := validateTimes(raw.Times)
		if err != nil {
			return When{}, false, err
		}
		return When{Kind: WhenMonthly, Day: dayStr, Times: times}, true, nil
	case WhenInterval:
		if !allowedIntervalMinutes[raw.EveryMinutes] {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "every_minutes must be one of 15, 30, 60, 120, 180, 240, 360, 480, 720, 1440")
		}
		days, err := validateDays(raw.Days, false)
		if err != nil {
			return When{}, false, err
		}
		from := strings.TrimSpace(raw.From)
		to := strings.TrimSpace(raw.To)
		if (from == "") != (to == "") {
			return When{}, false, Errorf(ErrorCodeInvalidArgument, "interval from and to must both be set or both be empty")
		}
		if from != "" {
			fh, fm, ok := wallclock.ParseHourMinute(from)
			if !ok {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "interval from %q must be 24-hour HH:MM", from)
			}
			th, tm, ok := wallclock.ParseHourMinute(to)
			if !ok {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "interval to %q must be 24-hour HH:MM", to)
			}
			if fh == th && fm == tm {
				return When{}, false, Errorf(ErrorCodeInvalidArgument, "interval from and to must differ")
			}
			from = fmt.Sprintf("%02d:%02d", fh, fm)
			to = fmt.Sprintf("%02d:%02d", th, tm)
		}
		return When{Kind: WhenInterval, EveryMinutes: raw.EveryMinutes, Days: days, From: from, To: to}, true, nil
	case WhenCron:
		expr := strings.TrimSpace(raw.Expr)
		if _, err := ParseExpression(expr); err != nil {
			return When{}, false, err
		}
		return When{Kind: WhenCron, Expr: expr}, true, nil
	default:
		return When{}, false, Errorf(ErrorCodeInvalidArgument, "unsupported when kind %q", raw.Kind)
	}
}

func ValidateStoredWhen(w *When) error {
	if w == nil {
		return Errorf(ErrorCodeInvalidArgument, "when specification must not be nil")
	}
	switch w.Kind {
	case WhenOnce:
		if w.FireAtUTC != "" {
			if _, err := time.Parse(time.RFC3339, w.FireAtUTC); err != nil {
				if _, err2 := time.Parse(time.RFC3339Nano, w.FireAtUTC); err2 != nil {
					return Errorf(ErrorCodeInvalidArgument, "once fire_at_utc is not valid RFC3339")
				}
			}
			return nil
		}
		if _, _, _, ok := parseStrictDate(w.Date); !ok {
			return Errorf(ErrorCodeInvalidArgument, "once date is not valid")
		}
		if _, _, ok := wallclock.ParseHourMinute(w.Time); !ok {
			return Errorf(ErrorCodeInvalidArgument, "once time is not valid")
		}
		return nil
	case WhenDaily:
		_, err := validateTimes(w.Times)
		return err
	case WhenWeekly:
		if _, err := validateDays(w.Days, true); err != nil {
			return err
		}
		_, err := validateTimes(w.Times)
		return err
	case WhenMonthly:
		if w.Day != "last" {
			n, err := strconv.Atoi(w.Day)
			if err != nil || n < 1 || n > 28 {
				return Errorf(ErrorCodeInvalidArgument, "monthly day must be 1 to 28 or last")
			}
		}
		_, err := validateTimes(w.Times)
		return err
	case WhenInterval:
		if !allowedIntervalMinutes[w.EveryMinutes] {
			return Errorf(ErrorCodeInvalidArgument, "interval every_minutes is not valid")
		}
		if _, err := validateDays(w.Days, false); err != nil {
			return err
		}
		if (w.From == "") != (w.To == "") {
			return Errorf(ErrorCodeInvalidArgument, "interval from and to must both be set or empty")
		}
		if w.From != "" {
			fh, fm, ok1 := wallclock.ParseHourMinute(w.From)
			th, tm, ok2 := wallclock.ParseHourMinute(w.To)
			if !ok1 || !ok2 || (fh == th && fm == tm) {
				return Errorf(ErrorCodeInvalidArgument, "interval window is not valid")
			}
		}
		return nil
	case WhenCron:
		_, err := ParseExpression(w.Expr)
		return err
	default:
		return Errorf(ErrorCodeInvalidArgument, "unsupported when kind %q", w.Kind)
	}
}

func DeriveCronExpression(w *When) string {
	if w == nil {
		return "0 9 * * *"
	}
	switch w.Kind {
	case WhenCron:
		return strings.TrimSpace(w.Expr)
	case WhenOnce:
		if w.Date != "" && w.Time != "" {
			if _, m, d, ok := parseStrictDate(w.Date); ok {
				if h, minute, ok2 := wallclock.ParseHourMinute(w.Time); ok2 {
					return fmt.Sprintf("%d %d %d %d *", minute, h, d, int(m))
				}
			}
		}
		if w.FireAtUTC != "" {
			if t, err := time.Parse(time.RFC3339, w.FireAtUTC); err == nil {
				return fmt.Sprintf("%d %d %d %d *", t.Minute(), t.Hour(), t.Day(), int(t.Month()))
			}
		}
		return "0 0 1 1 *"
	case WhenDaily:
		h, minute, ok := firstTime(w.Times)
		if !ok {
			return "0 9 * * *"
		}
		return fmt.Sprintf("%d %d * * *", minute, h)
	case WhenWeekly:
		h, minute, ok := firstTime(w.Times)
		if !ok {
			return "0 9 * * 1"
		}
		dow := make([]string, 0, len(w.Days))
		for _, d := range w.Days {
			if code, exists := canonicalDayCron[d]; exists {
				dow = append(dow, code)
			}
		}
		if len(dow) == 0 {
			return fmt.Sprintf("%d %d * * *", minute, h)
		}
		return fmt.Sprintf("%d %d * * %s", minute, h, strings.Join(dow, ","))
	case WhenMonthly:
		h, minute, ok := firstTime(w.Times)
		if !ok {
			return "0 9 1 * *"
		}
		dom := w.Day
		if dom == "last" || dom == "" {
			dom = "28"
		}
		return fmt.Sprintf("%d %d %s * *", minute, h, dom)
	case WhenInterval:
		switch {
		case w.EveryMinutes < 60:
			return fmt.Sprintf("*/%d * * * *", w.EveryMinutes)
		case w.EveryMinutes == 60:
			return "0 * * * *"
		case w.EveryMinutes < 1440:
			return fmt.Sprintf("0 */%d * * *", w.EveryMinutes/60)
		default:
			return "0 0 * * *"
		}
	default:
		return "0 9 * * *"
	}
}

func firstTime(times []string) (hour, minute int, ok bool) {
	if len(times) == 0 {
		return 0, 0, false
	}
	return wallclock.ParseHourMinute(times[0])
}

func NextFireWhen(w *When, loc *time.Location, after time.Time) (time.Time, error) {
	if w == nil {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "when specification must not be nil")
	}
	if loc == nil {
		return time.Time{}, Errorf(ErrorCodeTimezoneInvalid, "location must not be nil")
	}
	switch w.Kind {
	case WhenOnce:
		inst, err := OnceInstant(w, loc)
		if err != nil {
			return time.Time{}, err
		}
		if inst.After(after) {
			return inst, nil
		}
		return time.Time{}, ErrNoNextFire
	case WhenCron:
		sched, err := ParseExpression(w.Expr)
		if err != nil {
			return time.Time{}, err
		}
		return NextFire(&sched, loc, after)
	case WhenDaily, WhenWeekly, WhenMonthly:
		return nextFireWallClock(w, loc, after)
	case WhenInterval:
		return nextFireInterval(w, loc, after)
	default:
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "unsupported when kind %q", w.Kind)
	}
}

func OnceInstant(w *When, loc *time.Location) (time.Time, error) {
	if w == nil || w.Kind != WhenOnce {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "expected once schedule")
	}
	if w.FireAtUTC != "" {
		parsed, err := time.Parse(time.RFC3339, w.FireAtUTC)
		if err != nil {
			parsed, err = time.Parse(time.RFC3339Nano, w.FireAtUTC)
			if err != nil {
				return time.Time{}, Errorf(ErrorCodeInvalidArgument, "once fire_at_utc is not valid")
			}
		}
		return parsed.UTC().Truncate(time.Second), nil
	}
	if loc == nil {
		loc = time.UTC
	}
	y, m, d, ok := parseStrictDate(w.Date)
	if !ok {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "once date is not valid")
	}
	h, minute, ok := wallclock.ParseHourMinute(w.Time)
	if !ok {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "once time is not valid")
	}
	return wallclock.ResolveLocalInstant(loc, y, m, d, h, minute).UTC(), nil
}

func weekdaySet(days []string) map[time.Weekday]bool {
	if len(days) == 0 {
		return nil
	}
	set := make(map[time.Weekday]bool, len(days))
	for _, d := range days {
		if wd, ok := canonicalDayToWeekday[d]; ok {
			set[wd] = true
		}
	}
	return set
}

func nextFireWallClock(w *When, loc *time.Location, after time.Time) (time.Time, error) {
	type hm struct{ h, m int }
	slots := make([]hm, 0, len(w.Times))
	for _, raw := range w.Times {
		h, m, ok := wallclock.ParseHourMinute(raw)
		if !ok {
			return time.Time{}, Errorf(ErrorCodeInvalidArgument, "invalid time %q", raw)
		}
		slots = append(slots, hm{h: h, m: m})
	}
	if len(slots) == 0 {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "times must not be empty")
	}
	daySet := weekdaySet(w.Days)
	monthlyDay := 0
	monthlyLast := false
	if w.Kind == WhenMonthly {
		if w.Day == "last" {
			monthlyLast = true
		} else {
			n, err := strconv.Atoi(w.Day)
			if err != nil || n < 1 || n > 28 {
				return time.Time{}, Errorf(ErrorCodeInvalidArgument, "invalid monthly day %q", w.Day)
			}
			monthlyDay = n
		}
	}

	localAfter := after.In(loc)
	start := time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day(), 12, 0, 0, 0, loc).AddDate(0, 0, -1)
	var best time.Time
	for offset := range maxWhenScanDays {
		cur := start.AddDate(0, 0, offset)
		y, m, d := cur.Date()
		switch w.Kind {
		case WhenWeekly:
			if !daySet[cur.Weekday()] {
				continue
			}
		case WhenMonthly:
			if monthlyLast {
				if d != daysInMonth(y, m) {
					continue
				}
			} else if d != monthlyDay {
				continue
			}
		}
		for _, s := range slots {
			inst := wallclock.ResolveLocalInstant(loc, y, m, d, s.h, s.m).UTC()
			if !inst.After(after) {
				continue
			}
			if best.IsZero() || inst.Before(best) {
				best = inst
			}
		}
		if !best.IsZero() && offset >= 2 {
			return best, nil
		}
	}
	if !best.IsZero() {
		return best, nil
	}
	return time.Time{}, Errorf(ErrorCodeExpressionInvalid, "schedule never fires")
}

func nextFireInterval(w *When, loc *time.Location, after time.Time) (time.Time, error) {
	step := w.EveryMinutes
	if !allowedIntervalMinutes[step] {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "invalid interval %d", step)
	}
	daySet := weekdaySet(w.Days)
	hasWindow := w.From != "" && w.To != ""
	var fromMin, toMin int
	if hasWindow {
		fh, fm, ok1 := wallclock.ParseHourMinute(w.From)
		th, tm, ok2 := wallclock.ParseHourMinute(w.To)
		if !ok1 || !ok2 {
			return time.Time{}, Errorf(ErrorCodeInvalidArgument, "invalid interval window")
		}
		fromMin = fh*60 + fm
		toMin = th*60 + tm
	}

	localAfter := after.In(loc)
	start := time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day(), 12, 0, 0, 0, loc).AddDate(0, 0, -1)
	var best time.Time

	for offset := range maxWhenScanDays {
		cur := start.AddDate(0, 0, offset)
		if daySet != nil && !daySet[cur.Weekday()] {
			continue
		}
		y, m, d := cur.Date()
		nextCur := cur.AddDate(0, 0, 1)
		ny, nm, nd := nextCur.Date()

		switch {
		case !hasWindow:
			for mins := 0; mins < 24*60; mins += step {
				inst := wallclock.ResolveLocalInstant(loc, y, m, d, mins/60, mins%60).UTC()
				if inst.After(after) && (best.IsZero() || inst.Before(best)) {
					best = inst
				}
			}
		case fromMin < toMin:
			for mins := fromMin; mins <= toMin; mins += step {
				inst := wallclock.ResolveLocalInstant(loc, y, m, d, mins/60, mins%60).UTC()
				if inst.After(after) && (best.IsZero() || inst.Before(best)) {
					best = inst
				}
			}
		default:
			span := (24*60 - fromMin) + toMin
			for delta := 0; delta <= span; delta += step {
				total := fromMin + delta
				var inst time.Time
				if total < 24*60 {
					inst = wallclock.ResolveLocalInstant(loc, y, m, d, total/60, total%60).UTC()
				} else {
					rem := total - 24*60
					inst = wallclock.ResolveLocalInstant(loc, ny, nm, nd, rem/60, rem%60).UTC()
				}
				if inst.After(after) && (best.IsZero() || inst.Before(best)) {
					best = inst
				}
			}
		}
		if !best.IsZero() && offset >= 2 {
			return best, nil
		}
	}
	if !best.IsZero() {
		return best, nil
	}
	return time.Time{}, Errorf(ErrorCodeExpressionInvalid, "interval never fires")
}

func TypicalInterval(w *When, cronExpr string) time.Duration {
	if w != nil {
		switch w.Kind {
		case WhenOnce:
			return 24 * time.Hour
		case WhenInterval:
			if w.EveryMinutes > 0 {
				return time.Duration(w.EveryMinutes) * time.Minute
			}
		case WhenDaily:
			return minTimesGap(w.Times, 24*time.Hour)
		case WhenWeekly:
			if len(w.Times) > 1 {
				return minTimesGap(w.Times, 24*time.Hour)
			}
			return minWeekdayGap(w.Days)
		case WhenMonthly:
			if len(w.Times) > 1 {
				return minTimesGap(w.Times, 24*time.Hour)
			}
			return 28 * 24 * time.Hour
		case WhenCron:
			cronExpr = w.Expr
		}
	}
	sched, err := ParseExpression(strings.TrimSpace(cronExpr))
	if err != nil {
		return 0
	}
	anchor := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	t1, err := NextFire(&sched, time.UTC, anchor)
	if err != nil {
		return 0
	}
	t2, err := NextFire(&sched, time.UTC, t1)
	if err != nil {
		return 24 * time.Hour
	}
	gap := t2.Sub(t1)
	if t3, err := NextFire(&sched, time.UTC, t2); err == nil {
		if g2 := t3.Sub(t2); g2 < gap {
			gap = g2
		}
	}
	return gap
}

func IsLongInterval(w *When, cronExpr string) bool {
	return TypicalInterval(w, cronExpr) >= longIntervalMin
}

func minTimesGap(times []string, singleDefault time.Duration) time.Duration {
	if len(times) <= 1 {
		return singleDefault
	}
	mins := make([]int, 0, len(times))
	for _, raw := range times {
		if h, m, ok := wallclock.ParseHourMinute(raw); ok {
			mins = append(mins, h*60+m)
		}
	}
	if len(mins) <= 1 {
		return singleDefault
	}
	slices.Sort(mins)
	best := (24*60 - mins[len(mins)-1]) + mins[0]
	for i := 1; i < len(mins); i++ {
		if diff := mins[i] - mins[i-1]; diff < best {
			best = diff
		}
	}
	return time.Duration(best) * time.Minute
}

func minWeekdayGap(days []string) time.Duration {
	if len(days) <= 1 {
		return 7 * 24 * time.Hour
	}
	idx := make([]int, 0, len(days))
	for i, d := range canonicalDaysOrder {
		if slices.Contains(days, d) {
			idx = append(idx, i)
		}
	}
	if len(idx) <= 1 {
		return 7 * 24 * time.Hour
	}
	best := (7 - idx[len(idx)-1]) + idx[0]
	for i := 1; i < len(idx); i++ {
		if diff := idx[i] - idx[i-1]; diff < best {
			best = diff
		}
	}
	return time.Duration(best) * 24 * time.Hour
}

func FormatWhen(w *When, loc *time.Location, now time.Time) string {
	if w == nil {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	switch w.Kind {
	case WhenOnce:
		inst, err := OnceInstant(w, loc)
		if err != nil {
			return w.Date + " " + w.Time
		}
		return formatOnceMoment(inst, loc, now)
	case WhenDaily:
		return "Every day at " + formatTimesList(w.Times)
	case WhenWeekly:
		return formatDaysList(w.Days) + " at " + formatTimesList(w.Times)
	case WhenMonthly:
		if w.Day == "last" {
			return "Every last day of the month at " + formatTimesList(w.Times)
		}
		n, _ := strconv.Atoi(w.Day)
		return fmt.Sprintf("Every %s of the month at %s", ordinalDay(n), formatTimesList(w.Times))
	case WhenInterval:
		base := formatEveryMinutes(w.EveryMinutes)
		if len(w.Days) > 0 {
			base += ", " + formatDaysList(w.Days)
		}
		if w.From != "" && w.To != "" {
			base += fmt.Sprintf(", from %s to %s", w.From, w.To)
		}
		return base
	case WhenCron:
		return "Custom timing"
	default:
		return ""
	}
}

func FormatReminderLine(w *When, loc *time.Location, now time.Time) string {
	if w == nil {
		return "Reminder set"
	}
	if loc == nil {
		loc = time.UTC
	}
	if w.Kind == WhenOnce {
		inst, err := OnceInstant(w, loc)
		if err == nil {
			diff := inst.Sub(now.UTC())
			localInst := inst.In(loc)
			if diff > 0 && diff <= time.Hour {
				mins := max(int((diff+30*time.Second)/time.Minute), 1)
				unit := "minutes"
				if mins == 1 {
					unit = "minute"
				}
				return fmt.Sprintf("Reminder set: at %s, in %d %s", localInst.Format("15:04"), mins, unit)
			}
			return fmt.Sprintf("Reminder set: %s, %s", formatCalendarDay(localInst, now.In(loc)), localInst.Format("15:04"))
		}
	}
	return "Reminder set: " + FormatWhen(w, loc, now)
}

func formatOnceMoment(inst time.Time, loc *time.Location, now time.Time) string {
	localInst := inst.In(loc)
	diff := inst.Sub(now.UTC())
	if diff > 0 && diff <= time.Hour {
		mins := max(int((diff+30*time.Second)/time.Minute), 1)
		unit := "minutes"
		if mins == 1 {
			unit = "minute"
		}
		return fmt.Sprintf("at %s, in %d %s", localInst.Format("15:04"), mins, unit)
	}
	return fmt.Sprintf("%s at %s", formatCalendarDay(localInst, now.In(loc)), localInst.Format("15:04"))
}

func formatCalendarDay(localInst, localNow time.Time) string {
	if localInst.Year() != localNow.Year() {
		return localInst.Format("Monday 2 January 2006")
	}
	return localInst.Format("Monday 2 January")
}

func formatTimesList(times []string) string {
	switch len(times) {
	case 0:
		return ""
	case 1:
		return times[0]
	case 2:
		return times[0] + " and " + times[1]
	default:
		return strings.Join(times[:len(times)-1], ", ") + ", and " + times[len(times)-1]
	}
}

func formatDaysList(days []string) string {
	if len(days) == 7 {
		return "Every day"
	}
	if slices.Equal(days, []string{"mon", "tue", "wed", "thu", "fri"}) {
		return "Monday to Friday"
	}
	if slices.Equal(days, []string{"sat", "sun"}) {
		return "Saturday and Sunday"
	}
	labels := make([]string, 0, len(days))
	for _, d := range days {
		if label, ok := canonicalDayLabel[d]; ok {
			labels = append(labels, label)
		}
	}
	switch len(labels) {
	case 0:
		return ""
	case 1:
		return "Every " + labels[0]
	case 2:
		return "Every " + labels[0] + " and " + labels[1]
	default:
		return "Every " + strings.Join(labels[:len(labels)-1], ", ") + ", and " + labels[len(labels)-1]
	}
}

func formatEveryMinutes(mins int) string {
	switch {
	case mins < 60:
		return fmt.Sprintf("Every %d minutes", mins)
	case mins == 60:
		return "Every hour"
	case mins < 1440:
		return fmt.Sprintf("Every %d hours", mins/60)
	default:
		return "Every day"
	}
}

func ordinalDay(n int) string {
	if n <= 0 {
		return strconv.Itoa(n)
	}
	mod100 := n % 100
	if mod100 >= 11 && mod100 <= 13 {
		return strconv.Itoa(n) + "th"
	}
	switch n % 10 {
	case 1:
		return strconv.Itoa(n) + "st"
	case 2:
		return strconv.Itoa(n) + "nd"
	case 3:
		return strconv.Itoa(n) + "rd"
	default:
		return strconv.Itoa(n) + "th"
	}
}

func FormatFailureReason(code string) string {
	switch strings.TrimSpace(code) {
	case "":
		return ""
	case "cost_limit_reached", "budget_exhausted", "scope_budget_exhausted":
		return "Limit used up"
	case "stopped":
		return "Stopped by you"
	case "parked_limit_reached":
		return "Too many items waiting for your OK"
	case "policy_denied", "approval_rejected", "approval_expired", "tool_denied", "owner_turn_required":
		return "Permission refused"
	case "model_unavailable", "provider_error", "unavailable", "cron_runtime_overloaded":
		return "Model down"
	case "timeout", "deadline_exceeded", "context_deadline_exceeded":
		return "Took too long"
	case "network_error", "unreachable", "web_only_unavailable":
		return "Page not reachable"
	default:
		if strings.HasPrefix(code, "notify_failed:") {
			return "Could not send message"
		}
		return "Something went wrong"
	}
}
