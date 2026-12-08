package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	defaultCalendarID        = "primary"
	defaultListMaxResults    = 20
	maxListMaxResults        = 50
	maxSummaryRunes          = 256
	maxQueryRunes            = 256
	maxListDescriptionRunes  = 1024
	maxEventDescriptionRunes = 16384
	maxEventAttendees        = 100
)

type apiEventDateTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"dateTime,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

type apiPerson struct {
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
}

type apiAttendee struct {
	Email          string `json:"email"`
	DisplayName    string `json:"displayName"`
	ResponseStatus string `json:"responseStatus"`
	Optional       bool   `json:"optional"`
	Self           bool   `json:"self,omitempty"`
}

type apiConferenceData struct {
	EntryPoints []struct {
		EntryPointType string `json:"entryPointType"`
		URI            string `json:"uri"`
	} `json:"entryPoints"`
}

type apiEvent struct {
	ID               string             `json:"id"`
	ETag             string             `json:"etag"`
	Updated          string             `json:"updated,omitempty"`
	Status           string             `json:"status"`
	Transparency     string             `json:"transparency"`
	Summary          string             `json:"summary"`
	Description      string             `json:"description"`
	Location         string             `json:"location"`
	Start            apiEventDateTime   `json:"start"`
	End              apiEventDateTime   `json:"end"`
	Organizer        *apiPerson         `json:"organizer"`
	Attendees        []apiAttendee      `json:"attendees"`
	AttendeesOmitted bool               `json:"attendeesOmitted,omitempty"`
	Recurrence       []string           `json:"recurrence"`
	RecurringEventID string             `json:"recurringEventId"`
	HangoutLink      string             `json:"hangoutLink"`
	ConferenceData   *apiConferenceData `json:"conferenceData"`
	HTMLLink         string             `json:"htmlLink"`
}

func extractSelfResponseStatus(attendees []apiAttendee) string {
	for i := range attendees {
		if attendees[i].Self {
			return sanitizeField(attendees[i].ResponseStatus, 64)
		}
	}
	return ""
}

func resolveCalendarID(raw string) (string, error) {
	if raw == "" {
		return defaultCalendarID, nil
	}
	if err := googleapi.ValidateCalendarID(raw); err != nil {
		return "", err
	}
	return raw, nil
}

func sanitizeBounded(raw string, maxRunes int) (string, bool) {
	clean := googleapi.SanitizeText(raw)
	return googleapi.TruncateRunes(clean, maxRunes)
}

func sanitizeField(raw string, maxRunes int) string {
	out, _ := sanitizeBounded(raw, maxRunes)
	return out
}

func extractEventTimes(ev *apiEvent) (start, end, tz string, allDay bool) {
	if ev.Start.Date != "" && ev.Start.DateTime == "" {
		return sanitizeField(ev.Start.Date, 64), sanitizeField(ev.End.Date, 64), sanitizeField(ev.Start.TimeZone, 64), true
	}
	tz = ev.Start.TimeZone
	if tz == "" {
		tz = ev.End.TimeZone
	}
	return sanitizeField(ev.Start.DateTime, 64), sanitizeField(ev.End.DateTime, 64), sanitizeField(tz, 64), false
}

func extractConferenceURI(ev *apiEvent) string {
	if ev.ConferenceData != nil {
		for _, ep := range ev.ConferenceData.EntryPoints {
			if ep.EntryPointType == "video" && ep.URI != "" {
				return sanitizeField(ep.URI, 512)
			}
		}
		for _, ep := range ev.ConferenceData.EntryPoints {
			if ep.URI != "" {
				return sanitizeField(ep.URI, 512)
			}
		}
	}
	return sanitizeField(ev.HangoutLink, 512)
}

func (s *Service) listCalendars(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		MaxResults int    `json:"max_results"`
		ShowHidden bool   `json:"show_hidden"`
		PageToken  string `json:"page_token"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if args.MaxResults == 0 {
		args.MaxResults = defaultListMaxResults
	}
	if args.MaxResults < 1 || args.MaxResults > maxListMaxResults {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := googleapi.ValidatePageToken(args.PageToken); err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Set("maxResults", strconv.Itoa(args.MaxResults))
	if args.ShowHidden {
		params.Set("showHidden", "true")
	}
	if args.PageToken != "" {
		params.Set("pageToken", args.PageToken)
	}

	var apiResp struct {
		Items []struct {
			ID         string `json:"id"`
			Summary    string `json:"summary"`
			TimeZone   string `json:"timeZone"`
			Primary    bool   `json:"primary"`
			AccessRole string `json:"accessRole"`
			Hidden     bool   `json:"hidden"`
		} `json:"items"`
		NextPageToken string `json:"nextPageToken"`
	}
	endpoint := apiBase + "/users/me/calendarList?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &apiResp); err != nil {
		return nil, err
	}

	type calendarSummary struct {
		ID         string `json:"id"`
		Summary    string `json:"summary"`
		TimeZone   string `json:"time_zone"`
		Primary    bool   `json:"primary"`
		AccessRole string `json:"access_role"`
		Hidden     bool   `json:"hidden"`
	}
	calendars := make([]calendarSummary, 0, len(apiResp.Items))
	for _, item := range apiResp.Items {
		calendars = append(calendars, calendarSummary{
			ID:         sanitizeField(item.ID, 256),
			Summary:    sanitizeField(item.Summary, maxSummaryRunes),
			TimeZone:   sanitizeField(item.TimeZone, 64),
			Primary:    item.Primary,
			AccessRole: sanitizeField(item.AccessRole, 64),
			Hidden:     item.Hidden,
		})
	}
	return googleapi.MarshalOutput(struct {
		Calendars     []calendarSummary `json:"calendars"`
		NextPageToken string            `json:"next_page_token,omitempty"`
	}{
		Calendars:     calendars,
		NextPageToken: sanitizeField(apiResp.NextPageToken, 512),
	})
}

func (s *Service) listEvents(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarID   string `json:"calendar_id"`
		TimeMin      string `json:"time_min"`
		TimeMax      string `json:"time_max"`
		Query        string `json:"query"`
		SingleEvents *bool  `json:"single_events"`
		MaxResults   int    `json:"max_results"`
		PageToken    string `json:"page_token"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calID, err := resolveCalendarID(args.CalendarID)
	if err != nil {
		return nil, err
	}
	if args.MaxResults == 0 {
		args.MaxResults = defaultListMaxResults
	}
	if args.MaxResults < 1 || args.MaxResults > maxListMaxResults {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := googleapi.ValidatePageToken(args.PageToken); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(args.Query) > maxQueryRunes || googleapi.HasControlChars(args.Query, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	var minTime, maxTime bool
	var parsedMin, parsedMax int64
	if args.TimeMin != "" {
		t, err := googleapi.ValidateRFC3339(args.TimeMin)
		if err != nil {
			return nil, err
		}
		minTime = true
		parsedMin = t.UnixNano()
	}
	if args.TimeMax != "" {
		t, err := googleapi.ValidateRFC3339(args.TimeMax)
		if err != nil {
			return nil, err
		}
		maxTime = true
		parsedMax = t.UnixNano()
	}
	if minTime && maxTime && parsedMax <= parsedMin {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	singleEvents := true
	if args.SingleEvents != nil {
		singleEvents = *args.SingleEvents
	}

	params := url.Values{}
	params.Set("maxResults", strconv.Itoa(args.MaxResults))
	if singleEvents {
		params.Set("singleEvents", "true")
		params.Set("orderBy", "startTime")
	}
	if args.TimeMin != "" {
		params.Set("timeMin", args.TimeMin)
	}
	if args.TimeMax != "" {
		params.Set("timeMax", args.TimeMax)
	}
	if strings.TrimSpace(args.Query) != "" {
		params.Set("q", args.Query)
	}
	if args.PageToken != "" {
		params.Set("pageToken", args.PageToken)
	}

	var apiResp struct {
		Items         []apiEvent `json:"items"`
		NextPageToken string     `json:"nextPageToken"`
	}
	endpoint := apiBase + "/calendars/" + url.PathEscape(calID) + "/events?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &apiResp); err != nil {
		return nil, err
	}

	type eventSummary struct {
		ID                   string `json:"id"`
		Summary              string `json:"summary"`
		Status               string `json:"status"`
		Start                string `json:"start"`
		End                  string `json:"end"`
		AllDay               bool   `json:"all_day"`
		Location             string `json:"location,omitempty"`
		Description          string `json:"description,omitempty"`
		DescriptionTruncated bool   `json:"description_truncated,omitempty"`
		AttendeesCount       int    `json:"attendees_count"`
		SelfResponseStatus   string `json:"self_response_status,omitempty"`
		OrganizerEmail       string `json:"organizer_email,omitempty"`
		RecurringEventID     string `json:"recurring_event_id,omitempty"`
		HTMLLink             string `json:"html_link,omitempty"`
		ETag                 string `json:"etag,omitempty"`
		Updated              string `json:"updated,omitempty"`
	}
	events := make([]eventSummary, 0, len(apiResp.Items))
	for i := range apiResp.Items {
		ev := &apiResp.Items[i]
		start, end, _, allDay := extractEventTimes(ev)
		desc, descTrunc := sanitizeBounded(ev.Description, maxListDescriptionRunes)
		organizerEmail := ""
		if ev.Organizer != nil {
			organizerEmail = sanitizeField(ev.Organizer.Email, 254)
		}
		events = append(events, eventSummary{
			ID:                   sanitizeField(ev.ID, 256),
			Summary:              sanitizeField(ev.Summary, maxSummaryRunes),
			Status:               sanitizeField(ev.Status, 64),
			Start:                start,
			End:                  end,
			AllDay:               allDay,
			Location:             sanitizeField(ev.Location, 500),
			Description:          desc,
			DescriptionTruncated: descTrunc,
			AttendeesCount:       len(ev.Attendees),
			SelfResponseStatus:   extractSelfResponseStatus(ev.Attendees),
			OrganizerEmail:       organizerEmail,
			RecurringEventID:     sanitizeField(ev.RecurringEventID, 256),
			HTMLLink:             sanitizeField(ev.HTMLLink, 512),
			ETag:                 sanitizeField(ev.ETag, 256),
			Updated:              sanitizeField(ev.Updated, 64),
		})
	}
	return googleapi.MarshalOutput(struct {
		CalendarID    string         `json:"calendar_id"`
		Events        []eventSummary `json:"events"`
		NextPageToken string         `json:"next_page_token,omitempty"`
	}{
		CalendarID:    calID,
		Events:        events,
		NextPageToken: sanitizeField(apiResp.NextPageToken, 512),
	})
}

func (s *Service) getEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarID string `json:"calendar_id"`
		EventID    string `json:"event_id"`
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

	var ev apiEvent
	endpoint := apiBase + "/calendars/" + url.PathEscape(calID) + "/events/" + url.PathEscape(args.EventID)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &ev); err != nil {
		return nil, err
	}

	type personOut struct {
		Email       string `json:"email,omitempty"`
		DisplayName string `json:"display_name,omitempty"`
	}
	type attendeeOut struct {
		Email          string `json:"email"`
		DisplayName    string `json:"display_name,omitempty"`
		ResponseStatus string `json:"response_status,omitempty"`
		Optional       bool   `json:"optional,omitempty"`
	}

	start, end, tz, allDay := extractEventTimes(&ev)
	desc, descTrunc := sanitizeBounded(ev.Description, maxEventDescriptionRunes)
	var organizer *personOut
	if ev.Organizer != nil {
		organizer = &personOut{
			Email:       sanitizeField(ev.Organizer.Email, 254),
			DisplayName: sanitizeField(ev.Organizer.DisplayName, 256),
		}
	}
	selfResponse := extractSelfResponseStatus(ev.Attendees)
	attendeesTrunc := len(ev.Attendees) > maxEventAttendees
	limit := min(len(ev.Attendees), maxEventAttendees)
	attendees := make([]attendeeOut, 0, limit)
	for i := range limit {
		a := ev.Attendees[i]
		attendees = append(attendees, attendeeOut{
			Email:          sanitizeField(a.Email, 254),
			DisplayName:    sanitizeField(a.DisplayName, 256),
			ResponseStatus: sanitizeField(a.ResponseStatus, 64),
			Optional:       a.Optional,
		})
	}
	recurrence := make([]string, 0, len(ev.Recurrence))
	for _, r := range ev.Recurrence {
		recurrence = append(recurrence, sanitizeField(r, 256))
	}

	return googleapi.MarshalOutput(struct {
		CalendarID           string        `json:"calendar_id"`
		ID                   string        `json:"id"`
		ETag                 string        `json:"etag,omitempty"`
		Updated              string        `json:"updated,omitempty"`
		Status               string        `json:"status,omitempty"`
		Transparency         string        `json:"transparency,omitempty"`
		Summary              string        `json:"summary"`
		Start                string        `json:"start"`
		End                  string        `json:"end"`
		AllDay               bool          `json:"all_day"`
		TimeZone             string        `json:"time_zone,omitempty"`
		Location             string        `json:"location,omitempty"`
		Description          string        `json:"description,omitempty"`
		DescriptionTruncated bool          `json:"description_truncated,omitempty"`
		Organizer            *personOut    `json:"organizer,omitempty"`
		Attendees            []attendeeOut `json:"attendees"`
		AttendeesTruncated   bool          `json:"attendees_truncated,omitempty"`
		SelfResponseStatus   string        `json:"self_response_status,omitempty"`
		Recurrence           []string      `json:"recurrence,omitempty"`
		RecurringEventID     string        `json:"recurring_event_id,omitempty"`
		ConferenceURI        string        `json:"conference_uri,omitempty"`
		HTMLLink             string        `json:"html_link,omitempty"`
	}{
		CalendarID:           calID,
		ID:                   sanitizeField(ev.ID, 256),
		ETag:                 sanitizeField(ev.ETag, 256),
		Updated:              sanitizeField(ev.Updated, 64),
		Status:               sanitizeField(ev.Status, 64),
		Transparency:         sanitizeField(ev.Transparency, 32),
		Summary:              sanitizeField(ev.Summary, maxSummaryRunes),
		Start:                start,
		End:                  end,
		AllDay:               allDay,
		TimeZone:             sanitizeField(tz, 64),
		Location:             sanitizeField(ev.Location, 500),
		Description:          desc,
		DescriptionTruncated: descTrunc,
		Organizer:            organizer,
		Attendees:            attendees,
		AttendeesTruncated:   attendeesTrunc,
		SelfResponseStatus:   selfResponse,
		Recurrence:           recurrence,
		RecurringEventID:     sanitizeField(ev.RecurringEventID, 256),
		ConferenceURI:        extractConferenceURI(&ev),
		HTMLLink:             sanitizeField(ev.HTMLLink, 512),
	})
}
