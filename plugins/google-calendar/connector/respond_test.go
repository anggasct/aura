package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestRespondEventPreservesOtherAttendeesAndHandlesGuards(t *testing.T) {
	t.Parallel()
	svc := New()

	t.Run("accepts invitation preserving other attendees and unknown fields", func(t *testing.T) {
		t.Parallel()
		var patchBody map[string]any
		var patchURL string
		var patchIfMatch string
		step := 0
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			step++
			if step == 1 {
				return &wire.Response{
					Status: http.StatusOK,
					Body: []byte(`{
						"id":"ev1",
						"etag":"\"etag-1\"",
						"attendees":[
							{"email":"alice@example.com","displayName":"Alice","responseStatus":"accepted","comment":"see you"},
							{"email":"me@example.com","self":true,"responseStatus":"needsAction","additionalGuests":1}
						]
					}`),
				}, nil
			}
			patchURL = req.URL
			patchIfMatch = req.Headers["If-Match"]
			_ = json.Unmarshal(req.Body, &patchBody)
			return &wire.Response{
				Status: http.StatusOK,
				Body: []byte(`{
					"id":"ev1",
					"etag":"\"etag-2\"",
					"status":"confirmed",
					"summary":"Design Review",
					"start":{"dateTime":"2026-12-10T10:00:00Z"},
					"end":{"dateTime":"2026-12-10T11:00:00Z"},
					"attendees":[
						{"email":"alice@example.com","responseStatus":"accepted"},
						{"email":"me@example.com","self":true,"responseStatus":"accepted"}
					]
				}`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "respond_event",
			Arguments: json.RawMessage(`{"event_id":"ev1","response_status":"accepted","expected_etag":"\"etag-1\""}`),
		}, do)
		if err != nil {
			t.Fatalf("respond_event: %v", err)
		}
		if !strings.Contains(patchURL, "sendUpdates=none") || patchIfMatch != `"etag-1"` {
			t.Fatalf("patch url=%q if-match=%q", patchURL, patchIfMatch)
		}
		attendees, ok := patchBody["attendees"].([]any)
		if !ok || len(attendees) != 2 {
			t.Fatalf("patch attendees = %#v", patchBody["attendees"])
		}
		other, ok := attendees[0].(map[string]any)
		if !ok || other["comment"] != "see you" || other["responseStatus"] != "accepted" {
			t.Fatalf("other attendee clobbered: %#v", attendees[0])
		}
		selfMap, ok := attendees[1].(map[string]any)
		if !ok || selfMap["responseStatus"] != "accepted" || selfMap["additionalGuests"] != float64(1) {
			t.Fatalf("self attendee = %#v", attendees[1])
		}
		if !strings.Contains(string(out), `"self_response_status":"accepted"`) {
			t.Fatalf("output = %s", out)
		}
	})

	t.Run("refuses attendeesOmitted true without mutating", func(t *testing.T) {
		t.Parallel()
		calls := 0
		do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			calls++
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"ev1","etag":"\"e1\"","attendeesOmitted":true,"attendees":[{"email":"me@example.com","self":true,"responseStatus":"needsAction"}]}`),
			}, nil
		}
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "respond_event",
			Arguments: json.RawMessage(`{"event_id":"ev1","response_status":"accepted"}`),
		}, do)
		if calls != 1 || err == nil || err.Error() != googleapi.CodeConflict {
			t.Fatalf("attendeesOmitted err=%v calls=%d, want %s calls=1", err, calls, googleapi.CodeConflict)
		}
	})

	t.Run("returns not_found when self attendee absent", func(t *testing.T) {
		t.Parallel()
		calls := 0
		do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			calls++
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"ev1","etag":"\"e1\"","attendees":[{"email":"other@example.com","responseStatus":"accepted"}]}`),
			}, nil
		}
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "respond_event",
			Arguments: json.RawMessage(`{"event_id":"ev1","response_status":"declined"}`),
		}, do)
		if calls != 1 || err == nil || err.Error() != googleapi.CodeNotFound {
			t.Fatalf("missing self err=%v calls=%d, want %s calls=1", err, calls, googleapi.CodeNotFound)
		}
	})

	t.Run("get_event extracts self_response_status past 100 attendee truncation", func(t *testing.T) {
		t.Parallel()
		attendees := make([]map[string]any, 0, 105)
		for i := range 104 {
			attendees = append(attendees, map[string]any{
				"email":          fmt.Sprintf("user%d@example.com", i),
				"responseStatus": "accepted",
			})
		}
		attendees = append(attendees, map[string]any{
			"email":          "owner@example.com",
			"self":           true,
			"responseStatus": "needsAction",
		})
		body, _ := json.Marshal(map[string]any{
			"id":        "big1",
			"etag":      `"e-big"`,
			"updated":   "2026-12-08T01:00:00Z",
			"summary":   "All Hands",
			"start":     map[string]string{"dateTime": "2026-12-10T10:00:00Z"},
			"end":       map[string]string{"dateTime": "2026-12-10T11:00:00Z"},
			"attendees": attendees,
		})
		do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			return &wire.Response{Status: http.StatusOK, Body: body}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "get_event",
			Arguments: json.RawMessage(`{"event_id":"big1"}`),
		}, do)
		if err != nil {
			t.Fatalf("get_event: %v", err)
		}
		if !strings.Contains(string(out), `"self_response_status":"needsAction"`) || !strings.Contains(string(out), `"attendees_truncated":true`) || !strings.Contains(string(out), `"updated":"2026-12-08T01:00:00Z"`) {
			t.Fatalf("get_event output = %s", out)
		}
	})
}
