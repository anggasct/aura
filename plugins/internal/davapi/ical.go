package davapi

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/plugins/internal/googleapi"
)

type Event struct {
	UID                string
	Summary            string
	Description        string
	Location           string
	Start              string
	End                string
	AllDay             bool
	Status             string
	RRule              string
	SelfResponseStatus string
}

type Task struct {
	UID         string
	Summary     string
	Description string
	Status      string
	Due         string
	Completed   string
	Priority    int
}

type EventWrite struct {
	UID         string
	Summary     string
	Description string
	Location    string
	Start       string
	End         string
	AllDay      bool
	Now         time.Time
}

type EventPatch struct {
	Summary     *string
	Description *string
	Location    *string
	Start       *string
	End         *string
	AllDay      *bool
	Now         time.Time
}

type TaskWrite struct {
	UID         string
	Summary     string
	Description string
	Due         string
	Priority    int
	Now         time.Time
}

type TaskPatch struct {
	Summary     *string
	Description *string
	Due         *string
	Status      *string
	Priority    *int
	CompletedAt *time.Time
	Now         time.Time
}

func UnfoldLines(raw string) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if line != "" && (line[0] == ' ' || line[0] == '\t') {
			if len(out) > 0 {
				out[len(out)-1] += line[1:]
				continue
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func FoldLine(line string) string {
	const maxOctets = 75
	if len(line) <= maxOctets {
		return line
	}
	var out strings.Builder
	out.Grow(len(line) + len(line)/maxOctets*3)
	first := true
	curBytes := 0
	limit := maxOctets
	for _, r := range line {
		rLen := utf8.RuneLen(r)
		if rLen < 0 {
			rLen = 1
		}
		if curBytes > 0 && curBytes+rLen > limit {
			out.WriteString("\r\n ")
			first = false
			curBytes = 1
			limit = maxOctets
		}
		out.WriteRune(r)
		curBytes += rLen
		if first && curBytes >= limit {
			limit = maxOctets
		}
	}
	return out.String()
}

func EscapeICalText(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, ",", `\,`)
	s = strings.ReplaceAll(s, ";", `\;`)
	return s
}

func UnescapeICalText(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 'N':
				out.WriteByte('\n')
			case '\\', ',', ';':
				out.WriteByte(s[i])
			default:
				out.WriteByte('\\')
				out.WriteByte(s[i])
			}
			continue
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

func splitContentLine(line string) (name string, params map[string]string, value string, ok bool) {
	inQuotes := false
	colon := -1
	for i := range len(line) {
		switch line[i] {
		case '"':
			inQuotes = !inQuotes
		case ':':
			if !inQuotes {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon <= 0 {
		return "", nil, "", false
	}
	head := line[:colon]
	value = line[colon+1:]
	parts := splitOutsideQuotes(head, ';')
	name = strings.ToUpper(strings.TrimSpace(parts[0]))
	if len(parts) > 1 {
		params = make(map[string]string, len(parts)-1)
		for _, p := range parts[1:] {
			k, v, hasEq := strings.Cut(p, "=")
			if hasEq {
				params[strings.ToUpper(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
			}
		}
	}
	return name, params, value, name != ""
}

func splitOutsideQuotes(s string, sep byte) []string {
	var out []string
	inQuotes := false
	start := 0
	for i := range len(s) {
		switch s[i] {
		case '"':
			inQuotes = !inQuotes
		case sep:
			if !inQuotes {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func parseICalDateTime(val string, params map[string]string) (formatted string, parsed time.Time, allDay bool) {
	val = strings.TrimSpace(val)
	if strings.EqualFold(params["VALUE"], "DATE") || (len(val) == 8 && !strings.ContainsRune(val, 'T')) {
		if d, err := time.Parse("20060102", val); err == nil {
			return d.Format("2006-01-02"), d, true
		}
		return val, time.Time{}, true
	}
	if strings.HasSuffix(val, "Z") {
		if t, err := time.Parse("20060102T150405Z", val); err == nil {
			return t.UTC().Format(time.RFC3339), t.UTC(), false
		}
	}
	if tzid := params["TZID"]; tzid != "" {
		if loc, err := time.LoadLocation(tzid); err == nil {
			if t, err := time.ParseInLocation("20060102T150405", val, loc); err == nil {
				return t.Format(time.RFC3339), t, false
			}
		}
	}
	if t, err := time.Parse("20060102T150405", val); err == nil {
		return t.Format("2006-01-02T15:04:05"), t, false
	}
	return val, time.Time{}, false
}

func parseICalDuration(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	negative := false
	switch s[0] {
	case '-':
		negative = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if !strings.HasPrefix(s, "P") {
		return 0, false
	}
	s = s[1:]
	var total time.Duration
	inTime := false
	numStart := -1
	for i := range len(s) {
		ch := s[i]
		if ch == 'T' {
			inTime = true
			continue
		}
		if ch >= '0' && ch <= '9' {
			if numStart < 0 {
				numStart = i
			}
			continue
		}
		if numStart < 0 {
			return 0, false
		}
		n, err := strconv.Atoi(s[numStart:i])
		if err != nil {
			return 0, false
		}
		numStart = -1
		switch ch {
		case 'W':
			total += time.Duration(n) * 7 * 24 * time.Hour
		case 'D':
			total += time.Duration(n) * 24 * time.Hour
		case 'H':
			if !inTime {
				return 0, false
			}
			total += time.Duration(n) * time.Hour
		case 'M':
			if !inTime {
				return 0, false
			}
			total += time.Duration(n) * time.Minute
		case 'S':
			if !inTime {
				return 0, false
			}
			total += time.Duration(n) * time.Second
		default:
			return 0, false
		}
	}
	if negative {
		total = -total
	}
	return total, total != 0
}

func ParseEvent(raw string) (Event, error) {
	events, err := ParseEvents(raw)
	if err != nil {
		return Event{}, err
	}
	return events[0], nil
}

func ParseEvents(raw string) ([]Event, error) {
	lines := UnfoldLines(raw)
	var (
		events      []Event
		ev          Event
		inEvent     bool
		nestedDepth int
		startTime   time.Time
		durationRaw string
	)
	finalizeEvent := func() {
		if ev.End == "" && durationRaw != "" && !startTime.IsZero() {
			if dur, ok := parseICalDuration(durationRaw); ok {
				endTime := startTime.Add(dur)
				switch {
				case ev.AllDay:
					ev.End = endTime.Format("2006-01-02")
				case strings.HasSuffix(ev.Start, "Z") || (len(ev.Start) >= 10 && strings.ContainsAny(ev.Start[10:], "+-")):
					ev.End = endTime.Format(time.RFC3339)
				default:
					ev.End = endTime.Format("2006-01-02T15:04:05")
				}
			}
		}
		events = append(events, ev)
		ev = Event{}
		startTime = time.Time{}
		durationRaw = ""
		inEvent = false
		nestedDepth = 0
	}
	for _, line := range lines {
		name, params, val, ok := splitContentLine(line)
		if !ok {
			continue
		}
		if name == "BEGIN" {
			upper := strings.ToUpper(strings.TrimSpace(val))
			if !inEvent && upper == "VEVENT" {
				inEvent = true
				continue
			}
			if inEvent {
				nestedDepth++
			}
			continue
		}
		if name == "END" {
			upper := strings.ToUpper(strings.TrimSpace(val))
			if inEvent && nestedDepth > 0 {
				nestedDepth--
				continue
			}
			if inEvent && upper == "VEVENT" {
				finalizeEvent()
			}
			continue
		}
		if !inEvent || nestedDepth > 0 {
			continue
		}
		switch name {
		case "UID":
			ev.UID = strings.TrimSpace(val)
		case "SUMMARY":
			ev.Summary = UnescapeICalText(val)
		case "DESCRIPTION":
			ev.Description = UnescapeICalText(val)
		case "LOCATION":
			ev.Location = UnescapeICalText(val)
		case "STATUS":
			ev.Status = strings.TrimSpace(val)
		case "RRULE":
			ev.RRule = strings.TrimSpace(val)
		case "DTSTART":
			ev.Start, startTime, ev.AllDay = parseICalDateTime(val, params)
		case "DTEND":
			ev.End, _, _ = parseICalDateTime(val, params)
		case "DURATION":
			durationRaw = strings.TrimSpace(val)
		case "ATTENDEE":
			if ps := params["PARTSTAT"]; ps != "" && ev.SelfResponseStatus == "" {
				if strings.EqualFold(ps, "NEEDS-ACTION") {
					ev.SelfResponseStatus = "needsAction"
				}
			}
		}
	}
	if len(events) == 0 {
		return nil, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	return events, nil
}

func ParseTask(raw string) (Task, error) {
	lines := UnfoldLines(raw)
	var (
		task        Task
		found       bool
		inTodo      bool
		nestedDepth int
	)
	for _, line := range lines {
		name, params, val, ok := splitContentLine(line)
		if !ok {
			continue
		}
		if name == "BEGIN" {
			upper := strings.ToUpper(strings.TrimSpace(val))
			if !inTodo && upper == "VTODO" {
				inTodo = true
				found = true
				continue
			}
			if inTodo {
				nestedDepth++
			}
			continue
		}
		if name == "END" {
			upper := strings.ToUpper(strings.TrimSpace(val))
			if inTodo && nestedDepth > 0 {
				nestedDepth--
				continue
			}
			if inTodo && upper == "VTODO" {
				break
			}
			continue
		}
		if !inTodo || nestedDepth > 0 {
			continue
		}
		switch name {
		case "UID":
			task.UID = strings.TrimSpace(val)
		case "SUMMARY":
			task.Summary = UnescapeICalText(val)
		case "DESCRIPTION":
			task.Description = UnescapeICalText(val)
		case "STATUS":
			task.Status = strings.TrimSpace(val)
		case "DUE":
			task.Due, _, _ = parseICalDateTime(val, params)
		case "COMPLETED":
			task.Completed, _, _ = parseICalDateTime(val, params)
		case "PRIORITY":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n >= 0 && n <= 9 {
				task.Priority = n
			}
		}
	}
	if !found {
		return Task{}, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	return task, nil
}

func formatICalDateProp(propName, raw string, allDay bool) (string, time.Time, error) {
	if allDay {
		d, err := googleapi.ValidateDateYYYYMMDD(raw)
		if err != nil {
			return "", time.Time{}, err
		}
		return propName + ";VALUE=DATE:" + d.Format("20060102"), d, nil
	}
	t, err := googleapi.ValidateRFC3339(raw)
	if err != nil {
		return "", time.Time{}, err
	}
	return propName + ":" + t.UTC().Format("20060102T150405Z"), t.UTC(), nil
}

func formatDueProp(raw string) (string, error) {
	if len(raw) == 10 {
		d, err := googleapi.ValidateDateYYYYMMDD(raw)
		if err != nil {
			return "", err
		}
		return "DUE;VALUE=DATE:" + d.Format("20060102"), nil
	}
	t, err := googleapi.ValidateRFC3339(raw)
	if err != nil {
		return "", err
	}
	return "DUE:" + t.UTC().Format("20060102T150405Z"), nil
}

func renderICalLines(lines []string) string {
	var out strings.Builder
	for _, line := range lines {
		out.WriteString(FoldLine(line))
		out.WriteString("\r\n")
	}
	return out.String()
}

func BuildEvent(w *EventWrite) (string, error) {
	if w == nil || ValidateUID(w.UID) != nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	dtStart, startTime, err := formatICalDateProp("DTSTART", w.Start, w.AllDay)
	if err != nil {
		return "", err
	}
	dtEnd, endTime, err := formatICalDateProp("DTEND", w.End, w.AllDay)
	if err != nil {
		return "", err
	}
	if !endTime.After(startTime) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	now := w.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//Aura//CalDAV Connector//EN",
		"BEGIN:VEVENT",
		"UID:" + w.UID,
		"DTSTAMP:" + now.UTC().Format("20060102T150405Z"),
		"SUMMARY:" + EscapeICalText(w.Summary),
		dtStart,
		dtEnd,
	}
	if w.Location != "" {
		lines = append(lines, "LOCATION:"+EscapeICalText(w.Location))
	}
	if w.Description != "" {
		lines = append(lines, "DESCRIPTION:"+EscapeICalText(w.Description))
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	return renderICalLines(lines), nil
}

func BuildTask(w *TaskWrite) (string, error) {
	if w == nil || ValidateUID(w.UID) != nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	now := w.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//Aura//CalDAV Connector//EN",
		"BEGIN:VTODO",
		"UID:" + w.UID,
		"DTSTAMP:" + now.UTC().Format("20060102T150405Z"),
		"SUMMARY:" + EscapeICalText(w.Summary),
		"STATUS:NEEDS-ACTION",
	}
	if w.Description != "" {
		lines = append(lines, "DESCRIPTION:"+EscapeICalText(w.Description))
	}
	if w.Due != "" {
		dueLine, err := formatDueProp(w.Due)
		if err != nil {
			return "", err
		}
		lines = append(lines, dueLine)
	}
	if w.Priority > 0 {
		lines = append(lines, "PRIORITY:"+strconv.Itoa(w.Priority))
	}
	lines = append(lines, "END:VTODO", "END:VCALENDAR")
	return renderICalLines(lines), nil
}

func patchICalComponent(raw, targetComp string, updates map[string]string, removals map[string]bool, now time.Time) (string, error) {
	lines := UnfoldLines(raw)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	dtstamp := "DTSTAMP:" + now.UTC().Format("20060102T150405Z")

	out := make([]string, 0, len(lines)+len(updates)+2)
	inTarget := false
	patchedTarget := false
	nestedDepth := 0
	applied := make(map[string]bool, len(updates)+2)
	seqSeen := false

	for _, line := range lines {
		name, _, val, ok := splitContentLine(line)
		if !ok {
			out = append(out, line)
			continue
		}
		if name == "BEGIN" {
			upper := strings.ToUpper(strings.TrimSpace(val))
			if !inTarget && !patchedTarget && upper == targetComp {
				inTarget = true
				out = append(out, line)
				continue
			}
			if inTarget {
				nestedDepth++
			}
			out = append(out, line)
			continue
		}
		if name == "END" {
			upper := strings.ToUpper(strings.TrimSpace(val))
			if inTarget && nestedDepth > 0 {
				nestedDepth--
				out = append(out, line)
				continue
			}
			if inTarget && upper == targetComp {
				if !applied["DTSTAMP"] {
					out = append(out, dtstamp)
				}
				if !seqSeen {
					out = append(out, "SEQUENCE:1")
				}
				for _, key := range orderedPatchKeys(updates) {
					if !applied[key] {
						out = append(out, updates[key])
					}
				}
				inTarget = false
				patchedTarget = true
				out = append(out, line)
				continue
			}
			out = append(out, line)
			continue
		}
		if !inTarget || nestedDepth > 0 {
			out = append(out, line)
			continue
		}
		if name == "DTSTAMP" {
			out = append(out, dtstamp)
			applied["DTSTAMP"] = true
			continue
		}
		if name == "SEQUENCE" {
			seq := 0
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n >= 0 {
				seq = n
			}
			out = append(out, "SEQUENCE:"+strconv.Itoa(seq+1))
			seqSeen = true
			continue
		}
		if removals[name] {
			continue
		}
		if replacement, hasUpdate := updates[name]; hasUpdate {
			if !applied[name] {
				out = append(out, replacement)
				applied[name] = true
			}
			continue
		}
		out = append(out, line)
	}
	if !patchedTarget {
		return "", googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	return renderICalLines(out), nil
}

func orderedPatchKeys(m map[string]string) []string {
	order := []string{"SUMMARY", "DTSTART", "DTEND", "DUE", "STATUS", "COMPLETED", "PRIORITY", "LOCATION", "DESCRIPTION"}
	out := make([]string, 0, len(m))
	for _, k := range order {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	for k := range m {
		found := false
		for _, seen := range out {
			if seen == k {
				found = true
				break
			}
		}
		if !found {
			out = append(out, k)
		}
	}
	return out
}

func PatchEvent(raw string, p *EventPatch) (string, error) {
	if p == nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	existing, err := ParseEvent(raw)
	if err != nil {
		return "", err
	}
	updates := map[string]string{}
	removals := map[string]bool{}
	if p.Summary != nil {
		updates["SUMMARY"] = "SUMMARY:" + EscapeICalText(*p.Summary)
	}
	if p.Description != nil {
		if *p.Description == "" {
			removals["DESCRIPTION"] = true
		} else {
			updates["DESCRIPTION"] = "DESCRIPTION:" + EscapeICalText(*p.Description)
		}
	}
	if p.Location != nil {
		if *p.Location == "" {
			removals["LOCATION"] = true
		} else {
			updates["LOCATION"] = "LOCATION:" + EscapeICalText(*p.Location)
		}
	}
	if p.AllDay != nil && p.Start == nil && p.End == nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	allDay := existing.AllDay
	if p.AllDay != nil {
		allDay = *p.AllDay
	}
	if p.Start != nil || p.End != nil {
		startVal := existing.Start
		endVal := existing.End
		if p.Start != nil {
			startVal = *p.Start
		}
		if p.End != nil {
			endVal = *p.End
		}
		dtStart, startTime, err := formatICalDateProp("DTSTART", startVal, allDay)
		if err != nil {
			return "", err
		}
		dtEnd, endTime, err := formatICalDateProp("DTEND", endVal, allDay)
		if err != nil {
			return "", err
		}
		if !endTime.After(startTime) {
			return "", googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		updates["DTSTART"] = dtStart
		updates["DTEND"] = dtEnd
		removals["DURATION"] = true
	}
	return patchICalComponent(raw, "VEVENT", updates, removals, p.Now)
}

func PatchTask(raw string, p *TaskPatch) (string, error) {
	if p == nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	updates := map[string]string{}
	removals := map[string]bool{}
	if p.Summary != nil {
		updates["SUMMARY"] = "SUMMARY:" + EscapeICalText(*p.Summary)
	}
	if p.Description != nil {
		if *p.Description == "" {
			removals["DESCRIPTION"] = true
		} else {
			updates["DESCRIPTION"] = "DESCRIPTION:" + EscapeICalText(*p.Description)
		}
	}
	if p.Due != nil {
		if *p.Due == "" {
			removals["DUE"] = true
		} else {
			dueLine, err := formatDueProp(*p.Due)
			if err != nil {
				return "", err
			}
			updates["DUE"] = dueLine
		}
	}
	if p.Status != nil {
		status := strings.TrimSpace(*p.Status)
		if status == "" || googleapi.HasControlChars(status, false) {
			return "", googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		updates["STATUS"] = "STATUS:" + status
		if status == "NEEDS-ACTION" {
			removals["COMPLETED"] = true
		}
	}
	if p.CompletedAt != nil {
		updates["COMPLETED"] = "COMPLETED:" + p.CompletedAt.UTC().Format("20060102T150405Z")
	}
	if p.Priority != nil {
		if *p.Priority == 0 {
			removals["PRIORITY"] = true
		} else {
			updates["PRIORITY"] = "PRIORITY:" + strconv.Itoa(*p.Priority)
		}
	}
	return patchICalComponent(raw, "VTODO", updates, removals, p.Now)
}
