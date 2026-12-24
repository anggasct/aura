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
}
