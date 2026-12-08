package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxWriteSummaryRunes     = 500
	maxWriteLocationRunes    = 500
	maxWriteDescriptionRunes = 4000
	maxWriteAttendees        = 25
	maxETagBytes             = 256
)

var (
	validSendUpdates    = []string{"none", "all", "externalOnly"}
	validResponseStatus = []string{"accepted", "declined", "tentative"}
)

func validateSendUpdates(raw string) (string, error) {
	if raw == "" {
		return "none", nil
	}
	if !slices.Contains(validSendUpdates, raw) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return raw, nil
}

func validateEventWindow(start, end, tz string, allDay bool) (startDT, endDT apiEventDateTime, err error) {
	if err := googleapi.ValidateIANAOrEmpty(tz); err != nil {
		return apiEventDateTime{}, apiEventDateTime{}, err
	}
	if allDay {
		if tz != "" {
			return apiEventDateTime{}, apiEventDateTime{}, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		s, err := googleapi.ValidateDateYYYYMMDD(start)
		if err != nil {
			return apiEventDateTime{}, apiEventDateTime{}, err
		}
		e, err := googleapi.ValidateDateYYYYMMDD(end)
		if err != nil {
			return apiEventDateTime{}, apiEventDateTime{}, err
		}
		if !e.After(s) {
			return apiEventDateTime{}, apiEventDateTime{}, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		return apiEventDateTime{Date: start}, apiEventDateTime{Date: end}, nil
	}
	s, err := googleapi.ValidateRFC3339(start)
	if err != nil {
		return apiEventDateTime{}, apiEventDateTime{}, err
	}
	e, err := googleapi.ValidateRFC3339(end)
	if err != nil {
		return apiEventDateTime{}, apiEventDateTime{}, err
	}
	if !e.After(s) {
		return apiEventDateTime{}, apiEventDateTime{}, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return apiEventDateTime{DateTime: start, TimeZone: tz}, apiEventDateTime{DateTime: end, TimeZone: tz}, nil
}

func validateAttendees(raw []string) ([]map[string]string, error) {
	if len(raw) > maxWriteAttendees {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	out := make([]map[string]string, 0, len(raw))
	for _, entry := range raw {
		email, err := googleapi.ValidateBareEmail(entry)
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"email": email})
	}
	return out, nil
}

func validatePrintableETag(etag string) error {
	if etag == "" {
		return nil
	}
	if strings.TrimSpace(etag) == "" || len(etag) > maxETagBytes {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	for i := range len(etag) {
		if etag[i] < 0x20 || etag[i] > 0x7E {
			return googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	}
	return nil
}

func writeEventOutput(calID, sendUpdates string, ev *apiEvent) (json.RawMessage, error) {
	start, end, _, allDay := extractEventTimes(ev)
	return googleapi.MarshalOutput(struct {
		CalendarID  string `json:"calendar_id"`
		ID          string `json:"id"`
		ETag        string `json:"etag,omitempty"`
		Status      string `json:"status,omitempty"`
		Summary     string `json:"summary"`
		Start       string `json:"start"`
		End         string `json:"end"`
		AllDay      bool   `json:"all_day"`
		HTMLLink    string `json:"html_link,omitempty"`
		SendUpdates string `json:"send_updates"`
	}{
		CalendarID:  calID,
		ID:          sanitizeField(ev.ID, 256),
		ETag:        sanitizeField(ev.ETag, 256),
		Status:      sanitizeField(ev.Status, 64),
		Summary:     sanitizeField(ev.Summary, maxWriteSummaryRunes),
		Start:       start,
		End:         end,
		AllDay:      allDay,
		HTMLLink:    sanitizeField(ev.HTMLLink, 512),
		SendUpdates: sendUpdates,
	})
}

func (s *Service) createEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarID  string   `json:"calendar_id"`
		Summary     string   `json:"summary"`
		Start       string   `json:"start"`
		End         string   `json:"end"`
		TimeZone    string   `json:"time_zone"`
		AllDay      bool     `json:"all_day"`
		Location    string   `json:"location"`
		Description string   `json:"description"`
		Attendees   []string `json:"attendees"`
		SendUpdates string   `json:"send_updates"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calID, err := resolveCalendarID(args.CalendarID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Summary) == "" || utf8.RuneCountInString(args.Summary) > maxWriteSummaryRunes || googleapi.HasControlChars(args.Summary, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(args.Location) > maxWriteLocationRunes || googleapi.HasControlChars(args.Location, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(args.Description) > maxWriteDescriptionRunes || googleapi.HasControlChars(args.Description, true) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	sendUpdates, err := validateSendUpdates(args.SendUpdates)
	if err != nil {
		return nil, err
	}
	startObj, endObj, err := validateEventWindow(args.Start, args.End, args.TimeZone, args.AllDay)
	if err != nil {
		return nil, err
	}
	attendees, err := validateAttendees(args.Attendees)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"summary": args.Summary,
		"start":   startObj,
		"end":     endObj,
	}
	if args.Location != "" {
		payload["location"] = args.Location
	}
	if args.Description != "" {
		payload["description"] = args.Description
	}
	if len(attendees) > 0 {
		payload["attendees"] = attendees
	}

	var created apiEvent
	endpoint := apiBase + "/calendars/" + url.PathEscape(calID) + "/events?sendUpdates=" + url.QueryEscape(sendUpdates)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    endpoint,
		Body:   payload,
	}, &created); err != nil {
		return nil, err
	}
	return writeEventOutput(calID, sendUpdates, &created)
}

func (s *Service) updateEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarID   string    `json:"calendar_id"`
		EventID      string    `json:"event_id"`
		ExpectedETag string    `json:"expected_etag"`
		Summary      *string   `json:"summary"`
		Start        *string   `json:"start"`
		End          *string   `json:"end"`
		TimeZone     *string   `json:"time_zone"`
		AllDay       bool      `json:"all_day"`
		Location     *string   `json:"location"`
		Description  *string   `json:"description"`
		Attendees    *[]string `json:"attendees"`
		SendUpdates  string    `json:"send_updates"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calID, err := resolveCalendarID(args.CalendarID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateEventID(args.EventID); err != nil {
		return nil, err
	}
	if err := validatePrintableETag(args.ExpectedETag); err != nil {
		return nil, err
	}
	sendUpdates, err := validateSendUpdates(args.SendUpdates)
	if err != nil {
		return nil, err
	}

	patch := map[string]any{}
	if args.Summary != nil {
		if strings.TrimSpace(*args.Summary) == "" || utf8.RuneCountInString(*args.Summary) > maxWriteSummaryRunes || googleapi.HasControlChars(*args.Summary, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		patch["summary"] = *args.Summary
	}
	if (args.Start != nil) != (args.End != nil) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Start == nil && args.AllDay {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	tz := ""
	if args.TimeZone != nil {
		if err := googleapi.ValidateIANAOrEmpty(*args.TimeZone); err != nil {
			return nil, err
		}
		tz = *args.TimeZone
		if args.Start == nil && tz == "" {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	}
	if args.Start != nil && args.End != nil {
		startObj, endObj, err := validateEventWindow(*args.Start, *args.End, tz, args.AllDay)
		if err != nil {
			return nil, err
		}
		if args.AllDay {
			patch["start"] = map[string]any{"date": startObj.Date, "dateTime": nil}
			patch["end"] = map[string]any{"date": endObj.Date, "dateTime": nil}
		} else {
			startPatch := map[string]any{"date": nil, "dateTime": startObj.DateTime}
			endPatch := map[string]any{"date": nil, "dateTime": endObj.DateTime}
			if startObj.TimeZone != "" {
				startPatch["timeZone"] = startObj.TimeZone
				endPatch["timeZone"] = endObj.TimeZone
			}
			patch["start"] = startPatch
			patch["end"] = endPatch
		}
	} else if tz != "" {
		patch["start"] = map[string]any{"timeZone": tz}
		patch["end"] = map[string]any{"timeZone": tz}
	}
	if args.Location != nil {
		if utf8.RuneCountInString(*args.Location) > maxWriteLocationRunes || googleapi.HasControlChars(*args.Location, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		patch["location"] = *args.Location
	}
	if args.Description != nil {
		if utf8.RuneCountInString(*args.Description) > maxWriteDescriptionRunes || googleapi.HasControlChars(*args.Description, true) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		patch["description"] = *args.Description
	}
	if args.Attendees != nil {
		attendees, err := validateAttendees(*args.Attendees)
		if err != nil {
			return nil, err
		}
		patch["attendees"] = attendees
	}
	if len(patch) == 0 {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	baseEventURL := apiBase + "/calendars/" + url.PathEscape(calID) + "/events/" + url.PathEscape(args.EventID)
	var extraHeaders map[string]string
	if args.ExpectedETag != "" {
		var current struct {
			ID   string `json:"id"`
			ETag string `json:"etag"`
		}
		if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
			Call:   call,
			Method: http.MethodGet,
			URL:    baseEventURL + "?fields=id,etag",
		}, &current); err != nil {
			return nil, err
		}
		if current.ETag != args.ExpectedETag {
			return nil, googleapi.Fail(googleapi.CodeETagMismatch)
		}
		extraHeaders = map[string]string{"If-Match": args.ExpectedETag}
	}

	var updated apiEvent
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:    call,
		Method:  http.MethodPatch,
		URL:     baseEventURL + "?sendUpdates=" + url.QueryEscape(sendUpdates),
		Body:    patch,
		Headers: extraHeaders,
	}, &updated); err != nil {
		return nil, err
	}
	return writeEventOutput(calID, sendUpdates, &updated)
}

func (s *Service) deleteEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarID  string `json:"calendar_id"`
		EventID     string `json:"event_id"`
		SendUpdates string `json:"send_updates"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calID, err := resolveCalendarID(args.CalendarID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateEventID(args.EventID); err != nil {
		return nil, err
	}
	sendUpdates, err := validateSendUpdates(args.SendUpdates)
	if err != nil {
		return nil, err
	}

	endpoint := apiBase + "/calendars/" + url.PathEscape(calID) + "/events/" + url.PathEscape(args.EventID) + "?sendUpdates=" + url.QueryEscape(sendUpdates)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodDelete,
		URL:    endpoint,
	}, nil); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		CalendarID  string `json:"calendar_id"`
		EventID     string `json:"event_id"`
		Deleted     bool   `json:"deleted"`
		SendUpdates string `json:"send_updates"`
	}{
		CalendarID:  calID,
		EventID:     args.EventID,
		Deleted:     true,
		SendUpdates: sendUpdates,
	})
}

func (s *Service) respondEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarID     string `json:"calendar_id"`
		EventID        string `json:"event_id"`
		ResponseStatus string `json:"response_status"`
		SendUpdates    string `json:"send_updates"`
		ExpectedETag   string `json:"expected_etag"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calID, err := resolveCalendarID(args.CalendarID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateEventID(args.EventID); err != nil {
		return nil, err
	}
	if !slices.Contains(validResponseStatus, args.ResponseStatus) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	sendUpdates, err := validateSendUpdates(args.SendUpdates)
	if err != nil {
		return nil, err
	}
	if err := validatePrintableETag(args.ExpectedETag); err != nil {
		return nil, err
	}

	baseEventURL := apiBase + "/calendars/" + url.PathEscape(calID) + "/events/" + url.PathEscape(args.EventID)
	var current struct {
		ETag             string           `json:"etag"`
		AttendeesOmitted bool             `json:"attendeesOmitted"`
		Attendees        []map[string]any `json:"attendees"`
	}
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    baseEventURL,
	}, &current); err != nil {
		return nil, err
	}
	if args.ExpectedETag != "" && current.ETag != args.ExpectedETag {
		return nil, googleapi.Fail(googleapi.CodeETagMismatch)
	}
	if current.AttendeesOmitted {
		return nil, googleapi.Fail(googleapi.CodeConflict)
	}
	selfIdx := -1
	for i, attendee := range current.Attendees {
		if isSelf, ok := attendee["self"].(bool); ok && isSelf {
			selfIdx = i
			break
		}
	}
	if selfIdx < 0 {
		return nil, googleapi.Fail(googleapi.CodeNotFound)
	}
	current.Attendees[selfIdx]["responseStatus"] = args.ResponseStatus

	var extraHeaders map[string]string
	if current.ETag != "" {
		extraHeaders = map[string]string{"If-Match": current.ETag}
	}
	var updated apiEvent
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:    call,
		Method:  http.MethodPatch,
		URL:     baseEventURL + "?sendUpdates=" + url.QueryEscape(sendUpdates),
		Body:    map[string]any{"attendees": current.Attendees},
		Headers: extraHeaders,
	}, &updated); err != nil {
		return nil, err
	}
	start, end, _, allDay := extractEventTimes(&updated)
	return googleapi.MarshalOutput(struct {
		CalendarID         string `json:"calendar_id"`
		ID                 string `json:"id"`
		ETag               string `json:"etag,omitempty"`
		Status             string `json:"status,omitempty"`
		Summary            string `json:"summary"`
		Start              string `json:"start"`
		End                string `json:"end"`
		AllDay             bool   `json:"all_day"`
		SelfResponseStatus string `json:"self_response_status"`
		SendUpdates        string `json:"send_updates"`
		HTMLLink           string `json:"html_link,omitempty"`
	}{
		CalendarID:         calID,
		ID:                 sanitizeField(updated.ID, 256),
		ETag:               sanitizeField(updated.ETag, 256),
		Status:             sanitizeField(updated.Status, 64),
		Summary:            sanitizeField(updated.Summary, maxWriteSummaryRunes),
		Start:              start,
		End:                end,
		AllDay:             allDay,
		SelfResponseStatus: extractSelfResponseStatus(updated.Attendees),
		SendUpdates:        sendUpdates,
		HTMLLink:           sanitizeField(updated.HTMLLink, 512),
	})
}
