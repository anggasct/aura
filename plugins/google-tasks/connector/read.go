package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	defaultTaskListID   = "@default"
	defaultListMax      = 20
	maxListMax          = 50
	maxTaskIDLen        = 128
	maxTitleRunes       = 500
	maxListNotesRunes   = 1024
	maxDetailNotesRunes = 4000
)

type apiTaskList struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
}

type apiTask struct {
	ID        string `json:"id"`
	ETag      string `json:"etag"`
	Title     string `json:"title"`
	Notes     string `json:"notes"`
	Status    string `json:"status"`
	Due       string `json:"due"`
	Completed string `json:"completed"`
	Updated   string `json:"updated"`
	Parent    string `json:"parent"`
	Position  string `json:"position"`
}

type taskOut struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Notes          string `json:"notes,omitempty"`
	NotesTruncated bool   `json:"notes_truncated,omitempty"`
	Status         string `json:"status"`
	Due            string `json:"due,omitempty"`
	Completed      string `json:"completed,omitempty"`
	Updated        string `json:"updated,omitempty"`
	ParentID       string `json:"parent_id,omitempty"`
	Position       string `json:"position,omitempty"`
	ETag           string `json:"etag,omitempty"`
}

func validateTaskListID(raw string) (string, error) {
	if raw == "" || raw == defaultTaskListID {
		return defaultTaskListID, nil
	}
	if err := googleapi.ValidateResourceID(raw, maxTaskIDLen); err != nil {
		return "", err
	}
	return raw, nil
}

func sanitizeField(raw string, maxRunes int) string {
	out, _ := googleapi.TruncateRunes(googleapi.SanitizeText(raw), maxRunes)
	return out
}

func formatTask(t *apiTask, maxNotes int) taskOut {
	notes, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(t.Notes), maxNotes)
	return taskOut{
		ID:             sanitizeField(t.ID, maxTaskIDLen),
		Title:          sanitizeField(t.Title, maxTitleRunes),
		Notes:          notes,
		NotesTruncated: trunc,
		Status:         sanitizeField(t.Status, 32),
		Due:            sanitizeField(t.Due, 64),
		Completed:      sanitizeField(t.Completed, 64),
		Updated:        sanitizeField(t.Updated, 64),
		ParentID:       sanitizeField(t.Parent, maxTaskIDLen),
		Position:       sanitizeField(t.Position, 64),
		ETag:           sanitizeField(t.ETag, 256),
	}
}

func (s *Service) listTaskLists(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		MaxResults int    `json:"max_results"`
		PageToken  string `json:"page_token"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultListMax
	}
	if limit < 1 || limit > maxListMax {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := googleapi.ValidatePageToken(args.PageToken); err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("maxResults", strconv.Itoa(limit))
	if args.PageToken != "" {
		params.Set("pageToken", args.PageToken)
	}

	var apiResp struct {
		Items         []apiTaskList `json:"items"`
		NextPageToken string        `json:"nextPageToken"`
	}
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    apiBase + "/users/@me/lists?" + params.Encode(),
	}, &apiResp); err != nil {
		return nil, err
	}
	type listOut struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Updated string `json:"updated,omitempty"`
	}
	lists := make([]listOut, 0, len(apiResp.Items))
	for i := range apiResp.Items {
		item := &apiResp.Items[i]
		lists = append(lists, listOut{
			ID:      sanitizeField(item.ID, maxTaskIDLen),
			Title:   sanitizeField(item.Title, maxTitleRunes),
			Updated: sanitizeField(item.Updated, 64),
		})
	}
	return googleapi.MarshalOutput(struct {
		TaskLists     []listOut `json:"task_lists"`
		NextPageToken string    `json:"next_page_token,omitempty"`
	}{
		TaskLists:     lists,
		NextPageToken: sanitizeField(apiResp.NextPageToken, 512),
	})
}

func (s *Service) listTasks(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		TaskListID    string `json:"task_list_id"`
		ShowCompleted bool   `json:"show_completed"`
		DueMin        string `json:"due_min"`
		DueMax        string `json:"due_max"`
		MaxResults    int    `json:"max_results"`
		PageToken     string `json:"page_token"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	listID, err := validateTaskListID(args.TaskListID)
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
	if err := googleapi.ValidatePageToken(args.PageToken); err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("maxResults", strconv.Itoa(limit))
	params.Set("showCompleted", strconv.FormatBool(args.ShowCompleted))
	params.Set("showHidden", "false")
	if args.DueMin != "" {
		if _, err := googleapi.ValidateRFC3339(args.DueMin); err != nil {
			return nil, err
		}
		params.Set("dueMin", args.DueMin)
	}
	if args.DueMax != "" {
		if _, err := googleapi.ValidateRFC3339(args.DueMax); err != nil {
			return nil, err
		}
		params.Set("dueMax", args.DueMax)
	}
	if args.PageToken != "" {
		params.Set("pageToken", args.PageToken)
	}

	var apiResp struct {
		Items         []apiTask `json:"items"`
		NextPageToken string    `json:"nextPageToken"`
	}
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &apiResp); err != nil {
		return nil, err
	}
	tasks := make([]taskOut, 0, len(apiResp.Items))
	for i := range apiResp.Items {
		tasks = append(tasks, formatTask(&apiResp.Items[i], maxListNotesRunes))
	}
	return googleapi.MarshalOutput(struct {
		TaskListID    string    `json:"task_list_id"`
		Tasks         []taskOut `json:"tasks"`
		NextPageToken string    `json:"next_page_token,omitempty"`
	}{
		TaskListID:    listID,
		Tasks:         tasks,
		NextPageToken: sanitizeField(apiResp.NextPageToken, 512),
	})
}

func (s *Service) getTask(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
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
	var item apiTask
	endpoint := apiBase + "/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(args.TaskID)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &item); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		TaskListID string `json:"task_list_id"`
		taskOut
	}{
		TaskListID: listID,
		taskOut:    formatTask(&item, maxDetailNotesRunes),
	})
}
