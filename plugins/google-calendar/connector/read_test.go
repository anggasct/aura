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

func assertWireCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %s", want)
	}
	var coder wire.Coder
	if !errors.As(err, &coder) || coder.ErrorCode() != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func TestListCalendarsAndEventsAndGetEvent(t *testing.T) {
	svc := New()

	t.Run("list_calendars sanitizes summary and passes query", func(t *testing.T) {
		var gotURL string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			if req.Method != http.MethodGet {
				t.Fatalf("method = %s, want GET", req.Method)
			}
			gotURL = req.URL
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"items":[{"id":"primary","summary":"Work\u202E\u0007Cal","timeZone":"UTC","primary":true,"accessRole":"owner"}],"nextPageToken":"next-1"}`),
			}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "list_calendars",
			Arguments: json.RawMessage(`{"max_results":10,"show_hidden":true,"page_token":"tok1"}`),
		}, do)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		parsed, err := url.Parse(gotURL)
		if err != nil {
			t.Fatalf("parse url: %v", err)
		}
		if parsed.Query().Get("maxResults") != "10" || parsed.Query().Get("showHidden") != "true" || parsed.Query().Get("pageToken") != "tok1" {
			t.Fatalf("query = %s", parsed.RawQuery)
		}
		var out struct {
			Calendars []struct {
				Summary string `json:"summary"`
			} `json:"calendars"`
			NextPageToken string `json:"next_page_token"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Calendars) != 1 || out.Calendars[0].Summary != "WorkCal" || out.NextPageToken != "next-1" {
			t.Fatalf("out = %+v", out)
		}
	})

	t.Run("list_events sends orderBy only when single_events is true", func(t *testing.T) {
		for _, single := range []bool{true, false} {
			var gotQuery url.Values
			do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
				u, err := url.Parse(req.URL)
				if err != nil {
					t.Fatalf("parse url: %v", err)
				}
				gotQuery = u.Query()
				return &wire.Response{
					Status: http.StatusOK,
					Body:   []byte(`{"items":[{"id":"e1","summary":"Sync","status":"confirmed","start":{"dateTime":"2026-11-30T10:00:00Z"},"end":{"dateTime":"2026-11-30T10:30:00Z"},"description":"` + strings.Repeat("a", 1100) + `"}]}`),
				}, nil
			}
			args, _ := json.Marshal(map[string]any{
				"single_events": single,
				"time_min":      "2026-11-30T00:00:00Z",
				"time_max":      "2026-12-01T00:00:00Z",
			})
			raw, err := svc.Invoke(t.Context(), &wire.Call{Tool: "list_events", Arguments: args}, do)
			if err != nil {
				t.Fatalf("Invoke(single=%v): %v", single, err)
			}
			if single && (gotQuery.Get("singleEvents") != "true" || gotQuery.Get("orderBy") != "startTime") {
				t.Fatalf("single=true query = %v", gotQuery)
			}
			if !single && (gotQuery.Get("singleEvents") != "" || gotQuery.Get("orderBy") != "") {
				t.Fatalf("single=false query = %v", gotQuery)
			}
			var out struct {
				Events []struct {
					Description          string `json:"description"`
					DescriptionTruncated bool   `json:"description_truncated"`
				} `json:"events"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !out.Events[0].DescriptionTruncated || len(out.Events[0].Description) != maxListDescriptionRunes {
				t.Fatalf("description truncation = %d, %v", len(out.Events[0].Description), out.Events[0].DescriptionTruncated)
			}
		}
	})

	t.Run("get_event bounds attendees and extracts video conference uri", func(t *testing.T) {
		attendees := make([]map[string]any, 0, 105)
		for range 105 {
			attendees = append(attendees, map[string]any{"email": "u@example.com", "responseStatus": "accepted"})
		}
		evBody, _ := json.Marshal(map[string]any{
			"id":        "evt_1",
			"etag":      `"e1"`,
			"summary":   "Review",
			"start":     map[string]string{"dateTime": "2026-11-30T10:00:00Z", "timeZone": "UTC"},
			"end":       map[string]string{"dateTime": "2026-11-30T11:00:00Z", "timeZone": "UTC"},
			"attendees": attendees,
			"conferenceData": map[string]any{
				"entryPoints": []map[string]string{
					{"entryPointType": "phone", "uri": "tel:+1234"},
					{"entryPointType": "video", "uri": "https://meet.google.com/abc-defg-hij"},
				},
			},
		})
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			if !strings.HasSuffix(req.URL, "/calendars/primary/events/evt_1") {
				t.Fatalf("url = %s", req.URL)
			}
			return &wire.Response{Status: http.StatusOK, Body: evBody}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "get_event",
			Arguments: json.RawMessage(`{"event_id":"evt_1"}`),
		}, do)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		var out struct {
			Attendees          []any  `json:"attendees"`
			AttendeesTruncated bool   `json:"attendees_truncated"`
			ConferenceURI      string `json:"conference_uri"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Attendees) != maxEventAttendees || !out.AttendeesTruncated || out.ConferenceURI != "https://meet.google.com/abc-defg-hij" {
			t.Fatalf("out = %+v", out)
		}
	})

	t.Run("invalid inputs never hit HTTP", func(t *testing.T) {
		noHTTP := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			t.Fatal("unexpected HTTP call")
			return nil, googleapi.Fail(googleapi.CodeRequestFailed)
		}
		assertWireCode(t, func() error {
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "list_events",
				Arguments: json.RawMessage(`{"time_min":"2026-11-30T12:00:00Z","time_max":"2026-11-30T11:00:00Z"}`),
			}, noHTTP)
			return err
		}(), googleapi.CodeInvalidArguments)
		assertWireCode(t, func() error {
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "get_event",
				Arguments: json.RawMessage(`{"event_id":"../secret"}`),
			}, noHTTP)
			return err
		}(), googleapi.CodeInvalidArguments)
		assertWireCode(t, func() error {
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "unknown_tool",
				Arguments: json.RawMessage(`{}`),
			}, noHTTP)
			return err
		}(), googleapi.CodeUnknownTool)
	})
}
