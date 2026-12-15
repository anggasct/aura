package commandcenter

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubToolInspector struct {
	defs       []tools.Definition
	activeCaps []string
}

func (s stubToolInspector) ReadOnlyTools(names []string) []string {
	return FilterReadOnlyDefinitions(s.defs, names, s.activeCaps)
}

type recordingVerificationObserver struct {
	mu      sync.Mutex
	events  []VerificationFailureEvent
	ctxErrs []error
}

func (o *recordingVerificationObserver) ObserveVerificationFailure(ctx context.Context, event *VerificationFailureEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ctxErrs = append(o.ctxErrs, ctx.Err())
	if event != nil {
		o.events = append(o.events, *event)
	}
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
	if got := FilterReadOnlyDefinitions(defs, nil, nil); len(got) != 0 {
		t.Fatalf("FilterReadOnlyDefinitions(nil) = %v, want empty (fail closed)", got)
	}
	allNames := []string{
		"read_file", "list_dir", "kb_search", "write_file", "edit_file",
		"web_fetch", "exec", "cc_post_message", "aura_memory_search",
		"ask_question", "opt_in_tool", "mcp_srv_read", "plugin_gh_read",
	}
	filtered := FilterReadOnlyDefinitions(defs, allNames, nil)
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
	verifier := NewVerifierService(mgr, stubToolInspector{defs: defs}, nil)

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
	if res.Verdict.Status != cc.VerdictApproved || !slices.Equal(res.ReadOnlyTools, []string{"read_file"}) {
		t.Fatalf("round 1 result = %+v", res)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal VerifyProposalResult: %v", err)
	}
	if !strings.Contains(string(encoded), `"read_only_tools":["read_file"]`) || strings.Contains(string(encoded), `"read_only_capabilities"`) {
		t.Fatalf("VerifyProposalResult json = %s, want read_only_tools and no read_only_capabilities", encoded)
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
	verifier := NewVerifierService(mgr, stubToolInspector{defs: []tools.Definition{{Name: "read_file"}}}, nil)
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

func TestFilterReadOnlyDefinitionsActiveCapabilities(t *testing.T) {
	defs := []tools.Definition{
		{Name: "read_file"},
		{Name: "git_status", RequiredCapabilities: []string{"exec-linux"}},
		{Name: "git_diff", RequiredCapabilities: []string{"exec-linux", "workspace-read"}},
		{Name: "code_mode_run", OptIn: true, Orchestration: true, RequiredCapabilities: []string{"code-interpreter"}},
		{Name: "spawn_child", OptIn: true, Orchestration: true},
		{Name: "write_file", Effectful: true, RequiredCapabilities: []string{"workspace-write"}},
	}
	allowed := []string{"read_file", "git_status", "git_diff", "code_mode_run", "spawn_child", "write_file"}

	cases := []struct {
		name   string
		active []string
		want   []string
	}{
		{name: "nil active caps fails closed for gated tools", active: nil, want: []string{"read_file"}},
		{name: "empty active caps fails closed for gated tools", active: []string{}, want: []string{"read_file"}},
		{name: "partial active caps admits only satisfied tools", active: []string{"exec-linux"}, want: []string{"git_status", "read_file"}},
		{name: "all active caps admits read-only tools without code-interpreter", active: []string{"exec-linux", "workspace-read", "workspace-write"}, want: []string{"git_diff", "git_status", "read_file"}},
		{name: "code-interpreter admits code_mode_run but not other orchestration tools", active: []string{"exec-linux", "workspace-read", "code-interpreter"}, want: []string{"code_mode_run", "git_diff", "git_status", "read_file"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FilterReadOnlyDefinitions(defs, allowed, tc.active)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("FilterReadOnlyDefinitions = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseVerificationVerdictShapesAndSmugglingGuards(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		raw        string
		wantStatus cc.VerdictStatus
		wantReason VerificationFailureReason
	}{
		{
			name:       "bare strict json",
			raw:        `{"verdict":"APPROVED","summary":"verified clean","findings":[]}`,
			wantStatus: cc.VerdictApproved,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "single json fenced block",
			raw:        "```json\n{\"verdict\":\"APPROVED\",\"summary\":\"fenced ok\",\"findings\":[]}\n```",
			wantStatus: cc.VerdictApproved,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "single untyped fenced block with CRLF",
			raw:        "```\r\n{\"verdict\":\"CHANGES_REQUESTED\",\"summary\":\"issue found\",\"findings\":[{\"severity\":\"P1\",\"issue\":\"bug\"}]}\r\n```",
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "clean preamble plus trailing line-anchored bare json",
			raw:        "I inspected the repository and checked all tests.\n\n{\"verdict\":\"APPROVED\",\"summary\":\"all checks pass\",\"findings\":[]}",
			wantStatus: cc.VerdictApproved,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "clean preamble plus trailing multiline pretty json",
			raw:        "I checked the code.\n{\n  \"verdict\": \"APPROVED\",\n  \"summary\": \"clean\",\n  \"findings\": [\n    {\n      \"severity\": \"P2\",\n      \"issue\": \"minor style nit\"\n    }\n  ]\n}",
			wantStatus: cc.VerdictApproved,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "clean preamble with benign non-verdict json plus trailing json",
			raw:        "Observed {\"files\":2} during check.\n{\"verdict\":\"APPROVED\",\"summary\":\"clean\",\"findings\":[]}",
			wantStatus: cc.VerdictApproved,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "clean preamble plus trailing fenced block",
			raw:        "Reviewed diff and tests carefully.\n```json\n{\"verdict\":\"APPROVED\",\"summary\":\"clean\",\"findings\":[]}\n```",
			wantStatus: cc.VerdictApproved,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "approved with P1 finding downgrades without failure reason",
			raw:        `{"verdict":"APPROVED","summary":"mostly ok","findings":[{"severity":"P1","issue":"missing check"}]}`,
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureNone,
		},
		{
			name:       "mid-line embedded json rejected",
			raw:        `Final result: {"verdict":"APPROVED","summary":"smuggled","findings":[]}`,
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureInvalidFormat,
		},
		{
			name:       "mid-line opening fence rejected",
			raw:        "Verdict: ```json\n{\"verdict\":\"APPROVED\",\"summary\":\"smuggled\",\"findings\":[]}\n```",
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureInvalidFormat,
		},
		{
			name:       "preamble containing another fenced block fails closed as ambiguous",
			raw:        "Checked:\n```go\nfunc f() {}\n```\n{\"verdict\":\"APPROVED\",\"summary\":\"ok\",\"findings\":[]}",
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureAmbiguousOutput,
		},
		{
			name:       "preamble containing verdict json object fails closed as ambiguous",
			raw:        "Draft: {\"verdict\":\"CHANGES_REQUESTED\",\"summary\":\"draft\",\"findings\":[]}\n{\"verdict\":\"APPROVED\",\"summary\":\"final\",\"findings\":[]}",
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureAmbiguousOutput,
		},
		{
			name:       "two fenced verdict blocks fail closed as ambiguous",
			raw:        "```json\n{\"verdict\":\"APPROVED\",\"summary\":\"first\",\"findings\":[]}\n```\n```json\n{\"verdict\":\"CHANGES_REQUESTED\",\"summary\":\"second\",\"findings\":[]}\n```",
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureAmbiguousOutput,
		},
		{
			name:       "trailing garbage after bare json",
			raw:        `{"verdict":"APPROVED","summary":"ok","findings":[]} trailing`,
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureTrailingData,
		},
		{
			name:       "trailing garbage after fenced block",
			raw:        "```json\n{\"verdict\":\"APPROVED\",\"summary\":\"ok\",\"findings\":[]}\n```\nextra text",
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureTrailingData,
		},
		{
			name:       "unknown field fails schema validation",
			raw:        `{"verdict":"APPROVED","summary":"ok","findings":[],"extra":true}`,
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureInvalidSchema,
		},
		{
			name:       "oversized raw output fails closed",
			raw:        `{"verdict":"APPROVED","summary":"` + strings.Repeat("x", maxVerdictBytes+1) + `","findings":[]}`,
			wantStatus: cc.VerdictChangesRequested,
			wantReason: VerificationFailureOversized,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict, reason := parseVerificationVerdict(tc.raw, 1, "ver-1", now)
			if verdict.Status != tc.wantStatus || reason != tc.wantReason {
				t.Fatalf("parseVerificationVerdict = (status=%s, reason=%q), want (status=%s, reason=%q)", verdict.Status, reason, tc.wantStatus, tc.wantReason)
			}
		})
	}
}

func TestVerifierBoundedRepairRetryAndObserver(t *testing.T) {
	setup := func(t *testing.T, now time.Time) (*SQLiteStore, *Manager, *fakeLauncher, *recordingVerificationObserver, *VerifierService, string) {
		t.Helper()
		db := openCommandCenterTestDB(t)
		seedTestSession(t.Context(), t, db, "sess-repair")
		store, err := NewSQLiteStore(db)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		launcher := &fakeLauncher{db: db, t: t}
		cfg := Default()
		cfg.Enabled = true
		cfg.MaxVerificationRounds = 3
		mgr, err := NewManager(&ManagerDeps{
			Config:   cfg,
			Store:    store,
			Launcher: launcher,
			Now:      func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		obs := &recordingVerificationObserver{}
		verifier := NewVerifierService(mgr, stubToolInspector{defs: []tools.Definition{{Name: "read_file"}}}, obs)
		snap, err := mgr.StartRun(t.Context(), &StartRunInput{
			SessionID:     "sess-repair",
			ParentTurnID:  "turn-r",
			ParentAgentID: "main",
			Title:         "Repair Run",
		})
		if err != nil {
			t.Fatalf("StartRun: %v", err)
		}
		return store, mgr, launcher, obs, verifier, snap.RunID
	}

	t.Run("repairs gen1 malformed output on gen2 and preserves taint and usage", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
		store, _, launcher, obs, verifier, runID := setup(t, now)
		launcher.onSpawn = func(childID string) {
			launcher.mu.Lock()
			v := launcher.views[childID]
			v.State = "succeeded"
			v.Generation = 1
			v.Tainted = true
			v.TokensUsed = 300
			v.CostMicros = 1200
			v.ResultOutput = "Not valid JSON at all"
			launcher.views[childID] = v
			sub := launcher.sub
			launcher.mu.Unlock()
			if sub != nil {
				sub(childID)
			}
		}
		launcher.onMessage = func(call recordedWorkerMessage) error {
			launcher.mu.Lock()
			launcher.onSubscribe = func() {
				launcher.mu.Lock()
				v := launcher.views[call.childID]
				v.State = "succeeded"
				v.Generation = 2
				v.Tainted = false
				v.TokensUsed = 450
				v.CostMicros = 1900
				v.ResultOutput = `{"verdict":"APPROVED","summary":"repaired clean","findings":[]}`
				launcher.views[call.childID] = v
				sub := launcher.sub
				launcher.onSubscribe = nil
				launcher.mu.Unlock()
				if sub != nil {
					sub(call.childID)
				}
			}
			launcher.mu.Unlock()
			return nil
		}

		res, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
			RunID:              runID,
			SessionID:          "sess-repair",
			OwnerID:            "owner",
			ProposalSummary:    "Fix handler",
			ParentCapabilities: []string{"read_file"},
			Timeout:            30 * time.Second,
		})
		if err != nil {
			t.Fatalf("VerifyProposal: %v", err)
		}
		if res.Verdict.Status != cc.VerdictApproved || !res.RunTainted {
			t.Fatalf("result = %+v, want APPROVED + tainted", res)
		}
		launcher.mu.Lock()
		calls := slices.Clone(launcher.messageCalls)
		launcher.mu.Unlock()
		if len(calls) != 1 {
			t.Fatalf("MessageWorker calls = %d, want 1", len(calls))
		}
		if !calls[0].tainted || len([]rune(calls[0].idempotencyKey)) > 128 || !strings.HasPrefix(calls[0].idempotencyKey, "cc-verify-repair:") {
			t.Fatalf("unexpected repair message call: %+v", calls[0])
		}
		if len(obs.events) != 0 {
			t.Fatalf("observer events on repaired success = %+v, want none", obs.events)
		}
		workers, err := store.ListWorkers(t.Context(), runID)
		if err != nil || len(workers) != 1 {
			t.Fatalf("ListWorkers = (%+v, %v)", workers, err)
		}
		if workers[0].TokensUsed != 450 || workers[0].CostMicros != 1900 || !workers[0].Tainted {
			t.Fatalf("persisted worker = %+v, want tokens=450 cost=1900 tainted=true", workers[0])
		}
	})

	t.Run("retries at most once and notifies observer when gen2 stays invalid", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 11, 5, 0, 0, time.UTC)
		_, _, launcher, obs, verifier, runID := setup(t, now)
		launcher.onSpawn = func(childID string) {
			launcher.mu.Lock()
			v := launcher.views[childID]
			v.State = "succeeded"
			v.Generation = 1
			v.ResultOutput = "plain prose"
			launcher.views[childID] = v
			launcher.mu.Unlock()
		}
		launcher.onMessage = func(call recordedWorkerMessage) error {
			launcher.mu.Lock()
			v := launcher.views[call.childID]
			v.State = "succeeded"
			v.Generation = 2
			v.ResultOutput = `{"verdict":"APPROVED","summary":"ok","findings":[]} trailing`
			launcher.views[call.childID] = v
			launcher.mu.Unlock()
			return nil
		}

		res, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
			RunID:              runID,
			SessionID:          "sess-repair",
			OwnerID:            "owner",
			ProposalSummary:    "Fix handler",
			ParentCapabilities: []string{"read_file"},
			Timeout:            30 * time.Second,
		})
		if err != nil {
			t.Fatalf("VerifyProposal: %v", err)
		}
		if res.Verdict.Status != cc.VerdictChangesRequested {
			t.Fatalf("verdict = %+v, want fail-closed CHANGES_REQUESTED", res.Verdict)
		}
		launcher.mu.Lock()
		msgCount := len(launcher.messageCalls)
		launcher.mu.Unlock()
		if msgCount != 1 {
			t.Fatalf("MessageWorker calls = %d, want 1", msgCount)
		}
		if len(obs.events) != 1 || obs.events[0].ReasonCode != VerificationFailureTrailingData || obs.events[0].RunID != runID || obs.events[0].Round != 1 {
			t.Fatalf("observer events = %+v, want 1 trailing_data event", obs.events)
		}
	})

	t.Run("message error falls back cleanly preserving gen1 taint and usage", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 11, 10, 0, 0, time.UTC)
		store, _, launcher, obs, verifier, runID := setup(t, now)
		launcher.onSpawn = func(childID string) {
			launcher.mu.Lock()
			v := launcher.views[childID]
			v.State = "succeeded"
			v.Generation = 1
			v.Tainted = true
			v.TokensUsed = 777
			v.CostMicros = 3333
			v.ResultOutput = "bad output"
			launcher.views[childID] = v
			launcher.mu.Unlock()
		}
		launcher.onMessage = func(recordedWorkerMessage) error {
			return errors.New("child message rejected")
		}

		res, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
			RunID:              runID,
			SessionID:          "sess-repair",
			OwnerID:            "owner",
			ProposalSummary:    "Fix handler",
			ParentCapabilities: []string{"read_file"},
			Timeout:            30 * time.Second,
		})
		if err != nil {
			t.Fatalf("VerifyProposal should fall back cleanly, got err = %v", err)
		}
		if res.Verdict.Status != cc.VerdictChangesRequested || !res.RunTainted {
			t.Fatalf("result = %+v, want fail-closed tainted", res)
		}
		workers, err := store.ListWorkers(t.Context(), runID)
		if err != nil || len(workers) != 1 || workers[0].TokensUsed != 777 || workers[0].CostMicros != 3333 || !workers[0].Tainted {
			t.Fatalf("persisted worker = %+v, err=%v, want preserved gen1 usage/taint", workers, err)
		}
		if len(obs.events) != 1 || obs.events[0].ReasonCode != VerificationFailureInvalidFormat || !obs.events[0].Tainted {
			t.Fatalf("observer events = %+v, want 1 tainted invalid_format event", obs.events)
		}
	})

	t.Run("gen2 timeout merges gen1 taint and usage monotonically", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 11, 15, 0, 0, time.UTC)
		store, _, launcher, obs, verifier, runID := setup(t, now)
		launcher.onSpawn = func(childID string) {
			launcher.mu.Lock()
			v := launcher.views[childID]
			v.State = "succeeded"
			v.Generation = 1
			v.Tainted = true
			v.TokensUsed = 510
			v.CostMicros = 2500
			v.ResultOutput = "not json"
			launcher.views[childID] = v
			launcher.mu.Unlock()
		}
		ctx, cancel := context.WithCancel(t.Context())
		launcher.onMessage = func(call recordedWorkerMessage) error {
			launcher.mu.Lock()
			v := launcher.views[call.childID]
			v.State = "running"
			v.Generation = 2
			v.Tainted = false
			v.TokensUsed = 620
			v.CostMicros = 2100
			launcher.views[call.childID] = v
			launcher.mu.Unlock()
			cancel()
			return nil
		}

		res, err := verifier.VerifyProposal(ctx, &VerifyProposalInput{
			RunID:              runID,
			SessionID:          "sess-repair",
			OwnerID:            "owner",
			ProposalSummary:    "Fix handler",
			ParentCapabilities: []string{"read_file"},
			Timeout:            30 * time.Second,
		})
		if err != nil {
			t.Fatalf("VerifyProposal: %v", err)
		}
		if res.Verdict.Status != cc.VerdictChangesRequested || !res.RunTainted {
			t.Fatalf("result = %+v, want fail-closed tainted", res)
		}
		workers, err := store.ListWorkers(t.Context(), runID)
		if err != nil || len(workers) != 1 {
			t.Fatalf("ListWorkers = (%+v, %v)", workers, err)
		}
		if workers[0].TokensUsed != 620 || workers[0].CostMicros != 2500 || !workers[0].Tainted {
			t.Fatalf("worker = %+v, want monotonic tokens=620 cost=2500 tainted=true", workers[0])
		}
		if len(obs.events) != 1 || obs.events[0].ReasonCode != VerificationFailureWorkerCancelled {
			t.Fatalf("observer events = %+v, want worker_cancelled", obs.events)
		}
		if obs.ctxErrs[0] != nil {
			t.Fatalf("observer received cancelled ctx: %v", obs.ctxErrs[0])
		}
	})

	t.Run("insufficient remaining budget skips repair retry", func(t *testing.T) {
		now := time.Date(2026, 12, 2, 11, 20, 0, 0, time.UTC)
		_, _, launcher, obs, verifier, runID := setup(t, now)
		launcher.onSpawn = func(childID string) {
			launcher.mu.Lock()
			v := launcher.views[childID]
			v.State = "succeeded"
			v.Generation = 1
			v.ResultOutput = "bad"
			launcher.views[childID] = v
			launcher.mu.Unlock()
		}

		res, err := verifier.VerifyProposal(t.Context(), &VerifyProposalInput{
			RunID:              runID,
			SessionID:          "sess-repair",
			OwnerID:            "owner",
			ProposalSummary:    "Fix handler",
			ParentCapabilities: []string{"read_file"},
			Timeout:            4 * time.Second,
		})
		if err != nil {
			t.Fatalf("VerifyProposal: %v", err)
		}
		if res.Verdict.Status != cc.VerdictChangesRequested {
			t.Fatalf("verdict = %+v, want fail-closed", res.Verdict)
		}
		launcher.mu.Lock()
		msgCount := len(launcher.messageCalls)
		launcher.mu.Unlock()
		if msgCount != 0 {
			t.Fatalf("MessageWorker calls = %d, want 0 when <5s remaining", msgCount)
		}
		if len(obs.events) != 1 || obs.events[0].ReasonCode != VerificationFailureInvalidFormat {
			t.Fatalf("observer events = %+v, want invalid_format", obs.events)
		}
	})
}

type staticCCAgentTools map[string][]string

func (s staticCCAgentTools) EffectiveOwnerTools(agentID string) ([]string, bool) {
	list, ok := s[agentID]
	return list, ok
}

func (s staticCCAgentTools) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	p, ok := s[parentAgentID]
	if !ok {
		return nil, false
	}
	t, ok := s[targetAgentID]
	if !ok {
		return nil, false
	}
	return intersectAllowedWorkerTools(p, t), true
}

func TestSpawnWorkerArgsAndAllowedToolDenial(t *testing.T) {
	if _, err := validateSpawnWorkerArgs(json.RawMessage(`{"run_id":"r1","worker_name":"w1","task":"check","tools":["read_file"]}`)); err != nil {
		t.Fatalf("validateSpawnWorkerArgs(tools) err = %v", err)
	}
	if _, err := validateSpawnWorkerArgs(json.RawMessage(`{"run_id":"r1","worker_name":"w1","task":"check","capabilities":["read_file"]}`)); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("validateSpawnWorkerArgs(capabilities) err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	db := openCommandCenterTestDB(t)
	seedTestSession(t.Context(), t, db, "sess-tools")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	mgr, err := NewManager(&ManagerDeps{
		Config:   Default(),
		Store:    store,
		Launcher: &fakeLauncher{t: t, db: db},
		Now:      func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	snap, err := mgr.StartRun(t.Context(), &StartRunInput{
		SessionID:     "sess-tools",
		ParentTurnID:  "turn-1",
		ParentAgentID: "main",
		Title:         "Tool Vocab",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	prov := NewToolProvider(mgr, nil, staticCCAgentTools{
		"main":     {"read_file", "grep_search", "write_file", SpawnWorkerToolName},
		"reviewer": {"read_file", "grep_search"},
		"empty":    {SpawnWorkerToolName},
	})
	var spawnAdapter toolbroker.Adapter
	for _, reg := range prov.Tools() {
		if reg.Definition.Name == SpawnWorkerToolName {
			spawnAdapter = reg.Adapter
		}
	}
	if spawnAdapter == nil {
		t.Fatal("cc_spawn_worker adapter not found")
	}

	call := func(workerName, agentID string, toolsList []string) error {
		args, mErr := json.Marshal(map[string]any{
			"run_id":      snap.RunID,
			"worker_name": workerName,
			"agent_id":    agentID,
			"task":        "audit",
			"tools":       toolsList,
		})
		if mErr != nil {
			t.Fatalf("marshal: %v", mErr)
		}
		_, err := spawnAdapter(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-" + workerName,
			TurnID:         "turn-1",
			SessionID:      "sess-tools",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
			ToolName:       SpawnWorkerToolName,
			ToolVersion:    tools.Version,
			Arguments:      args,
		}, approval.Constraints{})
		return err
	}

	err = call("w-cap-name", "reviewer", []string{"workspace-read"})
	if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("workspace-read err = %v, want policy_denied", err)
	}
	if !strings.Contains(err.Error(), `"workspace-read"`) || !strings.Contains(err.Error(), "allowed tools: grep_search, read_file") {
		t.Fatalf("workspace-read err = %q, want requested tool and allowed list", err.Error())
	}

	err = call("w-empty", "empty", []string{"read_file"})
	if !fault.HasCode(err, toolbroker.ResultPolicyDenied) || !strings.Contains(err.Error(), "allowed tools: none") {
		t.Fatalf("empty intersection err = %v, want allowed tools: none", err)
	}

	if err := call("w-valid", "reviewer", []string{"read_file"}); err != nil {
		t.Fatalf("valid tools err = %v", err)
	}
}
