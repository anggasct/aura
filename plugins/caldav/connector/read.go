package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/davapi"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	defaultListMax        = 20
	maxListMax            = 50
	defaultWindowDays     = 7
	maxWindowDays         = 90
	maxSummaryRunes       = 500
	maxLocationRunes      = 500
	maxListDescRunes      = 1024
	maxDetailDescRunes    = 4000
	propfindDiscoveryBody = `<?xml version="1.0" encoding="utf-8"?>` +
		`<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` +
		`<D:prop><D:current-user-principal/><C:calendar-home-set/><D:resourcetype/><D:displayname/><D:getetag/><C:supported-calendar-component-set/></D:prop>` +
		`</D:propfind>`
	propfindCalendarsBody = `<?xml version="1.0" encoding="utf-8"?>` +
		`<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` +
		`<D:prop><D:displayname/><D:resourcetype/><D:getetag/><C:supported-calendar-component-set/></D:prop>` +
		`</D:propfind>`
	reportVTodoBody = `<?xml version="1.0" encoding="utf-8"?>` +
		`<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` +
		`<D:prop><D:getetag/><C:calendar-data/></D:prop>` +
		`<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VTODO"/></C:comp-filter></C:filter>` +
		`</C:calendar-query>`
)

func sanitizeField(raw string, maxRunes int) string {
	out, _ := googleapi.TruncateRunes(googleapi.SanitizeText(raw), maxRunes)
	return out
}

func (s *Service) listCalendars(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct{}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}

	homeURL := s.baseURL
	resp0, err := davapi.DoXML(ctx, do, call, davapi.MethodPropfind, s.baseURL.String(), "0", []byte(propfindDiscoveryBody))
	if err != nil {
		return nil, err
	}
	items0, err := davapi.ParseMultistatus(resp0.Body)
	if err != nil {
		return nil, err
	}
	var principalHref, calHomeHref string
	for i := range items0 {
		if items0[i].CalendarHomeHref != "" && calHomeHref == "" {
			calHomeHref = items0[i].CalendarHomeHref
		}
		if items0[i].CurrentUserPrincipalHref != "" && principalHref == "" {
			principalHref = items0[i].CurrentUserPrincipalHref
		}
	}
	homeReqURL := s.baseURL
	if calHomeHref == "" && principalHref != "" {
		principalURL, rErr := davapi.ResolveHref(s.baseURL, principalHref)
		if rErr != nil {
			return nil, rErr
		}
		homeReqURL = principalURL
		respP, pErr := davapi.DoXML(ctx, do, call, davapi.MethodPropfind, principalURL.String(), "0", []byte(propfindDiscoveryBody))
		if pErr != nil {
			return nil, pErr
		}
		itemsP, parseErr := davapi.ParseMultistatus(respP.Body)
		if parseErr != nil {
			return nil, parseErr
		}
		for i := range itemsP {
			if itemsP[i].CalendarHomeHref != "" {
				calHomeHref = itemsP[i].CalendarHomeHref
				break
			}
		}
	}
	if calHomeHref != "" {
		resolved, rErr := davapi.ResolveRelativeHref(s.baseURL, homeReqURL, calHomeHref)
		if rErr != nil {
			return nil, rErr
		}
		homeURL = resolved
	}

	resp1, err := davapi.DoXML(ctx, do, call, davapi.MethodPropfind, homeURL.String(), "1", []byte(propfindCalendarsBody))
	if err != nil {
		return nil, err
	}
	items1, err := davapi.ParseMultistatus(resp1.Body)
	if err != nil {
		return nil, err
	}
	type calOut struct {
		Href        string   `json:"href"`
		DisplayName string   `json:"display_name"`
		Components  []string `json:"components"`
		ETag        string   `json:"etag,omitempty"`
	}
	cals := make([]calOut, 0, len(items1))
	for i := range items1 {
		if !items1[i].IsCalendar || items1[i].Href == "" {
			continue
		}
		resolved, rErr := davapi.ResolveRelativeHref(s.baseURL, homeURL, items1[i].Href)
		if rErr != nil {
			return nil, rErr
		}
		cals = append(cals, calOut{
			Href:        resolved.EscapedPath(),
			DisplayName: sanitizeField(items1[i].DisplayName, 256),
			Components:  items1[i].Components,
			ETag:        sanitizeField(items1[i].ETag, 256),
		})
	}
	return googleapi.MarshalOutput(struct {
		Calendars []calOut `json:"calendars"`
	}{Calendars: cals})
}

func (s *Service) listEvents(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarHref string `json:"calendar_href"`
		TimeMin      string `json:"time_min"`
		TimeMax      string `json:"time_max"`
		MaxResults   int    `json:"max_results"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calURL, err := davapi.ResolveHref(s.baseURL, args.CalendarHref)
	if err != nil {
		return nil, err
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultListMax
	}
	if limit < 1 || limit > maxListMax {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	tMin := s.now().UTC()
	if args.TimeMin != "" {
		tMin, err = googleapi.ValidateRFC3339(args.TimeMin)
		if err != nil {
			return nil, err
		}
		tMin = tMin.UTC()
	}
	tMax := tMin.Add(defaultWindowDays * 24 * time.Hour)
	if args.TimeMax != "" {
		tMax, err = googleapi.ValidateRFC3339(args.TimeMax)
		if err != nil {
			return nil, err
		}
		tMax = tMax.UTC()
	}
	if !tMax.After(tMin) || tMax.Sub(tMin) > maxWindowDays*24*time.Hour {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	startStr := tMin.Format("20060102T150405Z")
	endStr := tMax.Format("20060102T150405Z")
	queryXML := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`+
			`<D:prop><D:getetag/><C:calendar-data><C:expand start="%s" end="%s"/></C:calendar-data></D:prop>`+
			`<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"><C:time-range start="%s" end="%s"/></C:comp-filter></C:comp-filter></C:filter>`+
			`</C:calendar-query>`,
		startStr, endStr, startStr, endStr,
	)

	resp, err := davapi.DoXML(ctx, do, call, davapi.MethodReport, calURL.String(), "1", []byte(queryXML))
	if err != nil {
		return nil, err
	}
	items, err := davapi.ParseMultistatus(resp.Body)
	if err != nil {
		return nil, err
	}
	type eventOut struct {
		Href                 string `json:"href"`
		UID                  string `json:"uid"`
		ETag                 string `json:"etag,omitempty"`
		Summary              string `json:"summary"`
		Start                string `json:"start"`
		End                  string `json:"end"`
		AllDay               bool   `json:"all_day"`
		Location             string `json:"location,omitempty"`
		Status               string `json:"status,omitempty"`
		SelfResponseStatus   string `json:"self_response_status,omitempty"`
		Description          string `json:"description,omitempty"`
		DescriptionTruncated bool   `json:"description_truncated,omitempty"`
	}
	events := make([]eventOut, 0, min(len(items), limit))
	for i := range items {
		if len(events) >= limit {
			break
		}
		if items[i].CalendarData == "" || items[i].Href == "" {
			continue
		}
		resURL, rErr := davapi.ResolveRelativeHref(s.baseURL, calURL, items[i].Href)
		if rErr != nil {
			return nil, rErr
		}
		parsedEvents, parseErr := davapi.ParseEvents(items[i].CalendarData)
		if parseErr != nil {
			continue
		}
		for j := range parsedEvents {
			if len(events) >= limit {
				break
			}
			ev := &parsedEvents[j]
			desc, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(ev.Description), maxListDescRunes)
			events = append(events, eventOut{
				Href:                 resURL.EscapedPath(),
				UID:                  sanitizeField(ev.UID, 128),
				ETag:                 sanitizeField(items[i].ETag, 256),
				Summary:              sanitizeField(ev.Summary, maxSummaryRunes),
				Start:                sanitizeField(ev.Start, 64),
				End:                  sanitizeField(ev.End, 64),
				AllDay:               ev.AllDay,
				Location:             sanitizeField(ev.Location, maxLocationRunes),
				Status:               sanitizeField(ev.Status, 64),
				SelfResponseStatus:   sanitizeField(ev.SelfResponseStatus, 64),
				Description:          desc,
				DescriptionTruncated: trunc,
			})
		}
	}
	return googleapi.MarshalOutput(struct {
		CalendarHref string     `json:"calendar_href"`
		Events       []eventOut `json:"events"`
	}{
		CalendarHref: calURL.EscapedPath(),
		Events:       events,
	})
}

func (s *Service) getEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		EventHref string `json:"event_href"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.EventHref)
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/calendar"}, nil)
	if err != nil {
		return nil, err
	}
	ev, err := davapi.ParseEvent(string(resp.Body))
	if err != nil {
		return nil, err
	}
	desc, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(ev.Description), maxDetailDescRunes)
	return googleapi.MarshalOutput(struct {
		Href                 string `json:"href"`
		UID                  string `json:"uid"`
		ETag                 string `json:"etag,omitempty"`
		Summary              string `json:"summary"`
		Start                string `json:"start"`
		End                  string `json:"end"`
		AllDay               bool   `json:"all_day"`
		Location             string `json:"location,omitempty"`
		Status               string `json:"status,omitempty"`
		RRule                string `json:"rrule,omitempty"`
		Description          string `json:"description,omitempty"`
		DescriptionTruncated bool   `json:"description_truncated,omitempty"`
	}{
		Href:                 resURL.EscapedPath(),
		UID:                  sanitizeField(ev.UID, 128),
		ETag:                 sanitizeField(resp.Headers["ETag"], 256),
		Summary:              sanitizeField(ev.Summary, maxSummaryRunes),
		Start:                sanitizeField(ev.Start, 64),
		End:                  sanitizeField(ev.End, 64),
		AllDay:               ev.AllDay,
		Location:             sanitizeField(ev.Location, maxLocationRunes),
		Status:               sanitizeField(ev.Status, 64),
		RRule:                sanitizeField(ev.RRule, 256),
		Description:          desc,
		DescriptionTruncated: trunc,
	})
}

func (s *Service) listTasks(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarHref     string `json:"calendar_href"`
		IncludeCompleted bool   `json:"include_completed"`
		MaxResults       int    `json:"max_results"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calURL, err := davapi.ResolveHref(s.baseURL, args.CalendarHref)
	if err != nil {
		return nil, err
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultListMax
	}
	if limit < 1 || limit > maxListMax {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	resp, err := davapi.DoXML(ctx, do, call, davapi.MethodReport, calURL.String(), "1", []byte(reportVTodoBody))
	if err != nil {
		return nil, err
	}
	items, err := davapi.ParseMultistatus(resp.Body)
	if err != nil {
		return nil, err
	}
	type taskOut struct {
		Href                 string `json:"href"`
		UID                  string `json:"uid"`
		ETag                 string `json:"etag,omitempty"`
		Summary              string `json:"summary"`
		Status               string `json:"status"`
		Due                  string `json:"due,omitempty"`
		Completed            string `json:"completed,omitempty"`
		Priority             int    `json:"priority,omitempty"`
		Description          string `json:"description,omitempty"`
		DescriptionTruncated bool   `json:"description_truncated,omitempty"`
	}
	tasks := make([]taskOut, 0, min(len(items), limit))
	for i := range items {
		if len(tasks) >= limit {
			break
		}
		if items[i].CalendarData == "" || items[i].Href == "" {
			continue
		}
		resURL, rErr := davapi.ResolveRelativeHref(s.baseURL, calURL, items[i].Href)
		if rErr != nil {
			return nil, rErr
		}
		tk, parseErr := davapi.ParseTask(items[i].CalendarData)
		if parseErr != nil {
			continue
		}
		if !args.IncludeCompleted && strings.EqualFold(tk.Status, "COMPLETED") {
			continue
		}
		desc, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(tk.Description), maxListDescRunes)
		tasks = append(tasks, taskOut{
			Href:                 resURL.EscapedPath(),
			UID:                  sanitizeField(tk.UID, 128),
			ETag:                 sanitizeField(items[i].ETag, 256),
			Summary:              sanitizeField(tk.Summary, maxSummaryRunes),
			Status:               sanitizeField(tk.Status, 32),
			Due:                  sanitizeField(tk.Due, 64),
			Completed:            sanitizeField(tk.Completed, 64),
			Priority:             tk.Priority,
			Description:          desc,
			DescriptionTruncated: trunc,
		})
	}
	return googleapi.MarshalOutput(struct {
		CalendarHref string    `json:"calendar_href"`
		Tasks        []taskOut `json:"tasks"`
	}{
		CalendarHref: calURL.EscapedPath(),
		Tasks:        tasks,
	})
}

func (s *Service) getTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskHref string `json:"task_href"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.TaskHref)
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/calendar"}, nil)
	if err != nil {
		return nil, err
	}
	tk, err := davapi.ParseTask(string(resp.Body))
	if err != nil {
		return nil, err
	}
	desc, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(tk.Description), maxDetailDescRunes)
	return googleapi.MarshalOutput(struct {
		Href                 string `json:"href"`
		UID                  string `json:"uid"`
		ETag                 string `json:"etag,omitempty"`
		Summary              string `json:"summary"`
		Status               string `json:"status"`
		Due                  string `json:"due,omitempty"`
		Completed            string `json:"completed,omitempty"`
		Priority             int    `json:"priority,omitempty"`
		Description          string `json:"description,omitempty"`
		DescriptionTruncated bool   `json:"description_truncated,omitempty"`
	}{
		Href:                 resURL.EscapedPath(),
		UID:                  sanitizeField(tk.UID, 128),
		ETag:                 sanitizeField(resp.Headers["ETag"], 256),
		Summary:              sanitizeField(tk.Summary, maxSummaryRunes),
		Status:               sanitizeField(tk.Status, 32),
		Due:                  sanitizeField(tk.Due, 64),
		Completed:            sanitizeField(tk.Completed, 64),
		Priority:             tk.Priority,
		Description:          desc,
		DescriptionTruncated: trunc,
	})
}
