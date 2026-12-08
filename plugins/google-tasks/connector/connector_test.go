package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestGoogleTasksReadWriteAndQueryParams(t *testing.T) {
	t.Parallel()
	svc := New()

	t.Run("list_tasks defaults to @default and formats output", func(t *testing.T) {
		t.Parallel()
		var gotURL string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			gotURL = req.URL
			return &wire.Response{
				Status: http.StatusOK,
				Body: []byte(`{
					"items":[
						{"id":"t1","etag":"\"e1\"","title":"Buy milk","status":"needsAction","due":"2026-12-09T00:00:00Z","updated":"2026-12-08T01:00:00Z"}
					]
				}`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "list_tasks",
			Arguments: json.RawMessage(`{}`),
		}, do)
		if err != nil {
			t.Fatalf("list_tasks: %v", err)
		}
		if !strings.Contains(gotURL, "/lists/@default/tasks?") || !strings.Contains(gotURL, "showCompleted=false") {
			t.Fatalf("gotURL = %q", gotURL)
		}
		if !strings.Contains(string(out), `"id":"t1"`) || !strings.Contains(string(out), `"updated":"2026-12-08T01:00:00Z"`) {
			t.Fatalf("out = %s", out)
		}
	})

	t.Run("create_task sends parent as query parameter and normalizes YYYY-MM-DD due", func(t *testing.T) {
		t.Parallel()
		var gotURL string
		var gotBody map[string]any
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			gotURL = req.URL
			_ = json.Unmarshal(req.Body, &gotBody)
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"t2","title":"Subtask","status":"needsAction","due":"2026-12-12T00:00:00Z","parent":"p1"}`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "create_task",
			Arguments: json.RawMessage(`{"title":"Subtask","due":"2026-12-12","parent_id":"p1"}`),
		}, do)
		if err != nil {
			t.Fatalf("create_task: %v", err)
		}
		if !strings.Contains(gotURL, "/lists/@default/tasks?parent=p1") {
			t.Fatalf("create_task URL = %q, want ?parent=p1", gotURL)
		}
		if _, hasParentInBody := gotBody["parent"]; hasParentInBody || gotBody["due"] != "2026-12-12T00:00:00Z" {
			t.Fatalf("create_task body = %#v", gotBody)
		}
		if !strings.Contains(string(out), `"parent_id":"p1"`) {
			t.Fatalf("create_task out = %s", out)
		}
	})

	t.Run("move_task sends parent and previous as query parameters", func(t *testing.T) {
		t.Parallel()
		var gotURL string
		var gotBody []byte
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			gotURL = req.URL
			gotBody = req.Body
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"t2","title":"Subtask","status":"needsAction","parent":"p1"}`),
			}, nil
		}
		if _, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "move_task",
			Arguments: json.RawMessage(`{"task_id":"t2","parent_id":"p1","previous_id":"prev1"}`),
		}, do); err != nil {
			t.Fatalf("move_task: %v", err)
		}
		if !strings.Contains(gotURL, "/tasks/t2/move?") || !strings.Contains(gotURL, "parent=p1") || !strings.Contains(gotURL, "previous=prev1") || len(gotBody) != 0 {
			t.Fatalf("move_task url=%q body=%q", gotURL, gotBody)
		}
	})

	t.Run("complete_task and delete_task and invalid task_list_id", func(t *testing.T) {
		t.Parallel()
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			switch req.Method {
			case http.MethodPatch:
				return &wire.Response{Status: http.StatusOK, Body: []byte(`{"id":"t2","title":"Done","status":"completed"}`)}, nil
			case http.MethodDelete:
				return &wire.Response{Status: http.StatusNoContent}, nil
			default:
				t.Fatalf("unexpected method %s", req.Method)
				return nil, errors.New("unexpected method")
			}
		}
		comp, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "complete_task",
			Arguments: json.RawMessage(`{"task_id":"t2"}`),
		}, do)
		if err != nil || !strings.Contains(string(comp), `"status":"completed"`) {
			t.Fatalf("complete_task = (%s, %v)", comp, err)
		}
		del, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "delete_task",
			Arguments: json.RawMessage(`{"task_id":"t2"}`),
		}, do)
		if err != nil || !strings.Contains(string(del), `"deleted":true`) {
			t.Fatalf("delete_task = (%s, %v)", del, err)
		}
		if _, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "list_tasks",
			Arguments: json.RawMessage(`{"task_list_id":"../evil"}`),
		}, do); err == nil || err.Error() != googleapi.CodeInvalidArguments {
			t.Fatalf("invalid task_list_id = %v, want %s", err, googleapi.CodeInvalidArguments)
		}
	})
}
