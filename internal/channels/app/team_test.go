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
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type fakeTeamSvc struct {
	mu            sync.Mutex
	groups        map[string]appchannel.TeamGroup
	details       map[string]appchannel.TeamTaskDetailResponse
	sessionCounts map[string]appchannel.SessionTeamCounts
	lastFilter    *appchannel.TeamGroupFilter
}

func (f *fakeTeamSvc) ListGroups(_ context.Context, filter *appchannel.TeamGroupFilter) ([]appchannel.TeamGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if filter != nil {
		cp := *filter
		f.lastFilter = &cp
	}
	if filter != nil && filter.OwnerID != principal.OwnerID {
		return []appchannel.TeamGroup{}, nil
	}
	out := make([]appchannel.TeamGroup, 0, len(f.groups))
	for id := range f.groups {
		g := f.groups[id]
		if filter != nil && filter.SessionID != "" && g.SessionID != filter.SessionID {
			continue
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b appchannel.TeamGroup) int {
		return strings.Compare(a.ID, b.ID)
	})
	if filter != nil && filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (f *fakeTeamSvc) GetGroup(_ context.Context, ownerID, groupID string) (appchannel.TeamGroup, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ownerID != principal.OwnerID {
		return appchannel.TeamGroup{}, false, nil
	}
	g, ok := f.groups[groupID]
	return g, ok, nil
}

func (f *fakeTeamSvc) GetTaskDetail(_ context.Context, ownerID, childID string, _ int) (appchannel.TeamTaskDetailResponse, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ownerID != principal.OwnerID {
		return appchannel.TeamTaskDetailResponse{}, false, nil
	}
	d, ok := f.details[childID]
	return d, ok, nil
}

func (f *fakeTeamSvc) SessionCounts(_ context.Context, ownerID string, sessionIDs []string) (map[string]appchannel.SessionTeamCounts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ownerID != principal.OwnerID {
		return map[string]appchannel.SessionTeamCounts{}, nil
	}
	out := make(map[string]appchannel.SessionTeamCounts, len(sessionIDs))
	for _, id := range sessionIDs {
		if c, ok := f.sessionCounts[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

type fakeTeamClarifications struct {
	mu       sync.Mutex
	items    map[string]appchannel.StaffClarificationItem
	answered map[string]string
}

func (f *fakeTeamClarifications) ListPendingForOwner(_ context.Context, ownerID string, _ int) ([]appchannel.StaffClarificationItem, error) {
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

func (f *fakeTeamClarifications) GetByTokenForOwner(_ context.Context, ownerID, tokenID string) (appchannel.StaffClarificationItem, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item, ok := f.items[tokenID]
	if !ok || item.OwnerID != ownerID {
		return appchannel.StaffClarificationItem{}, false, nil
	}
	return item, true, nil
}

func (f *fakeTeamClarifications) AnswerForOwner(_ context.Context, ownerID, tokenID, answer string) (appchannel.StaffClarificationItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item := f.items[tokenID]
	if item.OwnerID != ownerID {
		return appchannel.StaffClarificationItem{}, nil
	}
	item.State = "answered"
	f.items[tokenID] = item
	if f.answered == nil {
		f.answered = map[string]string{}
	}
	f.answered[tokenID] = answer
	return item, nil
}

type stubDelegateCommandOp struct{}

func (stubDelegateCommandOp) Plan(_ string, _ []string) command.OperationPlan {
	return command.OperationPlan{
		Operation: "staff.delegate",
		Input:     json.RawMessage(`{}`),
	}
}

func (stubDelegateCommandOp) Run(_ context.Context, _ *command.OperationRun) command.OperationReply {
	return command.OperationReply{
		Lines:  []string{"Delegated group sg-delegate-1"},
		Record: json.RawMessage(`{"group_id":"sg-delegate-1","round":1,"state":"working"}`),
	}
}

func TestTeamEndpointsPermissionsBoundsAndSessionCounts(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc := &fakeTeamSvc{
		groups: map[string]appchannel.TeamGroup{
			"sg-1": {
				ID:            "sg-1",
				SessionID:     "main/app/sess-team-1",
				SessionTitle:  "Launch plan",
				Title:         "Audit docs",
				State:         "working",
				Round:         1,
				NeedsYou:      true,
				Counts:        appchannel.TeamGroupCounts{Total: 1},
				SpentMicros:   1500,
				MaxCostMicros: 2000000,
				CostKnown:     true,
				Tasks: []appchannel.TeamTask{{
					Position: 0,
					Title:    "Audit API",
					State:    "running",
					Attempt:  1,
					After:    []int{},
					Persona:  appchannel.TeamPersonaRef{ID: "reviewer", Name: "Reviewer", IsBuiltin: true},
					ChildID:  "ch-1",
					Private:  true,
					Changes:  appchannel.TeamTaskChanges{State: "none"},
				}},
				Check:     appchannel.TeamCheck{State: "none", Findings: []appchannel.TeamCheckFinding{}},
				CreatedAt: now,
				UpdatedAt: now,
			},
			"child:ch-solo": {
				ID:        "child:ch-solo",
				SessionID: "main/app/sess-team-2",
				Title:     "Quick research",
				State:     "done",
				Round:     1,
				Counts:    appchannel.TeamGroupCounts{Total: 1, Done: 1},
				Tasks: []appchannel.TeamTask{{
					Position: 0,
					Title:    "Quick research",
					State:    "done",
					Attempt:  1,
					After:    []int{},
					Persona:  appchannel.TeamPersonaRef{ID: "custom", Name: "Custom", IsBuiltin: false},
					ChildID:  "ch-solo",
					Changes:  appchannel.TeamTaskChanges{State: "ready", Branch: "aura/child/ch-solo", Files: 2},
				}},
				Check:     appchannel.TeamCheck{State: "passed", Summary: "Looks good", Findings: []appchannel.TeamCheckFinding{}},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
		details: map[string]appchannel.TeamTaskDetailResponse{
			"ch-1": {
				GroupID: "sg-1",
				Task: appchannel.TeamTask{
					Position: 0,
					Title:    "Audit API",
					State:    "running",
					Persona:  appchannel.TeamPersonaRef{ID: "reviewer", Name: "Reviewer", IsBuiltin: true},
					ChildID:  "ch-1",
					Private:  true,
					Changes:  appchannel.TeamTaskChanges{State: "none"},
				},
				Asked:  "Inspect local notes",
				Output: "Private local draft summary",
				Events: []appchannel.ActivityTraceEvent{{
					Sequence:  1,
					Kind:      "message",
					Summary:   "Read local note",
					CreatedAt: now,
				}},
			},
		},
		sessionCounts: map[string]appchannel.SessionTeamCounts{
			"main/app/sess-team-1": {Working: 1, NeedsYou: 1},
		},
	}

	rigNil := newTestRig(t)
	_, nilCred, _ := rigNil.pairDevice(t, []string{appdevice.CapabilityChat})
	nilReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, rigNil.server.URL+"/v1/app/team/groups", http.NoBody)
	nilReq.Header.Set("Authorization", "Bearer "+nilCred)
	nilResp, err := rigNil.server.Client().Do(nilReq)
	if err != nil {
		t.Fatalf("GET nil team: %v", err)
	}
	_ = nilResp.Body.Close()
	if nilResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /v1/app/team/groups with nil service = %d, want 503", nilResp.StatusCode)
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Team = svc
	})
	ts := turnstore.NewTurnStore(rig.db)
	for _, sessID := range []string{"main/app/sess-team-1", "main/app/sess-team-2"} {
		if err := ts.CreateSession(t.Context(), &turn.Session{
			ID:        sessID,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Title:     sessID,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", sessID, err)
		}
	}

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, noChatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityApprovals})

	doGet := func(path, cred string) (int, []byte) {
		t.Helper()
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+path, http.NoBody)
		if reqErr != nil {
			t.Fatalf("NewRequest(%s): %v", path, reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, doErr := rig.server.Client().Do(req)
		if doErr != nil {
			t.Fatalf("Do(%s): %v", path, doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	for _, forbiddenPath := range []string{"/v1/app/team/groups", "/v1/app/team/groups/sg-1", "/v1/app/team/tasks/ch-1"} {
		if code, _ := doGet(forbiddenPath, noChatCred); code != http.StatusForbidden {
			t.Fatalf("GET %s without CapabilityChat = %d, want 403", forbiddenPath, code)
		}
	}

	for _, badPath := range []string{
		"/v1/app/team/groups?view=bogus",
		"/v1/app/team/groups?limit=0",
		"/v1/app/team/groups?limit=101",
		"/v1/app/team/tasks/ch-1?limit=201",
	} {
		if code, _ := doGet(badPath, chatCred); code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400", badPath, code)
		}
	}

	code, raw := doGet("/v1/app/team/groups?view=all&limit=10", chatCred)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/app/team/groups = %d (%s)", code, raw)
	}
	var listResp appchannel.TeamGroupsResponse
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("unmarshal groups: %v", err)
	}
	if len(listResp.Groups) != 2 || listResp.Groups[0].ID != "child:ch-solo" || listResp.Groups[1].ID != "sg-1" {
		t.Fatalf("groups = %+v", listResp.Groups)
	}
	if !listResp.Groups[1].Tasks[0].Persona.IsBuiltin || listResp.Groups[0].Tasks[0].Persona.IsBuiltin {
		t.Fatalf("unexpected persona is_builtin flags: %+v", listResp.Groups)
	}

	if code, _ = doGet("/v1/app/team/groups/foreign-id", chatCred); code != http.StatusNotFound {
		t.Fatalf("GET foreign group = %d, want 404", code)
	}
	if code, raw = doGet("/v1/app/team/groups/child:ch-solo", chatCred); code != http.StatusOK || !strings.Contains(string(raw), `"child:ch-solo"`) {
		t.Fatalf("GET child:ch-solo = %d (%s)", code, raw)
	}

	if code, _ = doGet("/v1/app/team/tasks/foreign-child", chatCred); code != http.StatusNotFound {
		t.Fatalf("GET foreign task = %d, want 404", code)
	}
	code, raw = doGet("/v1/app/team/tasks/ch-1", chatCred)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/app/team/tasks/ch-1 = %d (%s)", code, raw)
	}
	var detail appchannel.TeamTaskDetailResponse
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("unmarshal task detail: %v", err)
	}
	if detail.Output != "Private local draft summary" || detail.Asked != "Inspect local notes" || len(detail.Events) != 1 {
		t.Fatalf("task detail = %+v", detail)
	}

	code, raw = doGet("/v1/app/sessions", chatCred)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions = %d (%s)", code, raw)
	}
	var sessResp struct {
		Sessions []struct {
			ID   string                       `json:"id"`
			Team appchannel.SessionTeamCounts `json:"team"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &sessResp); err != nil {
		t.Fatalf("unmarshal sessions: %v", err)
	}
	countsByID := make(map[string]appchannel.SessionTeamCounts, len(sessResp.Sessions))
	for _, s := range sessResp.Sessions {
		countsByID[s.ID] = s.Team
	}
	if countsByID["main/app/sess-team-1"] != (appchannel.SessionTeamCounts{Working: 1, NeedsYou: 1}) {
		t.Fatalf("sess-team-1 team counts = %+v", countsByID["main/app/sess-team-1"])
	}
	if countsByID["main/app/sess-team-2"] != (appchannel.SessionTeamCounts{}) {
		t.Fatalf("sess-team-2 team counts = %+v, want zeroes", countsByID["main/app/sess-team-2"])
	}

	if !slices.Contains(appchannel.DeclaredFeatures(), "team.v1") {
		t.Fatalf("DeclaredFeatures = %+v, want team.v1", appchannel.DeclaredFeatures())
	}
}

func TestTeamLiveGroupFrameStaffClarificationAndDelegateCommandData(t *testing.T) {
	now := time.Now().UTC()
	var inboxMu sync.Mutex
	var inboxChangedOwners []string

	svc := &fakeTeamSvc{
		groups: map[string]appchannel.TeamGroup{
			"sg-live-1": {
				ID:        "sg-live-1",
				SessionID: "main/app/sess-live",
				Title:     "Docs Check",
				State:     "working",
				Round:     1,
				Counts:    appchannel.TeamGroupCounts{Total: 1},
				Tasks: []appchannel.TeamTask{{
					Position: 0,
					Title:    "Review docs",
					State:    "needs_you",
					Persona:  appchannel.TeamPersonaRef{ID: "reviewer", Name: "Reviewer", IsBuiltin: true},
					ChildID:  "ch-live-1",
					Private:  true,
				}},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
		details: map[string]appchannel.TeamTaskDetailResponse{
			"ch-live-1": {
				GroupID: "sg-live-1",
			},
		},
	}
	clar := &fakeTeamClarifications{
		items: map[string]appchannel.StaffClarificationItem{
			"tok-local-1": {
				TokenID:         "tok-local-1",
				ChildID:         "ch-live-1",
				ParentSessionID: "main/app/sess-live",
				SpecialistID:    "reviewer",
				SpecialistName:  "Reviewer",
				OwnerID:         principal.OwnerID,
				Question:        "Should I update docs/reference?",
				State:           "pending",
				CreatedAt:       now,
				ExpiresAt:       now.Add(10 * time.Minute),
			},
		},
	}

	cmdOp := stubDelegateCommandOp{}
	binding := appchannel.CommandBinding()
	binding.Names = append(binding.Names, "staff")
	defs := append(command.Catalog(), command.Definition{
		Name:     "staff",
		Kind:     command.KindOperation,
		Audience: command.AudienceOwner,
		MaxArgs:  command.Variadic,
		Usage:    "/staff",
		Summary:  "Delegate team work",
	})
	cmdReg, err := command.NewRegistry(defs, binding)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	dispatcher, err := command.NewDispatcher(cmdReg, &command.Ports{
		Sessions:   fixedSessions{},
		Skills:     namedSkills{},
		Operations: cmdOp,
	}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Team = svc
		opts.StaffClarifications = clar
		opts.ActivityEmitter = appchannel.NewActivityEmitter(opts.Hub, 40*time.Millisecond)
		opts.OnInboxChanged = func(_ context.Context, ownerID string) {
			inboxMu.Lock()
			inboxChangedOwners = append(inboxChangedOwners, ownerID)
			inboxMu.Unlock()
		}
		opts.Commands = dispatcher
		opts.CommandEffects = &invokingEffects{}
		opts.Skills = namedSkills{}
		t.Cleanup(opts.ActivityEmitter.Close)
	})

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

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

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/clarifications/tok-local-1/answer", strings.NewReader(`{"free_text":"Yes, update both files"}`))
	req.Header.Set("Authorization", "Bearer "+chatCred)
	req.Header.Set("Content-Type", "application/json")
	resp, err := rig.server.Client().Do(req)
	if err != nil {
		t.Fatalf("POST clarification answer: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST answer status = %d, want 200", resp.StatusCode)
	}

	inboxMu.Lock()
	gotOwners := append([]string(nil), inboxChangedOwners...)
	inboxMu.Unlock()
	if !slices.Equal(gotOwners, []string{principal.OwnerID}) {
		t.Fatalf("onInboxChanged owners = %+v, want [%s]", gotOwners, principal.OwnerID)
	}

	var sawClar, sawTeamGroup bool
	readCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for !sawClar || !sawTeamGroup {
		_, msg, rErr := conn.Read(readCtx)
		if rErr != nil {
			t.Fatalf("ws read frames (sawClar=%v sawTeamGroup=%v): %v", sawClar, sawTeamGroup, rErr)
		}
		var frame turn.HubFrame
		if uErr := json.Unmarshal(msg, &frame); uErr != nil {
			t.Fatalf("unmarshal frame: %v", uErr)
		}
		if frame.Stream == turn.HubStreamActivity && frame.Type == appchannel.ActivityFrameStaffClarification {
			sawClar = true
		}
		if frame.Stream == turn.HubStreamActivity && frame.Type == appchannel.TeamFrameGroupUpdated {
			var g appchannel.TeamGroup
			if uErr := json.Unmarshal(frame.Payload, &g); uErr != nil || g.ID != "sg-live-1" {
				t.Fatalf("team.group.updated payload = %s (%v)", frame.Payload, uErr)
			}
			sawTeamGroup = true
		}
	}

	ts := turnstore.NewTurnStore(rig.db)
	if err := ts.CreateSession(t.Context(), &turn.Session{
		ID:        commandTestSession,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	cmdReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/sessions/"+commandTestSession+"/messages", strings.NewReader(`{"text":"/staff delegate"}`))
	cmdReq.Header.Set("Authorization", "Bearer "+chatCred)
	cmdReq.Header.Set("Content-Type", "application/json")
	cmdReq.Header.Set("Idempotency-Key", "cmd-delegate-1")
	cmdResp, err := rig.server.Client().Do(cmdReq)
	if err != nil {
		t.Fatalf("POST /staff delegate: %v", err)
	}
	defer func() { _ = cmdResp.Body.Close() }()
	var cmdBody struct {
		Kind string `json:"kind"`
		Data struct {
			GroupID string `json:"group_id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(cmdResp.Body).Decode(&cmdBody); err != nil {
		t.Fatalf("decode command response: %v", err)
	}
	if cmdBody.Data.GroupID != "sg-delegate-1" {
		t.Fatalf("command.result data.group_id = %q, want sg-delegate-1 (kind=%q)", cmdBody.Data.GroupID, cmdBody.Kind)
	}
}
