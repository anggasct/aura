package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type fakePersonalProactiveNotifier struct {
	calls []*proactive.NotifyRequest
}

func (n *fakePersonalProactiveNotifier) Notify(_ context.Context, req *proactive.NotifyRequest) (string, error) {
	n.calls = append(n.calls, req)
	return "bc-personal-1", nil
}

func registerFakePersonalPluginTool(
	t *testing.T,
	broker *toolbroker.Broker,
	pluginID string,
	toolName string,
	schema string,
	handler func(context.Context, *toolbroker.ToolRequest) (json.RawMessage, error),
) {
	t.Helper()
	wireName := tools.PluginToolWireName(pluginID, toolName)
	def := tools.Definition{
		Name:      wireName,
		Version:   tools.Version,
		Plugin:    &tools.PluginRef{ID: pluginID, Description: pluginID},
		Schema:    json.RawMessage(schema),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := approval.Rule{
		ToolName:         wireName,
		ToolVersion:      tools.Version,
		RequiresApproval: false,
		AllowedTrust: []approval.TrustLabel{
			approval.TrustOwnerInput,
			approval.TrustTrustedConfiguration,
			approval.TrustDerivedUntrusted,
		},
	}
	if err := broker.RegisterTool(&def, func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		out, err := handler(ctx, req)
		if err != nil {
			return toolbroker.ToolResult{}, err
		}
		return toolbroker.ToolResult{
			ToolName:    req.ToolName,
			ToolVersion: req.ToolVersion,
			Class:       toolbroker.ResultOK,
			Untrusted:   true,
			Output:      out,
		}, nil
	}, &rule); err != nil {
		t.Fatalf("broker.RegisterTool(%s): %v", wireName, err)
	}
}

func TestPersonalConnectorsProactiveSourceE2E(t *testing.T) {
	t.Parallel()
	now := time.Date(2025, 12, 8, 10, 0, 0, 0, time.UTC)
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	var seenReqs []*toolbroker.ToolRequest
	registerFakePersonalPluginTool(t, broker, "google-calendar", "list_events",
		`{"type":"object","properties":{"calendar_id":{"type":"string"},"time_min":{"type":"string"},"time_max":{"type":"string"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, req *toolbroker.ToolRequest) (json.RawMessage, error) {
			seenReqs = append(seenReqs, req)
			return json.RawMessage(`{
				"events":[
					{
						"id":"ev-invite",
						"etag":"\"e1\"",
						"updated":"2025-12-08T09:00:00Z",
						"summary":"Board Sync\r\n\tImportant",
						"start":"2025-12-08T11:00:00Z",
						"end":"2025-12-08T11:30:00Z",
						"status":"confirmed",
						"location":"Room 1",
						"self_response_status":"needsAction"
					},
					{
						"id":"ev-later",
						"etag":"\"e2\"",
						"updated":"2025-12-08T09:00:00Z",
						"summary":"Evening Dinner",
						"start":"2025-12-08T19:00:00Z",
						"end":"2025-12-08T20:00:00Z",
						"status":"confirmed",
						"self_response_status":"accepted"
					},
					{
						"id":"ev-declined",
						"etag":"\"e3\"",
						"summary":"Declined Meeting",
						"start":"2025-12-08T10:30:00Z",
						"status":"confirmed",
						"self_response_status":"declined"
					},
					{
						"id":"ev-cancelled",
						"etag":"\"e4\"",
						"summary":"Cancelled Meeting",
						"start":"2025-12-08T10:30:00Z",
						"status":"cancelled"
					}
				]
			}`), nil
		},
	)

	registerFakePersonalPluginTool(t, broker, "google-tasks", "list_tasks",
		`{"type":"object","properties":{"task_list_id":{"type":"string"},"show_completed":{"type":"boolean"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, req *toolbroker.ToolRequest) (json.RawMessage, error) {
			seenReqs = append(seenReqs, req)
			return json.RawMessage(`{
				"tasks":[
					{
						"id":"t-overdue",
						"title":"Pay invoice",
						"notes":"Before late fee",
						"status":"needsAction",
						"due":"2025-12-08T08:00:00Z",
						"updated":"2025-12-08T07:00:00Z"
					},
					{
						"id":"t-soon",
						"title":"Send report",
						"status":"needsAction",
						"due":"2025-12-08T18:00:00Z",
						"updated":"2025-12-08T09:00:00Z"
					},
					{
						"id":"t-future",
						"title":"Next month task",
						"status":"needsAction",
						"due":"2026-01-10T00:00:00Z"
					}
				]
			}`), nil
		},
	)

	registerFakePersonalPluginTool(t, broker, "caldav", "list_calendars",
		`{"type":"object","properties":{}}`,
		func(_ context.Context, req *toolbroker.ToolRequest) (json.RawMessage, error) {
			seenReqs = append(seenReqs, req)
			return json.RawMessage(`{
				"calendars":[
					{"href":"/dav/events-only/","display_name":"Events","components":["VEVENT"]},
					{"href":"/dav/tasks-only/","display_name":"Tasks","components":["VTODO"]}
				]
			}`), nil
		},
	)
	registerFakePersonalPluginTool(t, broker, "caldav", "list_events",
		`{"type":"object","properties":{"calendar_href":{"type":"string"},"time_min":{"type":"string"},"time_max":{"type":"string"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, req *toolbroker.ToolRequest) (json.RawMessage, error) {
			seenReqs = append(seenReqs, req)
			if !strings.Contains(string(req.Arguments), `"/dav/events-only/"`) {
				t.Errorf("caldav list_events queried wrong calendar: %s", string(req.Arguments))
			}
			return json.RawMessage(`{
				"events":[
					{
						"href":"/dav/events-only/ev-dav-1.ics",
						"uid":"dav-ev-1",
						"etag":"\"d1\"",
						"summary":"Dentist",
						"start":"2025-12-08T11:30:00Z",
						"end":"2025-12-08T12:00:00Z",
						"status":"CONFIRMED"
					}
				]
			}`), nil
		},
	)
	registerFakePersonalPluginTool(t, broker, "caldav", "list_tasks",
		`{"type":"object","properties":{"calendar_href":{"type":"string"},"include_completed":{"type":"boolean"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, req *toolbroker.ToolRequest) (json.RawMessage, error) {
			seenReqs = append(seenReqs, req)
			if !strings.Contains(string(req.Arguments), `"/dav/tasks-only/"`) {
				t.Errorf("caldav list_tasks queried wrong calendar: %s", string(req.Arguments))
			}
			return json.RawMessage(`{
				"tasks":[
					{
						"href":"/dav/tasks-only/t-dav-1.ics",
						"uid":"dav-task-1",
						"etag":"\"dt1\"",
						"summary":"Renew passport",
						"status":"NEEDS-ACTION",
						"due":"2025-12-08T16:00:00Z"
					}
				]
			}`), nil
		},
	)

	src := &personalConnectorsSource{
		broker:  broker,
		agentID: "main",
		logger:  slog.Default(),
		now:     func() time.Time { return now },
	}
	obs, err := src.Observe(t.Context(), now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if len(seenReqs) != 5 {
		t.Fatalf("broker calls = %d, want 5", len(seenReqs))
	}
	for _, req := range seenReqs {
		if req.Tainted {
			t.Fatalf("request %s set Tainted=true, want false for host-generated read query", req.ToolName)
		}
		if req.Origin != turn.OriginProactive || !req.Unattended {
			t.Fatalf("request %s origin=%q unattended=%v, want proactive+unattended", req.ToolName, req.Origin, req.Unattended)
		}
		if req.ToolVersion != tools.Version {
			t.Fatalf("request %s version=%q, want %q", req.ToolName, req.ToolVersion, tools.Version)
		}
	}

	byID := make(map[string]proactive.Observation, len(obs))
	for _, o := range obs {
		if o.Source != proactive.SourcePersonal {
			t.Fatalf("observation %s source=%q, want %q", o.ExternalID, o.Source, proactive.SourcePersonal)
		}
		if !o.Untrusted {
			t.Fatalf("observation %s Untrusted=false, want true", o.ExternalID)
		}
		if strings.ContainsAny(o.Title, "\r\n\t") {
			t.Fatalf("observation %s title not sanitized: %q", o.ExternalID, o.Title)
		}
		byID[o.ExternalID] = o
	}

	if len(byID) != 7 {
		t.Fatalf("observation count = %d, want 7 (got keys: %v)", len(byID), slices.Collect(func(yield func(string) bool) {
			for k := range byID {
				if !yield(k) {
					return
				}
			}
		}))
	}
	if byID["gcal:invite:ev-invite"].Category != "calendar_invitation" || byID["gcal:invite:ev-invite"].Priority != proactive.PriorityInfo {
		t.Fatalf("invite obs = %+v", byID["gcal:invite:ev-invite"])
	}
	if byID["gcal:event:ev-invite"].Priority != proactive.PriorityWarning {
		t.Fatalf("upcoming <2h event priority = %q, want warning", byID["gcal:event:ev-invite"].Priority)
	}
	if byID["gcal:event:ev-later"].Priority != proactive.PriorityInfo {
		t.Fatalf("upcoming >2h event priority = %q, want info", byID["gcal:event:ev-later"].Priority)
	}
	if byID["gtasks:t-overdue"].Priority != proactive.PriorityWarning {
		t.Fatalf("overdue task priority = %q, want warning", byID["gtasks:t-overdue"].Priority)
	}
	if byID["gtasks:t-soon"].Priority != proactive.PriorityInfo {
		t.Fatalf("due-soon task priority = %q, want info", byID["gtasks:t-soon"].Priority)
	}
	if byID["caldav:event:dav-ev-1:2025-12-08T11:30:00Z"].Priority != proactive.PriorityWarning {
		t.Fatalf("caldav upcoming event = %+v", byID["caldav:event:dav-ev-1:2025-12-08T11:30:00Z"])
	}
	if byID["caldav:task:dav-task-1"].Category != "task_due" {
		t.Fatalf("caldav task obs = %+v", byID["caldav:task:dav-task-1"])
	}

	db := sqlitetest.OpenMigrated(t, proactive.Schema())
	store, err := proactive.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := proactive.Default()
	cfg.Enabled = true
	cfg.DestinationAlias = "owner"
	cfg.EnabledSources = []string{proactive.SourcePersonal}
	notifier := &fakePersonalProactiveNotifier{}
	svc, err := proactive.NewService(&proactive.ServiceDeps{
		Config:   cfg,
		Store:    store,
		Notifier: notifier,
		Sources:  []proactive.Source{src},
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTrigger(t.Context(), &proactive.AddTriggerInput{
		Name:     "overdue personal tasks",
		Kind:     proactive.TriggerKindConditional,
		Source:   proactive.SourcePersonal,
		Priority: proactive.PriorityWarning,
		Condition: proactive.Condition{
			Match: "all",
			Predicates: []proactive.Predicate{
				{Field: "category", Op: "eq", Value: "task_due"},
				{Field: "priority", Op: "eq", Value: proactive.PriorityWarning},
			},
		},
	}); err != nil {
		t.Fatalf("AddTrigger: %v", err)
	}
	checkRes, err := svc.RunNow(t.Context(), proactive.CheckKindPeriodic)
	if err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	if checkRes.FindingsCount == 0 {
		t.Fatalf("RunNow findings = 0, want >= 1 (%+v)", checkRes)
	}
	if len(notifier.calls) == 0 || !notifier.calls[0].Tainted {
		t.Fatalf("notifier calls = %+v, want tainted notification from personal connectors", notifier.calls)
	}
}

func TestPersonalConnectorsProactiveSourcePartialFailureAndBound(t *testing.T) {
	t.Parallel()
	now := time.Date(2025, 12, 8, 10, 0, 0, 0, time.UTC)
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	registerFakePersonalPluginTool(t, broker, "google-calendar", "list_events",
		`{"type":"object","properties":{"calendar_id":{"type":"string"},"time_min":{"type":"string"},"time_max":{"type":"string"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, _ *toolbroker.ToolRequest) (json.RawMessage, error) {
			events := make([]map[string]any, 0, 40)
			for i := range 40 {
				events = append(events, map[string]any{
					"id":      fmt.Sprintf("ev-%d", i),
					"etag":    fmt.Sprintf(`"e-%d"`, i),
					"summary": fmt.Sprintf("Event %d", i),
					"start":   "2025-12-08T15:00:00Z",
					"status":  "confirmed",
				})
			}
			raw, _ := json.Marshal(map[string]any{"events": events})
			return raw, nil
		},
	)
	registerFakePersonalPluginTool(t, broker, "google-tasks", "list_tasks",
		`{"type":"object","properties":{"task_list_id":{"type":"string"},"show_completed":{"type":"boolean"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, _ *toolbroker.ToolRequest) (json.RawMessage, error) {
			return nil, errors.New("upstream 503 unavailable")
		},
	)

	src := &personalConnectorsSource{
		broker:  broker,
		agentID: "main",
		logger:  slog.Default(),
		now:     func() time.Time { return now },
	}
	obs, err := src.Observe(t.Context(), now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("Observe with partial failure returned error: %v", err)
	}
	if len(obs) != personalSourceMaxObservations {
		t.Fatalf("len(obs) = %d, want bounded %d", len(obs), personalSourceMaxObservations)
	}

	partialBroker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerFakePersonalPluginTool(t, partialBroker, "google-calendar", "list_events",
		`{"type":"object","properties":{"calendar_id":{"type":"string"},"time_min":{"type":"string"},"time_max":{"type":"string"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, _ *toolbroker.ToolRequest) (json.RawMessage, error) {
			return nil, errors.New("upstream 503 unavailable")
		},
	)
	registerFakePersonalPluginTool(t, partialBroker, "google-tasks", "list_tasks",
		`{"type":"object","properties":{"task_list_id":{"type":"string"},"show_completed":{"type":"boolean"},"max_results":{"type":"integer"}}}`,
		func(_ context.Context, _ *toolbroker.ToolRequest) (json.RawMessage, error) {
			return json.RawMessage(`{"tasks":[{"id":"t-ok","title":"Still returned","status":"needsAction","due":"2025-12-08T12:00:00Z"}]}`), nil
		},
	)
	partialSrc := &personalConnectorsSource{
		broker:  partialBroker,
		agentID: "main",
		now:     func() time.Time { return now },
	}
	partialObs, err := partialSrc.Observe(t.Context(), now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("partial Observe returned error: %v", err)
	}
	if len(partialObs) != 1 || partialObs[0].ExternalID != "gtasks:t-ok" {
		t.Fatalf("partialObs = %+v, want single gtasks:t-ok observation", partialObs)
	}
}
