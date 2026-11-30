package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestCreateFolderValidAndInvalidInputs(t *testing.T) {
	t.Parallel()
	svc := New()

	var gotMethod, gotURL string
	var gotBody map[string]any
	raw, err := svc.Invoke(t.Context(), &wire.Call{
		Tool:      "create_folder",
		Arguments: json.RawMessage(`{"name":"Quarterly Reports","parent_id":"root"}`),
	}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		gotMethod = req.Method
		gotURL = req.URL
		if err := json.Unmarshal(req.Body, &gotBody); err != nil {
			t.Fatalf("unmarshal req body: %v", err)
		}
		return &wire.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"id":"fld-1","name":"Quarterly Reports","mimeType":"application/vnd.google-apps.folder","parents":["root"],"webViewLink":"https://drive.google.com/drive/folders/fld-1"}`),
		}, nil
	})
	if err != nil {
		t.Fatalf("create_folder: %v", err)
	}
	if gotMethod != http.MethodPost || !strings.Contains(gotURL, "/files?fields=") {
		t.Fatalf("req = %s %s", gotMethod, gotURL)
	}
	if gotBody["mimeType"] != folderMIME || gotBody["name"] != "Quarterly Reports" {
		t.Fatalf("body = %+v", gotBody)
	}
	var out writeFileOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.ID != "fld-1" || out.MimeType != folderMIME {
		t.Fatalf("out = %+v", out)
	}

	called := false
	neverDo := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
		called = true
		return nil, errors.New("unexpected http call")
	}
	for _, bad := range []string{
		`{"name":""}`,
		`{"name":"   "}`,
		`{"name":"a/b"}`,
		`{"name":"a\\b"}`,
		`{"name":".."}`,
		`{"name":"."}`,
		`{"name":"bad\nname"}`,
		`{"name":"ok","parent_id":"../escape"}`,
		`{"name":"ok","extra":1}`,
	} {
		_, err := svc.Invoke(t.Context(), &wire.Call{Tool: "create_folder", Arguments: json.RawMessage(bad)}, neverDo)
		if got := errorCode(err); got != googleapi.CodeInvalidArguments {
			t.Fatalf("bad input %s: code = %q, want %q", bad, got, googleapi.CodeInvalidArguments)
		}
	}
	if called {
		t.Fatal("invalid create_folder args must not issue HTTP calls")
	}
}

func TestMoveRenamePreflightAndPatch(t *testing.T) {
	t.Parallel()
	svc := New()

	t.Run("rejects trashed item before patch", func(t *testing.T) {
		steps := 0
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "move_rename",
			Arguments: json.RawMessage(`{"file_id":"f-1","new_name":"Renamed"}`),
		}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			steps++
			if req.Method != http.MethodGet {
				t.Fatalf("step %d method = %s, want GET", steps, req.Method)
			}
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"f-1","parents":["p-old"],"trashed":true}`),
			}, nil
		})
		if got := errorCode(err); got != googleapi.CodeNotFound || steps != 1 {
			t.Fatalf("code=%q steps=%d, want %q and 1", got, steps, googleapi.CodeNotFound)
		}
	})

	t.Run("refuses no-op same-parent move before patch", func(t *testing.T) {
		steps := 0
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "move_rename",
			Arguments: json.RawMessage(`{"file_id":"f-1","new_parent_id":"p-same"}`),
		}, func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			steps++
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"f-1","parents":["p-same"],"trashed":false}`),
			}, nil
		})
		if got := errorCode(err); got != googleapi.CodeInvalidArguments || steps != 1 {
			t.Fatalf("code=%q steps=%d, want %q and 1", got, steps, googleapi.CodeInvalidArguments)
		}
	})

	t.Run("refuses self move and empty update without HTTP", func(t *testing.T) {
		called := false
		neverDo := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			called = true
			return nil, errors.New("unexpected http call")
		}
		for _, bad := range []string{
			`{"file_id":"f-1"}`,
			`{"file_id":"f-1","new_parent_id":"f-1"}`,
		} {
			_, err := svc.Invoke(t.Context(), &wire.Call{Tool: "move_rename", Arguments: json.RawMessage(bad)}, neverDo)
			if got := errorCode(err); got != googleapi.CodeInvalidArguments {
				t.Fatalf("input %s: code = %q, want %q", bad, got, googleapi.CodeInvalidArguments)
			}
		}
		if called {
			t.Fatal("invalid move_rename args must not issue HTTP calls")
		}
	})

	t.Run("move and rename computes addParents and removeParents", func(t *testing.T) {
		var patchURL string
		var patchBody map[string]any
		steps := 0
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "move_rename",
			Arguments: json.RawMessage(`{"file_id":"f-1","new_name":"Moved.txt","new_parent_id":"p-new"}`),
		}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			steps++
			if steps == 1 {
				if req.Method != http.MethodGet {
					t.Fatalf("step 1 method = %s, want GET", req.Method)
				}
				return &wire.Response{
					Status: http.StatusOK,
					Body:   []byte(`{"id":"f-1","parents":["p-old-1","p-old-2"],"trashed":false}`),
				}, nil
			}
			if req.Method != http.MethodPatch {
				t.Fatalf("step 2 method = %s, want PATCH", req.Method)
			}
			patchURL = req.URL
			if err := json.Unmarshal(req.Body, &patchBody); err != nil {
				t.Fatalf("unmarshal patch body: %v", err)
			}
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"f-1","name":"Moved.txt","mimeType":"text/plain","parents":["p-new"]}`),
			}, nil
		})
		if err != nil {
			t.Fatalf("move_rename: %v", err)
		}
		u, err := url.Parse(patchURL)
		if err != nil {
			t.Fatalf("parse URL: %v", err)
		}
		if u.Query().Get("addParents") != "p-new" || u.Query().Get("removeParents") != "p-old-1,p-old-2" {
			t.Fatalf("patch query = %s", u.RawQuery)
		}
		if patchBody["name"] != "Moved.txt" {
			t.Fatalf("patch body = %+v", patchBody)
		}
		var out writeFileOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Name != "Moved.txt" || len(out.Parents) != 1 || out.Parents[0] != "p-new" {
			t.Fatalf("out = %+v", out)
		}
	})
}
