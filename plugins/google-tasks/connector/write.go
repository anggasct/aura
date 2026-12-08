package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func normalizeDue(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if len(raw) == 10 {
		d, err := googleapi.ValidateDateYYYYMMDD(raw)
		if err != nil {
			return "", err
		}
		return d.UTC().Format(time.RFC3339), nil
	}
	t, err := googleapi.ValidateRFC3339(raw)
	if err != nil {
		return "", err
	}
	return t.UTC().Format(time.RFC3339), nil
}

func (s *Service) createTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskListID string `json:"task_list_id"`
		Title      string `json:"title"`
		Notes      string `json:"notes"`
		Due        string `json:"due"`
		ParentID   string `json:"parent_id"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	listID, err := validateTaskListID(args.TaskListID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Title) == "" || utf8.RuneCountInString(args.Title) > maxTitleRunes || googleapi.HasControlChars(args.Title, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(args.Notes) > maxDetailNotesRunes || googleapi.HasControlChars(args.Notes, true) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	due, err := normalizeDue(args.Due)
	if err != nil {
		return nil, err
	}
	if args.ParentID != "" {
		if err := googleapi.ValidateResourceID(args.ParentID, maxTaskIDLen); err != nil {
			return nil, err
		}
	}

	body := map[string]any{"title": args.Title}
	if args.Notes != "" {
		body["notes"] = args.Notes
	}
	if due != "" {
		body["due"] = due
	}
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks"
	if args.ParentID != "" {
		params := url.Values{}
		params.Set("parent", args.ParentID)
		endpoint += "?" + params.Encode()
	}

	var created apiTask
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    endpoint,
		Body:   body,
	}, &created); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		TaskListID string `json:"task_list_id"`
		taskOut
	}{
		TaskListID: listID,
		taskOut:    formatTask(&created, maxDetailNotesRunes),
	})
}

func (s *Service) updateTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskListID string  `json:"task_list_id"`
		TaskID     string  `json:"task_id"`
		Title      *string `json:"title"`
		Notes      *string `json:"notes"`
		Due        *string `json:"due"`
		Status     *string `json:"status"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	listID, err := validateTaskListID(args.TaskListID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateResourceID(args.TaskID, maxTaskIDLen); err != nil {
		return nil, err
	}
	patch := map[string]any{}
	if args.Title != nil {
		if strings.TrimSpace(*args.Title) == "" || utf8.RuneCountInString(*args.Title) > maxTitleRunes || googleapi.HasControlChars(*args.Title, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		patch["title"] = *args.Title
	}
	if args.Notes != nil {
		if utf8.RuneCountInString(*args.Notes) > maxDetailNotesRunes || googleapi.HasControlChars(*args.Notes, true) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		patch["notes"] = *args.Notes
	}
	if args.Due != nil {
		if *args.Due == "" {
			patch["due"] = nil
		} else {
			due, err := normalizeDue(*args.Due)
			if err != nil {
				return nil, err
			}
			patch["due"] = due
		}
	}
	if args.Status != nil {
		if *args.Status != "needsAction" && *args.Status != "completed" {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		patch["status"] = *args.Status
		if *args.Status == "needsAction" {
			patch["completed"] = nil
		}
	}
	if len(patch) == 0 {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	var updated apiTask
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(args.TaskID)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPatch,
		URL:    endpoint,
		Body:   patch,
	}, &updated); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		TaskListID string `json:"task_list_id"`
		taskOut
	}{
		TaskListID: listID,
		taskOut:    formatTask(&updated, maxDetailNotesRunes),
	})
}

func (s *Service) completeTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskListID string `json:"task_list_id"`
		TaskID     string `json:"task_id"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	listID, err := validateTaskListID(args.TaskListID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateResourceID(args.TaskID, maxTaskIDLen); err != nil {
		return nil, err
	}

	var updated apiTask
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(args.TaskID)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPatch,
		URL:    endpoint,
		Body:   map[string]any{"status": "completed"},
	}, &updated); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		TaskListID string `json:"task_list_id"`
		taskOut
	}{
		TaskListID: listID,
		taskOut:    formatTask(&updated, maxDetailNotesRunes),
	})
}

func (s *Service) moveTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskListID string `json:"task_list_id"`
		TaskID     string `json:"task_id"`
		ParentID   string `json:"parent_id"`
		PreviousID string `json:"previous_id"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	listID, err := validateTaskListID(args.TaskListID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateResourceID(args.TaskID, maxTaskIDLen); err != nil {
		return nil, err
	}
	params := url.Values{}
	if args.ParentID != "" {
		if err := googleapi.ValidateResourceID(args.ParentID, maxTaskIDLen); err != nil {
			return nil, err
		}
		params.Set("parent", args.ParentID)
	}
	if args.PreviousID != "" {
		if err := googleapi.ValidateResourceID(args.PreviousID, maxTaskIDLen); err != nil {
			return nil, err
		}
		params.Set("previous", args.PreviousID)
	}
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(args.TaskID) + "/move"
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	var moved apiTask
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    endpoint,
	}, &moved); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		TaskListID string `json:"task_list_id"`
		taskOut
	}{
		TaskListID: listID,
		taskOut:    formatTask(&moved, maxDetailNotesRunes),
	})
}

func (s *Service) deleteTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskListID string `json:"task_list_id"`
		TaskID     string `json:"task_id"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	listID, err := validateTaskListID(args.TaskListID)
	if err != nil {
		return nil, err
	}
	if err := googleapi.ValidateResourceID(args.TaskID, maxTaskIDLen); err != nil {
		return nil, err
	}
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(args.TaskID)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodDelete,
		URL:    endpoint,
	}, nil); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		TaskListID string `json:"task_list_id"`
		ID         string `json:"id"`
		Deleted    bool   `json:"deleted"`
	}{
		TaskListID: listID,
		ID:         args.TaskID,
		Deleted:    true,
	})
}
