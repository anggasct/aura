package app

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/staff"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type recordingWakeupSender struct {
	woke []string
}

func (r *recordingWakeupSender) AdmitClarificationWakeup(_ context.Context, req *staff.ClarificationWakeup) error {
	if req != nil {
		r.woke = append(r.woke, req.TokenID)
	}
	return nil
}

type stubTeamCmdSessions struct{}

func (stubTeamCmdSessions) EventCount(context.Context, string) (int, error) { return 1, nil }

func (stubTeamCmdSessions) Create(_ context.Context, caller *command.Caller) (command.Session, error) {
	return command.Session{ID: caller.SessionID, OwnerID: caller.PrincipalID, AgentID: caller.AgentID}, nil
}

func (stubTeamCmdSessions) Switch(_ context.Context, _ *command.Caller, id string) (command.Session, error) {
	return command.Session{ID: id}, nil
}

func TestTeamWorkAPIServiceBridgePushAndClarifications(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	db := sqlitetest.OpenMigrated(
		t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		effect.Schema(),
		usage.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		workspace.Schema(),
		child.Schema(),
		staff.Schema(),
		broadcast.Schema(),
	)
	clk := durabletest.NewManualClock(now)
	id, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      id,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	phonePriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen p256: %v", err)
	}
	phoneAuth := make([]byte, relayproto.PushAuthSecretBytes)
	_, _ = rand.Read(phoneAuth)
	capSender := &decryptedPushCapture{priv: phonePriv, auth: phoneAuth}
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:            db,
		Store:         devStore,
		Sender:        capSender,
		QuietHours:    newBroadcastQuietHoursPolicy(&broadcast.Config{Timezone: "UTC"}),
		Fallback:      fallbackFunc(func(context.Context, *appdevice.FallbackMessage) error { return nil }),
		FallbackGuard: &appPushFallbackGuard{db: db},
		Foreground:    &testForegroundSet{},
		Clock:         clk.Now,
	})
	phone, _, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Test Phone",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: generateTestNotifyEd25519Pub(t),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}
	if _, err := devStore.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID:         phone.ID,
		Provider:         appdevice.PushProviderGateway,
		Target:           "handle-1",
		P256DH:           base64.RawURLEncoding.EncodeToString(phonePriv.PublicKey().Bytes()),
		Auth:             base64.RawURLEncoding.EncodeToString(phoneAuth),
		NotificationTier: appdevice.NotificationTierAllFinished,
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}

	knownTools := []string{
		"read_file", "write_file", "edit_file", "delete_file", "list_dir", "find_files", "grep_search", "move_file",
		"exec", "web_fetch", "web_search", "kb_search", "kb_read", "ask_question", staff.AskCoordinatorToolName,
		"aura_operation_search", "aura_staff_delegate", "aura_staff_message", "aura_staff_list",
		"aura_staff_cancel", "aura_staff_answer", "aura_staff_specialists",
	}
	registry, err := auraagent.Build([]auraagent.Persona{
		{
			ID:          "main",
			Name:        "Aura",
			Audience:    auraagent.AudienceOwner,
			Tools:       []string{"read_file", "aura_staff_delegate", "aura_staff_answer"},
			DelegatesTo: []string{"reviewer", "custom_helper", "private_persona"},
		},
		{
			ID:           "custom_helper",
			Name:         "Custom Helper",
			Description:  "Custom non-builtin helper",
			Instructions: "Help with custom tasks.",
			Audience:     auraagent.AudienceOwner,
			MemoryScope:  auraagent.MemoryScopePersona,
			Tools:        []string{"read_file"},
		},
		{
			ID:           "private_persona",
			Name:         "Private",
			Description:  "Private local-only persona",
			Instructions: "Handle sensitive local data only.",
			Audience:     auraagent.AudienceOwner,
			MemoryScope:  auraagent.MemoryScopePersona,
			PrivacyMode:  string(privacy.ModeLocalOnly),
			Tools:        []string{"read_file", staff.AskCoordinatorToolName},
		},
	}, knownTools, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	cfg := appconfig.Default()
	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&cfg)
	vault := secret.New()
	vault.Set("demo_secret", "super-secret-token-xyz-987654321")
	notifier := &ownerNotifier{
		db:            db,
		cfg:           &cfg,
		liveCfg:       &liveCfg,
		registry:      registry,
		vault:         vault,
		sessions:      turnstore.NewSessionService(db),
		approvalCards: durablesqlite.NewApprovalCardStore(db),
		clarStore:     durablesqlite.NewClarificationStore(db),
	}
	notifier.pushRef.Store(disp)
	rig := &unifiedNotifyRig{
		db:        db,
		clk:       clk,
		store:     devStore,
		disp:      disp,
		notifier:  notifier,
		capSender: capSender,
	}

	ts := turnstore.NewTurnStore(db)
	for _, s := range []turn.Session{
		{ID: "main/app/team-s1", OwnerID: principal.OwnerID, AgentID: "main", Title: "Team Alpha", CreatedAt: now, UpdatedAt: now},
		{ID: "main/app/team-s2", OwnerID: principal.OwnerID, AgentID: "main", Title: "Team Beta", CreatedAt: now, UpdatedAt: now},
		{ID: "sess-term-local", OwnerID: principal.OwnerID, AgentID: "main", Title: "Terminal Local", CreatedAt: now, UpdatedAt: now},
		{ID: "child:ch-grp-1", OwnerID: principal.OwnerID, AgentID: "reviewer", CreatedAt: now, UpdatedAt: now},
		{ID: "child:ch-grp-2", OwnerID: principal.OwnerID, AgentID: "custom_helper", CreatedAt: now, UpdatedAt: now},
		{ID: "child:ch-priv-1", OwnerID: principal.OwnerID, AgentID: "private_persona", CreatedAt: now, UpdatedAt: now},
		{ID: "child:ch-priv-2", OwnerID: principal.OwnerID, AgentID: "private_persona", CreatedAt: now, UpdatedAt: now},
		{ID: "child:ch-solo", OwnerID: principal.OwnerID, AgentID: "custom_helper", CreatedAt: now, UpdatedAt: now},
	} {
		if err := ts.CreateSession(ctx, &s); err != nil {
			t.Fatalf("CreateSession(%s): %v", s.ID, err)
		}
	}

	priceReg := usage.NewPriceRegistry()
	if err := priceReg.Put(&usage.Price{
		ModelDefinitionID:            "priced_model",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  250000,
		MicrosPerMillionOutputTokens: 2000000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           200,
		Source:                       "test",
	}); err != nil {
		t.Fatalf("priceReg.Put: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   priceReg,
		Currency: "USD",
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}
	if !ledger.ModelHasPrice("priced_model") || ledger.ModelHasPrice("unpriced_model") {
		t.Fatalf("unexpected ModelHasPrice results")
	}

	if res, rErr := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-grp-priced",
		Attempt:           1,
		ModelDefinitionID: "priced_model",
		AgentID:           "reviewer",
		GroupKey:          staff.GroupUsageKey("sg-ready"),
		KnownInputTokens:  1000,
	}); rErr != nil {
		t.Fatalf("Reserve priced: %v", rErr)
	} else if _, sErr := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID: res.ID,
		Usage:         usage.Usage{InputTokens: 1000, OutputTokens: 500},
	}); sErr != nil {
		t.Fatalf("Settle priced: %v", sErr)
	}

	if res, rErr := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-grp-unpriced",
		Attempt:           1,
		ModelDefinitionID: "unpriced_model",
		AgentID:           "private_persona",
		GroupKey:          staff.GroupUsageKey("sg-paused"),
		KnownInputTokens:  1000,
	}); rErr != nil {
		t.Fatalf("Reserve unpriced: %v", rErr)
	} else if _, sErr := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID: res.ID,
		Usage:         usage.Usage{InputTokens: 1000, OutputTokens: 500},
	}); sErr != nil {
		t.Fatalf("Settle unpriced: %v", sErr)
	}

	waitCh2 := make(chan toolbroker.ToolResult, 1)
	var staffModRef *staff.Module
	fakeRuntime := durabletest.NewFake()
	fakeRuntime.RegisterHandler(child.HandlerName, func(context.Context, durable.Invocation) error { return nil })
	fakeRuntime.RegisterHandler("hold_child", func(hCtx context.Context, _ durable.Invocation) error {
		<-hCtx.Done()
		return nil
	})
	fakeRuntime.RegisterHandler("wait_clarify_cancel", func(hCtx context.Context, inv durable.Invocation) error {
		sigPayload, ok := inv.Signal(hCtx, "clrf-2")
		res, fErr := staffModRef.Clarifications().FinishWait(hCtx, &toolbroker.DurableWaitOpenResult{TokenID: "clrf-2"}, sigPayload, !ok, now)
		if fErr != nil {
			return fErr
		}
		waitCh2 <- res
		return nil
	})
	if _, sErr := fakeRuntime.Start(ctx, durable.StartRequest{Key: "child/ch-priv-1/g1", Handler: "hold_child", Payload: []byte(`{}`)}); sErr != nil {
		t.Fatalf("fakeRuntime.Start(ch-priv-1): %v", sErr)
	}
	journal, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: ts})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker := newChiefOfStaffTestBroker(t, effectsExec)

	childCfg := child.Default()
	childCfg.Enabled = true
	exposeDirect := false
	childMod, err := child.New(&child.ModuleDeps{
		DB:                db,
		Config:            childCfg,
		Sessions:          turnstore.NewSessionService(db),
		Events:            turnstore.NewEventStore(db),
		Runtime:           fakeRuntime,
		TaintReader:       turnstore.NewTaintReader(db),
		AgentTools:        childAgentToolResolver{registry: registry, broker: broker},
		ExtraChildTools:   []string{staff.AskCoordinatorToolName},
		Logger:            slog.New(slog.DiscardHandler),
		Personas:          auraagent.RegistryPersonas{Registry: registry},
		ExposeDirectTools: &exposeDirect,
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	childSvc, _ := child.NewService(childMod.Registry())
	launcher, _ := child.AdaptRuntime(fakeRuntime)
	starter, _ := child.NewStarter(childSvc, launcher, nil)
	canceller, _ := child.NewDurableCanceller(fakeRuntime)

	staffCfg := staff.Default()
	staffCfg.Enabled = true
	wakeupRec := &recordingWakeupSender{}
	staffMod, err := staff.New(&staff.ModuleDeps{
		DB:     db,
		Config: staffCfg,
		Catalog: staffSpecialistCatalog{
			registry:     registry,
			toolResolver: childAgentToolResolver{registry: registry, broker: broker},
		},
		Backend: &staffDelegationBackend{
			childMod:        childMod,
			childStore:      childMod.Store(),
			starter:         starter,
			canceller:       canceller,
			taintReader:     turnstore.NewTaintReader(db),
			vault:           rig.notifier.vault,
			extraChildTools: []string{staff.AskCoordinatorToolName},
			cfg:             childCfg,
		},
		Signals:       staffSignalSender{runtime: fakeRuntime},
		Admitter:      wakeupRec,
		ToolInspector: staffToolActivityInspector{sessions: turnstore.NewSessionService(db), broker: broker},
		TaintReader:   turnstore.NewTaintReader(db),
		Secrets:       staticVaultSecretSource{vault: rig.notifier.vault},
		Logger:        slog.New(slog.DiscardHandler),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("staff.New: %v", err)
	}
	staffModRef = staffMod
	if _, sErr := fakeRuntime.Start(ctx, durable.StartRequest{Key: "child/ch-priv-2/g1", Handler: "wait_clarify_cancel", Payload: []byte(`{}`)}); sErr != nil {
		t.Fatalf("fakeRuntime.Start(ch-priv-2): %v", sErr)
	}
	if err := broker.RegisterProvider(staffMod); err != nil {
		t.Fatalf("RegisterProvider(staffMod): %v", err)
	}
	opReg, err := operation.NewRegistry([]operation.Catalog{staff.Catalog()}, staffMod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effectsExec,
		Tools:   broker,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(opReg); err != nil {
		t.Fatalf("RegisterProvider(opReg): %v", err)
	}

	reqJSON, err := json.Marshal(staff.StoredTaskRequest{Prompt: "Inspect repository and secrets"})
	if err != nil {
		t.Fatalf("marshal StoredTaskRequest: %v", err)
	}
	if err := staffMod.Store().CreateGroup(ctx, &staff.GroupRecord{
		ID:             "sg-ready",
		SessionID:      "main/app/team-s1",
		ParentAgentID:  "main",
		ParentOrigin:   string(turn.OriginApp),
		IdempotencyKey: "idem-ready",
		Title:          "Ready Group",
		State:          staff.GroupStateDone,
		Round:          1,
		MaxCostMicros:  2000000,
		DeadlineAt:     now.Add(15 * time.Minute),
		CheckState:     staff.CheckStateApproved,
		CheckJSON:      `{"summary":"All checks green"}`,
		CreatedAt:      now,
		UpdatedAt:      now,
		CompletedAt:    now,
	}, []staff.GroupTaskRecord{
		{
			GroupID:     "sg-ready",
			Position:    1,
			Title:       "Builtin reviewer task",
			AgentID:     "reviewer",
			RequestJSON: string(reqJSON),
			State:       staff.TaskStateDone,
			Attempt:     1,
			ChildID:     "ch-grp-1",
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			GroupID:     "sg-ready",
			Position:    2,
			Title:       "Custom helper task",
			AgentID:     "custom_helper",
			RequestJSON: string(reqJSON),
			State:       staff.TaskStateDone,
			Attempt:     1,
			ChildID:     "ch-grp-2",
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}); err != nil {
		t.Fatalf("CreateGroup sg-ready: %v", err)
	}

	if err := staffMod.Store().CreateGroup(ctx, &staff.GroupRecord{
		ID:             "sg-paused",
		SessionID:      "main/app/team-s2",
		ParentAgentID:  "main",
		ParentOrigin:   string(turn.OriginApp),
		IdempotencyKey: "idem-paused",
		Title:          "Paused Private Group",
		State:          staff.GroupStatePausedLimit,
		Round:          1,
		MaxCostMicros:  2000000,
		DeadlineAt:     now.Add(15 * time.Minute),
		CheckState:     staff.CheckStateNone,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, []staff.GroupTaskRecord{
		{
			GroupID:     "sg-paused",
			Position:    1,
			Title:       "Private local check",
			AgentID:     "private_persona",
			RequestJSON: string(reqJSON),
			State:       staff.TaskStatePaused,
			Attempt:     1,
			ChildID:     "ch-priv-1",
			Private:     true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			GroupID:     "sg-paused",
			Position:    2,
			Title:       "Private local check 2",
			AgentID:     "private_persona",
			RequestJSON: string(reqJSON),
			State:       staff.TaskStatePaused,
			Attempt:     1,
			ChildID:     "ch-priv-2",
			Private:     true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}); err != nil {
		t.Fatalf("CreateGroup sg-paused: %v", err)
	}

	wtDir := filepath.Join(t.TempDir(), "wt-ready")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("mkdir wtDir: %v", err)
	}
	runGitCmd(t, wtDir, "init")
	runGitCmd(t, wtDir, "config", "user.email", "test@aura.local")
	runGitCmd(t, wtDir, "config", "user.name", "Aura Test")
	if err := os.WriteFile(filepath.Join(wtDir, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGitCmd(t, wtDir, "add", "README.md")
	runGitCmd(t, wtDir, "commit", "-m", "init")
	headOut, err := exec.CommandContext(ctx, "git", "-C", wtDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	baseCommit := strings.TrimSpace(string(headOut))
	if err := os.WriteFile(filepath.Join(wtDir, "a.txt"), []byte("1\n"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "b.txt"), []byte("2\n"), 0o600); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "c.txt"), []byte("3\n"), 0o600); err != nil {
		t.Fatalf("write c.txt: %v", err)
	}
	runGitCmd(t, wtDir, "add", "a.txt", "b.txt", "c.txt")
	runGitCmd(t, wtDir, "commit", "-m", "add three files")

	for _, run := range []child.Run{
		{
			ID:                 "ch-grp-1",
			IdempotencyKey:     "idem-grp-1",
			ParentSessionID:    "main/app/team-s1",
			ParentTurnID:       "turn-1",
			ParentInvocation:   "inv-1",
			ChildSessionID:     "child:ch-grp-1",
			DurableKey:         "child/ch-grp-1/g1",
			ContextDigest:      "dig-1",
			GrantsJSON:         `[]`,
			BudgetJSON:         `{"max_tokens":1000}`,
			State:              child.StatusSucceeded,
			Background:         true,
			AgentID:            "reviewer",
			TaskSummary:        "Builtin reviewer task",
			WorkspaceRoot:      wtDir,
			WorktreeBranch:     "aura/child/ch-grp-1",
			WorktreeRepo:       wtDir,
			WorktreeBaseCommit: baseCommit,
			GroupBound:         true,
			Deadline:           now.Add(5 * time.Minute),
			CreatedAt:          now,
			UpdatedAt:          now,
		},
		{
			ID:               "ch-grp-2",
			IdempotencyKey:   "idem-grp-2",
			ParentSessionID:  "main/app/team-s1",
			ParentTurnID:     "turn-1",
			ParentInvocation: "inv-2",
			ChildSessionID:   "child:ch-grp-2",
			DurableKey:       "child/ch-grp-2/g1",
			ContextDigest:    "dig-2",
			GrantsJSON:       `[]`,
			BudgetJSON:       `{"max_tokens":1000}`,
			State:            child.StatusSucceeded,
			Background:       true,
			AgentID:          "custom_helper",
			TaskSummary:      "Custom helper task",
			GroupBound:       true,
			Deadline:         now.Add(5 * time.Minute),
			CreatedAt:        now,
			UpdatedAt:        now,
		},
		{
			ID:               "ch-priv-1",
			IdempotencyKey:   "idem-priv-1",
			ParentSessionID:  "main/app/team-s2",
			ParentOrigin:     string(turn.OriginTerminal),
			ParentTurnID:     "turn-2",
			ParentInvocation: "inv-3",
			ChildSessionID:   "child:ch-priv-1",
			DurableKey:       "child/ch-priv-1/g1",
			ContextDigest:    "dig-3",
			GrantsJSON:       `["ask_coordinator"]`,
			BudgetJSON:       `{"max_tokens":1000}`,
			State:            child.StatusInterrupted,
			Background:       true,
			AgentID:          "private_persona",
			TaskSummary:      "Private local task one",
			ResultOutput:     "Private local output 1",
			Private:          true,
			GroupBound:       true,
			Deadline:         now.Add(5 * time.Minute),
			CreatedAt:        now,
			UpdatedAt:        now,
		},
		{
			ID:               "ch-priv-2",
			IdempotencyKey:   "idem-priv-2",
			ParentSessionID:  "main/app/team-s2",
			ParentOrigin:     string(turn.OriginTerminal),
			ParentTurnID:     "turn-2",
			ParentInvocation: "inv-4",
			ChildSessionID:   "child:ch-priv-2",
			DurableKey:       "child/ch-priv-2/g1",
			ContextDigest:    "dig-4",
			GrantsJSON:       `["ask_coordinator"]`,
			BudgetJSON:       `{"max_tokens":1000}`,
			State:            child.StatusInterrupted,
			Background:       true,
			AgentID:          "private_persona",
			TaskSummary:      "Private local task two",
			Private:          true,
			GroupBound:       true,
			Deadline:         now.Add(5 * time.Minute),
			CreatedAt:        now,
			UpdatedAt:        now,
		},
		{
			ID:               "ch-solo",
			IdempotencyKey:   "idem-solo",
			ParentSessionID:  "main/app/team-s1",
			ParentTurnID:     "turn-solo",
			ParentInvocation: "inv-solo",
			ChildSessionID:   "child:ch-solo",
			DurableKey:       "child/ch-solo/g1",
			ContextDigest:    "dig-solo",
			GrantsJSON:       `[]`,
			BudgetJSON:       `{"max_tokens":1000}`,
			State:            child.StatusRunning,
			Background:       true,
			AgentID:          "custom_helper",
			TaskSummary:      "Ungrouped solo worker",
			GroupBound:       false,
			Deadline:         now.Add(5 * time.Minute),
			CreatedAt:        now,
			UpdatedAt:        now,
		},
	} {
		rCopy := run
		if err := childMod.Store().InsertRun(ctx, &rCopy); err != nil {
			t.Fatalf("InsertRun(%s): %v", run.ID, err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE child_run SET result_output = 'Private local output 1' WHERE id = 'ch-priv-1'`); err != nil {
		t.Fatalf("update ch-priv-1 result_output: %v", err)
	}
	if err := ts.AppendEvent(ctx, &turn.Event{
		ID:            "ev-priv-out-1",
		SessionID:     "child:ch-priv-1",
		Sequence:      1,
		TurnID:        "turn-priv-c1",
		InvocationID:  "inv-priv-c1",
		Author:        "model",
		Kind:          turnstore.EventKindMessage,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"content":{"role":"model","parts":[{"text":"Private local output 1"}]}}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("AppendEvent ch-priv-1: %v", err)
	}
	for _, gc := range []staff.GroupChildRecord{
		{ChildID: "ch-grp-1", GroupID: "sg-ready", Role: staff.ChildRoleWorker, Position: 1, HasPosition: true, Attempt: 1, Round: 1, CreatedAt: now},
		{ChildID: "ch-grp-2", GroupID: "sg-ready", Role: staff.ChildRoleWorker, Position: 2, HasPosition: true, Attempt: 1, Round: 1, CreatedAt: now},
		{ChildID: "ch-priv-1", GroupID: "sg-paused", Role: staff.ChildRoleWorker, Position: 1, HasPosition: true, Attempt: 1, Round: 1, CreatedAt: now},
		{ChildID: "ch-priv-2", GroupID: "sg-paused", Role: staff.ChildRoleWorker, Position: 2, HasPosition: true, Attempt: 1, Round: 1, CreatedAt: now},
	} {
		rec := gc
		if err := staffMod.Store().InsertGroupChild(ctx, &rec); err != nil {
			t.Fatalf("InsertGroupChild(%s): %v", gc.ChildID, err)
		}
	}

	teamSvc := newAppTeamService(db, childMod, staffMod, registry, ledger, durablesqlite.NewApprovalCardStore(db), rig.notifier.vault, func() time.Time { return now })

	if _, found, gErr := teamSvc.GetGroup(ctx, "foreign-owner", "sg-ready"); gErr != nil || found {
		t.Fatalf("foreign GetGroup = (found=%v, err=%v), want false", found, gErr)
	}
	if _, found, dErr := teamSvc.GetTaskDetail(ctx, "foreign-owner", "ch-priv-1", 20); dErr != nil || found {
		t.Fatalf("foreign GetTaskDetail = (found=%v, err=%v), want false", found, dErr)
	}
	if _, found, gErr := teamSvc.GetGroup(ctx, principal.OwnerID, "child:ch-grp-1"); gErr != nil || found {
		t.Fatalf("group_bound child must not synthesize child:ch-grp-1 (found=%v, err=%v)", found, gErr)
	}

	soloGroup, found, err := teamSvc.GetGroup(ctx, principal.OwnerID, "child:ch-solo")
	if err != nil || !found {
		t.Fatalf("GetGroup(child:ch-solo) = (found=%v, err=%v)", found, err)
	}
	if soloGroup.MaxCostMicros != 0 || len(soloGroup.Tasks) != 1 || soloGroup.Tasks[0].Persona.IsBuiltin {
		t.Fatalf("soloGroup = %+v", soloGroup)
	}

	readyGroup, found, err := teamSvc.GetGroup(ctx, principal.OwnerID, "sg-ready")
	if err != nil || !found {
		t.Fatalf("GetGroup(sg-ready) = (found=%v, err=%v)", found, err)
	}
	if !readyGroup.CostKnown || !readyGroup.Tasks[0].Persona.IsBuiltin || readyGroup.Tasks[1].Persona.IsBuiltin {
		t.Fatalf("readyGroup CostKnown/is_builtin mismatch: %+v", readyGroup)
	}
	if readyGroup.Tasks[0].Changes.State != "ready" || readyGroup.Tasks[0].Changes.Files != 3 {
		t.Fatalf("readyGroup changes mismatch: %+v", readyGroup.Tasks[0].Changes)
	}

	pausedGroup, found, err := teamSvc.GetGroup(ctx, principal.OwnerID, "sg-paused")
	if err != nil || !found {
		t.Fatalf("GetGroup(sg-paused) = (found=%v, err=%v)", found, err)
	}
	if pausedGroup.CostKnown {
		t.Fatalf("pausedGroup uses unpriced model so CostKnown must be false")
	}

	privDetail, found, err := teamSvc.GetTaskDetail(ctx, principal.OwnerID, "ch-priv-1", 20)
	if err != nil || !found {
		t.Fatalf("GetTaskDetail(ch-priv-1) = (found=%v, err=%v)", found, err)
	}
	if privDetail.Output != "Private local output 1" || privDetail.Asked == "" {
		t.Fatalf("owner should see full private detail: %+v", privDetail)
	}

	counts, err := teamSvc.SessionCounts(ctx, principal.OwnerID, []string{"main/app/team-s1", "main/app/team-s2"})
	if err != nil {
		t.Fatalf("SessionCounts: %v", err)
	}
	if counts["main/app/team-s1"].Working != 1 {
		t.Fatalf("team-s1 counts = %+v, want Working=1 from ungrouped active child", counts["main/app/team-s1"])
	}

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	emitter := appchannel.NewActivityEmitter(hub, 25*time.Millisecond)
	t.Cleanup(emitter.Close)
	bridge := newAppTeamBridge(teamSvc, emitter, rig.notifier)
	t.Cleanup(bridge.Close)

	staffMod.GroupBus().Notify("sg-ready")
	staffMod.GroupBus().Notify("sg-ready")
	staffMod.GroupBus().Notify("sg-paused")
	staffMod.GroupBus().Notify("sg-paused")

	var sawReady, sawPaused bool
	deadline := time.After(2 * time.Second)
	for !sawReady || !sawPaused {
		select {
		case fr := <-sub.Frames():
			if fr.Stream == turn.HubStreamActivity && fr.Type == appchannel.TeamFrameGroupUpdated {
				var g appchannel.TeamGroup
				if uErr := json.Unmarshal(fr.Payload, &g); uErr == nil {
					if g.ID == "sg-ready" {
						sawReady = true
					}
					if g.ID == "sg-paused" {
						sawPaused = true
					}
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for team.group.updated frames (ready=%v, paused=%v)", sawReady, sawPaused)
		}
	}

	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce pushes: %v", err)
	}
	pushes := rig.capSender.drain()
	readyPushCount := 0
	pausedPushCount := 0
	for i := range pushes {
		if pushes[i].payload.Ref == "team_group:sg-ready:1" {
			readyPushCount++
			if pushes[i].priority != appdevice.PushPriorityNormal {
				t.Fatalf("changes ready push priority = %q, want normal", pushes[i].priority)
			}
		}
		if pushes[i].payload.Ref == "team_group:sg-paused:1" {
			pausedPushCount++
			if pushes[i].priority != appdevice.PushPriorityTimeSensitive {
				t.Fatalf("paused limit push priority = %q, want time_sensitive", pushes[i].priority)
			}
			if strings.Contains(pushes[i].payload.Text, "Paused Private Group") {
				t.Fatalf("local_only paused push leaked group title: %q", pushes[i].payload.Text)
			}
		}
	}
	if readyPushCount == 0 || pausedPushCount == 0 {
		t.Fatalf("expected team_group pushes, got ready=%d paused=%d", readyPushCount, pausedPushCount)
	}
	if err := rig.notifier.NotifyTeamGroupChangesReady(ctx, principal.OwnerID, &readyGroup); err != nil {
		t.Fatalf("duplicate NotifyTeamGroupChangesReady: %v", err)
	}
	if err := disp.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce duplicate: %v", err)
	}
	if extra := rig.capSender.drain(); len(extra) != 0 {
		t.Fatalf("duplicate round push was not deduplicated: %+v", extra)
	}

	open1, err := staffMod.Clarifications().OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     "child/ch-priv-1/g1",
		SignalName: "clrf-1",
		OpenedAt:   now,
		Request: &toolbroker.ToolRequest{
			SessionID:      "child:ch-priv-1",
			AgentID:        "private_persona",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Delegation: &turn.DelegationContext{
				ChildID:           "ch-priv-1",
				SpecialistAgentID: "private_persona",
				SpecialistName:    "Private",
				ParentSessionID:   "sess-term-local",
				ParentOrigin:      turn.OriginTerminal,
			},
			Arguments: json.RawMessage(`{"question":"First local secret question?","context_summary":"Checking key 1"}`),
		},
	})
	if err != nil {
		t.Fatalf("OpenWait 1: %v", err)
	}
	open2, err := staffMod.Clarifications().OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     "child/ch-priv-2/g1",
		SignalName: "clrf-2",
		OpenedAt:   now,
		Request: &toolbroker.ToolRequest{
			SessionID:      "child:ch-priv-2",
			AgentID:        "private_persona",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Delegation: &turn.DelegationContext{
				ChildID:           "ch-priv-2",
				SpecialistAgentID: "private_persona",
				SpecialistName:    "Private",
				ParentSessionID:   "sess-term-local",
				ParentOrigin:      turn.OriginTerminal,
			},
			Arguments: json.RawMessage(`{"question":"Second local secret question?","context_summary":"Checking key 2"}`),
		},
	})
	if err != nil {
		t.Fatalf("OpenWait 2: %v", err)
	}

	termBridge := terminal.NewStaffClarificationBridge(nil)
	ownerBridge := newStaffOwnerClarificationBridge(staffMod, nil, registry, rig.notifier.vault, termBridge)
	t.Cleanup(ownerBridge.Close)
	termBridge.BindResolver(ownerBridge)

	rec1, _, _ := staffMod.Store().GetByToken(ctx, open1.TokenID)
	rec2, _, _ := staffMod.Store().GetByToken(ctx, open2.TokenID)
	if !rec1.OwnerOnly || !rec2.OwnerOnly {
		t.Fatalf("expected OwnerOnly=true for local_only clarifications: %+v / %+v", rec1, rec2)
	}
	ownerBridge.onLifecycle(&rec1)
	ownerBridge.onLifecycle(&rec2)

	if len(wakeupRec.woke) != 0 {
		t.Fatalf("local_only owner questions must not wake coordinator, woke=%v", wakeupRec.woke)
	}
	pendingTerm := termBridge.PendingForSession("main/app/team-s2")
	if len(pendingTerm) != 2 || pendingTerm[0].PersonaName != "Private" {
		t.Fatalf("terminal pending local questions = %+v, want 2 headed by Private", pendingTerm)
	}

	_, _, agentAnswerErr := staffMod.Clarifications().PrepareAnswer(ctx, &staff.AnswerInput{
		TokenID:    open1.TokenID,
		Answer:     "agent spoof",
		AnsweredBy: "main",
		IsAgent:    true,
	})
	if !fault.HasCode(agentAnswerErr, staff.ErrorCodePermissionDenied) {
		t.Fatalf("agent answer on owner_only question = %v, want %s", agentAnswerErr, staff.ErrorCodePermissionDenied)
	}

	if err := termBridge.Answer(ctx, open1.TokenID, "Use vault reference"); err != nil {
		t.Fatalf("termBridge.Answer 1: %v", err)
	}
	if left := termBridge.PendingForSession("main/app/team-s2"); len(left) != 1 || left[0].TokenID != open2.TokenID {
		t.Fatalf("pending after first answer = %+v", left)
	}

	if err := ownerBridge.CancelOwnerQuestion(ctx, open2.TokenID); err != nil {
		t.Fatalf("CancelOwnerQuestion 2: %v", err)
	}
	select {
	case res2 := <-waitCh2:
		if !strings.Contains(string(res2.Output), `"cancelled"`) {
			t.Fatalf("waiting child result after cancel = %s, want cancelled", res2.Output)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CancelOwnerQuestion did not wake suspended waiting child")
	}

	stubChan := &stubPresenceChannel{name: "telegram"}
	pb := newCommandCenterPresenceBridge()
	wrapped := pb.WrapChannels([]runtimechannelhost.ChannelPort{stubChan})
	pb.AttachStaff(staffMod, childMod, registry, rig.notifier.vault)
	presence, ok := wrapped[0].(runtimechannelhost.PresencePort)
	if !ok {
		t.Fatalf("expected PresencePort")
	}
	if err := presence.PresenceStarted(ctx, &runtimechannelhost.DeliveryRequest{ConversationID: "main/app/team-s1", EffectID: "eff-1"}); err != nil {
		t.Fatalf("PresenceStarted: %v", err)
	}
	staffMod.GroupBus().Notify("sg-ready")

	pbDeadline := time.Now().Add(2 * time.Second)
	sawChecklist := false
	for time.Now().Before(pbDeadline) {
		stubChan.mu.Lock()
		for _, upd := range stubChan.updates {
			if upd.Checklist != nil && upd.Checklist.Title == "Ready Group" {
				sawChecklist = true
				break
			}
		}
		stubChan.mu.Unlock()
		if sawChecklist {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawChecklist {
		t.Fatalf("expected live checklist update from staff GroupBus on presence channel")
	}

	toolRes, err := broker.Execute(ctx, &toolbroker.ToolRequest{
		SessionID:           "main/app/team-s1",
		TurnID:              "turn-tool",
		RequestID:           "req-tool",
		AgentID:             "main",
		PrincipalID:         principal.OwnerID,
		PrincipalClass:      principal.ClassOwner,
		ToolName:            "aura_staff_delegate",
		ToolVersion:         tools.Version,
		Arguments:           json.RawMessage(`{"tasks":[{"agent_id":"reviewer","task":"Check code"}],"background":true}`),
		Trust:               approval.TrustOwnerInput,
		IdempotencyKey:      "k-del-tool",
		EventSequence:       1,
		EventInvocation:     "inv-del-tool",
		EventBranch:         "main",
		EventAuthor:         "main",
		Origin:              turn.OriginApp,
		ContentTaintTracked: true,
	})
	if err != nil {
		t.Fatalf("aura_staff_delegate: %v", err)
	}
	var delOut staff.DelegateResponse
	if err := json.Unmarshal(toolRes.Output, &delOut); err != nil || strings.TrimSpace(delOut.GroupID) == "" {
		t.Fatalf("aura_staff_delegate Output missing group_id: %s (%v)", toolRes.Output, err)
	}
	if !slices.Contains([]string{staff.GroupStateWorking, staff.GroupStateDone}, delOut.State) && delOut.GroupID == "" {
		t.Fatalf("unexpected DelegateResponse: %+v", delOut)
	}

	opChat, err := operation.NewChat(&operation.ChatDeps{
		Registry:     opReg,
		Capabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("operation.NewChat: %v", err)
	}
	opDefs := operation.ChatGroups([]operation.Catalog{staff.Catalog()})
	cmdBinding := appchannel.CommandBinding()
	for i := range opDefs {
		cmdBinding.Names = append(cmdBinding.Names, opDefs[i].Name)
	}
	cmdReg, err := command.NewRegistry(append(command.Catalog(), opDefs...), cmdBinding)
	if err != nil {
		t.Fatalf("command.NewRegistry: %v", err)
	}
	cmdDisp, err := command.NewDispatcher(cmdReg, &command.Ports{
		Sessions:   stubTeamCmdSessions{},
		Operations: opChat,
	}, nil)
	if err != nil {
		t.Fatalf("command.NewDispatcher: %v", err)
	}
	inv, matched := command.Parse(`/staff delegate --agent-id reviewer --task "Verify real chat op"`)
	if !matched {
		t.Fatalf("command.Parse failed")
	}
	outcome, err := chatcommand.Execute(ctx, &chatcommand.Run{
		Effects:    effectsExec,
		Dispatcher: cmdDisp,
		Logger:     slog.New(slog.DiscardHandler),
		Caller: &command.Caller{
			Channel:         appchannel.CommandChannel,
			PrincipalID:     principal.OwnerID,
			Class:           principal.ClassOwner,
			ConversationKey: "main/app/team-s1",
			SessionID:       "main/app/team-s1",
			AgentID:         "main",
			Direct:          true,
		},
		Invocation:     &inv,
		IdempotencyKey: "cmd-real-staff-delegate-1",
		EffectSession:  "main/app/team-s1",
	})
	if err != nil || outcome.Receipt == nil {
		t.Fatalf("chatcommand.Execute(/staff delegate) = (%+v, %v)", outcome, err)
	}
	var cmdData staff.DelegateResponse
	if err := json.Unmarshal(outcome.Receipt.Data, &cmdData); err != nil || strings.TrimSpace(cmdData.GroupID) == "" {
		t.Fatalf("command receipt data missing group_id: data=%s err=%v receipt=%+v", outcome.Receipt.Data, err, outcome.Receipt)
	}
}
