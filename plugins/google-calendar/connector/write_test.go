package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestWriteToolsCreateUpdateDelete(t *testing.T) {
	svc := New()

	t.Run("create_event defaults send_updates=none and sends attendees", func(t *testing.T) {
		var gotReq *wire.Request
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			gotReq = req
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"evt-1","etag":"\"e1\"","status":"confirmed","summary":"Planning","start":{"dateTime":"2026-11-30T10:00:00Z"},"end":{"dateTime":"2026-11-30T11:00:00Z"},"htmlLink":"https://calendar.google.com/e/1"}`),
			}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:           "create_event",
			IdempotencyKey: "idem-1",
			Arguments:      json.RawMessage(`{"summary":"Planning","start":"2026-11-30T10:00:00Z","end":"2026-11-30T11:00:00Z","attendees":["alice@example.com"]}`),
		}, do)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if gotReq.Method != http.MethodPost || !strings.HasSuffix(gotReq.URL, "/calendars/primary/events?sendUpdates=none") {
			t.Fatalf("req = %s %s", gotReq.Method, gotReq.URL)
		}
		if gotReq.Headers["X-Request-Id"] != "idem-1" {
			t.Fatalf("X-Request-Id = %q", gotReq.Headers["X-Request-Id"])
		}
		if !strings.Contains(string(raw), `"send_updates":"none"`) {
			t.Fatalf("out = %s", raw)
		}
	})

	t.Run("update_event stale expected_etag fails pre-flight without PATCH", func(t *testing.T) {
		calls := 0
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			calls++
			if req.Method != http.MethodGet {
				t.Fatalf("expected only pre-flight GET, got %s", req.Method)
			}
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"evt-1","etag":"\"newer-etag\""}`),
			}, nil
		}
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "update_event",
			Arguments: json.RawMessage(`{"event_id":"evt-1","expected_etag":"\"old-etag\"","summary":"New Title"}`),
		}, do)
		assertWireCode(t, err, googleapi.CodeETagMismatch)
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
	})

	t.Run("update_event matching etag sends If-Match and handles omitted vs empty attendees", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			args          string
			wantAttendees bool
		}{
			{"omitted preserves", `{"event_id":"evt-1","expected_etag":"\"e1\"","summary":"New"}`, false},
			{"explicit empty clears", `{"event_id":"evt-1","expected_etag":"\"e1\"","attendees":[]}`, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var patchReq *wire.Request
				do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
					if req.Method == http.MethodGet {
						return &wire.Response{Status: http.StatusOK, Body: []byte(`{"id":"evt-1","etag":"\"e1\""}`)}, nil
					}
					patchReq = req
					return &wire.Response{Status: http.StatusOK, Body: []byte(`{"id":"evt-1","etag":"\"e2\"","status":"confirmed","summary":"New"}`)}, nil
				}
				if _, err := svc.Invoke(t.Context(), &wire.Call{
					Tool:      "update_event",
					Arguments: json.RawMessage(tc.args),
				}, do); err != nil {
					t.Fatalf("Invoke: %v", err)
				}
				if patchReq == nil || patchReq.Method != http.MethodPatch || patchReq.Headers["If-Match"] != `"e1"` {
					t.Fatalf("patchReq = %+v", patchReq)
				}
				var body map[string]any
				if err := json.Unmarshal(patchReq.Body, &body); err != nil {
					t.Fatalf("unmarshal patch body: %v", err)
				}
				_, hasAttendees := body["attendees"]
				if hasAttendees != tc.wantAttendees {
					t.Fatalf("hasAttendees = %v, want %v (body=%s)", hasAttendees, tc.wantAttendees, patchReq.Body)
				}
			})
		}
	})

	t.Run("update_event clears counterpart field when converting timed and all-day", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			args         string
			wantNilKey   string
			wantValueKey string
		}{
			{
				name:         "to all_day clears dateTime",
				args:         `{"event_id":"evt-1","start":"2026-11-30","end":"2026-12-01","all_day":true}`,
				wantNilKey:   "dateTime",
				wantValueKey: "date",
			},
			{
				name:         "to timed clears date",
				args:         `{"event_id":"evt-1","start":"2026-11-30T10:00:00Z","end":"2026-11-30T11:00:00Z","time_zone":"UTC"}`,
				wantNilKey:   "date",
				wantValueKey: "dateTime",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var patchBody []byte
				do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
					patchBody = req.Body
					return &wire.Response{Status: http.StatusOK, Body: []byte(`{"id":"evt-1","status":"confirmed"}`)}, nil
				}
				if _, err := svc.Invoke(t.Context(), &wire.Call{
					Tool:      "update_event",
					Arguments: json.RawMessage(tc.args),
				}, do); err != nil {
					t.Fatalf("Invoke: %v", err)
				}
				var decoded map[string]map[string]any
				if err := json.Unmarshal(patchBody, &decoded); err != nil {
					t.Fatalf("unmarshal patch: %v", err)
				}
				for _, field := range []string{"start", "end"} {
					val, exists := decoded[field][tc.wantNilKey]
					if !exists || val != nil {
						t.Fatalf("%s.%s = %v (exists=%v), want explicit null in %s", field, tc.wantNilKey, val, exists, patchBody)
					}
					if decoded[field][tc.wantValueKey] == nil {
						t.Fatalf("%s.%s missing in %s", field, tc.wantValueKey, patchBody)
					}
				}
			})
		}
	})

	t.Run("delete_event handles 204 No Content", func(t *testing.T) {
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			if req.Method != http.MethodDelete || !strings.HasSuffix(req.URL, "/calendars/primary/events/evt-1?sendUpdates=all") {
				t.Fatalf("req = %s %s", req.Method, req.URL)
			}
			return &wire.Response{Status: http.StatusNoContent}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "delete_event",
			Arguments: json.RawMessage(`{"event_id":"evt-1","send_updates":"all"}`),
		}, do)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if !strings.Contains(string(raw), `"deleted":true`) || !strings.Contains(string(raw), `"send_updates":"all"`) {
			t.Fatalf("out = %s", raw)
		}
	})

	t.Run("update_event accepts standalone time_zone without start or end", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			args        string
			wantTZ      string
			wantSummary string
		}{
			{name: "time_zone only", args: `{"event_id":"evt-1","time_zone":"UTC"}`, wantTZ: "UTC"},
			{name: "time_zone with summary", args: `{"event_id":"evt-1","time_zone":"Asia/Jakarta","summary":"Updated"}`, wantTZ: "Asia/Jakarta", wantSummary: "Updated"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var gotBody map[string]any
				do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
					if req.Method != http.MethodPatch {
						t.Fatalf("method = %s, want PATCH", req.Method)
					}
					if err := json.Unmarshal(req.Body, &gotBody); err != nil {
						t.Fatalf("unmarshal PATCH body: %v", err)
					}
					return &wire.Response{
						Status: http.StatusOK,
						Body:   []byte(`{"id":"evt-1","summary":"Updated","start":{"dateTime":"2026-11-30T10:00:00Z","timeZone":"` + tc.wantTZ + `"},"end":{"dateTime":"2026-11-30T11:00:00Z","timeZone":"` + tc.wantTZ + `"}}`),
					}, nil
				}
				if _, err := svc.Invoke(t.Context(), &wire.Call{Tool: "update_event", Arguments: json.RawMessage(tc.args)}, do); err != nil {
					t.Fatalf("Invoke: %v", err)
				}
				for _, key := range []string{"start", "end"} {
					obj, ok := gotBody[key].(map[string]any)
					if !ok {
						t.Fatalf("patch[%s] = %#v, want object", key, gotBody[key])
					}
					if obj["timeZone"] != tc.wantTZ {
						t.Fatalf("patch[%s].timeZone = %#v, want %q", key, obj["timeZone"], tc.wantTZ)
					}
					if _, hasDate := obj["date"]; hasDate {
						t.Fatalf("patch[%s] unexpectedly contains date: %#v", key, obj)
					}
					if _, hasDateTime := obj["dateTime"]; hasDateTime {
						t.Fatalf("patch[%s] unexpectedly contains dateTime: %#v", key, obj)
					}
				}
				if tc.wantSummary != "" && gotBody["summary"] != tc.wantSummary {
					t.Fatalf("patch.summary = %#v, want %q", gotBody["summary"], tc.wantSummary)
				}
			})
		}
	})

	t.Run("rejects display-name email smuggling, duplicate keys, and partial update window", func(t *testing.T) {
		noHTTP := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			t.Fatal("unexpected HTTP call")
			return nil, googleapi.Fail(googleapi.CodeRequestFailed)
		}
		cases := []struct {
			tool string
			args string
		}{
			{"create_event", `{"summary":"x","start":"2026-11-30T10:00:00Z","end":"2026-11-30T11:00:00Z","attendees":["Boss <boss@example.com>"]}`},
			{"create_event", `{"summary":"x","Summary":"y","start":"2026-11-30T10:00:00Z","end":"2026-11-30T11:00:00Z"}`},
			{"create_event", `{"summary":"x","start":"2026-11-30","end":"2026-11-30","all_day":true}`},
			{"update_event", `{"event_id":"evt-1","start":"2026-11-30T10:00:00Z"}`},
			{"update_event", `{"event_id":"evt-1","time_zone":""}`},
			{"update_event", `{"event_id":"evt-1","time_zone":"","summary":"x"}`},
			{"update_event", `{"event_id":"evt-1","all_day":true,"summary":"x"}`},
			{"update_event", `{"event_id":"evt-1","start":"2026-11-30","end":"2026-12-01","all_day":true,"time_zone":"UTC"}`},
			{"update_event", `{"event_id":"evt-1","expected_etag":"   ","summary":"x"}`},
			{"update_event", `{"event_id":"evt-1"}`},
			{"delete_event", `{"event_id":"evt-1","send_updates":"invalid"}`},
		}
		for _, tc := range cases {
			_, err := svc.Invoke(t.Context(), &wire.Call{Tool: tc.tool, Arguments: json.RawMessage(tc.args)}, noHTTP)
			assertWireCode(t, err, googleapi.CodeInvalidArguments)
		}
	})
}
