package desktop

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	"image"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

type recordingApprovalCards struct {
	mu    sync.Mutex
	cards []*durable.ApprovalCard
}

func (c *recordingApprovalCards) CreateCard(_ context.Context, card *durable.ApprovalCard) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *card
	c.cards = append(c.cards, &cp)
	return nil
}

type fakeTaintRecorder struct {
	mu    sync.Mutex
	marks map[string][]turn.TaintMark
}

func (r *fakeTaintRecorder) RecordSessionTaint(_ context.Context, sessionID string, mark turn.TaintMark) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.marks == nil {
		r.marks = make(map[string][]turn.TaintMark)
	}
	r.marks[sessionID] = append(r.marks[sessionID], mark)
	return nil
}

func (r *fakeTaintRecorder) count(sessionID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.marks[sessionID])
}

type fakeTalkBridge struct {
	mu     sync.Mutex
	frames int
	lastID string
}

func (b *fakeTalkBridge) PushScreenShareFrame(_ context.Context, _, talkSessionID string, _ []byte, _, _ uint16, _ uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frames++
	b.lastID = talkSessionID
	return nil
}

func TestComputeAXDiffBoundedAndDeterministic(t *testing.T) {
	t.Parallel()
	prev := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_1",
		Nodes: []A11yNode{
			{RefID: "n_1", Role: "button", Name: "Back", AppID: "com.example.browser", Bounds: image.Rect(0, 0, 40, 20)},
			{RefID: "n_2", Role: "textbox", Name: "URL", AppID: "com.example.browser", Editable: true, Bounds: image.Rect(50, 0, 300, 20)},
		},
	}
	largeNodes := make([]A11yNode, 0, 400)
	for i := range 400 {
		largeNodes = append(largeNodes, A11yNode{
			RefID:       fmt.Sprintf("n_%04d", i),
			Role:        "button",
			Name:        strings.Repeat("Label-", 10) + strconv.Itoa(i),
			AppID:       "com.example.browser",
			WindowTitle: "Large Workspace Window",
			Bounds:      image.Rect(i, i, i+80, i+24),
		})
	}
	curr := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_0001",
		Nodes:        largeNodes,
	}

	diff, raw, err := ComputeAXDiff(prev, curr)
	if err != nil {
		t.Fatalf("ComputeAXDiff: %v", err)
	}
	if len(raw) > MaxAXDiffBytes {
		t.Fatalf("AXDiff serialized bytes = %d, want <= %d", len(raw), MaxAXDiffBytes)
	}
	if !diff.Truncated {
		t.Fatal("expected large AXDiff to set Truncated = true")
	}
	if diff.InteractiveCount != 400 {
		t.Fatalf("InteractiveCount = %d, want 400", diff.InteractiveCount)
	}
	if diff.CurrHash == "" || diff.PrevHash == "" || diff.CurrHash == diff.PrevHash {
		t.Fatalf("unexpected snapshot hashes: prev=%q curr=%q", diff.PrevHash, diff.CurrHash)
	}
}

func TestAdaptiveFPSGateFourStatesAndDecay(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	gate := NewAdaptiveFPSGate(AdaptiveFPSConfig{
		ActiveFPS:           2,
		MotionBurstFPS:      5,
		MotionBurstDuration: 3 * time.Second,
	}, base)

	idleEmitted := 0
	for i := range 30 {
		dec := gate.Evaluate(base.Add(time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       false,
			AXDiffChanged:      false,
			InteractiveAXNodes: 10,
		})
		if dec.State != AdaptiveStateIdle || dec.EmitFrame {
			t.Fatalf("tick %d: got (%s, emit=%v), want (idle, false)", i, dec.State, dec.EmitFrame)
		}
		if dec.EmitFrame {
			idleEmitted++
		}
	}
	if idleEmitted != 0 {
		t.Fatalf("idleEmitted = %d, want 0", idleEmitted)
	}

	axEmitted := 0
	for i := range 30 {
		dec := gate.Evaluate(base.Add(4*time.Second+time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       true,
			AXDiffChanged:      true,
			InteractiveAXNodes: 6,
		})
		if dec.State != AdaptiveStateAXSufficient || dec.EmitFrame {
			t.Fatalf("ax tick %d: got (%s, emit=%v), want (ax_sufficient, false)", i, dec.State, dec.EmitFrame)
		}
		if dec.EmitFrame {
			axEmitted++
		}
	}
	if axEmitted != 0 {
		t.Fatalf("axEmitted = %d, want 0", axEmitted)
	}

	activeEmitted := 0
	activeStart := base.Add(10 * time.Second)
	for i := range 10 {
		dec := gate.Evaluate(activeStart.Add(time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       true,
			InteractiveAXNodes: 1,
		})
		if dec.State != AdaptiveStateActiveVisual || dec.TargetFPS != 2 {
			t.Fatalf("active tick %d: got (%s, fps=%d), want (active_visual, 2)", i, dec.State, dec.TargetFPS)
		}
		if dec.EmitFrame {
			activeEmitted++
		}
	}
	if activeEmitted < 1 || activeEmitted > 3 {
		t.Fatalf("activeEmitted in 1s at 2 FPS = %d, want 1..3", activeEmitted)
	}

	motionStart := base.Add(20 * time.Second)
	motionEmitted := 0
	for i := range 10 {
		dec := gate.Evaluate(motionStart.Add(time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       true,
			InteractiveAXNodes: 1,
			MotionActive:       true,
		})
		if dec.State != AdaptiveStateMotionVerify || dec.TargetFPS != 5 {
			t.Fatalf("motion tick %d: got (%s, fps=%d), want (motion_verify, 5)", i, dec.State, dec.TargetFPS)
		}
		if dec.EmitFrame {
			motionEmitted++
		}
	}
	if motionEmitted < 4 {
		t.Fatalf("motionEmitted in 1s at 5 FPS = %d, want >= 4", motionEmitted)
	}

	decAfterDecay := gate.Evaluate(motionStart.Add(3500*time.Millisecond), &AdaptiveFPSSignal{
		FrameChanged:       true,
		InteractiveAXNodes: 1,
		MotionActive:       true,
	})
	if decAfterDecay.State != AdaptiveStateActiveVisual {
		t.Fatalf("expected motion burst to auto-decay after 3s, got %s", decAfterDecay.State)
	}
}

func TestAstralCoordinatorPersistsVisionTaintWithoutTalkSession(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	taintRec := &fakeTaintRecorder{}
	bridge := &fakeTalkBridge{}
	coord := NewAstralCoordinator(AdaptiveFPSConfig{ActiveFPS: 2}, taintRec, bridge, nil, func() time.Time { return now })
	coord.BindSession("dsess_cascade_1", "owner-1", "main/app/conv-1", "", ModeGuide)

	out, err := coord.ProcessFrameTick(t.Context(), "dsess_cascade_1", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         []byte{0xFF, 0xD8, 0xFF, 0xD9},
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	})
	if err != nil {
		t.Fatalf("ProcessFrameTick: %v", err)
	}
	if !out.FrameEmitted || !out.TaintMarked {
		t.Fatalf("expected emitted frame + persisted taint, got %+v", out)
	}
	if taintRec.count("main/app/conv-1") != 1 {
		t.Fatalf("taint mark count = %d, want 1", taintRec.count("main/app/conv-1"))
	}
	if bridge.frames != 0 {
		t.Fatalf("expected 0 talk bridge pushes for non-Talk session, got %d", bridge.frames)
	}
}

func TestDesktopSessionModeInvariantsGuideReadOnlyAndEscalation(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	privKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true
	manifestHash := strings.Repeat("a", 64)
	inspector := &staticNodeInspector{
		status: NodeDeviceStatus{
			DeviceID:                 "dev000000001",
			OwnerID:                  "owner-1",
			Active:                   true,
			HasDesktopUseCapability:  true,
			ManifestSHA256:           manifestHash,
			AccessibilityPermission:  "granted",
			ScreenRecordingPerm:      "granted",
			ScreenUnlocked:           true,
			InputMonitoringAvailable: false,
			EncryptionPublicKey:      privKey.PublicKey().Bytes(),
		},
	}
	vBackend := &memoryBackend{}
	nBackend := &memoryBackend{}
	cards := &recordingApprovalCards{}
	taintRec := &fakeTaintRecorder{}

	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: vBackend,
		NodeBackend:    nBackend,
		NodeInspector:  inspector,
		ApprovalCards:  cards,
		TaintRecorder:  taintRec,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.SetNodePolicy(t.Context(), &NodePolicy{
		DeviceID:              "dev000000001",
		OwnerID:               "owner-1",
		OwnerEnabled:          true,
		AllowedApps:           []string{"com.example.App"},
		ManifestSHA256:        manifestHash,
		RequireScreenUnlocked: true,
		PanicHotkey:           "Ctrl+Alt+Esc",
	}); err != nil {
		t.Fatalf("SetNodePolicy: %v", err)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-v",
		Target: TargetVirtual, Mode: ModeCopilot, IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("virtual target with copilot mode must fail invalid_argument, got %v", err)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-n",
		Target: TargetNode, Mode: ModeBackground, DeviceID: "dev000000001",
		FreshApproved: true, IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("node target with background mode must fail invalid_argument, got %v", err)
	}

	guideSess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-guide",
		Target: TargetNode, TalkSessionID: "talk_123", DeviceID: "dev000000001",
		FreshApproved: true, IsOwnerPersona: true,
	})
	if err != nil {
		t.Fatalf("StartSession in Guide mode without InputMonitoringAvailable must succeed: %v", err)
	}
	if guideSess.Mode != ModeGuide || guideSess.TalkSessionID != "talk_123" {
		t.Fatalf("unexpected persisted guide session: %+v", guideSess)
	}

	reloaded, found, err := store.GetSession(t.Context(), guideSess.ID)
	if err != nil || !found || reloaded.Mode != ModeGuide || reloaded.TalkSessionID != "talk_123" {
		t.Fatalf("reloaded session = (%+v, %v, %v), want mode=guide talk_session_id=talk_123", reloaded, found, err)
	}

	if _, err := svc.Screenshot(t.Context(), guideSess.ID); err != nil {
		t.Fatalf("Guide Screenshot must succeed: %v", err)
	}
	if taintRec.count("conv-guide") != 1 {
		t.Fatalf("expected non-Talk Screenshot to record live_vision taint, count=%d", taintRec.count("conv-guide"))
	}

	if err := svc.Navigate(t.Context(), &ActionRequest{
		SessionID: guideSess.ID, ActionKind: "click", NodeRefID: "n_1", TargetAppID: "com.example.App",
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("Guide Navigate must fail astral_guide_mode_readonly, got %v", err)
	}

	if _, err := svc.TransitionSessionMode(t.Context(), "owner-1", guideSess.ID, ModeCopilot, false); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("escalating to copilot without InputMonitoringAvailable must fail policy_denied, got %v", err)
	}

	inspector.status.InputMonitoringAvailable = true
	escRes, err := svc.TransitionSessionMode(t.Context(), "owner-1", guideSess.ID, ModeCopilot, false)
	if err != nil {
		t.Fatalf("TransitionSessionMode escalation request: %v", err)
	}
	if !escRes.ApprovalRequired || escRes.ApprovalTokenID == "" || escRes.RequestedMode != ModeCopilot {
		t.Fatalf("expected fresh approval required for guide -> copilot, got %+v", escRes)
	}
	if len(cards.cards) != 1 {
		t.Fatalf("expected 1 escalation approval card, got %d", len(cards.cards))
	}
	if err := svc.OnResolved(t.Context(), &durable.ApprovalCard{
		ApprovalID: cards.cards[0].ApprovalID,
		TokenID:    cards.cards[0].TokenID,
		Kind:       durable.ApprovalKindDeviceGrant,
		ToolName:   cards.cards[0].ToolName,
		ResolvedBy: "owner-1",
	}, "approved"); err != nil {
		t.Fatalf("OnResolved mode escalation: %v", err)
	}

	afterEsc, _, err := store.GetSession(t.Context(), guideSess.ID)
	if err != nil || afterEsc.Mode != ModeCopilot {
		t.Fatalf("after escalation mode = %q (err=%v), want copilot", afterEsc.Mode, err)
	}

	deEscRes, err := svc.TransitionSessionMode(t.Context(), "owner-1", guideSess.ID, ModeGuide, false)
	if err != nil {
		t.Fatalf("copilot -> guide de-escalation must succeed immediately without approval: %v", err)
	}
	if deEscRes.ApprovalRequired || deEscRes.Mode != ModeGuide {
		t.Fatalf("unexpected de-escalation result: %+v", deEscRes)
	}
}
