package desktop

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxAXDiffBytes               = 16 * 1024
	MaxAstralFrameBytes          = 128 * 1024
	MaxAstralFrameDimension      = 1024
	DefaultAdaptiveFPSActive     = 1
	MaxAdaptiveFPSActive         = 2
	DefaultAdaptiveFPSMotion     = 3
	MaxAdaptiveFPSMotion         = 5
	DefaultMotionBurstDuration   = 3 * time.Second
	MinMotionBurstDuration       = 1 * time.Second
	MaxMotionBurstDuration       = 5 * time.Second
	MinInteractiveAXNodesForTree = 3
	maxAXFlattenNodes            = 1000
	maxAXFlattenDepth            = 24
	maxAXHeaderFieldRunes        = 256
	maxAXNodeFieldRunes          = 256
)

type AdaptiveFPSState string

const (
	AdaptiveStateIdle         AdaptiveFPSState = "idle"
	AdaptiveStateAXSufficient AdaptiveFPSState = "ax_sufficient"
	AdaptiveStateActiveVisual AdaptiveFPSState = "active_visual"
	AdaptiveStateMotionVerify AdaptiveFPSState = "motion_verify"
)

type AXNodeChange struct {
	RefID         string `json:"ref_id"`
	Role          string `json:"role,omitempty"`
	Name          string `json:"name,omitempty"`
	AppID         string `json:"app_id,omitempty"`
	WindowTitle   string `json:"window_title,omitempty"`
	X             int    `json:"x"`
	Y             int    `json:"y"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Editable      bool   `json:"editable,omitempty"`
	PasswordField bool   `json:"password_field,omitempty"`
}

type AXDiff struct {
	PrevHash          string         `json:"prev_hash,omitempty"`
	CurrHash          string         `json:"curr_hash"`
	FocusedAppID      string         `json:"focused_app_id,omitempty"`
	FocusedAppChanged bool           `json:"focused_app_changed"`
	FocusedRefID      string         `json:"focused_ref_id,omitempty"`
	Added             []AXNodeChange `json:"added,omitempty"`
	Removed           []string       `json:"removed,omitempty"`
	Changed           []AXNodeChange `json:"changed,omitempty"`
	InteractiveCount  int            `json:"interactive_count"`
	Truncated         bool           `json:"truncated"`
}

func (d *AXDiff) HasChanges() bool {
	if d == nil {
		return false
	}
	return d.FocusedAppChanged || len(d.Added) > 0 || len(d.Removed) > 0 || len(d.Changed) > 0 || d.Truncated || (d.PrevHash != "" && d.PrevHash != d.CurrHash)
}

func clampAXString(raw string, maxRunes int) string {
	r := []rune(raw)
	if len(r) <= maxRunes {
		return raw
	}
	return string(r[:maxRunes])
}

func flattenA11yNodes(nodes []A11yNode) []A11yNode {
	var out []A11yNode
	var walk func(list []A11yNode, depth int)
	walk = func(list []A11yNode, depth int) {
		if depth > maxAXFlattenDepth || len(out) >= maxAXFlattenNodes {
			return
		}
		for i := range list {
			if len(out) >= maxAXFlattenNodes {
				return
			}
			cp := list[i]
			children := cp.Children
			cp.Children = nil
			out = append(out, cp)
			if len(children) > 0 {
				walk(children, depth+1)
			}
		}
	}
	walk(nodes, 0)
	return out
}

func sortAXNodesDeterministic(nodes []A11yNode) {
	slices.SortFunc(nodes, func(a, b A11yNode) int {
		if c := cmp.Compare(a.RefID, b.RefID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Role, b.Role); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Bounds.Min.X, b.Bounds.Min.X); c != 0 {
			return c
		}
		return cmp.Compare(a.Bounds.Min.Y, b.Bounds.Min.Y)
	})
}

func SnapshotHash(snap *AccessibilitySnapshot) string {
	if snap == nil {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte(snap.FocusedAppID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(snap.FocusedRefID))
	_, _ = h.Write([]byte{0})
	flat := flattenA11yNodes(snap.Nodes)
	sortAXNodesDeterministic(flat)
	for i := range flat {
		raw, err := json.Marshal(axNodeChangeFrom(&flat[i]))
		if err != nil {
			continue
		}
		_, _ = h.Write(raw)
		_, _ = h.Write([]byte{'\n'})
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
}

func axNodeChangeFrom(n *A11yNode) AXNodeChange {
	name := clampAXString(n.Name, maxAXNodeFieldRunes)
	if n.PasswordField {
		name = "[redacted]"
	}
	return AXNodeChange{
		RefID:         clampAXString(n.RefID, maxAXNodeFieldRunes),
		Role:          clampAXString(n.Role, maxAXNodeFieldRunes),
		Name:          name,
		AppID:         clampAXString(n.AppID, maxAXNodeFieldRunes),
		WindowTitle:   clampAXString(n.WindowTitle, maxAXNodeFieldRunes),
		X:             n.Bounds.Min.X,
		Y:             n.Bounds.Min.Y,
		Width:         n.Bounds.Dx(),
		Height:        n.Bounds.Dy(),
		Editable:      n.Editable,
		PasswordField: n.PasswordField,
	}
}

func isInteractiveAXNode(n *A11yNode) bool {
	if n == nil {
		return false
	}
	if n.Editable {
		return true
	}
	role := strings.ToLower(strings.TrimSpace(n.Role))
	switch role {
	case "button", "link", "textbox", "textfield", "text_field", "password",
		"checkbox", "radio", "menuitem", "menu_item", "tab", "combobox",
		"dropdown", "slider", "switch", "listitem", "list_item", "searchbox":
		return true
	default:
		return strings.TrimSpace(n.Name) != "" && (n.Bounds.Dx() > 0 && n.Bounds.Dy() > 0) && role != "" && role != "group" && role != "pane" && role != "window"
	}
}

func ComputeAXDiff(prev, curr *AccessibilitySnapshot) (AXDiff, []byte, error) {
	diff := AXDiff{
		PrevHash: SnapshotHash(prev),
		CurrHash: SnapshotHash(curr),
	}
	if curr == nil {
		raw, err := json.Marshal(diff)
		if err != nil {
			return AXDiff{}, nil, Wrapf(ErrorCodeBackendFailed, err, "encode empty ax diff")
		}
		return diff, raw, nil
	}

	diff.FocusedAppID = clampAXString(curr.FocusedAppID, maxAXHeaderFieldRunes)
	diff.FocusedRefID = clampAXString(curr.FocusedRefID, maxAXHeaderFieldRunes)
	if prev == nil || prev.FocusedAppID != curr.FocusedAppID {
		diff.FocusedAppChanged = true
	}

	prevMap := make(map[string]AXNodeChange)
	if prev != nil {
		prevFlat := flattenA11yNodes(prev.Nodes)
		for i := range prevFlat {
			c := axNodeChangeFrom(&prevFlat[i])
			prevMap[c.RefID] = c
		}
	}

	currNodes := flattenA11yNodes(curr.Nodes)
	sortAXNodesDeterministic(currNodes)
	currMap := make(map[string]struct{}, len(currNodes))

	for i := range currNodes {
		n := &currNodes[i]
		if isInteractiveAXNode(n) {
			diff.InteractiveCount++
		}
		c := axNodeChangeFrom(n)
		currMap[c.RefID] = struct{}{}
		old, existed := prevMap[c.RefID]
		if !existed {
			diff.Added = append(diff.Added, c)
		} else if old != c {
			diff.Changed = append(diff.Changed, c)
		}
	}

	if prev != nil {
		for refID := range prevMap {
			if _, ok := currMap[refID]; !ok {
				diff.Removed = append(diff.Removed, refID)
			}
		}
		slices.Sort(diff.Removed)
	}

	raw, err := marshalBoundedAXDiff(&diff, MaxAXDiffBytes)
	if err != nil {
		return AXDiff{}, nil, err
	}
	return diff, raw, nil
}

func marshalBoundedAXDiff(diff *AXDiff, maxBytes int) ([]byte, error) {
	raw, err := json.Marshal(diff)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "encode ax diff")
	}
	if len(raw) <= maxBytes {
		return raw, nil
	}
	diff.Truncated = true
	for len(raw) > maxBytes {
		switch {
		case len(diff.Added) > 0:
			cut := max(1, len(diff.Added)/2)
			diff.Added = diff.Added[:len(diff.Added)-cut]
		case len(diff.Changed) > 0:
			cut := max(1, len(diff.Changed)/2)
			diff.Changed = diff.Changed[:len(diff.Changed)-cut]
		case len(diff.Removed) > 0:
			cut := max(1, len(diff.Removed)/2)
			diff.Removed = diff.Removed[:len(diff.Removed)-cut]
		case len(diff.FocusedAppID) > 64:
			diff.FocusedAppID = clampAXString(diff.FocusedAppID, 64)
		case len(diff.FocusedRefID) > 64:
			diff.FocusedRefID = clampAXString(diff.FocusedRefID, 64)
		default:
			diff.FocusedAppID = ""
			diff.FocusedRefID = ""
			raw, err = json.Marshal(diff)
			if err != nil {
				return nil, Wrapf(ErrorCodeBackendFailed, err, "encode minimal ax diff")
			}
			return raw, nil
		}
		raw, err = json.Marshal(diff)
		if err != nil {
			return nil, Wrapf(ErrorCodeBackendFailed, err, "encode truncated ax diff")
		}
	}
	return raw, nil
}

type AdaptiveFPSConfig struct {
	ActiveFPS           int
	MotionBurstFPS      int
	MotionBurstDuration time.Duration
}

func normalizeAdaptiveFPSConfig(cfg AdaptiveFPSConfig) AdaptiveFPSConfig {
	if cfg.ActiveFPS < 1 {
		cfg.ActiveFPS = DefaultAdaptiveFPSActive
	}
	if cfg.ActiveFPS > MaxAdaptiveFPSActive {
		cfg.ActiveFPS = MaxAdaptiveFPSActive
	}
	if cfg.MotionBurstFPS < 1 {
		cfg.MotionBurstFPS = DefaultAdaptiveFPSMotion
	}
	if cfg.MotionBurstFPS > MaxAdaptiveFPSMotion {
		cfg.MotionBurstFPS = MaxAdaptiveFPSMotion
	}
	if cfg.MotionBurstDuration < MinMotionBurstDuration {
		cfg.MotionBurstDuration = DefaultMotionBurstDuration
	}
	if cfg.MotionBurstDuration > MaxMotionBurstDuration {
		cfg.MotionBurstDuration = MaxMotionBurstDuration
	}
	return cfg
}

type AdaptiveFPSSignal struct {
	FrameChanged       bool
	AXDiffChanged      bool
	InteractiveAXNodes int
	SpeechAboutScreen  bool
	ActionActive       bool
	MotionActive       bool
}

type AdaptiveFPSDecision struct {
	State     AdaptiveFPSState
	TargetFPS int
	EmitFrame bool
}

type fpsBucket struct {
	rate       int
	tokens     float64
	lastRefill time.Time
}

func newFPSBucket(rate int, now time.Time) *fpsBucket {
	return &fpsBucket{
		rate:       rate,
		tokens:     1.0,
		lastRefill: now,
	}
}

func (b *fpsBucket) allow(rate int, now time.Time) bool {
	if rate <= 0 {
		return false
	}
	if b.rate != rate {
		b.rate = rate
		b.tokens = min(b.tokens, 1.0)
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens = min(1.0, b.tokens+elapsed*float64(rate))
		b.lastRefill = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

type AdaptiveFPSGate struct {
	cfg           AdaptiveFPSConfig
	state         AdaptiveFPSState
	motionUntil   time.Time
	motionStarted time.Time
	bucket        *fpsBucket
}

func NewAdaptiveFPSGate(cfg AdaptiveFPSConfig, now time.Time) *AdaptiveFPSGate {
	norm := normalizeAdaptiveFPSConfig(cfg)
	return &AdaptiveFPSGate{
		cfg:    norm,
		state:  AdaptiveStateIdle,
		bucket: newFPSBucket(norm.ActiveFPS, now),
	}
}

func (g *AdaptiveFPSGate) State() AdaptiveFPSState {
	if g == nil {
		return AdaptiveStateIdle
	}
	return g.state
}

func (g *AdaptiveFPSGate) Evaluate(now time.Time, sig *AdaptiveFPSSignal) AdaptiveFPSDecision {
	if g == nil || sig == nil {
		return AdaptiveFPSDecision{State: AdaptiveStateIdle}
	}
	prevState := g.state
	if sig.MotionActive {
		if g.motionStarted.IsZero() {
			g.motionStarted = now
			g.motionUntil = now.Add(g.cfg.MotionBurstDuration)
		}
	} else {
		g.motionStarted = time.Time{}
		g.motionUntil = time.Time{}
	}

	if !g.motionUntil.IsZero() && now.Before(g.motionUntil) {
		g.state = AdaptiveStateMotionVerify
		emit := sig.FrameChanged && g.bucket.allow(g.cfg.MotionBurstFPS, now)
		return AdaptiveFPSDecision{
			State:     AdaptiveStateMotionVerify,
			TargetFPS: g.cfg.MotionBurstFPS,
			EmitFrame: emit,
		}
	}

	if !sig.FrameChanged && !sig.SpeechAboutScreen && !sig.ActionActive {
		g.state = AdaptiveStateIdle
		return AdaptiveFPSDecision{State: AdaptiveStateIdle}
	}

	if sig.InteractiveAXNodes >= MinInteractiveAXNodesForTree && !sig.SpeechAboutScreen && (sig.AXDiffChanged || !sig.FrameChanged) {
		g.state = AdaptiveStateAXSufficient
		return AdaptiveFPSDecision{State: AdaptiveStateAXSufficient}
	}

	g.state = AdaptiveStateActiveVisual
	enteredSpeechVisual := sig.SpeechAboutScreen && prevState != AdaptiveStateActiveVisual
	emit := (sig.FrameChanged || enteredSpeechVisual) && g.bucket.allow(g.cfg.ActiveFPS, now)
	return AdaptiveFPSDecision{
		State:     AdaptiveStateActiveVisual,
		TargetFPS: g.cfg.ActiveFPS,
		EmitFrame: emit,
	}
}

type AstralFrameTick struct {
	Snapshot          *AccessibilitySnapshot
	FrameChanged      bool
	JPEGBytes         []byte
	Width             uint16
	Height            uint16
	SpeechAboutScreen bool
	ActionActive      bool
	MotionActive      bool
}

type AstralTickOutcome struct {
	AXDiff       AXDiff
	AXDiffJSON   []byte
	FPSDecision  AdaptiveFPSDecision
	FrameEmitted bool
	TaintMarked  bool
}

type AstralCoordinatorDeps struct {
	FPS           AdaptiveFPSConfig
	TaintRecorder SessionTaintRecorder
	TalkBridge    TalkBridge
	Hub           *turn.SessionHub
	Now           func() time.Time
}

type AstralBindInput struct {
	SessionID             string
	OwnerID               string
	ConversationSessionID string
	TalkSessionID         string
	Mode                  SessionMode
}

type astralSessionState struct {
	ownerID               string
	conversationSessionID string
	talkSessionID         string
	mode                  SessionMode
	lastSnapshot          *AccessibilitySnapshot
	gate                  *AdaptiveFPSGate
	frameSeq              uint32
	tainted               bool
	lastFPSState          AdaptiveFPSState
}

type AstralCoordinator struct {
	taintRecorder SessionTaintRecorder
	talkBridge    TalkBridge
	hub           *turn.SessionHub
	fpsCfg        AdaptiveFPSConfig
	now           func() time.Time

	mu       sync.Mutex
	sessions map[string]*astralSessionState
}

func NewAstralCoordinator(deps *AstralCoordinatorDeps) *AstralCoordinator {
	var d AstralCoordinatorDeps
	if deps != nil {
		d = *deps
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &AstralCoordinator{
		taintRecorder: d.TaintRecorder,
		talkBridge:    d.TalkBridge,
		hub:           d.Hub,
		fpsCfg:        normalizeAdaptiveFPSConfig(d.FPS),
		now:           d.Now,
		sessions:      make(map[string]*astralSessionState),
	}
}

func (c *AstralCoordinator) BindSession(in *AstralBindInput) {
	if c == nil || in == nil || strings.TrimSpace(in.SessionID) == "" {
		return
	}
	now := c.now().UTC()
	c.mu.Lock()
	c.sessions[in.SessionID] = &astralSessionState{
		ownerID:               in.OwnerID,
		conversationSessionID: in.ConversationSessionID,
		talkSessionID:         strings.TrimSpace(in.TalkSessionID),
		mode:                  in.Mode,
		gate:                  NewAdaptiveFPSGate(c.fpsCfg, now),
		lastFPSState:          AdaptiveStateIdle,
	}
	c.mu.Unlock()
}

func (c *AstralCoordinator) UpdateMode(sessionID string, mode SessionMode) {
	if c == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	c.mu.Lock()
	st := c.sessions[sessionID]
	var ownerID string
	if st != nil {
		st.mode = mode
		ownerID = st.ownerID
	}
	c.mu.Unlock()
	if ownerID != "" && c.hub != nil {
		if payload, mErr := json.Marshal(struct {
			SessionID string      `json:"session_id"`
			Mode      SessionMode `json:"mode"`
		}{
			SessionID: sessionID,
			Mode:      mode,
		}); mErr == nil {
			c.hub.Publish(ownerID, &turn.HubFrame{
				Stream:    turn.HubStreamDesktop,
				Type:      "astral.overlay.state",
				SessionID: sessionID,
				Payload:   payload,
			})
		}
	}
}

func (c *AstralCoordinator) UnbindSession(sessionID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.sessions, sessionID)
	c.mu.Unlock()
}

func (c *AstralCoordinator) ProcessFrameTick(ctx context.Context, sessionID string, tick *AstralFrameTick) (AstralTickOutcome, error) {
	if c == nil || tick == nil || strings.TrimSpace(sessionID) == "" {
		return AstralTickOutcome{}, Errorf(ErrorCodeInvalidArgument, "session_id and tick are required")
	}

	now := c.now().UTC()
	c.mu.Lock()
	st := c.sessions[sessionID]
	if st == nil {
		c.mu.Unlock()
		return AstralTickOutcome{}, Errorf(ErrorCodeSessionNotFound, "astral session is not bound")
	}
	prevSnap := st.lastSnapshot
	diff, diffJSON, err := ComputeAXDiff(prevSnap, tick.Snapshot)
	if err != nil {
		c.mu.Unlock()
		return AstralTickOutcome{}, err
	}
	if tick.Snapshot != nil {
		st.lastSnapshot = tick.Snapshot
	}
	decision := st.gate.Evaluate(now, &AdaptiveFPSSignal{
		FrameChanged:       tick.FrameChanged,
		AXDiffChanged:      diff.HasChanges(),
		InteractiveAXNodes: diff.InteractiveCount,
		SpeechAboutScreen:  tick.SpeechAboutScreen,
		ActionActive:       tick.ActionActive,
		MotionActive:       tick.MotionActive,
	})
	fpsChanged := decision.State != st.lastFPSState
	st.lastFPSState = decision.State
	ownerID := st.ownerID
	convSessionID := st.conversationSessionID
	talkSessionID := st.talkSessionID
	needTaint := decision.EmitFrame && len(tick.JPEGBytes) > 0 && !st.tainted
	var seq uint32
	if decision.EmitFrame && len(tick.JPEGBytes) > 0 {
		st.frameSeq++
		seq = st.frameSeq
	}
	c.mu.Unlock()

	if fpsChanged && c.hub != nil && ownerID != "" {
		if payload, mErr := json.Marshal(struct {
			SessionID string           `json:"session_id"`
			State     AdaptiveFPSState `json:"state"`
			TargetFPS int              `json:"target_fps"`
		}{
			SessionID: sessionID,
			State:     decision.State,
			TargetFPS: decision.TargetFPS,
		}); mErr == nil {
			c.hub.Publish(ownerID, &turn.HubFrame{
				Stream:    turn.HubStreamDesktop,
				Type:      "astral.adaptive.fps",
				SessionID: sessionID,
				Payload:   payload,
			})
		}
	}

	outcome := AstralTickOutcome{
		AXDiff:      diff,
		AXDiffJSON:  diffJSON,
		FPSDecision: decision,
	}

	if !decision.EmitFrame || len(tick.JPEGBytes) == 0 {
		return outcome, nil
	}

	if len(tick.JPEGBytes) > MaxAstralFrameBytes {
		return AstralTickOutcome{}, Errorf(ErrorCodeInvalidArgument, "astral vision frame exceeds 128 KiB limit")
	}
	if tick.Width < 1 || tick.Height < 1 || tick.Width > MaxAstralFrameDimension || tick.Height > MaxAstralFrameDimension {
		return AstralTickOutcome{}, Errorf(ErrorCodeInvalidArgument, "astral vision frame dimensions must be between 1 and 1024")
	}

	if needTaint {
		if c.taintRecorder == nil {
			return AstralTickOutcome{}, Errorf(ErrorCodeCapabilityUnavailable, "vision taint recorder is unavailable")
		}
		if strings.TrimSpace(convSessionID) == "" {
			return AstralTickOutcome{}, Errorf(ErrorCodeInvalidArgument, "conversation_session_id is required to record vision taint")
		}
		if taintErr := c.taintRecorder.RecordSessionTaint(ctx, convSessionID, turn.TaintMark{
			Source:    turn.TaintSourceLiveVision,
			Detail:    "astral_live_vision_frame",
			Principal: ownerID,
		}); taintErr != nil {
			return AstralTickOutcome{}, Wrapf(ErrorCodeStorageFailed, taintErr, "persist astral vision taint")
		}
		c.mu.Lock()
		if cur := c.sessions[sessionID]; cur != nil {
			cur.tainted = true
		}
		c.mu.Unlock()
		outcome.TaintMarked = true
	}

	if talkSessionID != "" {
		if c.talkBridge == nil {
			return AstralTickOutcome{}, Errorf(ErrorCodeCapabilityUnavailable, "talk screen-share bridge is unavailable")
		}
		if pushErr := c.talkBridge.PushScreenShareFrame(ctx, ownerID, talkSessionID, tick.JPEGBytes, tick.Width, tick.Height, seq); pushErr != nil {
			return AstralTickOutcome{}, pushErr
		}
	}
	outcome.FrameEmitted = true
	return outcome, nil
}
