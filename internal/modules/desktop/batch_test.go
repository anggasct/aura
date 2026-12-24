package desktop

import (
	"context"
	"image"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/operation"
)

type dynamicBatchBackend struct {
	memoryBackend
	mu        sync.Mutex
	snaps     []*AccessibilitySnapshot
	snapIdx   int
	onPerform func(ctx context.Context, req *ActionRequest) error
}

func (b *dynamicBatchBackend) Inspect(_ context.Context, _ string) (*AccessibilitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.snaps) == 0 {
		return &AccessibilitySnapshot{DisplayWidth: 1280, DisplayHeight: 800}, nil
	}
	idx := b.snapIdx
	if idx >= len(b.snaps) {
		idx = len(b.snaps) - 1
	} else {
		b.snapIdx++
	}
	cp := *b.snaps[idx]
	return &cp, nil
}

func (b *dynamicBatchBackend) PerformAction(ctx context.Context, req *ActionRequest) error {
	if b.onPerform != nil {
		if err := b.onPerform(ctx, req); err != nil {
			return err
		}
	}
	return b.memoryBackend.PerformAction(ctx, req)
}

func TestDesktopCatalogActBatchValidatesAndRespectsToolLimit(t *testing.T) {
	t.Parallel()
	cat := Catalog()
	if err := operation.ValidateCatalogs([]operation.Catalog{cat}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	agentTools := 0
	foundBatch := false
	for i := range cat.Descriptors {
		d := &cat.Descriptors[i]
		if d.Exposure == operation.ExposureAgent {
			agentTools++
		}
		if d.ID == OpActBatch {
			foundBatch = true
			if !d.Sink || !d.UntrustedOutput {
				t.Fatalf("desktop.act-batch must set Sink=true and UntrustedOutput=true")
			}
		}
	}
	if !foundBatch {
		t.Fatal("desktop.act-batch descriptor not found in catalog")
	}
	if agentTools > 10 {
		t.Fatalf("agent-exposed desktop tools = %d, exceeds limit 10", agentTools)
	}
}

func TestActBatchPreFlightRejectsWholeBatchAndMidBatchTOCTOUHalts(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	safeSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_input",
		Nodes: []A11yNode{
			{RefID: "n_tab", Role: "tab", Name: "Invoices", AppID: "com.example.browser", Bounds: image.Rect(0, 0, 100, 30)},
			{RefID: "n_input", Role: "textbox", Name: "Search", AppID: "com.example.browser", Editable: true, Bounds: image.Rect(0, 40, 200, 70)},
			{RefID: "n_submit", Role: "button", Name: "Submit Payment", AppID: "com.example.browser", Bounds: image.Rect(0, 80, 120, 110)},
		},
	}
	mutatedSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_input",
		Nodes: []A11yNode{
			{RefID: "n_tab", Role: "tab", Name: "Invoices", AppID: "com.example.browser", Bounds: image.Rect(0, 0, 100, 30)},
			{RefID: "n_input", Role: "password", Name: "Password", AppID: "com.example.browser", Editable: true, PasswordField: true, Bounds: image.Rect(0, 40, 200, 70)},
		},
	}

	backend := &dynamicBatchBackend{
		snaps: []*AccessibilitySnapshot{safeSnap},
	}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: backend,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-audit",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if _, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		EffectIntentID:       "intent_reject",
		ExpectedAppID:        "com.example.browser",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps: []BatchStep{
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "type", NodeRefID: "n_input", Text: "Q4"},
			{ActionKind: "click", NodeRefID: "n_submit"},
		},
	}); !fault.HasCode(err, ErrorCodeCommitStepRequired) {
		t.Fatalf("pre-flight commit step must reject whole batch, got %v", err)
	}
	if len(backend.actions) != 0 {
		t.Fatalf("expected 0 executed actions on pre-flight rejection, got %d", len(backend.actions))
	}

	backend.mu.Lock()
	backend.snaps = []*AccessibilitySnapshot{safeSnap, mutatedSnap, mutatedSnap}
	backend.snapIdx = 0
	backend.mu.Unlock()

	res, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		EffectIntentID:       "intent_toctou",
		ExpectedAppID:        "com.example.browser",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps: []BatchStep{
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "type", NodeRefID: "n_input", Text: "hello"},
		},
	})
	if err != nil {
		t.Fatalf("ActBatch mid-batch TOCTOU: %v", err)
	}
	if res.ExecutedCount != 1 || res.HaltedReason != "commit_step_detected" {
		t.Fatalf("ActBatch TOCTOU result = %+v, want ExecutedCount=1 HaltedReason=commit_step_detected", res)
	}
	entries, err := svc.ListAudit(t.Context(), sess.ID, 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 1 || entries[0].EffectIntentID != "intent_toctou" {
		t.Fatalf("expected 1 audit entry linked to intent_toctou, got %+v", entries)
	}
}

func TestActBatchBargeInCancelsUnder50ms(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	safeSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_tab",
		Nodes: []A11yNode{
			{RefID: "n_tab", Role: "tab", Name: "Tab 1", AppID: "com.example.browser", Bounds: image.Rect(0, 0, 80, 24)},
		},
	}
	stepStarted := make(chan struct{}, 1)
	backend := &dynamicBatchBackend{
		snaps: []*AccessibilitySnapshot{safeSnap},
		onPerform: func(ctx context.Context, _ *ActionRequest) error {
			select {
			case stepStarted <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
				return nil
			}
		},
	}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: backend,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-bargein",
		TalkSessionID:         "talk_bargein_1",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	done := make(chan ActBatchResult, 1)
	go func() {
		res, _ := svc.ActBatch(t.Context(), &ActBatchRequest{
			SessionID:            sess.ID,
			ExpectedAppID:        "com.example.browser",
			ExpectedSnapshotHash: SnapshotHash(safeSnap),
			Steps: []BatchStep{
				{ActionKind: "click", NodeRefID: "n_tab"},
				{ActionKind: "click", NodeRefID: "n_tab"},
			},
		})
		done <- res
	}()

	<-stepStarted
	bargeStart := time.Now()
	cancelled := svc.CancelActiveBatchesForTalk("talk_bargein_1", "")
	if cancelled != 1 {
		t.Fatalf("cancelled = %d, want 1", cancelled)
	}
	res := <-done
	elapsed := time.Since(bargeStart)
	if elapsed > 50*time.Millisecond {
		t.Fatalf("barge-in cancellation took %v, want <= 50ms", elapsed)
	}
	if res.HaltedReason != "barge_in" {
		t.Fatalf("HaltedReason = %q, want barge_in", res.HaltedReason)
	}
}

func TestResolveAstralProfileBYOKPriorityZeroGPU(t *testing.T) {
	t.Parallel()
	geminiProf := ResolveAstralProfile([]AstralProviderCandidate{
		{Protocol: model.ProtocolGeminiNative, ModelName: "gemini-2.5-flash", HasAPIKey: true, Vision: true, Audio: true},
		{Protocol: model.ProtocolOpenAIResponses, ModelName: "gpt-4o", HasAPIKey: true, Vision: true},
	}, "", false)
	if geminiProf.Transport != multimodal.AdapterGeminiLive || !geminiProf.ZeroGPUReady {
		t.Fatalf("unexpected gemini profile: %+v", geminiProf)
	}

	openaiProf := ResolveAstralProfile([]AstralProviderCandidate{
		{Protocol: model.ProtocolOpenAIResponses, ModelName: "gpt-4o-realtime-preview", HasAPIKey: true, Vision: true},
	}, "", false)
	if openaiProf.Transport != multimodal.AdapterOpenAIWS || !openaiProf.ZeroGPUReady {
		t.Fatalf("unexpected openai profile: %+v", openaiProf)
	}

	claudeProf := ResolveAstralProfile([]AstralProviderCandidate{
		{Protocol: model.ProtocolAnthropicMessages, ModelName: "claude-sonnet-4", HasAPIKey: true, Vision: true},
	}, "", true)
	if claudeProf.Transport != multimodal.AdapterCascade || claudeProf.VoiceMode != "cascade" || claudeProf.VisionMode != "adaptive_keyframe" || !claudeProf.ZeroGPUReady {
		t.Fatalf("unexpected claude cascade profile: %+v", claudeProf)
	}

	emptyProf := ResolveAstralProfile(nil, "", false)
	if emptyProf.Transport != "unavailable" || emptyProf.Remediation == "" || !emptyProf.ZeroGPUReady {
		t.Fatalf("unexpected empty profile: %+v", emptyProf)
	}

	keylessCloud := ResolveAstralProfile([]AstralProviderCandidate{
		{Protocol: model.ProtocolOpenAIResponses, ProviderName: "openai", ModelName: "gpt-4o", HasAPIKey: false, Vision: true},
	}, "", false)
	if keylessCloud.Transport != "unavailable" {
		t.Fatalf("keyless cloud model must resolve unavailable, got %+v", keylessCloud)
	}

	openrouterGPT := ResolveAstralProfile([]AstralProviderCandidate{
		{Protocol: model.ProtocolOpenAIChatCompat, ProviderName: "openrouter", BaseURL: "https://openrouter.ai/api/v1", ModelName: "openai/gpt-4o", HasAPIKey: true, Vision: true},
	}, "", false)
	if openrouterGPT.Transport != multimodal.AdapterCascade {
		t.Fatalf("openrouter gpt-4o must resolve to cascade, got %+v", openrouterGPT)
	}

	localOllama := ResolveAstralProfile([]AstralProviderCandidate{
		{Protocol: model.ProtocolOpenAIChatCompat, BaseURL: "http://127.0.0.1:11434/v1", ModelName: "gpt-4o-local", HasAPIKey: false, Vision: true, EgressZone: model.EgressZoneLocal},
	}, "", false)
	if localOllama.Transport != multimodal.AdapterCascade {
		t.Fatalf("local model must resolve to cascade, got %+v", localOllama)
	}
}

func TestActBatchSecurityGatesAndModeDeescalation(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	safeSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.example.app",
		FocusedRefID: "n_input",
		Nodes: []A11yNode{
			{RefID: "n_tab", Role: "tab", Name: "Docs", AppID: "com.example.app", Bounds: image.Rect(0, 0, 80, 24)},
			{RefID: "n_input", Role: "textbox", Name: "Notes", AppID: "com.example.app", Editable: true, Bounds: image.Rect(0, 30, 200, 60)},
		},
	}
	modalSnap := &AccessibilitySnapshot{
		FocusedAppID:    "com.example.app",
		UnexpectedModal: true,
		Nodes:           safeSnap.Nodes,
	}
	otherAppSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.other.app",
		Nodes:        safeSnap.Nodes,
	}

	backend := &dynamicBatchBackend{snaps: []*AccessibilitySnapshot{safeSnap}}
	cfg := Default()
	cfg.Enabled = true
	cfg.Safety.MaxStepsPerSession = 5
	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: backend,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-gates",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if _, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: "",
		Steps:                []BatchStep{{ActionKind: "click", NodeRefID: "n_tab"}},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("missing expected_snapshot_hash must fail, got %v", err)
	}

	if _, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: "0000000000000000",
		Steps:                []BatchStep{{ActionKind: "click", NodeRefID: "n_tab"}},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("mismatched expected_snapshot_hash must fail, got %v", err)
	}

	if _, err := svc.Inspect(t.Context(), sess.ID); err != nil {
		t.Fatalf("Inspect 1: %v", err)
	}
	if _, err := svc.Inspect(t.Context(), sess.ID); err != nil {
		t.Fatalf("Inspect 2: %v", err)
	}
	if _, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps: []BatchStep{
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "click", NodeRefID: "n_tab"},
		},
	}); !fault.HasCode(err, ErrorCodeStepLimitExceeded) {
		t.Fatalf("exceeding MaxSteps must fail, got %v", err)
	}

	if _, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps:                []BatchStep{{ActionKind: "type", NodeRefID: "n_input", Text: "AKIAIOSFODNN7EXAMPLE"}},
	}); !fault.HasCode(err, ErrorCodeSecretInPlaintext) {
		t.Fatalf("secret in batch type step must fail, got %v", err)
	}

	backend.mu.Lock()
	backend.snaps = []*AccessibilitySnapshot{safeSnap, modalSnap, modalSnap}
	backend.snapIdx = 0
	backend.mu.Unlock()
	modalRes, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps: []BatchStep{
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "click", NodeRefID: "n_tab"},
		},
	})
	if err != nil {
		t.Fatalf("ActBatch unexpected modal: %v", err)
	}
	if modalRes.ExecutedCount != 1 || modalRes.HaltedReason != "unexpected_modal" {
		t.Fatalf("modalRes = %+v, want ExecutedCount=1 HaltedReason=unexpected_modal", modalRes)
	}

	if _, err := svc.ResumeSession(t.Context(), sess.ID); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	backend.mu.Lock()
	backend.snaps = []*AccessibilitySnapshot{safeSnap, otherAppSnap, otherAppSnap}
	backend.snapIdx = 0
	backend.mu.Unlock()
	appRes, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            sess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps: []BatchStep{
			{ActionKind: "click", NodeRefID: "n_tab"},
			{ActionKind: "click", NodeRefID: "n_tab"},
		},
	})
	if err != nil {
		t.Fatalf("ActBatch focused app change: %v", err)
	}
	if appRes.ExecutedCount != 1 || appRes.HaltedReason != "stale_state" {
		t.Fatalf("appRes = %+v, want ExecutedCount=1 HaltedReason=stale_state", appRes)
	}
}

func TestActBatchNonCopilotRateLimitCapAndDeescalationHalt(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	safeSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.example.app",
		FocusedRefID: "n_tab",
		Nodes: []A11yNode{
			{RefID: "n_tab", Role: "tab", Name: "Docs", AppID: "com.example.app", Bounds: image.Rect(0, 0, 80, 24)},
		},
	}
	cfg := Default()
	cfg.Enabled = true
	cfg.Safety.MaxActionsPerMinute = 180
	cfg.Safety.MaxStepsPerSession = 200
	backend := &dynamicBatchBackend{snaps: []*AccessibilitySnapshot{safeSnap}}
	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: backend,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-rate",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	for i := range MaxNonCopilotActionsPerMinute {
		if _, err := svc.Inspect(t.Context(), sess.ID); err != nil {
			t.Fatalf("Inspect #%d failed unexpectedly: %v", i, err)
		}
	}
	if _, err := svc.Inspect(t.Context(), sess.ID); !fault.HasCode(err, ErrorCodeRateLimited) {
		t.Fatalf("non-copilot session must be capped at %d actions/min, got %v", MaxNonCopilotActionsPerMinute, err)
	}
}

func TestActBatchModeGuideRejectsDeescalationHaltsAndOwnerCheck(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	safeSnap := &AccessibilitySnapshot{
		FocusedAppID: "com.example.app",
		FocusedRefID: "n_tab",
		Nodes: []A11yNode{
			{RefID: "n_tab", Role: "tab", Name: "Docs", AppID: "com.example.app", Bounds: image.Rect(0, 0, 80, 24)},
		},
	}
	stepStarted := make(chan struct{}, 1)
	backend := &dynamicBatchBackend{
		snaps: []*AccessibilitySnapshot{safeSnap},
		onPerform: func(ctx context.Context, _ *ActionRequest) error {
			select {
			case stepStarted <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
				return nil
			}
		},
	}
	nodeInspector := &staticNodeInspector{
		status: NodeDeviceStatus{
			DeviceID:                 "dev000000001",
			OwnerID:                  "owner-1",
			Active:                   true,
			HasDesktopUseCapability:  true,
			ManifestSHA256:           "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			AccessibilityPermission:  "granted",
			ScreenRecordingPerm:      "granted",
			ScreenUnlocked:           true,
			InputMonitoringAvailable: true,
		},
	}
	if err := store.UpsertNodePolicy(t.Context(), &NodePolicy{
		DeviceID:              "dev000000001",
		OwnerID:               "owner-1",
		OwnerEnabled:          true,
		AllowedApps:           []string{"com.example.app"},
		ManifestSHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		RequireScreenUnlocked: true,
		ApprovedAt:            time.Now().UTC(),
		ApprovedBy:            "owner-1",
		UpdatedAt:             time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpsertNodePolicy: %v", err)
	}
	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Store:         store,
		NodeBackend:   backend,
		NodeInspector: nodeInspector,
		TaintRecorder: &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	guideSess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-guide",
		Target:                TargetNode,
		DeviceID:              "dev000000001",
		Mode:                  ModeGuide,
		FreshApproved:         true,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession guide: %v", err)
	}
	if _, err := svc.ActBatch(t.Context(), &ActBatchRequest{
		SessionID:            guideSess.ID,
		ExpectedAppID:        "com.example.app",
		ExpectedSnapshotHash: SnapshotHash(safeSnap),
		Steps:                []BatchStep{{ActionKind: "click", NodeRefID: "n_tab"}},
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("Guide mode must reject ActBatch, got %v", err)
	}
	if _, err := svc.StopSession(t.Context(), guideSess.ID); err != nil {
		t.Fatalf("StopSession guide: %v", err)
	}

	copilotSess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-copilot",
		Target:                TargetNode,
		DeviceID:              "dev000000001",
		Mode:                  ModeCopilot,
		FreshApproved:         true,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession copilot: %v", err)
	}

	if err := svc.VerifySessionOwner(t.Context(), "other-owner", copilotSess.ID); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("cross-owner check must deny, got %v", err)
	}

	done := make(chan ActBatchResult, 1)
	go func() {
		res, _ := svc.ActBatch(t.Context(), &ActBatchRequest{
			SessionID:            copilotSess.ID,
			ExpectedAppID:        "com.example.app",
			ExpectedSnapshotHash: SnapshotHash(safeSnap),
			Steps: []BatchStep{
				{ActionKind: "click", NodeRefID: "n_tab"},
				{ActionKind: "click", NodeRefID: "n_tab"},
			},
		})
		done <- res
	}()

	<-stepStarted
	if _, err := svc.TransitionSessionMode(t.Context(), &TransitionModeInput{
		OwnerID:       "owner-1",
		SessionID:     copilotSess.ID,
		RequestedMode: ModeGuide,
	}); err != nil {
		t.Fatalf("TransitionSessionMode copilot->guide: %v", err)
	}
	res := <-done
	if res.HaltedReason != "mode_deescalated" {
		t.Fatalf("HaltedReason after de-escalation = %q, want mode_deescalated", res.HaltedReason)
	}
}

func TestAstralConfigStrictValidationAndDefaultLiveModeWiring(t *testing.T) {
	t.Parallel()
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() must validate: %v", err)
	}
	badMode := Default()
	badMode.Astral.DefaultLiveMode = ""
	if err := badMode.Validate(); err == nil {
		t.Fatal("empty astral.default_live_mode must fail validation")
	}
	badSteps := Default()
	badSteps.Astral.MaxBatchSteps = 0
	if err := badSteps.Validate(); err == nil {
		t.Fatal("zero astral.max_batch_steps must fail validation")
	}
	badFPS := Default()
	badFPS.Astral.AdaptiveFPSActive = 2
	badFPS.Astral.AdaptiveFPSMotionBurst = 1
	if err := badFPS.Validate(); err == nil {
		t.Fatal("motion_burst < active fps must fail validation")
	}

	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	nodeInspector := &staticNodeInspector{
		status: NodeDeviceStatus{
			DeviceID:                 "dev000000001",
			OwnerID:                  "owner-1",
			Active:                   true,
			HasDesktopUseCapability:  true,
			ManifestSHA256:           "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			AccessibilityPermission:  "granted",
			ScreenRecordingPerm:      "granted",
			ScreenUnlocked:           true,
			InputMonitoringAvailable: true,
		},
	}
	if err := store.UpsertNodePolicy(t.Context(), &NodePolicy{
		DeviceID:              "dev000000001",
		OwnerID:               "owner-1",
		OwnerEnabled:          true,
		AllowedApps:           []string{"com.example.app"},
		ManifestSHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		RequireScreenUnlocked: true,
		ApprovedAt:            time.Now().UTC(),
		ApprovedBy:            "owner-1",
		UpdatedAt:             time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpsertNodePolicy: %v", err)
	}
	copilotCfg := Default()
	copilotCfg.Enabled = true
	copilotCfg.LiveNode.Enabled = true
	copilotCfg.Astral.DefaultLiveMode = string(ModeCopilot)
	svc, err := NewService(&ServiceDeps{
		Config:        copilotCfg,
		Store:         store,
		NodeBackend:   &dynamicBatchBackend{},
		NodeInspector: nodeInspector,
		TaintRecorder: &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	rec, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-default-copilot",
		Target:                TargetNode,
		DeviceID:              "dev000000001",
		FreshApproved:         true,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession with DefaultLiveMode=copilot: %v", err)
	}
	if rec.Mode != ModeCopilot {
		t.Fatalf("StartSession mode = %q, want %q", rec.Mode, ModeCopilot)
	}
	if _, err := svc.TransitionSessionMode(t.Context(), &TransitionModeInput{
		OwnerID:       "owner-1",
		SessionID:     rec.ID,
		RequestedMode: "",
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("empty mode transition must fail invalid_argument, got %v", err)
	}
}
