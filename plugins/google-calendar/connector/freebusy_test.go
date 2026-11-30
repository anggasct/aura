package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestFreeBusyGetOnlyMergingClippingAndStepBudget(t *testing.T) {
	svc := New()

	t.Run("merges overlapping busy, excludes cancelled/transparent, computes free slots", func(t *testing.T) {
		var methods []string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			methods = append(methods, req.Method)
			u, _ := url.Parse(req.URL)
			if u.Query().Get("fields") != "items(start,end,status,transparency),nextPageToken" {
				t.Fatalf("fields = %q", u.Query().Get("fields"))
			}
			if strings.Contains(req.URL, "/calendars/primary/events") {
				return &wire.Response{
					Status: http.StatusOK,
					Body: []byte(`{"items":[
						{"start":{"dateTime":"2026-11-30T08:00:00Z"},"end":{"dateTime":"2026-11-30T10:00:00Z"},"status":"confirmed"},
						{"start":{"dateTime":"2026-11-30T10:00:00Z"},"end":{"dateTime":"2026-11-30T11:00:00Z"},"status":"confirmed"},
						{"start":{"dateTime":"2026-11-30T11:00:00Z"},"end":{"dateTime":"2026-11-30T12:00:00Z"},"status":"cancelled"},
						{"start":{"dateTime":"2026-11-30T12:00:00Z"},"end":{"dateTime":"2026-11-30T13:00:00Z"},"status":"confirmed","transparency":"transparent"}
					]}`),
				}, nil
			}
			return &wire.Response{
				Status: http.StatusOK,
				Body: []byte(`{"items":[
					{"start":{"dateTime":"2026-11-30T10:30:00Z"},"end":{"dateTime":"2026-11-30T12:00:00Z"},"status":"confirmed"},
					{"start":{"dateTime":"2026-11-30T14:00:00Z"},"end":{"dateTime":"2026-11-30T18:00:00Z"},"status":"confirmed"}
				]}`),
			}, nil
		}

		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool: "freebusy",
			Arguments: json.RawMessage(`{
				"time_min": "2026-11-30T09:00:00Z",
				"time_max": "2026-11-30T17:00:00Z",
				"calendar_ids": ["primary", "team@example.com"],
				"min_duration_minutes": 60
			}`),
		}, do)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		for _, m := range methods {
			if m != http.MethodGet {
				t.Fatalf("non-GET method used: %s", m)
			}
		}
		var out struct {
			CombinedBusy []intervalOut `json:"combined_busy"`
			Free         []intervalOut `json:"free"`
			Truncated    bool          `json:"truncated"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Truncated {
			t.Fatal("unexpected truncated=true")
		}
		if len(out.CombinedBusy) != 2 ||
			out.CombinedBusy[0].Start != "2026-11-30T09:00:00Z" || out.CombinedBusy[0].End != "2026-11-30T12:00:00Z" ||
			out.CombinedBusy[1].Start != "2026-11-30T14:00:00Z" || out.CombinedBusy[1].End != "2026-11-30T17:00:00Z" {
			t.Fatalf("combined_busy = %+v", out.CombinedBusy)
		}
		if len(out.Free) != 1 || out.Free[0].Start != "2026-11-30T12:00:00Z" || out.Free[0].End != "2026-11-30T14:00:00Z" {
			t.Fatalf("free = %+v", out.Free)
		}
	})

	t.Run("stops at maxFreeBusySteps and sets truncated", func(t *testing.T) {
		steps := 0
		do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			steps++
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"items":[],"nextPageToken":"more"}`),
			}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "freebusy",
			Arguments: json.RawMessage(`{"time_min":"2026-11-30T09:00:00Z","time_max":"2026-11-30T17:00:00Z"}`),
		}, do)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if steps != maxFreeBusySteps {
			t.Fatalf("steps = %d, want %d", steps, maxFreeBusySteps)
		}
		var out struct {
			Truncated bool `json:"truncated"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || !out.Truncated {
			t.Fatalf("out = %+v, err = %v; want truncated=true", out, err)
		}
	})

	t.Run("rejects window > 31 days, > 5 calendars, and duplicate calendars", func(t *testing.T) {
		noHTTP := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			t.Fatal("unexpected HTTP call")
			return nil, googleapi.Fail(googleapi.CodeRequestFailed)
		}
		cases := []string{
			`{"time_min":"2026-01-01T00:00:00Z","time_max":"2026-03-01T00:00:00Z"}`,
			`{"time_min":"2026-01-01T00:00:00Z","time_max":"2026-01-02T00:00:00Z","calendar_ids":["a","b","c","d","e","f"]}`,
			`{"time_min":"2026-01-01T00:00:00Z","time_max":"2026-01-02T00:00:00Z","calendar_ids":["primary","primary"]}`,
		}
		for _, raw := range cases {
			_, err := svc.Invoke(t.Context(), &wire.Call{Tool: "freebusy", Arguments: json.RawMessage(raw)}, noHTTP)
			assertWireCode(t, err, googleapi.CodeInvalidArguments)
		}
	})
}
