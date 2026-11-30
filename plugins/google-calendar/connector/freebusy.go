package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxFreeBusyCalendars = 5
	maxFreeBusyWindow    = 31 * 24 * time.Hour
	maxFreeBusySteps     = 15
	maxMinDurationMins   = 1440
)

type timeInterval struct {
	start time.Time
	end   time.Time
}

type intervalOut struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

func (s *Service) freeBusy(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TimeMin            string   `json:"time_min"`
		TimeMax            string   `json:"time_max"`
		CalendarIDs        []string `json:"calendar_ids"`
		TimeZone           string   `json:"time_zone"`
		MinDurationMinutes int      `json:"min_duration_minutes"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	winStart, err := googleapi.ValidateRFC3339(args.TimeMin)
	if err != nil {
		return nil, err
	}
	winEnd, err := googleapi.ValidateRFC3339(args.TimeMax)
	if err != nil {
		return nil, err
	}
	span := winEnd.Sub(winStart)
	if span <= 0 || span > maxFreeBusyWindow {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.TimeZone == "" {
		args.TimeZone = "UTC"
	}
	if err := googleapi.ValidateIANAOrEmpty(args.TimeZone); err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(args.TimeZone)
	if err != nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.MinDurationMinutes == 0 {
		args.MinDurationMinutes = 1
	}
	if args.MinDurationMinutes < 1 || args.MinDurationMinutes > maxMinDurationMins {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	calIDs := args.CalendarIDs
	if len(calIDs) == 0 {
		calIDs = []string{defaultCalendarID}
	}
	if len(calIDs) > maxFreeBusyCalendars {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	seenCals := make(map[string]struct{}, len(calIDs))
	for _, id := range calIDs {
		if err := googleapi.ValidateCalendarID(id); err != nil {
			return nil, err
		}
		if _, dup := seenCals[id]; dup {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		seenCals[id] = struct{}{}
	}

	type calendarBusyOut struct {
		CalendarID string        `json:"calendar_id"`
		Busy       []intervalOut `json:"busy"`
		Truncated  bool          `json:"truncated"`
	}
	stepsUsed := 0
	anyTruncated := false
	calendarsOut := make([]calendarBusyOut, 0, len(calIDs))
	var allBusy []timeInterval

	for _, calID := range calIDs {
		var calBusy []timeInterval
		calTruncated := false
		pageToken := ""
		for {
			if stepsUsed >= maxFreeBusySteps {
				calTruncated = true
				anyTruncated = true
				break
			}
			params := url.Values{}
			params.Set("singleEvents", "true")
			params.Set("orderBy", "startTime")
			params.Set("maxResults", "250")
			params.Set("fields", "items(start,end,status,transparency),nextPageToken")
			params.Set("timeMin", args.TimeMin)
			params.Set("timeMax", args.TimeMax)
			if pageToken != "" {
				params.Set("pageToken", pageToken)
			}
			var apiResp struct {
				Items []struct {
					Start        apiEventDateTime `json:"start"`
					End          apiEventDateTime `json:"end"`
					Status       string           `json:"status"`
					Transparency string           `json:"transparency"`
				} `json:"items"`
				NextPageToken string `json:"nextPageToken"`
			}
			endpoint := apiBase + "/calendars/" + url.PathEscape(calID) + "/events?" + params.Encode()
			stepsUsed++
			if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
				Call:   call,
				Method: http.MethodGet,
				URL:    endpoint,
			}, &apiResp); err != nil {
				return nil, err
			}
			for i := range apiResp.Items {
				item := &apiResp.Items[i]
				if item.Status == "cancelled" || item.Transparency == "transparent" {
					continue
				}
				iv, ok := parseBusyInterval(item.Start, item.End, loc, winStart, winEnd)
				if ok {
					calBusy = append(calBusy, iv)
				}
			}
			if apiResp.NextPageToken == "" {
				break
			}
			pageToken = apiResp.NextPageToken
		}
		merged := mergeIntervals(calBusy)
		allBusy = append(allBusy, merged...)
		calendarsOut = append(calendarsOut, calendarBusyOut{
			CalendarID: calID,
			Busy:       formatIntervals(merged, loc),
			Truncated:  calTruncated,
		})
	}

	combined := mergeIntervals(allBusy)
	free := computeFreeIntervals(winStart, winEnd, combined, time.Duration(args.MinDurationMinutes)*time.Minute)

	return googleapi.MarshalOutput(struct {
		TimeMin      string            `json:"time_min"`
		TimeMax      string            `json:"time_max"`
		TimeZone     string            `json:"time_zone"`
		Calendars    []calendarBusyOut `json:"calendars"`
		CombinedBusy []intervalOut     `json:"combined_busy"`
		Free         []intervalOut     `json:"free"`
		Truncated    bool              `json:"truncated"`
	}{
		TimeMin:      args.TimeMin,
		TimeMax:      args.TimeMax,
		TimeZone:     args.TimeZone,
		Calendars:    calendarsOut,
		CombinedBusy: formatIntervals(combined, loc),
		Free:         formatIntervals(free, loc),
		Truncated:    anyTruncated,
	})
}

func parseBusyInterval(start, end apiEventDateTime, loc *time.Location, winStart, winEnd time.Time) (timeInterval, bool) {
	var s, e time.Time
	var err error
	switch {
	case start.DateTime != "" && end.DateTime != "":
		s, err = time.Parse(time.RFC3339, start.DateTime)
		if err != nil {
			return timeInterval{}, false
		}
		e, err = time.Parse(time.RFC3339, end.DateTime)
		if err != nil {
			return timeInterval{}, false
		}
	case start.Date != "" && end.Date != "":
		s, err = time.ParseInLocation("2006-01-02", start.Date, loc)
		if err != nil {
			return timeInterval{}, false
		}
		e, err = time.ParseInLocation("2006-01-02", end.Date, loc)
		if err != nil {
			return timeInterval{}, false
		}
	default:
		return timeInterval{}, false
	}
	if s.Before(winStart) {
		s = winStart
	}
	if e.After(winEnd) {
		e = winEnd
	}
	if !e.After(s) {
		return timeInterval{}, false
	}
	return timeInterval{start: s, end: e}, true
}

func mergeIntervals(in []timeInterval) []timeInterval {
	if len(in) == 0 {
		return nil
	}
	sorted := slices.Clone(in)
	slices.SortFunc(sorted, func(a, b timeInterval) int {
		if a.start.Before(b.start) {
			return -1
		}
		if a.start.After(b.start) {
			return 1
		}
		if a.end.Before(b.end) {
			return -1
		}
		if a.end.After(b.end) {
			return 1
		}
		return 0
	})
	out := []timeInterval{sorted[0]}
	for _, iv := range sorted[1:] {
		last := &out[len(out)-1]
		if !iv.start.After(last.end) {
			if iv.end.After(last.end) {
				last.end = iv.end
			}
			continue
		}
		out = append(out, iv)
	}
	return out
}

func computeFreeIntervals(winStart, winEnd time.Time, busy []timeInterval, minDur time.Duration) []timeInterval {
	var free []timeInterval
	cursor := winStart
	for _, b := range busy {
		if b.start.After(cursor) && b.start.Sub(cursor) >= minDur {
			free = append(free, timeInterval{start: cursor, end: b.start})
		}
		if b.end.After(cursor) {
			cursor = b.end
		}
	}
	if winEnd.After(cursor) && winEnd.Sub(cursor) >= minDur {
		free = append(free, timeInterval{start: cursor, end: winEnd})
	}
	return free
}

func formatIntervals(in []timeInterval, loc *time.Location) []intervalOut {
	out := make([]intervalOut, 0, len(in))
	for _, iv := range in {
		out = append(out, intervalOut{
			Start: iv.start.In(loc).Format(time.RFC3339),
			End:   iv.end.In(loc).Format(time.RFC3339),
		})
	}
	return out
}
