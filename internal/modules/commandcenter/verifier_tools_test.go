package commandcenter

import (
	"slices"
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
	}
	filtered := FilterReadOnlyDefinitions(defs, nil)
	want := []string{"kb_search", "list_dir", "read_file"}
	if !slices.Equal(filtered, want) {
		t.Fatalf("FilterReadOnlyDefinitions = %v, want %v", filtered, want)
	}

	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	badVerdict := ParseVerificationVerdict("not json", 1, "v-1", now)
	if badVerdict.Status != cc.VerdictChangesRequested || len(badVerdict.Findings) != 1 || badVerdict.Findings[0].Severity != cc.SeverityP0 {
		t.Fatalf("malformed verdict = %+v, want fail-closed CHANGES_REQUESTED P0", badVerdict)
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
	go func() {
		for {
			launcher.mu.Lock()
			v, ok := launcher.views["ch-verifier-r1"]
			if ok && v.State == "running" {
				v.State = "succeeded"
				v.ResultOutput = `{"verdict":"APPROVED","summary":"all checks pass","findings":[]}`
				v.TokensUsed = 120
				launcher.views["ch-verifier-r1"] = v
				sub := launcher.sub
				launcher.mu.Unlock()
				if sub != nil {
					sub("ch-verifier-r1")
				}
				return
			}
			launcher.mu.Unlock()
		}
	}()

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
