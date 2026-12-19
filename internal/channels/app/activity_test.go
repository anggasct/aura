package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type fakeActivitySvc struct {
	runs   []appchannel.ActivityRunItem
	traces map[string]appchannel.ActivityTraceResponse
}

func (f *fakeActivitySvc) ListRuns(_ context.Context, filter *appchannel.ActivityRunFilter) ([]appchannel.ActivityRunItem, error) {
	if filter.OwnerID != principal.OwnerID {
		return []appchannel.ActivityRunItem{}, nil
	}
	return f.runs, nil
}

func (f *fakeActivitySvc) GetTrace(_ context.Context, ownerID, kind, id string, _ int) (appchannel.ActivityTraceResponse, bool, error) {
	if ownerID != principal.OwnerID {
		return appchannel.ActivityTraceResponse{}, false, nil
	}
	tr, ok := f.traces[kind+":"+id]
	return tr, ok, nil
}

type fakeStaffClarifications struct {
	mu       sync.Mutex
	items    map[string]appchannel.StaffClarificationItem
	answered map[string]string
}

func (f *fakeStaffClarifications) ListPendingForOwner(_ context.Context, ownerID string, _ int) ([]appchannel.StaffClarificationItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]appchannel.StaffClarificationItem, 0)
	for k := range f.items {
		item := f.items[k]
		if item.OwnerID == ownerID && item.State == "pending" {
			out = append(out, item)
		}
	}
	return out, nil
}

func (f *fakeStaffClarifications) GetByTokenForOwner(_ context.Context, ownerID, tokenID string) (appchannel.StaffClarificationItem, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item, ok := f.items[tokenID]
	if !ok || item.OwnerID != ownerID {
		return appchannel.StaffClarificationItem{}, false, nil
	}
	return item, true, nil
}

func (f *fakeStaffClarifications) AnswerForOwner(_ context.Context, ownerID, tokenID, answer string) (appchannel.StaffClarificationItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item := f.items[tokenID]
	item.State = "answered"
	f.items[tokenID] = item
	if f.answered == nil {
		f.answered = map[string]string{}
	}
	f.answered[tokenID] = answer
	return item, nil
}

func TestActivityEmitterCoalescingAndImmediateFlush(t *testing.T) {
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	emitter := appchannel.NewActivityEmitter(hub, 150*time.Millisecond)
	t.Cleanup(emitter.Close)

	now := time.Now().UTC()
	emitter.PublishChildUpdated(principal.OwnerID, &appchannel.ActivityChildUpdatedPayload{
		ChildID: "ch-1", Kind: "staff", State: "running", TokensUsed: 100, UpdatedAt: now,
	}, false)

	select {
	case frame := <-sub.Frames():
		if frame.Stream != turn.HubStreamActivity || frame.Type != appchannel.ActivityFrameChildUpdated {
			t.Fatalf("first frame = %+v", frame)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("initial state transition did not flush immediately")
	}

	for i := int64(200); i <= 500; i += 100 {
		emitter.PublishChildUpdated(principal.OwnerID, &appchannel.ActivityChildUpdatedPayload{
			ChildID: "ch-1", Kind: "staff", State: "running", FocusTool: "web_search", TokensUsed: i, UpdatedAt: now,
		}, false)
	}

	select {
	case frame := <-sub.Frames():
		var payload appchannel.ActivityChildUpdatedPayload
		if err := json.Unmarshal(frame.Payload, &payload); err != nil {
			t.Fatalf("unmarshal coalesced: %v", err)
		}
		if payload.TokensUsed != 500 {
			t.Fatalf("coalesced TokensUsed = %d, want latest 500", payload.TokensUsed)
		}
	case <-time.After(400 * time.Millisecond):
		t.Fatal("coalesced progress frame did not flush")
	}

	start := time.Now()
	emitter.PublishChildUpdated(principal.OwnerID, &appchannel.ActivityChildUpdatedPayload{
		ChildID: "ch-1", Kind: "staff", State: "failed", ErrorCode: "budget_exceeded", UpdatedAt: now,
	}, false)
	select {
	case frame := <-sub.Frames():
		if time.Since(start) > 100*time.Millisecond {
			t.Fatalf("failure transition took %v, want immediate flush", time.Since(start))
		}
		var payload appchannel.ActivityChildUpdatedPayload
		_ = json.Unmarshal(frame.Payload, &payload)
		if payload.State != "failed" || payload.ErrorCode != "budget_exceeded" {
			t.Fatalf("failure payload = %+v", payload)
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("failure transition did not flush immediately")
	}
}

func TestActivityEndpointsStaffClarificationBridgeAndWSGating(t *testing.T) {
	now := time.Now().UTC()
	activitySvc := &fakeActivitySvc{
		runs: []appchannel.ActivityRunItem{
			{Kind: "staff", ID: "ch-1", State: "failed", ErrorCode: "budget_exceeded", UpdatedAt: now},
		},
		traces: map[string]appchannel.ActivityTraceResponse{
			"staff:ch-1": {
				Kind:      "staff",
				ID:        "ch-1",
				State:     "failed",
				ErrorCode: "budget_exceeded",
				Events:    []appchannel.ActivityTraceEvent{{Sequence: 1, Kind: "message", Summary: "search step", Untrusted: true, CreatedAt: now}},
			},
		},
	}
	staffClar := &fakeStaffClarifications{
		items: map[string]appchannel.StaffClarificationItem{
			"tok-staff-1": {
				TokenID:         "tok-staff-1",
				ChildID:         "ch-1",
				ParentSessionID: "main/app/s1",
				SpecialistID:    "researcher",
				SpecialistName:  "Researcher",
				OwnerID:         principal.OwnerID,
				Question:        "Which region should I focus on?",
				State:           "pending",
				CreatedAt:       now,
				ExpiresAt:       now.Add(10 * time.Minute),
			},
		},
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Activity = activitySvc
		opts.StaffClarifications = staffClar
		opts.ActivityEmitter = appchannel.NewActivityEmitter(opts.Hub, 50*time.Millisecond)
		t.Cleanup(opts.ActivityEmitter.Close)
	})

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})
	_, noChatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityApprovals})

	doJSON := func(method, path, cred string, body any) (int, []byte) {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, rig.server.URL+path, reader)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := rig.server.Client().Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	if code, _ := doJSON(http.MethodGet, "/v1/app/activity/runs", noChatCred, nil); code != http.StatusForbidden {
		t.Fatalf("activity runs without CapabilityChat = %d, want 403", code)
	}
	code, raw := doJSON(http.MethodGet, "/v1/app/activity/runs", chatCred, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/app/activity/runs = %d (%s)", code, raw)
	}
	var runsResp appchannel.ActivityRunsResponse
	if err := json.Unmarshal(raw, &runsResp); err != nil {
		t.Fatalf("unmarshal runs: %v", err)
	}
	if len(runsResp.Runs) != 1 || runsResp.Runs[0].ErrorCode != "budget_exceeded" || len(runsResp.PendingStaffClarifications) != 1 {
		t.Fatalf("runsResp = %+v", runsResp)
	}

	code, raw = doJSON(http.MethodGet, "/v1/app/activity/runs/staff/ch-1/trace", chatCred, nil)
	if code != http.StatusOK {
		t.Fatalf("GET trace = %d (%s)", code, raw)
	}
	if code, _ := doJSON(http.MethodGet, "/v1/app/activity/runs/staff/unknown/trace", chatCred, nil); code != http.StatusNotFound {
		t.Fatalf("GET unknown trace = %d, want 404", code)
	}

	code, raw = doJSON(http.MethodGet, "/v1/app/clarifications", chatCred, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"kind":"staff"`) || !strings.Contains(string(raw), "tok-staff-1") {
		t.Fatalf("GET /v1/app/clarifications = %d (%s)", code, raw)
	}
	code, raw = doJSON(http.MethodPost, "/v1/app/clarifications/tok-staff-1/answer", chatCred, map[string]any{"free_text": "Southeast Asia"})
	if code != http.StatusOK || !strings.Contains(string(raw), `"state":"answered"`) {
		t.Fatalf("POST staff clarification answer = %d (%s)", code, raw)
	}

	if !slices.Contains(appchannel.CommandBinding().Names, "effort") {
		t.Fatalf("CommandBinding() missing effort: %+v", appchannel.CommandBinding().Names)
	}

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	conn, wsResp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + chatCred}},
	})
	if wsResp != nil && wsResp.Body != nil {
		defer func() { _ = wsResp.Body.Close() }()
	}
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	_, _, _ = conn.Read(t.Context())
	rig.hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:  turn.HubStreamActivity,
		Type:    appchannel.ActivityFrameChildUpdated,
		Payload: json.RawMessage(`{"child_id":"ch-1","state":"running"}`),
	})
	readCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, msg, err := conn.Read(readCtx)
	if err != nil {
		t.Fatalf("ws read activity frame: %v", err)
	}
	var got turn.HubFrame
	if err := json.Unmarshal(msg, &got); err != nil {
		t.Fatalf("unmarshal ws frame: %v", err)
	}
	if got.Stream != turn.HubStreamActivity || got.Type != appchannel.ActivityFrameChildUpdated {
		t.Fatalf("got ws frame = %+v", got)
	}
}

func TestAppSessionsNeverLeakChildSessions(t *testing.T) {
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	now := time.Now().UTC()
	ts := turnstore.NewTurnStore(rig.db)
	for _, id := range []string{
		"main/app/visible0123456789abcdef",
		"child:ch-staff-1",
		"child/ch-legacy-2",
	} {
		if err := ts.CreateSession(t.Context(), &turn.Session{
			ID:        id,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", id, err)
		}
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/sessions", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := rig.server.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/app/sessions: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var payload struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Sessions) != 1 || payload.Sessions[0].ID != "main/app/visible0123456789abcdef" {
		t.Fatalf("GET /v1/app/sessions leaked internal sessions: %+v", payload.Sessions)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/app/sessions/child:ch-staff-1/events", ""},
		{http.MethodPost, "/v1/app/sessions/child:ch-staff-1/messages", `{"text":"inject"}`},
		{http.MethodPost, "/v1/app/sessions/child:ch-staff-1/cancel", ""},
	} {
		var r *http.Request
		if tc.body != "" {
			r, err = http.NewRequestWithContext(t.Context(), tc.method, rig.server.URL+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r, err = http.NewRequestWithContext(t.Context(), tc.method, rig.server.URL+tc.path, http.NoBody)
		}
		if err != nil {
			t.Fatalf("new request %s %s: %v", tc.method, tc.path, err)
		}
		r.Header.Set("Authorization", "Bearer "+cred)
		res, err := rig.server.Client().Do(r)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", tc.method, tc.path, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s = %d, want 403", tc.method, tc.path, res.StatusCode)
		}
	}
}
