package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/davapi"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

var validTaskStatuses = []string{"NEEDS-ACTION", "IN-PROCESS", "COMPLETED", "CANCELLED"}

func validateEventWindow(start, end string, allDay bool) error {
	if allDay {
		s, err := googleapi.ValidateDateYYYYMMDD(start)
		if err != nil {
			return err
		}
		e, err := googleapi.ValidateDateYYYYMMDD(end)
		if err != nil {
			return err
		}
		if !e.After(s) {
			return googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		return nil
	}
	s, err := googleapi.ValidateRFC3339(start)
	if err != nil {
		return err
	}
	e, err := googleapi.ValidateRFC3339(end)
	if err != nil {
		return err
	}
	if !e.After(s) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func (s *Service) createEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarHref string `json:"calendar_href"`
		Summary      string `json:"summary"`
		Start        string `json:"start"`
		End          string `json:"end"`
		AllDay       bool   `json:"all_day"`
		Location     string `json:"location"`
		Description  string `json:"description"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calURL, err := davapi.ResolveHref(s.baseURL, args.CalendarHref)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Summary) == "" || utf8.RuneCountInString(args.Summary) > maxSummaryRunes || googleapi.HasControlChars(args.Summary, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(args.Location) > maxLocationRunes || googleapi.HasControlChars(args.Location, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(args.Description) > maxDetailDescRunes || googleapi.HasControlChars(args.Description, true) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := validateEventWindow(args.Start, args.End, args.AllDay); err != nil {
		return nil, err
	}
	uid, err := davapi.NewUID()
	if err != nil {
		return nil, err
	}
	ics, err := davapi.BuildEvent(&davapi.EventWrite{
		UID:         uid,
		Summary:     args.Summary,
		Description: args.Description,
		Location:    args.Location,
		Start:       args.Start,
		End:         args.End,
		AllDay:      args.AllDay,
		Now:         s.now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	targetURL, err := davapi.ChildResourceURL(calURL, uid, ".ics")
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, targetURL, map[string]string{
		"Content-Type":  "text/calendar; charset=utf-8",
		"If-None-Match": "*",
	}, []byte(ics))
	if err != nil {
		return nil, err
	}
	parsedTarget, _ := davapi.ResolveHref(s.baseURL, targetURL)
	hrefPath := ""
	if parsedTarget != nil {
		hrefPath = parsedTarget.EscapedPath()
	}
	return googleapi.MarshalOutput(struct {
		Href    string `json:"href"`
		UID     string `json:"uid"`
		ETag    string `json:"etag,omitempty"`
		Summary string `json:"summary"`
		Start   string `json:"start"`
		End     string `json:"end"`
		AllDay  bool   `json:"all_day"`
	}{
		Href:    hrefPath,
		UID:     uid,
		ETag:    sanitizeField(resp.Headers["ETag"], 256),
		Summary: sanitizeField(args.Summary, maxSummaryRunes),
		Start:   args.Start,
		End:     args.End,
		AllDay:  args.AllDay,
	})
}

func (s *Service) updateEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		EventHref    string  `json:"event_href"`
		ExpectedETag string  `json:"expected_etag"`
		Summary      *string `json:"summary"`
		Start        *string `json:"start"`
		End          *string `json:"end"`
		AllDay       *bool   `json:"all_day"`
		Location     *string `json:"location"`
		Description  *string `json:"description"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.EventHref)
	if err != nil {
		return nil, err
	}
	ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
	if err != nil {
		return nil, err
	}
	if args.Summary == nil && args.Start == nil && args.End == nil && args.AllDay == nil && args.Location == nil && args.Description == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.AllDay != nil && args.Start == nil && args.End == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Start != nil && args.End != nil && args.AllDay != nil {
		if err := validateEventWindow(*args.Start, *args.End, *args.AllDay); err != nil {
			return nil, err
		}
	}
	if args.Summary != nil && (strings.TrimSpace(*args.Summary) == "" || utf8.RuneCountInString(*args.Summary) > maxSummaryRunes || googleapi.HasControlChars(*args.Summary, false)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Location != nil && (utf8.RuneCountInString(*args.Location) > maxLocationRunes || googleapi.HasControlChars(*args.Location, false)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Description != nil && (utf8.RuneCountInString(*args.Description) > maxDetailDescRunes || googleapi.HasControlChars(*args.Description, true)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	getResp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/calendar"}, nil)
	if err != nil {
		return nil, err
	}
	if curETag := getResp.Headers["ETag"]; curETag != "" && !davapi.EqualETag(curETag, ifMatch) {
		return nil, googleapi.Fail(googleapi.CodeETagMismatch)
	}
	patched, err := davapi.PatchEvent(string(getResp.Body), &davapi.EventPatch{
		Summary:     args.Summary,
		Description: args.Description,
		Location:    args.Location,
		Start:       args.Start,
		End:         args.End,
		AllDay:      args.AllDay,
		Now:         s.now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	putResp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, resURL.String(), map[string]string{
		"Content-Type": "text/calendar; charset=utf-8",
		"If-Match":     ifMatch,
	}, []byte(patched))
	if err != nil {
		return nil, err
	}
	ev, _ := davapi.ParseEvent(patched)
	return googleapi.MarshalOutput(struct {
		Href    string `json:"href"`
		UID     string `json:"uid"`
		ETag    string `json:"etag,omitempty"`
		Summary string `json:"summary"`
		Start   string `json:"start"`
		End     string `json:"end"`
		AllDay  bool   `json:"all_day"`
	}{
		Href:    resURL.EscapedPath(),
		UID:     sanitizeField(ev.UID, 128),
		ETag:    sanitizeField(putResp.Headers["ETag"], 256),
		Summary: sanitizeField(ev.Summary, maxSummaryRunes),
		Start:   sanitizeField(ev.Start, 64),
		End:     sanitizeField(ev.End, 64),
		AllDay:  ev.AllDay,
	})
}

func (s *Service) deleteEvent(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		EventHref    string `json:"event_href"`
		ExpectedETag string `json:"expected_etag"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.EventHref)
	if err != nil {
		return nil, err
	}
	var hdr map[string]string
	if args.ExpectedETag != "" {
		ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
		if err != nil {
			return nil, err
		}
		hdr = map[string]string{"If-Match": ifMatch}
	}
	if _, err := davapi.DoRaw(ctx, do, call, http.MethodDelete, resURL.String(), hdr, nil); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		Href    string `json:"href"`
		Deleted bool   `json:"deleted"`
	}{Href: resURL.EscapedPath(), Deleted: true})
}

func (s *Service) createTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		CalendarHref string `json:"calendar_href"`
		Summary      string `json:"summary"`
		Description  string `json:"description"`
		Due          string `json:"due"`
		Priority     int    `json:"priority"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	calURL, err := davapi.ResolveHref(s.baseURL, args.CalendarHref)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Summary) == "" || utf8.RuneCountInString(args.Summary) > maxSummaryRunes || googleapi.HasControlChars(args.Summary, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(args.Description) > maxDetailDescRunes || googleapi.HasControlChars(args.Description, true) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Priority < 0 || args.Priority > 9 {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	uid, err := davapi.NewUID()
	if err != nil {
		return nil, err
	}
	ics, err := davapi.BuildTask(&davapi.TaskWrite{
		UID:         uid,
		Summary:     args.Summary,
		Description: args.Description,
		Due:         args.Due,
		Priority:    args.Priority,
		Now:         s.now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	targetURL, err := davapi.ChildResourceURL(calURL, uid, ".ics")
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, targetURL, map[string]string{
		"Content-Type":  "text/calendar; charset=utf-8",
		"If-None-Match": "*",
	}, []byte(ics))
	if err != nil {
		return nil, err
	}
	parsedTarget, _ := davapi.ResolveHref(s.baseURL, targetURL)
	hrefPath := ""
	if parsedTarget != nil {
		hrefPath = parsedTarget.EscapedPath()
	}
	return googleapi.MarshalOutput(struct {
		Href     string `json:"href"`
		UID      string `json:"uid"`
		ETag     string `json:"etag,omitempty"`
		Summary  string `json:"summary"`
		Status   string `json:"status"`
		Due      string `json:"due,omitempty"`
		Priority int    `json:"priority,omitempty"`
	}{
		Href:     hrefPath,
		UID:      uid,
		ETag:     sanitizeField(resp.Headers["ETag"], 256),
		Summary:  sanitizeField(args.Summary, maxSummaryRunes),
		Status:   "NEEDS-ACTION",
		Due:      args.Due,
		Priority: args.Priority,
	})
}

func (s *Service) updateTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskHref     string  `json:"task_href"`
		ExpectedETag string  `json:"expected_etag"`
		Summary      *string `json:"summary"`
		Description  *string `json:"description"`
		Due          *string `json:"due"`
		Status       *string `json:"status"`
		Priority     *int    `json:"priority"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.TaskHref)
	if err != nil {
		return nil, err
	}
	ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
	if err != nil {
		return nil, err
	}
	if args.Summary == nil && args.Description == nil && args.Due == nil && args.Status == nil && args.Priority == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Summary != nil && (strings.TrimSpace(*args.Summary) == "" || utf8.RuneCountInString(*args.Summary) > maxSummaryRunes || googleapi.HasControlChars(*args.Summary, false)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Description != nil && (utf8.RuneCountInString(*args.Description) > maxDetailDescRunes || googleapi.HasControlChars(*args.Description, true)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Status != nil && !slices.Contains(validTaskStatuses, *args.Status) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.Priority != nil && (*args.Priority < 0 || *args.Priority > 9) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	getResp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/calendar"}, nil)
	if err != nil {
		return nil, err
	}
	if curETag := getResp.Headers["ETag"]; curETag != "" && !davapi.EqualETag(curETag, ifMatch) {
		return nil, googleapi.Fail(googleapi.CodeETagMismatch)
	}
	patch := &davapi.TaskPatch{
		Summary:     args.Summary,
		Description: args.Description,
		Due:         args.Due,
		Status:      args.Status,
		Priority:    args.Priority,
		Now:         s.now().UTC(),
	}
	if args.Status != nil && *args.Status == "COMPLETED" {
		now := s.now().UTC()
		patch.CompletedAt = &now
	}
	patched, err := davapi.PatchTask(string(getResp.Body), patch)
	if err != nil {
		return nil, err
	}
	putResp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, resURL.String(), map[string]string{
		"Content-Type": "text/calendar; charset=utf-8",
		"If-Match":     ifMatch,
	}, []byte(patched))
	if err != nil {
		return nil, err
	}
	tk, _ := davapi.ParseTask(patched)
	return googleapi.MarshalOutput(struct {
		Href     string `json:"href"`
		UID      string `json:"uid"`
		ETag     string `json:"etag,omitempty"`
		Summary  string `json:"summary"`
		Status   string `json:"status"`
		Due      string `json:"due,omitempty"`
		Priority int    `json:"priority,omitempty"`
	}{
		Href:     resURL.EscapedPath(),
		UID:      sanitizeField(tk.UID, 128),
		ETag:     sanitizeField(putResp.Headers["ETag"], 256),
		Summary:  sanitizeField(tk.Summary, maxSummaryRunes),
		Status:   sanitizeField(tk.Status, 32),
		Due:      sanitizeField(tk.Due, 64),
		Priority: tk.Priority,
	})
}

func (s *Service) completeTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskHref     string `json:"task_href"`
		ExpectedETag string `json:"expected_etag"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.TaskHref)
	if err != nil {
		return nil, err
	}
	ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
	if err != nil {
		return nil, err
	}
	getResp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/calendar"}, nil)
	if err != nil {
		return nil, err
	}
	if curETag := getResp.Headers["ETag"]; curETag != "" && !davapi.EqualETag(curETag, ifMatch) {
		return nil, googleapi.Fail(googleapi.CodeETagMismatch)
	}
	now := s.now().UTC()
	status := "COMPLETED"
	patched, err := davapi.PatchTask(string(getResp.Body), &davapi.TaskPatch{
		Status:      &status,
		CompletedAt: &now,
		Now:         now,
	})
	if err != nil {
		return nil, err
	}
	putResp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, resURL.String(), map[string]string{
		"Content-Type": "text/calendar; charset=utf-8",
		"If-Match":     ifMatch,
	}, []byte(patched))
	if err != nil {
		return nil, err
	}
	tk, _ := davapi.ParseTask(patched)
	return googleapi.MarshalOutput(struct {
		Href      string `json:"href"`
		UID       string `json:"uid"`
		ETag      string `json:"etag,omitempty"`
		Summary   string `json:"summary"`
		Status    string `json:"status"`
		Completed string `json:"completed,omitempty"`
	}{
		Href:      resURL.EscapedPath(),
		UID:       sanitizeField(tk.UID, 128),
		ETag:      sanitizeField(putResp.Headers["ETag"], 256),
		Summary:   sanitizeField(tk.Summary, maxSummaryRunes),
		Status:    sanitizeField(tk.Status, 32),
		Completed: sanitizeField(tk.Completed, 64),
	})
}

func (s *Service) deleteTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskHref     string `json:"task_href"`
		ExpectedETag string `json:"expected_etag"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.TaskHref)
	if err != nil {
		return nil, err
	}
	var hdr map[string]string
	if args.ExpectedETag != "" {
		ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
		if err != nil {
			return nil, err
		}
		hdr = map[string]string{"If-Match": ifMatch}
	}
	if _, err := davapi.DoRaw(ctx, do, call, http.MethodDelete, resURL.String(), hdr, nil); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		Href    string `json:"href"`
		Deleted bool   `json:"deleted"`
	}{Href: resURL.EscapedPath(), Deleted: true})
}
