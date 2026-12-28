package schedule

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

type fakeRoutinePort struct {
	byDef    map[string]*PromotedRoutineInfo
	byOrigin map[string]*PromotedRoutineInfo
	promoted int
}

func newFakeRoutinePort() *fakeRoutinePort {
	return &fakeRoutinePort{
		byDef:    map[string]*PromotedRoutineInfo{},
		byOrigin: map[string]*PromotedRoutineInfo{},
	}
}

func (f *fakeRoutinePort) ResolveRoutine(_ context.Context, idOrOrigin string) (*PromotedRoutineInfo, bool, error) {
	if r, ok := f.byDef[idOrOrigin]; ok {
		cp := *r
		return &cp, true, nil
	}
	if r, ok := f.byOrigin[idOrOrigin]; ok {
		cp := *r
		return &cp, true, nil
	}
	return nil, false, nil
}

func (f *fakeRoutinePort) PromoteJob(_ context.Context, job *Job, _ string, nextVersion int64) (*PromotedRoutineInfo, error) {
	f.promoted++
	info := &PromotedRoutineInfo{
		DefinitionID: "routine_job_" + job.ID,
		OriginJobID:  job.ID,
		Name:         job.Name,
		Version:      nextVersion,
		NeedsCheck:   job.State == JobNeedsCheck,
		Tainted:      job.Tainted,
		TaintSource:  job.TaintSource,
		Context:      job.Context,
		Access:       job.Access,
		Tell:         job.Tell,
		Places:       append([]string(nil), job.Places...),
	}
	f.byDef[info.DefinitionID] = info
	f.byOrigin[info.OriginJobID] = info
	cp := *info
	return &cp, nil
}

func (f *fakeRoutinePort) BumpRoutineVersionCAS(_ context.Context, defID string, expectVersion int64, markTainted bool, taintSource string) (int64, error) {
	info, ok := f.byDef[defID]
	if !ok {
		return 0, fault.New(ErrorCodeJobNotFound, "routine not found")
	}
	if info.Version != expectVersion {
		return 0, fault.New(ErrorCodeScheduleChanged, "routine changed")
	}
	info.Version++
	if markTainted {
		info.NeedsCheck = true
		info.Tainted = true
		if info.TaintSource == "" {
			info.TaintSource = taintSource
		}
	}
	return info.Version, nil
}

func (f *fakeRoutinePort) ConfirmRoutine(_ context.Context, defID, newContext string) error {
	info, ok := f.byDef[defID]
	if !ok {
		return fault.New(ErrorCodeJobNotFound, "routine not found")
	}
	info.NeedsCheck = false
	info.Tainted = false
	info.TaintSource = ""
	if newContext != "" {
		info.Context = newContext
	}
	return nil
}

func TestAutomationStartsSetPromotionTaintAskAndValidation(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	starter := &startedRuns{}
	routines := newFakeRoutinePort()
	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	ops, err := NewOperations(&OperationDeps{
		Config:   Default(),
		Store:    store,
		Service:  svc,
		Starter:  starter,
		Routines: routines,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog(), AutomationCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return append(ops.Bindings(), ops.AutomationBindings()...)
		},
	})
	ownerCall := operation.Caller{
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Surface:     operation.SurfaceChat,
		Direct:      true,
		AgentID:     "main",
	}

	origJob := Job{
		ID:                  "job_tainted_1",
		Name:                "Check prices",
		CronExpression:      "0 8 * * *",
		Timezone:            "UTC",
		Prompt:              "Check ticket prices",
		OriginChannel:       PlaceApp,
		OriginDestination:   "owner",
		OverlapPolicy:       OverlapSkip,
		CatchUpGraceSeconds: 600,
		State:               JobNeedsCheck,
		Version:             1,
		CreatedAt:           now,
		UpdatedAt:           now,
		Context:             ContextWebOnly,
		Tainted:             true,
		TaintSource:         "external webpage",
		WhenJSON:            `{"kind":"daily","times":["08:00"]}`,
		Access:              AccessLook,
		Tell:                TellMatters,
		Places:              []string{PlaceApp},
		Mode:                JobModeRun,
	}
	if err := store.InsertJob(ctx, &origJob); err != nil {
		t.Fatal(err)
	}

	if _, err := rig.Registry.Invoke(ctx, operationAutoStartsSet, &operation.Call{
		Caller: ownerCall,
		Input:  json.RawMessage(`{"id":"job_tainted_1","version":1,"starts":[{"kind":"app","trigger_id":"trg_1"}]}`),
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("kind=app must be rejected with invalid_argument, got %v", err)
	}

	if _, err := rig.Registry.Invoke(ctx, operationAutoStartsSet, &operation.Call{
		Caller: ownerCall,
		Input:  json.RawMessage(`{"id":"job_tainted_1","version":99,"starts":[{"kind":"ask"}]}`),
	}); !fault.HasCode(err, ErrorCodeScheduleChanged) {
		t.Fatalf("stale version err = %v, want %s", err, ErrorCodeScheduleChanged)
	}

	res, err := rig.Registry.Invoke(ctx, operationAutoStartsSet, &operation.Call{
		Caller: ownerCall,
		Input: json.RawMessage(`{
			"id":"job_tainted_1",
			"version":1,
			"starts":[
				{"kind":"time","when":{"kind":"daily","times":["08:00"]}},
				{"kind":"time","when":{"kind":"daily","times":["20:00"]}}
			]
		}`),
	})
	if err != nil {
		t.Fatalf("promote to 2 starts: %v", err)
	}
	var out struct {
		ID           string `json:"id"`
		DefinitionID string `json:"definition_id"`
		Promoted     bool   `json:"promoted"`
		Version      int64  `json:"version"`
		StartsCount  int    `json:"starts_count"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Promoted || out.ID != "job_tainted_1" || out.StartsCount != 2 || out.Version != 2 {
		t.Fatalf("unexpected promote output: %+v", out)
	}
	info, ok := routines.byOrigin["job_tainted_1"]
	if !ok || !info.NeedsCheck || !info.Tainted || info.Context != ContextWebOnly {
		t.Fatalf("promoted routine meta lost taint/needs_check/web_only: %+v", info)
	}
	childJobs, err := store.ListJobsByWorkflowID(ctx, out.DefinitionID)
	if err != nil || len(childJobs) != 2 {
		t.Fatalf("expected 2 scheduled trigger jobs, got %+v, %v", childJobs, err)
	}
	for _, cj := range childJobs {
		if cj.Context != ContextFull {
			t.Fatalf("scheduled trigger job context = %q, want %q", cj.Context, ContextFull)
		}
		if cj.State != JobNeedsCheck {
			t.Fatalf("promoted tainted trigger job state = %q, want %q", cj.State, JobNeedsCheck)
		}
	}

	resAsk, err := rig.Registry.Invoke(ctx, operationAutoStartsSet, &operation.Call{
		Caller: ownerCall,
		Input:  json.RawMessage(`{"id":"job_tainted_1","version":2,"starts":[{"kind":"ask"}]}`),
	})
	if err != nil {
		t.Fatalf("switch to ask (0 time starts): %v", err)
	}
	var outAsk struct {
		Version     int64 `json:"version"`
		StartsCount int   `json:"starts_count"`
	}
	if err := json.Unmarshal(resAsk.Data, &outAsk); err != nil {
		t.Fatal(err)
	}
	if outAsk.StartsCount != 0 || outAsk.Version != 3 {
		t.Fatalf("ask output = %+v, want starts=0 version=3", outAsk)
	}
	remaining, err := store.ListJobsByWorkflowID(ctx, out.DefinitionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rj := range remaining {
		if rj.State != JobDeleted {
			t.Fatalf("removing last time start must delete trigger jobs, found state=%q", rj.State)
		}
	}
	if _, stillExists, err := routines.ResolveRoutine(ctx, "job_tainted_1"); err != nil || !stillExists {
		t.Fatal("routine metadata must survive removing the last time start")
	}

	if err := routines.ConfirmRoutine(ctx, out.DefinitionID, ContextFull); err != nil {
		t.Fatal(err)
	}
	taintedCall := ownerCall
	taintedCall.Tainted = true
	if _, err := rig.Registry.Invoke(ctx, operationAutoStartsSet, &operation.Call{
		Caller: taintedCall,
		Input: json.RawMessage(`{
			"id":"job_tainted_1",
			"version":3,
			"starts":[{"kind":"time","when":{"kind":"daily","times":["09:00"]}}]
		}`),
	}); err != nil {
		t.Fatalf("tainted routine starts set: %v", err)
	}
	afterTainted, ok := routines.byOrigin["job_tainted_1"]
	if !ok || !afterTainted.NeedsCheck || !afterTainted.Tainted {
		t.Fatalf("tainted starts update on clean routine must force needs_check and taint: %+v", afterTainted)
	}
	taintedTriggers, err := store.ListJobsByWorkflowID(ctx, out.DefinitionID)
	if err != nil {
		t.Fatal(err)
	}
	var foundNeedsCheck bool
	for _, tj := range taintedTriggers {
		if tj.State == JobNeedsCheck && tj.Tainted {
			foundNeedsCheck = true
		}
	}
	if !foundNeedsCheck {
		t.Fatalf("tainted starts update must insert trigger jobs in needs_check+tainted state: %+v", taintedTriggers)
	}
}
