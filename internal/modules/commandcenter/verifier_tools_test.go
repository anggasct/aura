package commandcenter

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
)

type stubToolInspector struct {
	defs []tools.Definition
}

func (s stubToolInspector) ReadOnlyCapabilities(names []string) []string {
	return FilterReadOnlyDefinitions(s.defs, names)
}

func TestVerifierReadOnlyCeilingFailClosedAndBoundedRounds(t *testing.T) {
	defs := []tools.Definition{
		{Name: "read_file"},
		{Name: "list_dir"},
		{Name: "kb_search"},
		{Name: "write_file", Effectful: true},
		{Name: "edit_file", StateChanging: true},
		{Name: "web_fetch", ExternalSink: true, ReachesNetwork: true},
		{Name: "exec", RequiresApproval: true},
		{Name: "cc_post_message"},
		{Name: "aura_memory_search", Operation: "memory.search", Risk: tools.RiskRead},
		{Name: "ask_question", DurableWait: true},
		{Name: "opt_in_tool", OptIn: true},
		{Name: "mcp_srv_read"},
		{Name: "plugin_gh_read"},
	}
	if got := FilterReadOnlyDefinitions(defs, nil); len(got) != 0 {
		t.Fatalf("FilterReadOnlyDefinitions(nil) = %v, want empty (fail closed)", got)
	}
	allNames := []string{
		"read_file", "list_dir", "kb_search", "write_file", "edit_file",
		"web_fetch", "exec", "cc_post_message", "aura_memory_search",
		"ask_question", "opt_in_tool", "mcp_srv_read", "plugin_gh_read",
	}
	filtered := FilterReadOnlyDefinitions(defs, allNames)
	want := []string{"kb_search", "list_dir", "read_file"}
	if !slices.Equal(filtered, want) {
		t.Fatalf("FilterReadOnlyDefinitions = %v, want %v", filtered, want)
	}

	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	oversized := `{"verdict":"APPROVED","summary":"` + strings.Repeat("a", maxVerdictBytes+1) + `","findings":[]}`
	if overVerdict := ParseVerificationVerdict(oversized, 1, "v-1", now); overVerdict.Status != cc.VerdictChangesRequested {
		t.Fatalf("oversized verdict = %+v, want fail-closed CHANGES_REQUESTED", overVerdict)
	}
	badVerdict := ParseVerificationVerdict("not json", 1, "v-1", now)
	if badVerdict.Status != cc.VerdictChangesRequested || len(badVerdict.Findings) != 1 || badVerdict.Findings[0].Severity != cc.SeverityP0 {
		t.Fatalf("malformed verdict = %+v, want fail-closed CHANGES_REQUESTED P0", badVerdict)
	}
	trailingVerdict := ParseVerificationVerdict(`{"verdict":"APPROVED","summary":"ok","findings":[]} trailing`, 1, "v-1", now)
	if trailingVerdict.Status != cc.VerdictChangesRequested || len(trailingVerdict.Findings) != 1 || trailingVerdict.Findings[0].Severity != cc.SeverityP0 {
		t.Fatalf("trailing garbage verdict = %+v, want fail-closed CHANGES_REQUESTED P0", trailingVerdict)
	}

	downgraded := ParseVerificationVerdict(`{"verdict":"APPROVED","summary":"looks good","findings":[{"severity":"P1","issue":"missing guard"}]}`, 1, "v-1", now)
	if downgraded.Status != cc.VerdictChangesRequested {
		t.Fatalf("APPROVED + P1 verdict = %q, want CHANGES_REQUESTED", downgraded.Status)
	}

	approved := ParseVerificationVerdict(`{"verdict":"APPROVED","summary":"verified clean","findings":[{"severity":"P2","issue":"minor nit"}]}`, 1, "v-1", now)
	if approved.Status != cc.VerdictApproved {
		t.Fatalf("APPROVED + P2 verdict = %q, want APPROVED", approved.Status)
	}

	db := openCommandCenterTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedTestSession(t.Context(), t, db, "sess-ver")
	launcher := &fakeLauncher{db: db, t: t}
	cfg := Default()
	cfg.Enabled = true
	cfg.MaxVerificationRounds = 1
	mgr, err := NewManager(&ManagerDeps{
		Config:   cfg,
		Store:    store,
		Launcher: launcher,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	verifier := NewVerifierService(mgr, stubToolInspector{defs: defs})

	snap, err := mgr.StartRun(t.Context(), &StartRunInput{
		SessionID:     "sess-ver",
		ParentTurnID:  "turn-v",
		ParentAgentID: "main",
		Title:         "Verify Run",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	launcher.views = map[string]WorkerStateView{}
	launcher.onSpawn = func(childID string) {
		launcher.mu.Lock()
		v := launcher.views[childID]
		v.State = "succeeded"
		v.ResultOutput = `{"verdict":"APPROVED","summary":"all checks pass","findings":[]}`
		v.TokensUsed = 120
		launcher.views[childID] = v
		sub := launcher.sub
		launcher.mu.Unlock()
		if sub != nil {
			sub(childID)
		}
	}

	res, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
		RunID:              snap.RunID,
		SessionID:          "sess-ver",
		OwnerID:            "owner",
		IdempotencyKey:     "idem-v1",
		ProposalSummary:    "Patch auth handler",
		ParentCapabilities: []string{"read_file", "write_file", "web_fetch", "cc_post_message"},
		Timeout:            5 * time.Second,
	})
	if err != nil {
		t.Fatalf("VerifyProposal(round 1): %v", err)
	}
	if res.Verdict.Status != cc.VerdictApproved || !slices.Equal(res.ReadOnlyCap, []string{"read_file"}) {
		t.Fatalf("round 1 result = %+v", res)
	}

	if _, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
		RunID:           snap.RunID,
		SessionID:       "sess-ver",
		OwnerID:         "owner",
		IdempotencyKey:  "idem-v2",
		ProposalSummary: "Patch again",
	}); !fault.HasCode(err, ErrorCodeVerificationExhausted) {
		t.Fatalf("round 2 err = %v, want %q", err, ErrorCodeVerificationExhausted)
	}
}

func TestOutputTaintsFailClosed(t *testing.T) {
	if !outputTaints(nil) || !outputTaints([]byte("not-json")) || !outputTaints([]byte(`{}`)) || !outputTaints([]byte(`{"tainted":true}`)) {
		t.Fatal("expected outputTaints to fail closed")
	}
	if outputTaints([]byte(`{"tainted":false}`)) {
		t.Fatal("expected tainted:false to return false")
	}
}

func TestCoordinatorSessionOwnershipAndTerminalVerificationGuard(t *testing.T) {
	db := openCommandCenterTestDB(t)
	seedTestSession(t.Context(), t, db, "sess-owner")
	seedTestSession(t.Context(), t, db, "sess-other")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	launcher := &fakeLauncher{t: t, db: db}
	now := time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)
	mgr, err := NewManager(&ManagerDeps{
		Config:   Default(),
		Store:    store,
		Launcher: launcher,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	snap, err := mgr.StartRun(t.Context(), &StartRunInput{
		SessionID:     "sess-owner",
		ParentTurnID:  "turn-1",
		ParentAgentID: "main",
		Title:         "Owned Run",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	if _, err := mgr.SpawnWorker(t.Context(), &SpawnWorkerInput{
		RunID:          snap.RunID,
		SessionID:      "sess-other",
		WorkerName:     "worker-x",
		IdempotencyKey: "idem-x",
		Task:           "steal",
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("cross-session SpawnWorker err = %v, want cc_permission_denied", err)
	}
	if _, err := mgr.UpdateSteps(t.Context(), snap.RunID, "sess-other", "hijack", []cc.RunStep{{Title: "x", Status: cc.StepPending}}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("cross-session UpdateSteps err = %v, want cc_permission_denied", err)
	}
	if _, err := mgr.FinishRun(t.Context(), snap.RunID, "sess-other", cc.RunStateSucceeded); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("cross-session FinishRun err = %v, want cc_permission_denied", err)
	}

	state, err := mgr.CancelRun(t.Context(), snap.RunID)
	if err != nil || state != cc.RunStateCancelled {
		t.Fatalf("CancelRun = (%s, %v), want (cancelled, nil)", state, err)
	}
	if err := store.UpdateVerificationTx(t.Context(), snap.RunID, cc.VerdictApproved, 1, `{}`, cc.RunStateRunning, false, now); err != nil {
		t.Fatalf("UpdateVerificationTx: %v", err)
	}
	after, found, err := store.GetRun(t.Context(), snap.RunID)
	if err != nil || !found {
		t.Fatalf("GetRun = (%v, %v)", found, err)
	}
	if after.State != cc.RunStateCancelled {
		t.Fatalf("cancelled run state = %s after UpdateVerificationTx, want cancelled", after.State)
	}
}

func TestVerifierContextCancelRecoversStateAndAdvancesRound(t *testing.T) {
	db := openCommandCenterTestDB(t)
	seedTestSession(t.Context(), t, db, "sess-cancel-v")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	launcher := &fakeLauncher{t: t, db: db}
	cfg := Default()
	cfg.Enabled = true
	cfg.MaxVerificationRounds = 2
	mgr, err := NewManager(&ManagerDeps{
		Config:   cfg,
		Store:    store,
		Launcher: launcher,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	verifier := NewVerifierService(mgr, stubToolInspector{defs: []tools.Definition{{Name: "read_file"}}})
	snap, err := mgr.StartRun(t.Context(), &StartRunInput{
		SessionID:     "sess-cancel-v",
		ParentTurnID:  "turn-cv",
		ParentAgentID: "main",
		Title:         "Cancel Verify Run",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	launcher.onSubscribe = func() {
		cancel()
	}
	res1, err := verifier.VerifyProposal(cancelCtx, &VerifyProposalInput{
		RunID:              snap.RunID,
		SessionID:          "sess-cancel-v",
		OwnerID:            "owner",
		ProposalSummary:    "Proposal round 1",
		ParentCapabilities: []string{"read_file"},
		Timeout:            5 * time.Second,
	})
	if err != nil {
		t.Fatalf("VerifyProposal(cancelled round 1) err = %v, want fail-closed verdict", err)
	}
	if res1.Verdict.Status != cc.VerdictChangesRequested || res1.Verdict.Round != 1 {
		t.Fatalf("round 1 verdict = %+v, want changes_requested round 1", res1.Verdict)
	}
	midRun, found, err := store.GetRun(t.Context(), snap.RunID)
	if err != nil || !found {
		t.Fatalf("GetRun after cancel = (%v, %v)", found, err)
	}
	if midRun.State != cc.RunStateRunning || midRun.VerificationRound != 1 {
		t.Fatalf("run after cancel = (state=%s, round=%d), want (running, 1)", midRun.State, midRun.VerificationRound)
	}

	launcher.onSubscribe = nil
	launcher.onSpawn = func(childID string) {
		launcher.mu.Lock()
		v := launcher.views[childID]
		v.State = "succeeded"
		v.ResultOutput = `{"verdict":"APPROVED","summary":"round 2 ok","findings":[]}`
		launcher.views[childID] = v
		sub := launcher.sub
		launcher.mu.Unlock()
		if sub != nil {
			sub(childID)
		}
	}
	res2, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
		RunID:              snap.RunID,
		SessionID:          "sess-cancel-v",
		OwnerID:            "owner",
		ProposalSummary:    "Proposal round 2",
		ParentCapabilities: []string{"read_file"},
		Timeout:            5 * time.Second,
	})
	if err != nil {
		t.Fatalf("VerifyProposal(round 2): %v", err)
	}
	if res2.Verdict.Status != cc.VerdictApproved || res2.Verdict.Round != 2 {
		t.Fatalf("round 2 verdict = %+v, want approved round 2", res2.Verdict)
	}
}

func TestCommandCenterToolArgValidators(t *testing.T) {
	cases := []struct {
		name      string
		validator func(json.RawMessage) (json.RawMessage, error)
		input     string
		wantErr   bool
	}{
		{
			name:      "start_run valid integers",
			validator: validateStartRunArgs,
			input:     `{"title":"Mission","max_workers":2,"max_messages":32,"max_tokens":10000,"timeout_seconds":120}`,
		},
		{
			name:      "start_run float rejected",
			validator: validateStartRunArgs,
			input:     `{"title":"Mission","max_workers":2.5}`,
			wantErr:   true,
		},
		{
			name:      "start_run out of bounds rejected",
			validator: validateStartRunArgs,
			input:     `{"title":"Mission","max_workers":99}`,
			wantErr:   true,
		},
		{
			name:      "spawn_worker valid integers",
			validator: validateSpawnWorkerArgs,
			input:     `{"run_id":"cc-1","worker_name":"w-1","task":"do work","budget_tokens":2000,"timeout_seconds":30}`,
		},
		{
			name:      "spawn_worker string budget rejected",
			validator: validateSpawnWorkerArgs,
			input:     `{"run_id":"cc-1","worker_name":"w-1","task":"do work","budget_tokens":"2000"}`,
			wantErr:   true,
		},
		{
			name:      "spawn_worker low budget rejected",
			validator: validateSpawnWorkerArgs,
			input:     `{"run_id":"cc-1","worker_name":"w-1","task":"do work","budget_tokens":500}`,
			wantErr:   true,
		},
		{
			name:      "verify_proposal valid timeout",
			validator: validateVerifyProposalArgs,
			input:     `{"run_id":"cc-1","proposal_summary":"plan","timeout_seconds":30}`,
		},
		{
			name:      "verify_proposal low timeout rejected",
			validator: validateVerifyProposalArgs,
			input:     `{"run_id":"cc-1","proposal_summary":"plan","timeout_seconds":5}`,
			wantErr:   true,
		},
		{
			name:      "read_board valid since and limit",
			validator: validateReadBoardArgs,
			input:     `{"run_id":"cc-1","since":0,"limit":20}`,
		},
		{
			name:      "read_board negative since rejected",
			validator: validateReadBoardArgs,
			input:     `{"run_id":"cc-1","since":-1}`,
			wantErr:   true,
		},
		{
			name:      "read_board zero limit rejected",
			validator: validateReadBoardArgs,
			input:     `{"run_id":"cc-1","limit":0}`,
			wantErr:   true,
		},
		{
			name:      "read_board float limit rejected",
			validator: validateReadBoardArgs,
			input:     `{"run_id":"cc-1","limit":1.5}`,
			wantErr:   true,
		},
		{
			name:      "read_board oversized limit rejected",
			validator: validateReadBoardArgs,
			input:     `{"run_id":"cc-1","limit":200}`,
			wantErr:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.validator(json.RawMessage(tc.input))
			if tc.wantErr && err == nil {
				t.Fatalf("validator(%s) = nil, want error", tc.input)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validator(%s) = %v, want nil", tc.input, err)
			}
		})
	}
}
