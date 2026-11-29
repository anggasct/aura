package connector

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

func TestGitHubReadToolsUseGetOnlyAndReturnBoundedUntrustedOutput(t *testing.T) {
	t.Run("list_prs", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if req.Method != http.MethodGet {
				t.Errorf("method = %s, want GET", req.Method)
			}
			if req.Headers["Accept"] != acceptJSON || req.Headers[apiVersionHeader] != apiVersionValue {
				t.Errorf("headers = %v", req.Headers)
			}
			if _, hasAuth := req.Headers["Authorization"]; hasAuth {
				t.Error("connector set Authorization header")
			}
			q := queryOf(t, req.URL)
			if q.Get("state") != "closed" || q.Get("head") != "octo:feat" || q.Get("base") != "main" || q.Get("per_page") != "2" || q.Get("page") != "2" {
				t.Errorf("query = %v", q)
			}
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{
					"number": 10, "title": "PR 10", "state": "closed", "draft": false,
					"user":       map[string]any{"login": "alice"},
					"head":       map[string]any{"ref": "feat", "sha": strings.Repeat("a", 40)},
					"base":       map[string]any{"ref": "main", "sha": strings.Repeat("b", 40)},
					"html_url":   "https://github.com/octo/repo/pull/10",
					"created_at": "2026-11-01T00:00:00Z", "updated_at": "2026-11-02T00:00:00Z",
				},
				{
					"number": 11, "title": "PR 11", "state": "closed", "draft": true,
					"user":       map[string]any{"login": "bob"},
					"head":       map[string]any{"ref": "feat2", "sha": strings.Repeat("c", 40)},
					"base":       map[string]any{"ref": "main", "sha": strings.Repeat("d", 40)},
					"html_url":   "https://github.com/octo/repo/pull/11",
					"created_at": "2026-11-01T00:00:00Z", "updated_at": "2026-11-02T00:00:00Z",
				},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{
			tool: toolListPRs,
			args: map[string]any{"repo": "octo/repo", "state": "closed", "head": "octo:feat", "base": "main", "per_page": 2, "page": 2},
		})
		if err != nil {
			t.Fatalf("list_prs: %v", err)
		}
		var out listPRsOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Count != 2 || !out.HasMore || out.Page != 2 || out.PerPage != 2 || out.PullRequests[0].Author != "alice" {
			t.Errorf("output = %+v", out)
		}
	})

	t.Run("get_pr truncates UTF-8 body on rune boundary", func(t *testing.T) {
		longBody := strings.Repeat("é", maxBodyBytes)
		mergeable := true
		api := newAPI(func(*wire.Request) (*wire.Response, error) {
			return jsonResponse(t, http.StatusOK, map[string]any{
				"number": 7, "title": "UTF8 PR", "state": "open", "draft": false, "merged": false,
				"mergeable": mergeable, "mergeable_state": "clean",
				"user":   map[string]any{"login": "alice"},
				"head":   map[string]any{"ref": "feat", "sha": strings.Repeat("a", 40)},
				"base":   map[string]any{"ref": "main", "sha": strings.Repeat("b", 40)},
				"labels": []map[string]any{{"name": "bug"}},
				"body":   longBody, "additions": 5, "deletions": 2, "changed_files": 1, "commits": 1,
				"html_url": "https://github.com/octo/repo/pull/7",
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{tool: toolGetPR, args: map[string]any{"repo": "octo/repo", "number": 7}})
		if err != nil {
			t.Fatalf("get_pr: %v", err)
		}
		var out getPROutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !out.BodyTruncated || len(out.Body) > maxBodyBytes || !utf8.ValidString(out.Body) {
			t.Errorf("body len=%d truncated=%t valid=%t", len(out.Body), out.BodyTruncated, utf8.ValidString(out.Body))
		}
		if len(out.Labels) != 1 || out.Labels[0] != "bug" || out.Mergeable == nil || !*out.Mergeable {
			t.Errorf("metadata = %+v", out)
		}
	})

	t.Run("get_pr_diff bounds output and maps response_too_large to diff_too_large", func(t *testing.T) {
		bigDiff := strings.Repeat("+", 2048)
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if req.Headers["Accept"] != acceptDiff {
				t.Errorf("Accept = %q, want %q", req.Headers["Accept"], acceptDiff)
			}
			return &wire.Response{Status: http.StatusOK, Body: []byte(bigDiff)}, nil
		})
		raw, err := invokeCall(t, api, &callSpec{
			tool: toolGetPRDiff,
			args: map[string]any{"repo": "octo/repo", "number": 7, "max_bytes": 1024},
		})
		if err != nil {
			t.Fatalf("get_pr_diff: %v", err)
		}
		var out getPRDiffOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !out.Truncated || len(out.Diff) != 1024 || out.TotalBytes != 2048 || out.Repo != "octo/repo" {
			t.Errorf("diff out = %+v", out)
		}

		tooBigAPI := newAPI(func(*wire.Request) (*wire.Response, error) {
			return &wire.Response{Failure: failureTooBig}, nil
		})
		_, err = invokeCall(t, tooBigAPI, &callSpec{tool: toolGetPRDiff, args: map[string]any{"repo": "octo/repo", "number": 7}})
		mustCode(t, err, CodeDiffTooLarge)
	})

	t.Run("list_pr_files truncates patches and respects include_patch=false", func(t *testing.T) {
		longPatch := strings.Repeat("x", maxPatchBytes+500)
		api := newAPI(func(*wire.Request) (*wire.Response, error) {
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{"filename": "a.go", "status": "modified", "additions": 10, "deletions": 2, "changes": 12, "patch": longPatch},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{tool: toolListPRFiles, args: map[string]any{"repo": "octo/repo", "number": 7}})
		if err != nil {
			t.Fatalf("list_pr_files: %v", err)
		}
		var out listPRFilesOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Count != 1 || !out.Files[0].PatchTruncated || len(out.Files[0].Patch) != maxPatchBytes {
			t.Errorf("files = %+v", out)
		}

		rawNoPatch, err := invokeCall(t, api, &callSpec{
			tool: toolListPRFiles,
			args: map[string]any{"repo": "octo/repo", "number": 7, "include_patch": false},
		})
		if err != nil {
			t.Fatalf("list_pr_files(no patch): %v", err)
		}
		var outNoPatch listPRFilesOutput
		if err := json.Unmarshal(rawNoPatch, &outNoPatch); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if outNoPatch.Files[0].Patch != "" || outNoPatch.Files[0].PatchTruncated {
			t.Errorf("patch not omitted: %+v", outNoPatch.Files[0])
		}
	})

	t.Run("list_pr_reviews truncates body", func(t *testing.T) {
		api := newAPI(func(*wire.Request) (*wire.Response, error) {
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{
					"id": 99, "user": map[string]any{"login": "reviewer"},
					"state": "APPROVED", "commit_id": strings.Repeat("a", 40),
					"body": strings.Repeat("r", maxCommentBytes+100), "submitted_at": "2026-11-02T00:00:00Z",
					"html_url": "https://github.com/octo/repo/pull/7#pullrequestreview-99",
				},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{tool: toolListPRReviews, args: map[string]any{"repo": "octo/repo", "number": 7}})
		if err != nil {
			t.Fatalf("list_pr_reviews: %v", err)
		}
		var out listPRReviewsOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Count != 1 || !out.Reviews[0].BodyTruncated || len(out.Reviews[0].Body) != maxCommentBytes {
			t.Errorf("reviews = %+v", out)
		}
	})

	t.Run("list_issues filters pull requests unless include_pull_requests is true", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			q := queryOf(t, req.URL)
			if q.Get("labels") != "bug,p1" || q.Get("assignee") != "alice" {
				t.Errorf("query = %v", q)
			}
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{"number": 1, "title": "Real issue", "state": "open", "user": map[string]any{"login": "alice"}},
				{"number": 2, "title": "A PR", "state": "open", "pull_request": map[string]any{"url": "x"}, "user": map[string]any{"login": "bob"}},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{
			tool: toolListIssues,
			args: map[string]any{"repo": "octo/repo", "labels": []string{"bug", "p1"}, "assignee": "alice", "per_page": 2},
		})
		if err != nil {
			t.Fatalf("list_issues: %v", err)
		}
		var out listIssuesOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Count != 1 || out.Issues[0].Number != 1 || !out.HasMore {
			t.Errorf("filtered issues = %+v, want 1 issue and has_more=true", out)
		}

		rawAll, err := invokeCall(t, api, &callSpec{
			tool: toolListIssues,
			args: map[string]any{"repo": "octo/repo", "labels": []string{"bug", "p1"}, "assignee": "alice", "include_pull_requests": true, "per_page": 2},
		})
		if err != nil {
			t.Fatalf("list_issues(include_pull_requests): %v", err)
		}
		var outAll listIssuesOutput
		if err := json.Unmarshal(rawAll, &outAll); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if outAll.Count != 2 || !outAll.Issues[1].IsPullRequest {
			t.Errorf("unfiltered issues = %+v, want 2 with PR flagged", outAll)
		}
	})

	t.Run("get_issue fetches comments optionally", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if strings.HasSuffix(req.URL, "/issues/5") {
				return jsonResponse(t, http.StatusOK, map[string]any{
					"number": 5, "title": "Bug", "state": "open", "body": "details", "comments": 1,
					"user": map[string]any{"login": "alice"},
				}), nil
			}
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{"id": 101, "user": map[string]any{"login": "bob"}, "body": strings.Repeat("c", maxCommentBytes+10)},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{tool: toolGetIssue, args: map[string]any{"repo": "octo/repo", "number": 5}})
		if err != nil {
			t.Fatalf("get_issue: %v", err)
		}
		var out getIssueOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Comments) != 1 || !out.Comments[0].BodyTruncated || len(api.seen()) != 2 {
			t.Errorf("issue = %+v requests=%d", out, len(api.seen()))
		}

		apiNoComments := newAPI(func(*wire.Request) (*wire.Response, error) {
			return jsonResponse(t, http.StatusOK, map[string]any{"number": 5, "title": "Bug", "state": "open", "body": "details"}), nil
		})
		if _, err := invokeCall(t, apiNoComments, &callSpec{
			tool: toolGetIssue,
			args: map[string]any{"repo": "octo/repo", "number": 5, "include_comments": false},
		}); err != nil {
			t.Fatalf("get_issue(no comments): %v", err)
		}
		if len(apiNoComments.seen()) != 1 {
			t.Errorf("requests = %d, want 1", len(apiNoComments.seen()))
		}
	})

	t.Run("get_ci_status combines check runs and commit statuses", func(t *testing.T) {
		api := newAPI(func(req *wire.Request) (*wire.Response, error) {
			if strings.Contains(req.URL, "/check-runs") {
				return jsonResponse(t, http.StatusOK, map[string]any{
					"total_count": 1,
					"check_runs": []map[string]any{{
						"id": 1, "name": "ci/test", "status": "completed", "conclusion": "success",
						"app":    map[string]any{"name": "GitHub Actions"},
						"output": map[string]any{"title": "All green", "summary": strings.Repeat("s", maxCheckSummaryBytes+50)},
					}},
				}), nil
			}
			return jsonResponse(t, http.StatusOK, map[string]any{
				"state": "success",
				"statuses": []map[string]any{{
					"context": "lint", "state": "success", "description": "0 issues",
				}},
			}), nil
		})
		raw, err := invokeCall(t, api, &callSpec{tool: toolGetCIStatus, args: map[string]any{"repo": "octo/repo", "ref": "feature/v1"}})
		if err != nil {
			t.Fatalf("get_ci_status: %v", err)
		}
		var out getCIStatusOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.CombinedState != "success" || out.TotalCheckRuns != 1 || len(out.CheckRuns) != 1 || !out.CheckRuns[0].OutputSummaryTruncated || len(out.Statuses) != 1 {
			t.Errorf("ci status = %+v", out)
		}
		if len(api.seen()) != 2 || !strings.Contains(api.seen()[0].URL, "/commits/feature/v1/check-runs") {
			t.Errorf("requests = %+v", api.seen())
		}
	})

	t.Run("status and failure codes never leak upstream text", func(t *testing.T) {
		statusCases := []struct {
			status int
			want   Code
		}{
			{http.StatusUnauthorized, CodeUnauthorized},
			{http.StatusForbidden, CodeForbidden},
			{http.StatusNotFound, CodeNotFound},
			{http.StatusTooManyRequests, CodeRateLimited},
			{http.StatusUnprocessableEntity, CodeValidationFailed},
			{http.StatusBadRequest, CodeRequestRejected},
			{http.StatusInternalServerError, CodeUpstream},
		}
		for _, tc := range statusCases {
			api := newAPI(func(*wire.Request) (*wire.Response, error) { return statusOnly(tc.status), nil })
			_, err := invokeCall(t, api, &callSpec{tool: toolGetPR, args: map[string]any{"repo": "octo/repo", "number": 1}})
			mustCode(t, err, tc.want)
		}
		tooBigAPI := newAPI(func(*wire.Request) (*wire.Response, error) { return &wire.Response{Failure: failureTooBig}, nil })
		_, err := invokeCall(t, tooBigAPI, &callSpec{tool: toolGetPR, args: map[string]any{"repo": "octo/repo", "number": 1}})
		mustCode(t, err, CodeResponseTooLarge)

		egressAPI := newAPI(func(*wire.Request) (*wire.Response, error) { return &wire.Response{Failure: failureEgress}, nil })
		_, err = invokeCall(t, egressAPI, &callSpec{tool: toolGetPR, args: map[string]any{"repo": "octo/repo", "number": 1}})
		mustCode(t, err, CodeEgressDenied)
	})
}
