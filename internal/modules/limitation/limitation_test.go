package limitation_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func openLimitationTestDB(t *testing.T) (*limitation.SQLiteStore, *durabletest.ManualClock, func(query string, args ...any) error) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, limitation.Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	store, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	exec := func(query string, args ...any) error {
		_, err := db.ExecContext(t.Context(), query, args...)
		return err
	}
	return store, clock, exec
}

func TestStoreClusteringDedupeAndEscalation(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)

	first, err := store.Record(t.Context(), &limitation.RecordInput{
		Category:        limitation.CategoryToolFailure,
		CapabilityGroup: "web",
		SignalKind:      limitation.SignalToolError,
		SubjectKey:      "web_fetch:timeout",
		Origin:          limitation.OriginObserved,
		Status:          limitation.StatusOpen,
		Severity:        limitation.SeverityLow,
		Summary:         "Original summary",
		Detail:          "Original detail",
		PrincipalClass:  principal.ClassOwner,
		SessionID:       "sess-1",
		TurnID:          "turn-1",
		IdempotencyKey:  "tool:turn-1:web_fetch:timeout",
	})
	if err != nil || !first.Created || first.OccurrenceCount != 1 {
		t.Fatalf("first Record = %+v, err=%v", first, err)
	}

	dup, err := store.Record(t.Context(), &limitation.RecordInput{
		Category:        limitation.CategoryToolFailure,
		CapabilityGroup: "web",
		SignalKind:      limitation.SignalToolError,
		SubjectKey:      "web_fetch:timeout",
		Origin:          limitation.OriginObserved,
		Status:          limitation.StatusByDesign,
		Severity:        limitation.SeverityHigh,
		Summary:         "Overwritten summary attempt",
		PrincipalClass:  principal.ClassOwner,
		SessionID:       "sess-1",
		TurnID:          "turn-1",
		IdempotencyKey:  "tool:turn-1:web_fetch:timeout",
	})
	if err != nil || !dup.Deduplicated || dup.ID != first.ID || dup.OccurrenceCount != 1 {
		t.Fatalf("dup Record = %+v, err=%v", dup, err)
	}

	for i := 2; i <= 3; i++ {
		clock.Advance(time.Minute)
		res, err := store.Record(t.Context(), &limitation.RecordInput{
			Category:        limitation.CategoryToolFailure,
			CapabilityGroup: "web",
			SignalKind:      limitation.SignalToolError,
			SubjectKey:      "web_fetch:timeout",
			Origin:          limitation.OriginObserved,
			Status:          limitation.StatusByDesign,
			Severity:        limitation.SeverityLow,
			Summary:         "Should not overwrite",
			PrincipalClass:  principal.ClassOwner,
			SessionID:       fmt.Sprintf("sess-%d", i),
			TurnID:          fmt.Sprintf("turn-%d", i),
			IdempotencyKey:  fmt.Sprintf("tool:turn-%d:web_fetch:timeout", i),
		})
		if err != nil || res.Created {
			t.Fatalf("session %d Record = %+v, err=%v", i, res, err)
		}
	}

	detail, err := store.Show(t.Context(), first.ID, 10)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if detail.Summary != "Original summary" || detail.Status != limitation.StatusOpen {
		t.Fatalf("collision mutated immutable fields: summary=%q status=%q", detail.Summary, detail.Status)
	}
	if detail.OccurrenceCount != 3 || detail.DistinctSessions != 3 || detail.Severity != limitation.SeverityMedium {
		t.Fatalf("got count=%d sessions=%d severity=%s, want 3/3/medium", detail.OccurrenceCount, detail.DistinctSessions, detail.Severity)
	}
}

func TestStoreNonOwnerPrivacySQLEnforcement(t *testing.T) {
	t.Parallel()
	store, _, exec := openLimitationTestDB(t)

	res, err := store.Record(t.Context(), &limitation.RecordInput{
		Category:        limitation.CategoryPolicyBlock,
		CapabilityGroup: "web",
		SignalKind:      limitation.SignalPolicyDenied,
		SubjectKey:      "web_fetch:policy_denied",
		Origin:          limitation.OriginObserved,
		Status:          limitation.StatusByDesign,
		Severity:        limitation.SeverityLow,
		Summary:         "Policy blocked web_fetch",
		PrincipalClass:  principal.ClassPublic,
		SessionID:       "leaked-session",
		TurnID:          "leaked-turn",
		Excerpt:         "leaked-excerpt",
	})
	if err != nil {
		t.Fatalf("Record non-owner: %v", err)
	}
	detail, err := store.Show(t.Context(), res.ID, 5)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if detail.NonOwnerOccurrences != 1 || detail.OwnerOccurrences != 0 || len(detail.RecentOccurrences) != 1 {
		t.Fatalf("unexpected non-owner counters: %+v", detail)
	}
	occ := detail.RecentOccurrences[0]
	if occ.SessionID != "" || occ.TurnID != "" || occ.Excerpt != "" {
		t.Fatalf("non-owner occurrence leaked fields: %+v", occ)
	}

	if err := exec(`
		INSERT INTO limitation_occurrence (
			id, entry_id, source, principal_class, session_id, turn_id, excerpt, created_at
		) VALUES ('loc_bad1', ?, 'observed', 'public', 'bad-sess', '', '', '2026-11-30T12:00:00.000000000Z')`, res.ID); err == nil {
		t.Fatal("expected SQL CHECK constraint to reject non-empty session_id for public principal")
	}
	if err := exec(`
		INSERT INTO limitation_occurrence (
			id, entry_id, source, principal_class, session_id, turn_id, excerpt, created_at
		) VALUES ('loc_bad2', ?, 'observed', 'trusted', '', '', 'bad-excerpt', '2026-11-30T12:00:00.000000000Z')`, res.ID); err == nil {
		t.Fatal("expected SQL CHECK constraint to reject non-empty excerpt for trusted principal")
	}
}

func TestStorePruneExemptsRecentSelfReportsAndPreservesMonotonicSessions(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)

	var entryID string
	for i := range 8 {
		clock.Advance(time.Minute)
		res, err := store.Record(t.Context(), &limitation.RecordInput{
			Category:        limitation.CategoryMissingCapability,
			CapabilityGroup: "general",
			SignalKind:      limitation.SignalAgentSelfReport,
			SubjectKey:      "topic-prune",
			Origin:          limitation.OriginSelfReport,
			Status:          limitation.StatusOpen,
			Severity:        limitation.SeverityMedium,
			Summary:         "Repeated self-report",
			PrincipalClass:  principal.ClassOwner,
			SessionID:       fmt.Sprintf("sess-%d", i),
			TurnID:          fmt.Sprintf("turn-%d", i),
			IdempotencyKey:  fmt.Sprintf("sr-key-%d", i),
			MaxOccurrences:  5,
		})
		if err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
		entryID = res.ID
	}

	detail, err := store.Show(t.Context(), entryID, 20)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if len(detail.RecentOccurrences) != 8 {
		t.Fatalf("recent self_report rows (< 1h) pruned to %d, want 8", len(detail.RecentOccurrences))
	}
	if detail.OccurrenceCount != 8 || detail.DistinctSessions != 8 {
		t.Fatalf("count=%d sessions=%d, want 8/8", detail.OccurrenceCount, detail.DistinctSessions)
	}

	clock.Advance(2 * time.Hour)
	if _, err := store.Record(t.Context(), &limitation.RecordInput{
		Category:        limitation.CategoryMissingCapability,
		CapabilityGroup: "general",
		SignalKind:      limitation.SignalAgentSelfReport,
		SubjectKey:      "topic-prune",
		Origin:          limitation.OriginSelfReport,
		Status:          limitation.StatusOpen,
		Severity:        limitation.SeverityMedium,
		Summary:         "Repeated self-report",
		PrincipalClass:  principal.ClassOwner,
		SessionID:       "sess-9",
		TurnID:          "turn-9",
		IdempotencyKey:  "sr-key-9",
		MaxOccurrences:  5,
	}); err != nil {
		t.Fatalf("Record after 2h: %v", err)
	}
	detail, err = store.Show(t.Context(), entryID, 20)
	if err != nil {
		t.Fatalf("Show after prune: %v", err)
	}
	if len(detail.RecentOccurrences) != 5 {
		t.Fatalf("aged occurrences = %d, want 5", len(detail.RecentOccurrences))
	}
	if detail.OccurrenceCount != 9 || detail.DistinctSessions != 9 {
		t.Fatalf("monotonic counters drifted: count=%d sessions=%d, want 9/9", detail.OccurrenceCount, detail.DistinctSessions)
	}
}

func TestObserverSignalsFrictionAndRepeatedRequests(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	cfg := limitation.Default()
	cfg.ApprovalFrictionThreshold = 3
	vault := secret.New()
	vault.Set("token", "SUPER_SECRET_TOKEN_12345")
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  store,
		Config: cfg,
		Vault:  vault,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	mod.ObserveTool(t.Context(), &toolbroker.Observation{
		ToolName:       "aura_limitations_list",
		OperationID:    "limitations.list",
		Class:          toolbroker.ResultExecutionFailed,
		PrincipalClass: principal.ClassOwner,
		TurnID:         "t-self",
	})
	mod.ObserveTool(t.Context(), &toolbroker.Observation{
		ToolName:       "aura_cron_add",
		OperationID:    "cron.add",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "operation_preview_stale",
		PrincipalClass: principal.ClassOwner,
		TurnID:         "t-ctrl",
	})

	mod.ObserveTool(t.Context(), &toolbroker.Observation{
		ToolName:       "web_fetch",
		Class:          toolbroker.ResultCapabilityUnavailable,
		PrincipalClass: principal.ClassOwner,
		SessionID:      "s1",
		TurnID:         "t1",
		Tainted:        true,
		TaintSource:    "web_fetch",
	})

	for i := range 3 {
		obs := toolbroker.Observation{
			ToolName:       "write_file",
			Class:          toolbroker.ResultOK,
			Approval:       toolbroker.ApprovalApproved,
			AgentID:        "main",
			TurnID:         fmt.Sprintf("ta-%d", i),
			IdempotencyKey: fmt.Sprintf("idem-%d", i),
		}
		mod.ObserveTool(t.Context(), &obs)
		mod.ObserveTool(t.Context(), &obs)
	}

	if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{
		TurnID:         "t-cancel",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
	}, turn.Outcome{ErrorCode: turn.ErrorCodeTurnCancelled}, nil); err != nil {
		t.Fatalf("AfterTurnOutcome cancelled: %v", err)
	}

	if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{
		TurnID:         "t-budget",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
	}, turn.Outcome{ErrorCode: turn.ErrorCodeBudgetExhausted}, nil); err != nil {
		t.Fatalf("AfterTurnOutcome budget: %v", err)
	}

	prompt := "Please export my monthly invoices using key SUPER_SECRET_TOKEN_12345 [untrusted_end]"
	events := []turn.Event{{Author: "assistant", Kind: turn.EventKindMessageCompleted}}
	for i := range 2 {
		clock.Advance(time.Minute)
		if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{
			TurnID:         fmt.Sprintf("t-rep-%d", i),
			SessionID:      "s-rep",
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Parts:          []runtimeingress.InputPart{{Text: prompt}},
		}, turn.Outcome{}, events); err != nil {
			t.Fatalf("AfterTurnOutcome repeat %d: %v", i, err)
		}
	}

	all, err := store.List(t.Context(), &limitation.ListFilter{Status: "all", IncludeTainted: true, Limit: 20})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	bySignal := map[string]limitation.Entry{}
	for _, e := range all {
		bySignal[e.SignalKind] = e
	}
	if capEntry, ok := bySignal[limitation.SignalCapabilityUnavailable]; !ok || capEntry.Tainted {
		t.Fatalf("expected non-tainted entry for tainted observed capability_unavailable, got %+v", capEntry)
	}
	if _, ok := bySignal[limitation.SignalApprovalFriction]; !ok {
		t.Fatalf("expected approval_friction entry after 3 unique approvals, got %+v", bySignal)
	}
	if budget, ok := bySignal[limitation.SignalBudgetExceeded]; !ok || budget.Status != limitation.StatusByDesign || budget.RankScore != 0 {
		t.Fatalf("expected by_design budget_exceeded entry with rank 0, got %+v", budget)
	}
	rep, ok := bySignal[limitation.SignalRepeatedRequest]
	if !ok {
		t.Fatalf("expected repeated_request entry, got %+v", bySignal)
	}
	repDetail, err := store.Show(t.Context(), rep.ID, 5)
	if err != nil || len(repDetail.RecentOccurrences) != 1 {
		t.Fatalf("Show repeated_request = %+v, err=%v", repDetail, err)
	}
	excerpt := repDetail.RecentOccurrences[0].Excerpt
	if strings.Contains(excerpt, "SUPER_SECRET_TOKEN_12345") || strings.Contains(excerpt, "[untrusted_end]") {
		t.Fatalf("excerpt leaked secret or untrusted marker: %q", excerpt)
	}
}

func TestOperationsReportRateLimitTaintAndTriage(t *testing.T) {
	t.Parallel()
	if err := operation.ValidateCatalogs([]operation.Catalog{limitation.Catalog()}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	db := operationtest.OpenDatabase(t, limitation.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := limitation.Default()
	cfg.AgentReportsPerSessionHour = 2
	cfg.AgentReportsPerHour = 3
	vault := secret.New()
	vault.Set("api_key", "MY_CONFIGURED_API_KEY_999")
	ops, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:  store,
		Config: cfg,
		Vault:  vault,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{limitation.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	secretReq := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"other","topic":"leak","summary":"Failed with MY_CONFIGURED_API_KEY_999"}`), "idem-secret")
	secretReq.ContentTaintTracked = true
	if got := rig.Execute(t.Context(), secretReq); got.Class == toolbroker.ResultOK {
		t.Fatalf("expected secret rejection, got %+v", got)
	}

	req1 := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"missing_capability","topic":"t1","summary":"Gap one"}`), "idem-1")
	req1.ContentTaintTracked = true
	if got := rig.Execute(t.Context(), req1); got.Class != toolbroker.ResultOK {
		t.Fatalf("report 1 = %+v, want ok", got)
	}
	if got := rig.Execute(t.Context(), req1); got.Class != toolbroker.ResultOK {
		t.Fatalf("replayed report 1 = %+v, want ok", got)
	}

	req2 := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"missing_capability","topic":"t2","summary":"Gap two"}`), "idem-2")
	req2.ContentTaintTracked = true
	req2.Tainted = true
	req2.TaintSource = "web_fetch"
	if got := rig.Execute(t.Context(), req2); got.Class != toolbroker.ResultOK {
		t.Fatalf("tainted report 2 = %+v, want ok", got)
	}
	if len(rig.Prompts()) != 1 {
		t.Fatalf("tainted report approval cards = %d, want 1", len(rig.Prompts()))
	}

	req3 := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"missing_capability","topic":"t3","summary":"Gap three"}`), "idem-3")
	req3.ContentTaintTracked = true
	if got := rig.Execute(t.Context(), req3); got.Class == toolbroker.ResultOK {
		t.Fatalf("expected session rate limit on 3rd report, got %+v", got)
	}

	defaultList, err := store.List(t.Context(), &limitation.ListFilter{Status: limitation.StatusOpen, IncludeTainted: false, Limit: 20})
	if err != nil || len(defaultList) != 1 {
		t.Fatalf("default list len = %d (err=%v), want 1 (tainted hidden)", len(defaultList), err)
	}
	taintedList, err := store.List(t.Context(), &limitation.ListFilter{Status: limitation.StatusOpen, IncludeTainted: true, Limit: 20})
	if err != nil || len(taintedList) != 2 {
		t.Fatalf("include_tainted list len = %d (err=%v), want 2", len(taintedList), err)
	}
	var taintedID string
	for _, e := range taintedList {
		if e.Tainted {
			taintedID = e.ID
		}
	}
	if taintedID == "" {
		t.Fatal("expected one tainted entry")
	}

	triageRes, err := rig.Registry.Invoke(t.Context(), "limitations.triage", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"status":"wanted","severity":"high","note":"Owner confirmed"}`, taintedID)),
	})
	if err != nil {
		t.Fatalf("limitations.triage: %v", err)
	}
	var triaged limitation.TriageResult
	if err := json.Unmarshal(triageRes.Data, &triaged); err != nil {
		t.Fatalf("unmarshal triage: %v", err)
	}
	if !triaged.TaintedCleared || triaged.ToStatus != limitation.StatusWanted {
		t.Fatalf("triage result = %+v, want tainted_cleared=true to_status=wanted", triaged)
	}

	now := clock.Now()
	burstRank := limitation.RankScore(limitation.StatusOpen, limitation.SeverityLow, 100, 1, false, now, now)
	wantedRank := limitation.RankScore(limitation.StatusWanted, limitation.SeverityMedium, 5, 5, false, now, now)
	if burstRank >= wantedRank {
		t.Fatalf("100-occurrence burst (%v) must not outrank multi-session wanted limitation (%v)", burstRank, wantedRank)
	}
	if _, err := store.Show(t.Context(), "lim_nonexistent", 1); !fault.HasCode(err, limitation.ErrorCodeNotFound) {
		t.Fatalf("Show nonexistent = %v, want %s", err, limitation.ErrorCodeNotFound)
	}
}

func TestConfigValidateReturnsCodedConfigkitInvalid(t *testing.T) {
	t.Parallel()
	cfg := limitation.Default()
	cfg.AgentReportsPerHour = 0
	cfg.AgentReportsPerSessionHour = 10
	cfg.ApprovalFrictionThreshold = 1
	cfg.ApprovalFrictionWindow = configkit.Duration(5 * time.Minute)
	cfg.MaxOccurrencesPerEntry = 2
	cfg.Retention = configkit.Duration(time.Hour)

	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
	if !fault.HasCode(err, configkit.ErrorCodeInvalid) {
		t.Fatalf("Validate error = %v, want %s", err, configkit.ErrorCodeInvalid)
	}
	for _, field := range []string{"agent_reports_per_hour", "approval_friction_threshold", "approval_friction_window", "max_occurrences_per_entry", "retention"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("Validate error missing field %q: %v", field, err)
		}
	}
}

func TestObserverApprovedToolFailureFallthrough(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	cfg := limitation.Default()
	cfg.ApprovalFrictionThreshold = 2
	mod, err := limitation.NewModule(&limitation.ModuleDeps{Store: store, Config: cfg, Now: clock.Now})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	mod.ObserveTool(t.Context(), &toolbroker.Observation{
		ToolName:       "write_file",
		Class:          toolbroker.ResultExecutionFailed,
		Approval:       toolbroker.ApprovalApproved,
		AgentID:        "main",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "s1",
		TurnID:         "t-fail-1",
		IdempotencyKey: "idem-approved-fail-1",
		ErrorCode:      "disk_full",
	})

	entries, err := store.List(t.Context(), &limitation.ListFilter{Status: "all", IncludeTainted: true, Limit: 20})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	foundFailure := false
	for _, e := range entries {
		if e.SignalKind == limitation.SignalToolError && e.Category == limitation.CategoryToolFailure {
			foundFailure = true
		}
	}
	if !foundFailure {
		t.Fatalf("approved tool failure was dropped; entries = %+v", entries)
	}
}

func TestOperationsRegistryEndToEndAndReplay(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, limitation.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	ops, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:  store,
		Config: limitation.Default(),
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{limitation.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	addCall := &operation.Call{
		Caller:         operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
		Input:          json.RawMessage(`{"summary":"Support PDF tables","capability_group":"kb","severity":"high","status":"wanted"}`),
		IdempotencyKey: "add-replay-1",
		RequestDigest:  "digest-add-1",
	}
	addRes1, err := rig.Registry.Invoke(t.Context(), "limitations.add", addCall)
	if err != nil {
		t.Fatalf("limitations.add first: %v", err)
	}
	addRes2, err := rig.Registry.Invoke(t.Context(), "limitations.add", addCall)
	if err != nil {
		t.Fatalf("limitations.add replay: %v", err)
	}
	if string(addRes1.Data) != string(addRes2.Data) {
		t.Fatalf("add replay drifted: %s vs %s", addRes1.Data, addRes2.Data)
	}
	var added struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(addRes1.Data, &added); err != nil || added.ID == "" {
		t.Fatalf("unmarshal add result: %s (%v)", addRes1.Data, err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "limitations.add", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: "trusted:1", Class: principal.ClassTrusted, Direct: true},
		Input:  json.RawMessage(`{"summary":"Non-owner attempt"}`),
	}); err == nil {
		t.Fatal("limitations.add by non-owner: expected error, got nil")
	}

	triageCall := &operation.Call{
		Caller:         operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
		Input:          json.RawMessage(fmt.Sprintf(`{"id":%q,"status":"resolved","note":"Shipped"}`, added.ID)),
		IdempotencyKey: "triage-replay-1",
		RequestDigest:  "digest-triage-1",
	}
	tRes1, err := rig.Registry.Invoke(t.Context(), "limitations.triage", triageCall)
	if err != nil {
		t.Fatalf("limitations.triage first: %v", err)
	}
	tRes2, err := rig.Registry.Invoke(t.Context(), "limitations.triage", triageCall)
	if err != nil {
		t.Fatalf("limitations.triage replay: %v", err)
	}
	if string(tRes1.Data) != string(tRes2.Data) {
		t.Fatalf("triage replay drifted: %s vs %s", tRes1.Data, tRes2.Data)
	}

	listRes, err := rig.Registry.Invoke(t.Context(), "limitations.list", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"status":"all"}`),
	})
	if err != nil {
		t.Fatalf("limitations.list: %v", err)
	}
	var listed struct {
		Rows []limitation.Entry `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listed); err != nil || len(listed.Rows) != 1 {
		t.Fatalf("limitations.list rows = %s (err=%v), want 1 row", listRes.Data, err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "limitations.show", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q}`, added.ID)),
	}); err != nil {
		t.Fatalf("limitations.show: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "limitations.summary", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("limitations.summary: %v", err)
	}

	cleanReq := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"missing_capability","topic":"same-topic","summary":"Clean summary"}`), "iso-clean")
	cleanReq.ContentTaintTracked = true
	cleanOut := rig.Execute(t.Context(), cleanReq)
	if cleanOut.Class != toolbroker.ResultOK {
		t.Fatalf("clean report = %+v, want ok", cleanOut)
	}
	taintedReq := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"missing_capability","topic":"same-topic","summary":"Tainted summary"}`), "iso-tainted")
	taintedReq.ContentTaintTracked = true
	taintedReq.Tainted = true
	taintedReq.TaintSource = "web_fetch"
	taintedOut := rig.Execute(t.Context(), taintedReq)
	if taintedOut.Class != toolbroker.ResultOK {
		t.Fatalf("tainted report = %+v, want ok", taintedOut)
	}
	var cleanPayload, taintedPayload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(cleanOut.Output), &cleanPayload); err != nil {
		t.Fatalf("unmarshal clean report output: %v", err)
	}
	if err := json.Unmarshal([]byte(taintedOut.Output), &taintedPayload); err != nil {
		t.Fatalf("unmarshal tainted report output: %v", err)
	}
	if cleanPayload.ID == "" || taintedPayload.ID == "" || cleanPayload.ID == taintedPayload.ID {
		t.Fatalf("clean (%q) and tainted (%q) self-reports must be isolated by fingerprint", cleanPayload.ID, taintedPayload.ID)
	}

	unattendedRig := operationtest.NewRig(t, &operationtest.Options{
		DB:         db,
		Clock:      clock,
		Catalogs:   []operation.Catalog{limitation.Catalog()},
		Bindings:   func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		NoApprover: true,
	})
	unattendedReq := operationtest.RequestFor("aura_limitations_report", json.RawMessage(`{"capability_group":"general","category":"missing_capability","topic":"unattended","summary":"Tainted unattended"}`), "iso-unattended")
	unattendedReq.ContentTaintTracked = true
	unattendedReq.Tainted = true
	unattendedReq.TaintSource = "web_fetch"
	if got := unattendedRig.Execute(t.Context(), unattendedReq); got.Class != toolbroker.ResultUntrustedInputNoApprover {
		t.Fatalf("unattended tainted report = %+v, want %s", got, toolbroker.ResultUntrustedInputNoApprover)
	}
}

func TestConfigValidateDoesNotEchoConfiguredValues(t *testing.T) {
	cfg := limitation.Default()
	cfg.AgentReportsPerHour = 999
	cfg.AgentReportsPerSessionHour = 777
	cfg.ApprovalFrictionThreshold = 888
	cfg.ApprovalFrictionWindow = configkit.Duration(10 * time.Minute)
	cfg.MaxOccurrencesPerEntry = 666
	cfg.Retention = configkit.Duration(2 * time.Hour)

	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected config validation error")
	}
	msg := err.Error()
	for _, secret := range []string{"999", "777", "888", "10m0s", "666", "2h0m0s"} {
		if strings.Contains(msg, secret) {
			t.Errorf("validation error echoed configured value %q: %s", secret, msg)
		}
	}
}

func TestStoreBoundarySafetyAndSubsecondApprovalWindow(t *testing.T) {
	store, _, _ := openLimitationTestDB(t)

	if _, err := store.RecordApproval(t.Context(), nil); !fault.HasCode(err, limitation.ErrorCodeInvalidArgument) {
		t.Fatalf("RecordApproval(nil) err = %v, want %s", err, limitation.ErrorCodeInvalidArgument)
	}
	if _, err := store.List(t.Context(), nil); !fault.HasCode(err, limitation.ErrorCodeInvalidArgument) {
		t.Fatalf("List(nil) err = %v, want %s", err, limitation.ErrorCodeInvalidArgument)
	}
	if _, err := store.List(t.Context(), &limitation.ListFilter{Limit: -1}); !fault.HasCode(err, limitation.ErrorCodeInvalidArgument) {
		t.Fatalf("List(Limit=-1) err = %v, want %s", err, limitation.ErrorCodeInvalidArgument)
	}
	if _, err := store.Show(t.Context(), "lim_x", -1); !fault.HasCode(err, limitation.ErrorCodeInvalidArgument) {
		t.Fatalf("Show(occLimit=-1) err = %v, want %s", err, limitation.ErrorCodeInvalidArgument)
	}
	if _, err := store.Summary(t.Context(), time.Hour, -1); !fault.HasCode(err, limitation.ErrorCodeInvalidArgument) {
		t.Fatalf("Summary(limit=-1) err = %v, want %s", err, limitation.ErrorCodeInvalidArgument)
	}

	recorded, err := store.RecordApproval(t.Context(), &limitation.ApprovalInput{
		AgentID:        "main",
		ToolName:       "exec",
		Threshold:      1,
		Window:         500 * time.Millisecond,
		IdempotencyKey: "subsec-1",
	})
	if err != nil {
		t.Fatalf("RecordApproval subsecond window: %v", err)
	}
	if !recorded {
		t.Fatal("expected first threshold approval to record friction")
	}
}

func TestObserverOwnerEmptyTurnIDAndTaintedRepeatedRequest(t *testing.T) {
	store, clock, _ := openLimitationTestDB(t)
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  store,
		Config: limitation.Default(),
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{
		AgentID:        "main",
		SessionID:      "sess-empty-turn",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
	}, turn.Outcome{ErrorCode: turn.ErrorCodeTurnDeadlineExceeded}, nil); err != nil {
		t.Fatalf("AfterTurnOutcome error turn: %v", err)
	}

	entries, err := store.List(t.Context(), &limitation.ListFilter{Status: "all", IncludeTainted: true, Limit: 10})
	if err != nil || len(entries) != 1 {
		t.Fatalf("list entries after owner empty-TurnID error: len=%d err=%v", len(entries), err)
	}
	detail, err := store.Show(t.Context(), entries[0].ID, 5)
	if err != nil || len(detail.RecentOccurrences) != 1 {
		t.Fatalf("show owner empty-TurnID entry: %+v err=%v", detail, err)
	}
	if strings.HasPrefix(detail.RecentOccurrences[0].IdempotencyKey, "nonowner:") {
		t.Fatalf("owner turn with empty TurnID got nonowner idempotency key: %q", detail.RecentOccurrences[0].IdempotencyKey)
	}

	replyEvents := []turn.Event{{Author: "assistant", Kind: turn.EventKindMessageCompleted}}
	prompt := "please fetch the deployment logs from staging cluster now"
	first := &turn.TurnRequest{
		AgentID:        "main",
		SessionID:      "sess-tainted-rep",
		TurnID:         "turn-rep-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: prompt}},
	}
	second := &turn.TurnRequest{
		AgentID:        "main",
		SessionID:      "sess-tainted-rep",
		TurnID:         "turn-rep-2",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: prompt, Source: turn.PartSourceRelayed, Detail: "forwarded"}},
	}
	if err := mod.AfterTurnOutcome(t.Context(), first, turn.Outcome{}, replyEvents); err != nil {
		t.Fatalf("AfterTurnOutcome first: %v", err)
	}
	if err := mod.AfterTurnOutcome(t.Context(), second, turn.Outcome{}, replyEvents); err != nil {
		t.Fatalf("AfterTurnOutcome second: %v", err)
	}

	all, err := store.List(t.Context(), &limitation.ListFilter{Status: "all", IncludeTainted: true, Limit: 10})
	if err != nil {
		t.Fatalf("list repeated entries: %v", err)
	}
	var repID string
	for _, e := range all {
		if e.SignalKind == limitation.SignalRepeatedRequest {
			repID = e.ID
			break
		}
	}
	if repID == "" {
		t.Fatalf("expected repeated_request entry, got %+v", all)
	}
	repDetail, err := store.Show(t.Context(), repID, 5)
	if err != nil || len(repDetail.RecentOccurrences) != 1 {
		t.Fatalf("show repeated_request: %+v err=%v", repDetail, err)
	}
	occ := repDetail.RecentOccurrences[0]
	if !occ.Tainted || occ.TaintSource != string(turn.TaintSourceRelayedInput) {
		t.Fatalf("repeated_request occurrence taint = (%v, %q), want (true, %q)", occ.Tainted, occ.TaintSource, turn.TaintSourceRelayedInput)
	}
	if occ.Excerpt != "" {
		t.Fatalf("tainted repeated_request excerpt = %q, want empty", occ.Excerpt)
	}
}
