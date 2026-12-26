package app

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestAppInboxAll12SourcesDoneAndRewindE2E(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "inbox_e2e.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	ss := turnstore.NewSessionService(db)
	ts := turnstore.NewTurnStore(db)
	cards := durablesqlite.NewApprovalCardStore(db)
	clarStore := durablesqlite.NewClarificationStore(db)

	workDir := filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	sess1 := &turn.Session{
		ID:      "sess-main-1",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  "app",
		Title:   "Refactor notes",
	}
	if err := ss.Create(ctx, sess1); err != nil {
		t.Fatalf("create sess1: %v", err)
	}
	sessOther := &turn.Session{
		ID:      "sess-other-2",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  "app",
		Title:   "Parallel session",
	}
	if err := ss.Create(ctx, sessOther); err != nil {
		t.Fatalf("create sessOther: %v", err)
	}

	chkMgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: filepath.Join(tmpDir, "data"),
		Config:   workspace.DefaultCheckpointConfig(),
		Clock:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}
	if err := ts.AppendEvent(ctx, &turn.Event{
		ID:            "ev-user-1",
		SessionID:     sess1.ID,
		TurnID:        "turn-1",
		Sequence:      1,
		Author:        "user",
		Kind:          turnstore.EventKindMessage,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"content":{"role":"user","parts":[{"text":"hi"}]}}`),
		CreatedAt:     now.Add(-10 * time.Minute),
	}); err != nil {
		t.Fatalf("append event 1: %v", err)
	}
	chk1, err := chkMgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     sess1.ID,
		TurnID:        "turn-1",
		EventSequence: 1,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: workDir,
		Label:         "Before edits",
	})
	if err != nil {
		t.Fatalf("Capture chk1: %v", err)
	}
	if _, err := chkMgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     sessOther.ID,
		TurnID:        "turn-other",
		EventSequence: 1,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: workDir,
		Label:         "Other session checkpoint",
	}); err != nil {
		t.Fatalf("Capture other chk: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatalf("edit notes.txt: %v", err)
	}

	dig := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	nowTS := now.UTC().Format(time.RFC3339Nano)
	for _, rk := range []string{"rk-1", "rk-p", "rk-done", "rk-c1"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`, rk, nowTS, nowTS); err != nil {
			t.Fatalf("seed durable_run %s: %v", rk, err)
		}
	}
	fullPermArgs := "path: config.yaml\ncontent: very long args"
	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:                "tok-perm-open",
		ApprovalID:             "appr-perm-open",
		Kind:                   durable.ApprovalKindTurn,
		RiskClass:              durable.ApprovalRiskChange,
		Channel:                durable.ApprovalChannelApp,
		RunKey:                 "rk-1",
		SignalName:             "sig-1",
		SessionID:              sess1.ID,
		TurnID:                 "turn-open",
		ToolName:               "files.write",
		ArgumentsDigest:        dig,
		Requester:              principal.OwnerID,
		RequesterClass:         string(principal.ClassTrusted),
		StandingAllowed:        true,
		StandingTTL:            7 * 24 * time.Hour,
		State:                  durable.ApprovalCardStatePending,
		CardText:               "Allow writing config?",
		AskJSON:                `{"title":"Allow writing config?","detail":"path: config.yaml","detail_truncated":true}`,
		FullArgumentsText:      &fullPermArgs,
		ReviewerAssessmentJSON: `{"signal":"caution","summary":"Writes outside project folder","matched_rule_ids":["rule-1"]}`,
		CreatedAt:              now.Add(-9 * time.Minute),
		ExpiresAt:              now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard perm: %v", err)
	}
	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:            "tok-dev-open",
		ApprovalID:         "appr-dev-open",
		Kind:               durable.ApprovalKindPairing,
		RiskClass:          durable.ApprovalRiskTrustGrant,
		Channel:            durable.ApprovalChannelApp,
		ToolName:           "device.pair",
		ArgumentsDigest:    dig,
		Requester:          principal.OwnerID,
		RequesterClass:     string(principal.ClassOwner),
		State:              durable.ApprovalCardStatePending,
		PairingPayloadJSON: `{"device_id":"dev-new","device_name":"iPad Air","device_class":"interactive","abilities":["chat"]}`,
		CreatedAt:          now.Add(-8 * time.Minute),
		ExpiresAt:          now.Add(20 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard device: %v", err)
	}
	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:             "tok-purch-open",
		ApprovalID:          "appr-purch-open",
		Kind:                durable.ApprovalKindPurchase,
		RiskClass:           durable.ApprovalRiskDestructive,
		Channel:             durable.ApprovalChannelApp,
		RunKey:              "rk-p",
		SignalName:          "sig-p",
		SessionID:           sess1.ID,
		TurnID:              "turn-p",
		ToolName:            "purchases.pay",
		ArgumentsDigest:     dig,
		Requester:           principal.OwnerID,
		RequesterClass:      string(principal.ClassOwner),
		State:               durable.ApprovalCardStatePending,
		PurchasePayloadJSON: `{"merchant":"Bookshop","amount":"19.00","currency":"USD","summary":"Buy handbook"}`,
		CreatedAt:           now.Add(-7 * time.Minute),
		ExpiresAt:           now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard purchase: %v", err)
	}
	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:         "tok-si-dup",
		ApprovalID:      "appr-si-dup",
		Kind:            durable.ApprovalKindSelfImprove,
		RiskClass:       durable.ApprovalRiskTrustGrant,
		Channel:         durable.ApprovalChannelApp,
		ToolName:        "improve.decide",
		ArgumentsDigest: dig,
		Requester:       principal.OwnerID,
		RequesterClass:  string(principal.ClassOwner),
		State:           durable.ApprovalCardStatePending,
		CardText:        "Self improve duplicate card",
		CreatedAt:       now.Add(-6 * time.Minute),
		ExpiresAt:       now.Add(30 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard self_improve: %v", err)
	}
	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:             "tok-perm-done",
		ApprovalID:          "appr-perm-done",
		Kind:                durable.ApprovalKindTurn,
		RiskClass:           durable.ApprovalRiskChange,
		Channel:             durable.ApprovalChannelApp,
		RunKey:              "rk-done",
		SignalName:          "sig-done",
		SessionID:           sess1.ID,
		TurnID:              "turn-1",
		ToolName:            "files.write",
		ArgumentsDigest:     dig,
		Requester:           principal.OwnerID,
		RequesterClass:      string(principal.ClassOwner),
		State:               durable.ApprovalCardStateResolved,
		Decision:            durable.ApprovalDecisionApproved,
		ResolvedBy:          principal.OwnerID,
		ResolvedDeviceLabel: "MacBook Pro",
		CardText:            "Updated notes.txt",
		CreatedAt:           now.Add(-15 * time.Minute),
		ExpiresAt:           now.Add(15 * time.Minute),
		ResolvedAt:          now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard done: %v", err)
	}

	pairings, err := principal.NewPairingStore(db, ts)
	if err != nil {
		t.Fatalf("NewPairingStore: %v", err)
	}
	if _, err := pairings.Issue(ctx, &principal.PairingIssue{
		CodeSHA256:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		PrincipalID:   "guest-discord-42",
		Account:       "discord:alex",
		Now:           now.Add(-5 * time.Minute),
		TTL:           time.Hour,
		Cooldown:      time.Second,
		MaxPerAccount: 5,
	}); err != nil {
		t.Fatalf("Issue pairing: %v", err)
	}

	if err := clarStore.Create(ctx, &durable.PendingClarification{
		TokenID:         "clar-turn-1",
		ClarificationID: "cid-1",
		RunKey:          "rk-c1",
		SignalName:      "sig-c1",
		SessionID:       sess1.ID,
		TurnID:          "turn-c1",
		PersonaID:       "main",
		Channel:         durable.ClarificationChannelApp,
		QuestionsJSON:   `[{"id":"q1","prompt":"Pick format","options":[{"label":"Markdown"}]}]`,
		State:           durable.ClarificationStatePending,
		CreatedAt:       now.Add(-4 * time.Minute),
		ExpiresAt:       now.Add(20 * time.Minute),
	}); err != nil {
		t.Fatalf("Create clarification: %v", err)
	}

	visitorSess := &turn.Session{
		ID:      "visitor-sess-1",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  "telegram",
		Title:   "Visitor inquiry",
	}
	if err := ss.Create(ctx, visitorSess); err != nil {
		t.Fatalf("create visitor session: %v", err)
	}
	handoffs, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("handoff store: %v", err)
	}
	if err := handoffs.Open(ctx, &handoff.Handoff{
		SessionID:   visitorSess.ID,
		PrincipalID: "guest-1",
		Channel:     "telegram",
		Reason:      "Needs human reply",
		OpenedAt:    now.Add(-3 * time.Minute),
	}); err != nil {
		t.Fatalf("handoff Open: %v", err)
	}

	staffStore, err := staff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("staff store: %v", err)
	}
	if err := staffStore.CreateGroup(ctx, &staff.GroupRecord{
		ID:             "grp-paused-1",
		SessionID:      sess1.ID,
		ParentAgentID:  "main",
		ParentOrigin:   "app",
		IdempotencyKey: "idem-grp-1",
		RequestDigest:  dig,
		Title:          "Research team",
		State:          staff.GroupStatePausedLimit,
		Round:          1,
		CheckState:     staff.CheckStateNone,
		MaxCostMicros:  5_000_000,
		DeadlineAt:     now.Add(time.Hour),
		CreatedAt:      now.Add(-4 * time.Minute),
		UpdatedAt:      now.Add(-3 * time.Minute),
		PausedAt:       now.Add(-3 * time.Minute),
	}, nil); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	wfStore, err := workflow.NewStore(db, ts)
	if err != nil {
		t.Fatalf("workflow store: %v", err)
	}
	if err := wfStore.CreateProposal(ctx, &workflow.Proposal{
		ID:          "wf-prop-1",
		SessionID:   sess1.ID,
		AgentID:     "main",
		PrincipalID: principal.OwnerID,
		Spec:        &workflow.Spec{ID: "wf-gen", Name: "Daily triage", Goal: "Summarize emails", Version: 1, Source: workflow.SourceGenerated, Steps: []workflow.StepSpec{{ID: "s1", Executor: workflow.ExecutorSpec{Kind: workflow.KindAgent, Prompt: "go"}}}},
		PlanText:    "Run every morning",
		Digest:      dig,
		Status:      workflow.ProposalProposed,
		CreatedAt:   now.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}

	goalsStore, err := goals.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("goals store: %v", err)
	}
	if err := goalsStore.CreateGoal(ctx, &goals.Goal{
		ID:              "goal-1",
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		Title:           "Ship Q4 report",
		Intent:          "Compile slides",
		BudgetMicros:    1_000_000,
		Status:          goals.StatusPendingApproval,
		OriginSessionID: sess1.ID,
		CreatedAt:       now.Add(-2 * time.Minute),
		UpdatedAt:       now.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}

	improveStore, err := selfimprove.NewSQLiteStore(db, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("selfimprove store: %v", err)
	}
	if _, err := improveStore.CreateProposal(ctx, &selfimprove.Proposal{
		ID:                    "si-prop-1",
		Kind:                  selfimprove.KindSkillCreate,
		Zone:                  selfimprove.ZoneSkills,
		Status:                selfimprove.StatusAwaitingApproval,
		Origin:                selfimprove.OriginScheduled,
		TargetKey:             "skill:git-helper",
		IdeaFingerprint:       dig,
		Title:                 "Add git helper skill",
		Rationale:             "Repeated git queries",
		ArtifactJSON:          json.RawMessage(`{"name":"git-helper"}`),
		ArtifactDigest:        dig,
		RequiresOwnerApproval: true,
		ApprovalTokenID:       "tok-si-dup",
		CreatedAt:             now.Add(-2 * time.Minute),
		UpdatedAt:             now.Add(-2 * time.Minute),
	}, principal.OwnerID, "app", "proposed"); err != nil {
		t.Fatalf("CreateProposal selfimprove: %v", err)
	}

	journal, err := effect.NewJournal(db, effect.Options{Turns: ts, Clock: inboxClockAdapter{fn: func() time.Time { return now }}})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effOld, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:      sess1.ID,
		TurnID:         "turn-eff-old",
		EventSequence:  2,
		ToolCallID:     "tc-eff-old",
		IdempotencyKey: "idem-eff-old",
		Provider:       "github",
		Operation:      "issue.create",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Prepare old effect: %v", err)
	}
	effOldStarted, err := journal.Start(ctx, effOld.ID)
	if err != nil {
		t.Fatalf("Start old effect: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, effOldStarted.ID, effOldStarted.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown old effect: %v", err)
	}
	oldTS := now.Add(-3 * time.Minute).UTC().Format(time.RFC3339Nano)
	_, _ = db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, oldTS, oldTS, effOld.ID)

	effFresh, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:      sess1.ID,
		TurnID:         "turn-eff-fresh",
		EventSequence:  3,
		ToolCallID:     "tc-eff-fresh",
		IdempotencyKey: "idem-eff-fresh",
		Provider:       "github",
		Operation:      "issue.comment",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Prepare fresh effect: %v", err)
	}
	effFreshStarted, err := journal.Start(ctx, effFresh.ID)
	if err != nil {
		t.Fatalf("Start fresh effect: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, effFreshStarted.ID, effFreshStarted.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown fresh effect: %v", err)
	}
	freshTS := now.Add(-30 * time.Second).UTC().Format(time.RFC3339Nano)
	_, _ = db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, freshTS, freshTS, effFresh.ID)

	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule store: %v", err)
	}
	if err := schedStore.InsertJob(ctx, &schedule.Job{
		ID:                "job-fail-3",
		Name:              "Nightly backup",
		CronExpression:    "0 2 * * *",
		Timezone:          "UTC",
		Prompt:            "Backup repo",
		Context:           "full",
		OriginChannel:     "app",
		OriginDestination: principal.OwnerID,
		OverlapPolicy:     schedule.OverlapSkip,
		State:             schedule.JobActive,
		Version:           1,
		CreatedAt:         now.Add(-5 * time.Hour),
		UpdatedAt:         now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("InsertJob: %v", err)
	}
	for i := range 3 {
		schedAt := now.Add(-time.Duration(3-i) * time.Hour)
		if err := schedStore.RecordFire(ctx, &schedule.Occurrence{
			ID:              "occ-fail-" + string(rune('a'+i)),
			JobID:           "job-fail-3",
			JobVersion:      1,
			ScheduledForUTC: schedAt,
			State:           schedule.OccurrenceFailed,
			SafeErrorCode:   "timeout",
			CreatedAt:       schedAt,
			UpdatedAt:       schedAt,
		}); err != nil {
			t.Fatalf("RecordFire: %v", err)
		}
	}

	standingGrants := principal.NewStandingGrantStore(db)
	if _, err := standingGrants.Grant(ctx, &principal.StandingGrant{
		ID:          "sg-1",
		PrincipalID: "discord:alex",
		AgentID:     "main",
		ToolName:    "files.read",
		GrantedBy:   principal.OwnerID,
		GrantedAt:   now.Add(-time.Hour),
		ExpiresAt:   now.Add(6 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("Grant standing: %v", err)
	}
	foreignSess := &turn.Session{
		ID:      "sess-foreign-1",
		OwnerID: "foreign-user",
		AgentID: "main",
		Origin:  "discord",
		Title:   "Foreign chat",
	}
	if err := ss.Create(ctx, foreignSess); err != nil {
		t.Fatalf("create foreignSess: %v", err)
	}
	effForeign, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:      foreignSess.ID,
		TurnID:         "turn-eff-foreign",
		EventSequence:  1,
		ToolCallID:     "tc-eff-foreign",
		IdempotencyKey: "idem-eff-foreign",
		Provider:       "email",
		Operation:      "send",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Prepare foreign effect: %v", err)
	}
	effForeignStarted, err := journal.Start(ctx, effForeign.ID)
	if err != nil {
		t.Fatalf("Start foreign effect: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, effForeignStarted.ID, effForeignStarted.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown foreign effect: %v", err)
	}
	_, _ = db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, oldTS, oldTS, effForeign.ID)
	allowStore := shellexec.NewAllowStore(db)
	if _, _, err := allowStore.Add(ctx, "git status", principal.OwnerID, now); err != nil {
		t.Fatalf("Add allow rule: %v", err)
	}
	revStore, err := reviewer.NewStore(db)
	if err != nil {
		t.Fatalf("reviewer store: %v", err)
	}
	if err := revStore.InsertDecision(ctx, &reviewer.DecisionRecord{
		ID:              "rev-dec-1",
		SessionID:       sess1.ID,
		TurnID:          "turn-1",
		ToolCallID:      "tc-rev-1",
		IdempotencyKey:  "idem-rev-1",
		ToolName:        "files.read",
		ToolVersion:     "v1",
		OperationClass:  "read",
		TrustTier:       "L0",
		RequestDigest:   dig,
		ArgumentsDigest: dig,
		Verdict:         "approve",
		Reason:          "safe read",
		CreatedAt:       now.Add(-10 * time.Minute),
	}); err != nil {
		t.Fatalf("InsertDecision: %v", err)
	}

	inboxSvc, inboxEffects, cleanup, err := buildAppInbox(&inboxWiringDeps{
		db:          db,
		checkpoints: chkMgr,
		clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("buildAppInbox: %v", err)
	}
	t.Cleanup(cleanup)

	turnOps := turnops.NewOperations(&turnops.OperationDeps{
		DB:          db,
		Checkpoints: chkMgr,
		Clock:       durable.RealClock(),
	})
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{turnops.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return turnOps.Bindings() },
	})
	chatOps, err := operation.NewChat(&operation.ChatDeps{Registry: opRig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}

	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, ApprovalCards: cards})
	p256Priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p256DER, _ := x509.MarshalPKIXPublicKey(&p256Priv.PublicKey)
	dev, tok, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Mac Studio",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(p256DER),
		Capabilities: []string{appdevice.CapabilityApprovals, appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:       &cfg,
		Store:        devStore,
		Sessions:     &appSessionStoreAdapter{db: db, ss: ss, ts: ts},
		Operations:   chatOps,
		Inbox:        inboxSvc,
		InboxEffects: inboxEffects,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	t.Cleanup(h.Close)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/inbox status = %d body=%s", rec.Code, rec.Body.String())
	}
	var list appchannel.InboxListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode inbox: %v", err)
	}
	if list.Needs != 12 {
		t.Fatalf("needs = %d, want 12 (all 12 sources deduplicated, excluding fresh and foreign unsure)", list.Needs)
	}
	wantGroups := map[string]string{
		inbox.KindPermission:   inbox.GroupWaits,
		inbox.KindDevice:       inbox.GroupWaits,
		inbox.KindGuestPairing: inbox.GroupWaits,
		inbox.KindPurchase:     inbox.GroupWaits,
		inbox.KindQuestion:     inbox.GroupWaits,
		inbox.KindVisitor:      inbox.GroupWaits,
		inbox.KindTeamLimit:    inbox.GroupWaits,
		inbox.KindWorkflow:     inbox.GroupDecide,
		inbox.KindGoal:         inbox.GroupDecide,
		inbox.KindImprovement:  inbox.GroupDecide,
		inbox.KindUnsure:       inbox.GroupDecide,
		inbox.KindAutomation:   inbox.GroupProblem,
	}
	seenKinds := map[string]int{}
	for i := range list.Items {
		it := &list.Items[i]
		seenKinds[it.Kind]++
		if wantG, ok := wantGroups[it.Kind]; ok && it.Group != wantG {
			t.Fatalf("item %s group = %q, want %q", it.Kind, it.Group, wantG)
		}
		if it.Kind == inbox.KindUnsure && (it.ID == effFresh.ID || it.ID == effForeign.ID) {
			t.Fatalf("fresh <2m or foreign unknown effect %s should not appear in inbox", it.ID)
		}
		if it.Kind == inbox.KindUnsure && bytes.Contains([]byte(it.Title), []byte("github.issue.create")) {
			t.Fatalf("unsure title leaked raw provider/operation: %q", it.Title)
		}
		if it.Kind == inbox.KindPermission {
			if !it.FullViewRequired {
				t.Fatalf("expected FullViewRequired=true on tok-perm-open")
			}
			if it.Reviewer == nil || it.Reviewer.Signal != "caution" || it.Reviewer.Summary != "Writes outside project folder" || !it.Reviewer.Flagged {
				t.Fatalf("unexpected reviewer summary: %+v", it.Reviewer)
			}
		}
	}
	for _, wantKind := range []string{
		inbox.KindPermission, inbox.KindDevice, inbox.KindGuestPairing, inbox.KindPurchase,
		inbox.KindQuestion, inbox.KindVisitor, inbox.KindTeamLimit, inbox.KindWorkflow,
		inbox.KindGoal, inbox.KindImprovement, inbox.KindUnsure, inbox.KindAutomation,
	} {
		if seenKinds[wantKind] != 1 {
			t.Fatalf("kind %s count = %d, want 1", wantKind, seenKinds[wantKind])
		}
	}

	doneReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox?view=done", http.NoBody)
	doneReq.Header.Set("Authorization", "Bearer "+tok)
	doneRec := httptest.NewRecorder()
	h.ServeHTTP(doneRec, doneReq)
	if doneRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/inbox?view=done status = %d", doneRec.Code)
	}
	var done appchannel.InboxListResponse
	if err := json.Unmarshal(doneRec.Body.Bytes(), &done); err != nil {
		t.Fatalf("decode done: %v", err)
	}
	if done.DoneSummary == nil || len(done.DoneSummary.StandingRules) != 2 || done.DoneSummary.ReviewerDecisions30d != 1 {
		t.Fatalf("unexpected done_summary: %+v", done.DoneSummary)
	}
	foundTrustedGrant := false
	for _, r := range done.DoneSummary.StandingRules {
		if r.ID == "sg-1" {
			foundTrustedGrant = true
			if bytes.Contains([]byte(r.Label), []byte("files.read")) {
				t.Fatalf("standing rule label leaked raw tool_name: %q", r.Label)
			}
		}
	}
	if !foundTrustedGrant {
		t.Fatalf("expected ClassTrusted standing grant sg-1 in done summary: %+v", done.DoneSummary.StandingRules)
	}
	if len(done.Items) != 1 || done.Items[0].Rewind == nil || done.Items[0].Rewind.CheckpointID != chk1.ID {
		t.Fatalf("done item rewind = %+v, want %s", done.Items, chk1.ID)
	}

	prevReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind/preview", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id": sess1.ID,
		"input":      map[string]any{"session": sess1.ID, "target": chk1.ID, "mode": "both"},
	})))
	prevReq.Header.Set("Authorization", "Bearer "+tok)
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("rewind preview status = %d body=%s", prevRec.Code, prevRec.Body.String())
	}
	var prev struct {
		RequestDigest   string `json:"request_digest"`
		PreviewDigest   string `json:"preview_digest"`
		UnlockChallenge struct {
			Nonce string `json:"nonce"`
		} `json:"unlock_challenge"`
	}
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}

	signOp := func(reqDig, prevDig, nonce string) string {
		m, err := appdevice.BuildOperationUnlockMessage("sessions.rewind", dev.ID, reqDig, prevDig, nonce)
		if err != nil {
			t.Fatalf("BuildOperationUnlockMessage: %v", err)
		}
		h := sha256.Sum256(m)
		sig, err := ecdsa.SignASN1(rand.Reader, p256Priv, h[:])
		if err != nil {
			t.Fatalf("SignASN1: %v", err)
		}
		return base64.StdEncoding.EncodeToString(sig)
	}

	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("v3-changed-during-preview\n"), 0o600); err != nil {
		t.Fatalf("mutate notes.txt: %v", err)
	}
	staleReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id":     sess1.ID,
		"input":          map[string]any{"session": sess1.ID, "target": chk1.ID, "mode": "both"},
		"preview_digest": prev.PreviewDigest,
		"unlock_proof": map[string]any{
			"nonce":         prev.UnlockChallenge.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": signOp(prev.RequestDigest, prev.PreviewDigest, prev.UnlockChallenge.Nonce),
		},
	})))
	staleReq.Header.Set("Authorization", "Bearer "+tok)
	staleRec := httptest.NewRecorder()
	h.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale rewind status = %d body=%s, want 409", staleRec.Code, staleRec.Body.String())
	}
	var staleResp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Preview struct {
			RequestDigest   string `json:"request_digest"`
			PreviewDigest   string `json:"preview_digest"`
			UnlockChallenge struct {
				Nonce string `json:"nonce"`
			} `json:"unlock_challenge"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(staleRec.Body.Bytes(), &staleResp); err != nil || staleResp.Error.Code != "preview_stale" {
		t.Fatalf("unexpected stale response: %s", staleRec.Body.String())
	}

	if err := ts.AppendEvent(ctx, &turn.Event{
		ID:            "ev-other-1",
		SessionID:     sessOther.ID,
		TurnID:        "turn-other",
		Sequence:      1,
		Author:        "user",
		Kind:          turnstore.EventKindMessage,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"content":{"role":"user","parts":[{"text":"hi"}]}}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("append event on other session: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_session_turn (turn_id, session_id, sequence, grant_sequence, state, descriptor_json, deadline, created_at, updated_at)
		 VALUES ('turn-busy-other', ?, 1, 1, 'active', '{}', ?, ?, ?)`,
		sessOther.ID, now.Add(time.Hour).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("insert active turn on other session: %v", err)
	}

	conflictReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id":     sess1.ID,
		"input":          map[string]any{"session": sess1.ID, "target": chk1.ID, "mode": "both"},
		"preview_digest": staleResp.Preview.PreviewDigest,
		"unlock_proof": map[string]any{
			"nonce":         staleResp.Preview.UnlockChallenge.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": signOp(staleResp.Preview.RequestDigest, staleResp.Preview.PreviewDigest, staleResp.Preview.UnlockChallenge.Nonce),
		},
	})))
	conflictReq.Header.Set("Authorization", "Bearer "+tok)
	conflictRec := httptest.NewRecorder()
	h.ServeHTTP(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("conflict rewind status = %d body=%s, want 409", conflictRec.Code, conflictRec.Body.String())
	}
	if !bytes.Contains(conflictRec.Body.Bytes(), []byte(`"rewind_conflict"`)) {
		t.Fatalf("expected rewind_conflict body, got %s", conflictRec.Body.String())
	}

	_, _ = db.ExecContext(ctx, `DELETE FROM durable_session_turn WHERE turn_id = 'turn-busy-other'`)

	prev2Req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind/preview", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id": sess1.ID,
		"input":      map[string]any{"session": sess1.ID, "target": chk1.ID, "mode": "both"},
	})))
	prev2Req.Header.Set("Authorization", "Bearer "+tok)
	prev2Rec := httptest.NewRecorder()
	h.ServeHTTP(prev2Rec, prev2Req)
	if prev2Rec.Code != http.StatusOK {
		t.Fatalf("preview2 status = %d", prev2Rec.Code)
	}
	_ = json.Unmarshal(prev2Rec.Body.Bytes(), &prev)

	rwReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id":     sess1.ID,
		"input":          map[string]any{"session": sess1.ID, "target": chk1.ID, "mode": "both"},
		"preview_digest": prev.PreviewDigest,
		"unlock_proof": map[string]any{
			"nonce":         prev.UnlockChallenge.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": signOp(prev.RequestDigest, prev.PreviewDigest, prev.UnlockChallenge.Nonce),
		},
	})))
	rwReq.Header.Set("Authorization", "Bearer "+tok)
	rwRec := httptest.NewRecorder()
	h.ServeHTTP(rwRec, rwReq)
	if rwRec.Code != http.StatusOK {
		t.Fatalf("rewind execute status = %d body=%s", rwRec.Code, rwRec.Body.String())
	}
	var rwExec struct {
		Data turnops.RewindResult `json:"data"`
	}
	if err := json.Unmarshal(rwRec.Body.Bytes(), &rwExec); err != nil || rwExec.Data.SafetyCheckpointID == "" {
		t.Fatalf("unexpected rewind result: %s", rwRec.Body.String())
	}
	gotBytes, err := os.ReadFile(filepath.Join(workDir, "notes.txt"))
	if err != nil || string(gotBytes) != "v1\n" {
		t.Fatalf("after rewind notes.txt = %q, want v1", string(gotBytes))
	}

	undoPrevReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind/preview", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id": sess1.ID,
		"input":      map[string]any{"session": sess1.ID, "target": rwExec.Data.SafetyCheckpointID, "mode": "workspace"},
	})))
	undoPrevReq.Header.Set("Authorization", "Bearer "+tok)
	undoPrevRec := httptest.NewRecorder()
	h.ServeHTTP(undoPrevRec, undoPrevReq)
	if undoPrevRec.Code != http.StatusOK {
		t.Fatalf("undo preview status = %d body=%s", undoPrevRec.Code, undoPrevRec.Body.String())
	}
	_ = json.Unmarshal(undoPrevRec.Body.Bytes(), &prev)

	undoReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/operations/sessions.rewind", bytes.NewReader(mustJSONMap(t, map[string]any{
		"session_id":     sess1.ID,
		"input":          map[string]any{"session": sess1.ID, "target": rwExec.Data.SafetyCheckpointID, "mode": "workspace"},
		"preview_digest": prev.PreviewDigest,
		"unlock_proof": map[string]any{
			"nonce":         prev.UnlockChallenge.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": signOp(prev.RequestDigest, prev.PreviewDigest, prev.UnlockChallenge.Nonce),
		},
	})))
	undoReq.Header.Set("Authorization", "Bearer "+tok)
	undoRec := httptest.NewRecorder()
	h.ServeHTTP(undoRec, undoReq)
	if undoRec.Code != http.StatusOK {
		t.Fatalf("undo execute status = %d body=%s", undoRec.Code, undoRec.Body.String())
	}
	restoredBytes, err := os.ReadFile(filepath.Join(workDir, "notes.txt"))
	if err != nil || string(restoredBytes) != "v3-changed-during-preview\n" {
		t.Fatalf("after undo notes.txt = %q, want v3-changed-during-preview", string(restoredBytes))
	}
	_ = slices.Contains([]string{""}, "")
}

func mustJSONMap(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	return b
}
