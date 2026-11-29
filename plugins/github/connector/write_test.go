package connector

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

func TestGitHubWriteToolsCreatePRAndComment(t *testing.T) {
	t.Run("create_pr sends exact body with X-Request-Id and returns external_id", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if req.Method != http.MethodPost || req.URL != apiBase+"/repos/octo/repo/pulls" {
				t.Errorf("request = %s %s", req.Method, req.URL)
			}
			if req.Headers["X-Request-Id"] != requestID("idem-pr-1") {
				t.Errorf("X-Request-Id = %q, want %q", req.Headers["X-Request-Id"], requestID("idem-pr-1"))
			}
			var sent map[string]any
			if err := json.Unmarshal(req.Body, &sent); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if sent["body"] != "Exact approved body." || sent["title"] != "Add feature" || sent["draft"] != true {
				t.Errorf("sent body = %v", sent)
			}
			return jsonResponse(t, http.StatusCreated, map[string]any{
				"number": 42, "draft": true, "html_url": "https://github.com/octo/repo/pull/42",
				"head": map[string]any{"sha": strings.Repeat("a", 40)},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{
			tool: toolCreatePR,
			key:  "idem-pr-1",
			args: map[string]any{
				"repo": "octo/repo", "head": "feat/x", "base": "main",
				"title": "Add feature", "draft": true, "body": "Exact approved body.",
			},
		})
		if err != nil {
			t.Fatalf("create_pr: %v", err)
		}
		var out createPROutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.ExternalID != "octo/repo#42" || out.Number != 42 || !out.Draft || out.HeadSHA != strings.Repeat("a", 40) {
			t.Errorf("output = %+v", out)
		}
	})

	t.Run("comment sends exact body with X-Request-Id", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if req.Method != http.MethodPost || req.URL != apiBase+"/repos/octo/repo/issues/42/comments" {
				t.Errorf("request = %s %s", req.Method, req.URL)
			}
			if req.Headers["X-Request-Id"] != requestID("idem-comment-1") {
				t.Errorf("X-Request-Id = %q", req.Headers["X-Request-Id"])
			}
			var sent map[string]any
			if err := json.Unmarshal(req.Body, &sent); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if sent["body"] != "Looks good!" {
				t.Errorf("sent body = %v", sent)
			}
			return jsonResponse(t, http.StatusCreated, map[string]any{
				"id": 777, "html_url": "https://github.com/octo/repo/issues/42#issuecomment-777",
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{
			tool: toolComment,
			key:  "idem-comment-1",
			args: map[string]any{"repo": "octo/repo", "number": 42, "body": "Looks good!"},
		})
		if err != nil {
			t.Fatalf("comment: %v", err)
		}
		var out commentOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.ID != 777 || out.URL == "" {
			t.Errorf("output = %+v", out)
		}
	})
}

func TestGitHubMergeEnforcesHeadSHALockPreFlightAndAtomicPut(t *testing.T) {
	goodSHA := strings.Repeat("a", 40)
	otherSHA := strings.Repeat("b", 40)

	t.Run("rejects bad sha and bad merge_method before any HTTP call", func(t *testing.T) {
		api := newAPI(nil)
		_, err := invokeCall(t, api, &callSpec{
			tool: toolMerge,
			args: map[string]any{"repo": "octo/repo", "number": 42, "sha": "not-a-sha", "merge_method": "squash"},
		})
		mustCode(t, err, CodeInvalidArgument)
		_, err = invokeCall(t, api, &callSpec{
			tool: toolMerge,
			args: map[string]any{"repo": "octo/repo", "number": 42, "sha": goodSHA, "merge_method": "fast-forward"},
		})
		mustCode(t, err, CodeInvalidArgument)
		if len(api.seen()) != 0 {
			t.Errorf("HTTP calls made on invalid input: %d", len(api.seen()))
		}
	})

	preFlightCases := []struct {
		name string
		pr   map[string]any
		want Code
	}{
		{
			name: "stale sha",
			pr:   map[string]any{"state": "open", "merged": false, "draft": false, "head": map[string]any{"sha": otherSHA}},
			want: CodeHeadSHAMismatch,
		},
		{
			name: "closed pr",
			pr:   map[string]any{"state": "closed", "merged": false, "draft": false, "head": map[string]any{"sha": goodSHA}},
			want: CodePRNotOpen,
		},
		{
			name: "already merged pr",
			pr:   map[string]any{"state": "open", "merged": true, "draft": false, "head": map[string]any{"sha": goodSHA}},
			want: CodePRNotOpen,
		},
		{
			name: "draft pr",
			pr:   map[string]any{"state": "open", "merged": false, "draft": true, "head": map[string]any{"sha": goodSHA}},
			want: CodePRIsDraft,
		},
	}
	for _, tc := range preFlightCases {
		t.Run("preflight/"+tc.name, func(t *testing.T) {
			api := newAPI(func(req *wire.Request) (*wire.Response, error) {
				if req.Method != http.MethodGet {
					t.Fatalf("unexpected mutating call %s %s", req.Method, req.URL)
				}
				return jsonResponse(t, http.StatusOK, tc.pr), nil
			})
			_, err := invokeCall(t, api, &callSpec{
				tool: toolMerge,
				args: map[string]any{"repo": "octo/repo", "number": 42, "sha": goodSHA, "merge_method": "squash"},
			})
			mustCode(t, err, tc.want)
			if len(api.seen()) != 1 {
				t.Errorf("requests = %d, want 1 preflight GET only", len(api.seen()))
			}
		})
	}

	t.Run("matching preflight sends sha-locked PUT merge", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if req.Method == http.MethodGet {
				return jsonResponse(t, http.StatusOK, map[string]any{
					"state": "open", "merged": false, "draft": false, "head": map[string]any{"sha": goodSHA},
				}), nil
			}
			if req.Method != http.MethodPut || req.URL != apiBase+"/repos/octo/repo/pulls/42/merge" {
				t.Errorf("unexpected request %s %s", req.Method, req.URL)
			}
			var sent map[string]any
			if err := json.Unmarshal(req.Body, &sent); err != nil {
				t.Fatalf("decode put body: %v", err)
			}
			if sent["sha"] != goodSHA || sent["merge_method"] != "squash" {
				t.Errorf("put body = %v", sent)
			}
			return jsonResponse(t, http.StatusOK, map[string]any{"merged": true, "sha": goodSHA}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{
			tool: toolMerge,
			key:  "idem-merge-1",
			args: map[string]any{"repo": "octo/repo", "number": 42, "sha": goodSHA, "merge_method": "squash"},
		})
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		var out mergeOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !out.Merged || out.SHA != goodSHA || len(api.seen()) != 2 {
			t.Errorf("output = %+v requests=%d", out, len(api.seen()))
		}
	})

	t.Run("405 maps to not_mergeable and 409 maps to upstream_error", func(t *testing.T) {
		for _, tc := range []struct {
			status int
			want   Code
		}{
			{http.StatusMethodNotAllowed, CodeNotMergeable},
			{http.StatusConflict, CodeUpstream},
		} {
			api := newAPI(func(req *wire.Request) (*wire.Response, error) {
				if req.Method == http.MethodGet {
					return jsonResponse(t, http.StatusOK, map[string]any{
						"state": "open", "merged": false, "draft": false, "head": map[string]any{"sha": goodSHA},
					}), nil
				}
				return statusOnly(tc.status), nil
			})
			_, err := invokeCall(t, api, &callSpec{
				tool: toolMerge,
				args: map[string]any{"repo": "octo/repo", "number": 42, "sha": goodSHA, "merge_method": "merge"},
			})
			mustCode(t, err, tc.want)
		}
	})
}
