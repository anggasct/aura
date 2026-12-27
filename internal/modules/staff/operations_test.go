package staff

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openStaffOperationsTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		effect.Schema(),
		operation.Schema(),
		testChildRunSchema(),
		Schema(),
	)
}

func TestOperationsCatalogAndHandlers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffOperationsTestDB(t)
	now := time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)

	backend := newFakeBackend(db, t)
	signals := &fakeSignalSender{}
	admitter := &fakeWakeupAdmitter{}
	cfg := Default()
	cfg.Enabled = true

	mod, err := New(&ModuleDeps{
		DB:            db,
		Config:        cfg,
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Signals:       signals,
		Admitter:      admitter,
		ToolInspector: newFakeToolInspector(),
		Logger:        slog.New(slog.DiscardHandler),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("staff.New: %v", err)
	}

	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{Effects: effectsExec})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider(mod): %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{Catalog()}, mod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effectsExec,
		Tools:   broker,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(reg); err != nil {
		t.Fatalf("RegisterProvider(reg): %v", err)
	}

	answerDesc, ok := reg.Descriptor(operationAnswer)
	if !ok || answerDesc.Sink || !answerDesc.OwnerNotice || answerDesc.Commit != operation.CommitTransactional {
		t.Fatalf("staff.answer descriptor mismatch: %+v", answerDesc)
	}
	listDesc, ok := reg.Descriptor(operationList)
	if !ok || listDesc.UntrustedOutput {
		t.Fatalf("staff.list descriptor must have UntrustedOutput=false: %+v", listDesc)
	}
	delegateDesc, ok := reg.Descriptor(operationDelegate)
	if !ok || delegateDesc.Commit != operation.CommitExternalIdempotent || !delegateDesc.Sink || !delegateDesc.UntrustedOutput {
		t.Fatalf("staff.delegate descriptor mismatch: %+v", delegateDesc)
	}

	nowText := now.UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES ('sess-owner', 'local-owner', 'main', ?, ?)`,
		nowText, nowText,
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	var seq uint64
	execTool := func(reqID, toolName, idemp string, tainted bool, args string) (toolbroker.ToolResult, error) {
		seq++
		return broker.Execute(ctx, &toolbroker.ToolRequest{
			RequestID:           reqID,
			TurnID:              "turn-1",
			SessionID:           "sess-owner",
			PrincipalID:         principal.OwnerID,
			PrincipalClass:      principal.ClassOwner,
			AgentID:             "main",
			ToolName:            toolName,
			ToolVersion:         tools.Version,
			Arguments:           json.RawMessage(args),
			Trust:               approval.TrustOwnerInput,
			IdempotencyKey:      idemp,
			EventSequence:       seq,
			EventInvocation:     "inv-1",
			EventBranch:         "main",
			EventAuthor:         "main",
			Origin:              turn.OriginTerminal,
			Tainted:             tainted,
			ContentTaintTracked: true,
		})
	}

	specRes, err := execTool("req-spec", "aura_staff_specialists", "k-spec", false, `{}`)
	if err != nil {
		t.Fatalf("aura_staff_specialists: %v", err)
	}
	var specPayload struct {
		Rows []SpecialistInfo `json:"rows"`
	}
	if err := json.Unmarshal(specRes.Output, &specPayload); err != nil || len(specPayload.Rows) != 2 {
		t.Fatalf("aura_staff_specialists output = %s, err = %v", string(specRes.Output), err)
	}

	if _, err := execTool("req-both", "aura_staff_delegate", "k-both", false, `{"task":"x","tasks":[{"task":"y"}]}`); err == nil {
		t.Fatal("expected mutual exclusivity error when both task and tasks are provided")
	}
	if _, err := execTool("req-unknown", "aura_staff_delegate", "k-unknown", false, `{"tasks":[{"task":"y","bogus":true}]}`); err == nil {
		t.Fatal("expected unknown field error in tasks JSON")
	}

	delRes, err := execTool("req-del", "aura_staff_delegate", "k-bg", false, `{"tasks":[{"agent_id":"researcher","task":"Task 1"},{"agent_id":"coder","task":"Task 2"}],"background":true}`)
	if err != nil {
		t.Fatalf("aura_staff_delegate: %v", err)
	}
	if !delRes.Untrusted {
		t.Fatal("aura_staff_delegate output must be marked untrusted")
	}
	var delOut DelegateResponse
	if err := json.Unmarshal(delRes.Output, &delOut); err != nil || len(delOut.Delegations) != 2 {
		t.Fatalf("aura_staff_delegate output = %s, err = %v", string(delRes.Output), err)
	}
	firstChildID := delOut.Delegations[0].ChildID

	if err := mod.Store().Open(ctx, &ClarificationRecord{
		TokenID:           "sc_op_1",
		ClarificationID:   "run:" + firstChildID + ":sig-1",
		RunKey:            "child:" + firstChildID,
		SignalName:        "sig-1",
		ChildID:           firstChildID,
		ChildSessionID:    "child:" + firstChildID,
		SpecialistAgentID: "researcher",
		ParentSessionID:   "sess-owner",
		ParentTurnID:      "turn-1",
		ParentAgentID:     "main",
		Question:          "Need clarification?",
		CreatedAt:         now,
		ExpiresAt:         now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("Open clarification: %v", err)
	}

	listRes, err := execTool("req-list", "aura_staff_list", "k-list", false, `{}`)
	if err != nil {
		t.Fatalf("aura_staff_list: %v", err)
	}
	if listRes.Untrusted {
		t.Fatal("aura_staff_list must NOT mark clean turns untrusted")
	}
	var listOut GroupListResponse
	if err := json.Unmarshal(listRes.Output, &listOut); err != nil || listOut.SchemaVersion != SnapshotSchemaVersion || len(listOut.Rows) != 1 {
		t.Fatalf("aura_staff_list output = %s, err = %v", string(listRes.Output), err)
	}
	if listOut.Rows[0].GroupID != delOut.GroupID || !listOut.Rows[0].NeedsYou || listOut.Rows[0].Total != 2 {
		t.Fatalf("expected group row with needs_you=true total=2: %+v", listOut.Rows[0])
	}

	ansRes, err := execTool("req-ans", "aura_staff_answer", "k-ans-1", true, `{"token_id":"sc_op_1","answer":"Proceed with option A"}`)
	if err != nil {
		t.Fatalf("aura_staff_answer on tainted turn must succeed without approval prompt: %v", err)
	}
	var ansOut map[string]any
	if err := json.Unmarshal(ansRes.Output, &ansOut); err != nil || ansOut["state"] != "answered" {
		t.Fatalf("aura_staff_answer output = %s, err = %v", string(ansRes.Output), err)
	}
	replayAnsRes, err := execTool("req-ans-replay", "aura_staff_answer", "k-ans-1", true, `{"token_id":"sc_op_1","answer":"Proceed with option A"}`)
	if err != nil {
		t.Fatalf("aura_staff_answer replay failed: %v", err)
	}
	if string(replayAnsRes.Output) != string(ansRes.Output) {
		t.Fatalf("replay output = %s, want %s", string(replayAnsRes.Output), string(ansRes.Output))
	}
	sigs := signals.all()
	if len(sigs) != 1 {
		t.Fatalf("expected 1 signal delivered (no duplicate on replay), got %d", len(sigs))
	}
	sigPayload, err := decodeClarificationSignal(sigs[0].payload)
	if err != nil || !sigPayload.Tainted || sigPayload.Answer != "Proceed with option A" {
		t.Fatalf("unexpected signal payload: %+v, err=%v", sigPayload, err)
	}

	cancelRes, err := execTool("req-cancel", "aura_staff_cancel", "k-cancel-1", false, `{"child_id":"`+firstChildID+`"}`)
	if err != nil {
		t.Fatalf("aura_staff_cancel: %v", err)
	}
	var cancelOut struct {
		CancelledIDs []string `json:"cancelled_ids"`
		State        string   `json:"state"`
	}
	if err := json.Unmarshal(cancelRes.Output, &cancelOut); err != nil || len(cancelOut.CancelledIDs) != 1 || cancelOut.CancelledIDs[0] != firstChildID {
		t.Fatalf("aura_staff_cancel output = %s, err = %v", string(cancelRes.Output), err)
	}
	if len(backend.cancelledKeys) != 1 {
		t.Fatalf("expected 1 post-commit durable cancel, got %v", backend.cancelledKeys)
	}

	cliRes, err := reg.Invoke(ctx, operationSpecialists, &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"coordinator":"main"}`),
	})
	if err != nil || len(cliRes.Data) == 0 {
		t.Fatalf("CLI staff.specialists = (%s, %v)", string(cliRes.Data), err)
	}

	if _, err := reg.Invoke(ctx, operationCancel, &operation.Call{
		Caller:         operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		IdempotencyKey: "k-cli-cancel-no-sess",
		Input:          json.RawMessage(`{"all":true}`),
	}); err == nil {
		t.Fatal("expected usage error for CLI staff.cancel --all without --session-id")
	}
	chatCancelRes, err := reg.Invoke(ctx, operationCancel, &operation.Call{
		Caller:         operation.Caller{Surface: operation.SurfaceChat, Direct: true, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, SessionID: "sess-owner"},
		IdempotencyKey: "k-chat-cancel-all",
		RequestDigest:  "digest-chat-cancel-all",
		Input:          json.RawMessage(`{"all":true}`),
	})
	if err != nil {
		t.Fatalf("chat staff.cancel --all: %v", err)
	}
	var chatCancelOut struct {
		CancelledIDs []string `json:"cancelled_ids"`
	}
	if err := json.Unmarshal(chatCancelRes.Data, &chatCancelOut); err != nil || len(chatCancelOut.CancelledIDs) != 1 {
		t.Fatalf("chat staff.cancel --all output = %s, err = %v", string(chatCancelRes.Data), err)
	}
}
