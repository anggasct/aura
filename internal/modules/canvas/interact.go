package canvas

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	FrameTypeCanvasInteract      = "canvas.interact"
	FrameTypeInteractionRecorded = "canvas.interaction.recorded"
)

type OperationPolicy struct {
	Exists         bool
	ExposedOnChat  bool
	RequiresUnlock bool
}

type OperationInspector interface {
	InspectOperation(operationID string) OperationPolicy
	ExecuteChatOperation(ctx context.Context, ownerID, sessionID, agentID, operationID string, input json.RawMessage) (json.RawMessage, error)
}

type InteractionEvent struct {
	InteractionID string           `json:"interaction_id"`
	PanelID       string           `json:"panel_id"`
	PanelVersion  int64            `json:"panel_version"`
	ActionID      string           `json:"action_id"`
	Tainted       bool             `json:"tainted"`
	TaintSource   turn.TaintSource `json:"taint_source,omitempty"`
	SubmittedTurn bool             `json:"submitted_turn"`
	OperationID   string           `json:"operation_id,omitempty"`
}

type InteractionEventRecorder interface {
	RecordCanvasInteraction(ctx context.Context, ownerID, sessionID string, ev *InteractionEvent) error
}

type PresentA2UIInput struct {
	PanelID   string
	OwnerID   string
	SessionID string
	Scope     string
	AgentID   string
	Kind      PanelKind
	Title     string
	Subtitle  string
	Status    PanelStatus
	Pinned    bool
	Tainted   bool
	Blueprint json.RawMessage
}

type PresentMCPAppInput struct {
	PanelID     string
	OwnerID     string
	SessionID   string
	Scope       string
	AgentID     string
	Kind        PanelKind
	Title       string
	Subtitle    string
	Status      PanelStatus
	Pinned      bool
	MCPServer   string
	ResourceURI string
}

type InteractRequest struct {
	PanelVersion   int64           `json:"panel_version"`
	ActionID       string          `json:"action_id"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	BridgeNonce    string          `json:"bridge_nonce,omitempty"`
	OperationID    string          `json:"operation_id,omitempty"`
}

type InteractResult struct {
	InteractionID   string           `json:"interaction_id"`
	Panel           Panel            `json:"panel"`
	PanelVersion    int64            `json:"panel_version"`
	ActionID        string           `json:"action_id"`
	SubmittedTurn   bool             `json:"submitted_turn"`
	SessionID       string           `json:"session_id"`
	Tainted         bool             `json:"tainted"`
	TaintSource     turn.TaintSource `json:"taint_source,omitempty"`
	UnlockRequired  bool             `json:"unlock_required,omitempty"`
	OperationID     string           `json:"operation_id,omitempty"`
	OperationInput  json.RawMessage  `json:"operation_input,omitempty"`
	OperationResult json.RawMessage  `json:"operation_result,omitempty"`
	CreatedAt       time.Time        `json:"created_at"`
}

func generateInteractionID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", wrapError(ErrorCodeUnavailable, "generate canvas interaction id", err)
	}
	return "int_" + hex.EncodeToString(buf[:]), nil
}

func computeInteractDigest(panelID string, panelVersion int64, actionID, operationID string, canonicalPayload []byte) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%d\x00%s\x00%s\x00", panelID, panelVersion, actionID, operationID)
	_, _ = h.Write(canonicalPayload)
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalizePayload(raw json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte(`{}`), nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, errorf(ErrorCodeInvalidSpec, "payload must be a JSON object")
	}
	return json.Marshal(obj)
}

func (s *Service) PresentA2UITx(ctx context.Context, in *PresentA2UIInput) (Panel, error) {
	if s == nil || s.store == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if in == nil {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "present_a2ui input must not be nil")
	}
	if !s.cfg.A2UIEnabled {
		return Panel{}, errorf(ErrorCodeForbidden, "canvas a2ui panels are disabled")
	}
	panelID := strings.TrimSpace(in.PanelID)
	if panelID == "" {
		generated, err := generatePanelID()
		if err != nil {
			return Panel{}, err
		}
		panelID = generated
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
		sessionID = ""
	}
	kind := in.Kind
	if kind == "" {
		kind = PanelKindDashboard
	}
	status := in.Status
	if status == "" {
		status = PanelStatusActive
	}
	now := s.now().UTC()
	panel := Panel{
		ID:            panelID,
		OwnerID:       strings.TrimSpace(in.OwnerID),
		SessionID:     sessionID,
		AgentID:       cmp.Or(strings.TrimSpace(in.AgentID), "main"),
		SchemaVersion: SchemaVersionA2UI,
		Kind:          kind,
		Title:         in.Title,
		Subtitle:      in.Subtitle,
		Status:        status,
		Pinned:        in.Pinned,
		Tainted:       in.Tainted,
		Components:    []Component{},
		Blueprint:     in.Blueprint,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	return s.store.UpsertWithConfig(ctx, &panel, &s.cfg)
}

func (s *Service) PresentA2UI(ctx context.Context, in *PresentA2UIInput) (Panel, error) {
	panel, err := s.PresentA2UITx(ctx, in)
	if err != nil {
		return Panel{}, err
	}
	s.BroadcastPanel(ctx, &panel)
	return panel, nil
}

func (s *Service) PresentMCPAppTx(ctx context.Context, in *PresentMCPAppInput) (Panel, error) {
	if s == nil || s.store == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if in == nil {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "present_mcp_app input must not be nil")
	}
	if !s.cfg.MCPAppsEnabled {
		return Panel{}, errorf(ErrorCodeForbidden, "canvas mcp apps are disabled")
	}
	if s.mcpApps == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "mcp app provider is unavailable")
	}
	serverName := strings.TrimSpace(in.MCPServer)
	resourceURI := strings.TrimSpace(in.ResourceURI)
	if serverName == "" || resourceURI == "" {
		return Panel{}, errorf(ErrorCodeInvalidSpec, "mcp_server and resource_uri are required")
	}
	if !strings.HasPrefix(strings.ToLower(resourceURI), "ui://") {
		return Panel{}, errorf(ErrorCodeInvalidSpec, "resource_uri must use ui:// scheme")
	}
	res, err := s.mcpApps.ReadUIResource(ctx, serverName, resourceURI)
	if err != nil {
		return Panel{}, err
	}
	desc, err := SanitizeMCPAppHTML(serverName, resourceURI, res.HTML, res.AllowedActions, s.cfg.MCPAppMaxHTMLBytes)
	if err != nil {
		return Panel{}, err
	}
	panelID := strings.TrimSpace(in.PanelID)
	if panelID == "" {
		generated, err := generatePanelID()
		if err != nil {
			return Panel{}, err
		}
		panelID = generated
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
		sessionID = ""
	}
	kind := in.Kind
	if kind == "" {
		kind = PanelKindDashboard
	}
	status := in.Status
	if status == "" {
		status = PanelStatusActive
	}
	now := s.now().UTC()
	panel := Panel{
		ID:            panelID,
		OwnerID:       strings.TrimSpace(in.OwnerID),
		SessionID:     sessionID,
		AgentID:       cmp.Or(strings.TrimSpace(in.AgentID), "main"),
		SchemaVersion: SchemaVersionMCPApp,
		Kind:          kind,
		Title:         in.Title,
		Subtitle:      in.Subtitle,
		Status:        status,
		Pinned:        in.Pinned,
		Tainted:       true,
		MCPServer:     serverName,
		ResourceURI:   resourceURI,
		Components:    []Component{},
		MCPApp:        &desc,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	return s.store.UpsertWithConfig(ctx, &panel, &s.cfg)
}

func (s *Service) PresentMCPApp(ctx context.Context, in *PresentMCPAppInput) (Panel, error) {
	panel, err := s.PresentMCPAppTx(ctx, in)
	if err != nil {
		return Panel{}, err
	}
	s.BroadcastPanel(ctx, &panel)
	return panel, nil
}

type idempotencyGate struct {
	mu    sync.Mutex
	locks map[string]*idempotencyLockEntry
}

type idempotencyLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (g *idempotencyGate) lock(key string) func() {
	g.mu.Lock()
	if g.locks == nil {
		g.locks = make(map[string]*idempotencyLockEntry)
	}
	entry, ok := g.locks[key]
	if !ok {
		entry = &idempotencyLockEntry{}
		g.locks[key] = entry
	}
	entry.refs++
	g.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		g.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(g.locks, key)
		}
		g.mu.Unlock()
	}
}

func (s *Service) Interact(ctx context.Context, ownerID, panelID string, req *InteractRequest) (InteractResult, error) {
	res, replayed, err := s.InteractTx(ctx, ownerID, panelID, req)
	if err != nil {
		return InteractResult{}, err
	}
	if !replayed {
		s.BroadcastInteractionRecorded(ctx, &res)
	}
	return res, nil
}

func (s *Service) InteractTx(ctx context.Context, ownerID, panelID string, req *InteractRequest) (InteractResult, bool, error) {
	if s == nil || s.store == nil {
		return InteractResult{}, false, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if req == nil {
		return InteractResult{}, false, errorf(ErrorCodeInvalidArgument, "canvas interact request must not be nil")
	}
	trimmedOwner := strings.TrimSpace(ownerID)
	trimmedPanel := strings.TrimSpace(panelID)
	actionID := strings.TrimSpace(req.ActionID)
	if trimmedOwner == "" || trimmedPanel == "" {
		return InteractResult{}, false, errorf(ErrorCodeInvalidArgument, "owner_id and panel_id are required")
	}
	if actionID == "" {
		return InteractResult{}, false, errorf(ErrorCodeInvalidSpec, "action_id is required")
	}
	if isReservedActionID(actionID) {
		return InteractResult{}, false, errorf(ErrorCodeForbidden, "action_id %q is reserved for system chrome", actionID)
	}
	if req.PanelVersion < 1 {
		return InteractResult{}, false, errorf(ErrorCodeInvalidSpec, "panel_version must be >= 1")
	}
	canonicalPayload, err := canonicalizePayload(req.Payload)
	if err != nil {
		return InteractResult{}, false, err
	}
	reqOpID := strings.TrimSpace(req.OperationID)
	digest := computeInteractDigest(trimmedPanel, req.PanelVersion, actionID, reqOpID, canonicalPayload)
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey != "" {
		unlock := s.idemGate.lock(trimmedOwner + "\x00" + idemKey)
		defer unlock()
		existing, found, lookupErr := s.store.GetInteractionByIdempotencyKey(ctx, trimmedOwner, idemKey)
		if lookupErr != nil {
			return InteractResult{}, false, lookupErr
		}
		if found {
			if existing.RequestDigest != digest {
				return InteractResult{}, false, errorf(ErrorCodeIdempotencyConflict, "idempotency key %q reused with different payload", idemKey)
			}
			var cached InteractResult
			if unmarshalErr := json.Unmarshal([]byte(existing.ResultJSON), &cached); unmarshalErr != nil {
				return InteractResult{}, false, storageErr("decode cached canvas interaction result", unmarshalErr)
			}
			return cached, true, nil
		}
	}

	panel, err := s.store.Get(ctx, trimmedOwner, trimmedPanel)
	if err != nil {
		return InteractResult{}, false, err
	}
	if panel.Version != req.PanelVersion {
		return InteractResult{}, false, errorf(ErrorCodeVersionConflict, "panel version conflict: expected %d, actual %d", req.PanelVersion, panel.Version)
	}

	var (
		tainted         bool
		taintSource     turn.TaintSource
		taintDetail     string
		submittedTurn   bool
		unlockRequired  bool
		operationID     string
		operationInput  json.RawMessage
		operationResult json.RawMessage
		resolvedSession = cmp.Or(strings.TrimSpace(req.SessionID), panel.SessionID)
	)

	switch panel.SchemaVersion {
	case SchemaVersionA2UI:
		bp, parseErr := ParseA2UIBlueprint(panel.Blueprint)
		if parseErr != nil {
			return InteractResult{}, false, parseErr
		}
		action, found := FindA2UIAction(&bp, actionID)
		if !found {
			return InteractResult{}, false, errorf(ErrorCodeNotFound, "action %q not found on panel %q", actionID, trimmedPanel)
		}
		if _, valErr := ValidateCallbackPayload(action.CallbackSchema, canonicalPayload); valErr != nil {
			return InteractResult{}, false, valErr
		}
		declaredOpID := strings.TrimSpace(action.OperationID)
		if reqOpID != "" && reqOpID != declaredOpID {
			if panel.Tainted {
				return InteractResult{}, false, errorf(ErrorCodeTaintedOpDenied, "direct operation execution is denied on tainted panels")
			}
			return InteractResult{}, false, errorf(ErrorCodeForbidden, "operation_id %q is not declared on action %q", reqOpID, actionID)
		}
		opID := declaredOpID
		switch {
		case panel.Tainted:
			if opID != "" {
				return InteractResult{}, false, errorf(ErrorCodeTaintedOpDenied, "direct operation execution is denied on tainted panels")
			}
			tainted = true
			taintSource = turn.TaintSourceCanvasInteraction
			taintDetail = panel.ID + ":" + actionID
			if s.turns == nil {
				return InteractResult{}, false, errorf(ErrorCodeUnavailable, "turn runtime is unavailable for canvas interactions")
			}
			prompt := formatInteractionPrompt(&panel, actionID, action.Prompt, canonicalPayload)
			sessID, submitErr := s.turns.SubmitPrompt(ctx, &PromptTurnRequest{
				OwnerID:          trimmedOwner,
				SessionID:        resolvedSession,
				AgentID:          panel.AgentID,
				Prompt:           prompt,
				InputTainted:     true,
				InputTaintSource: taintSource,
				InputTaintDetail: taintDetail,
			})
			if submitErr != nil {
				return InteractResult{}, false, submitErr
			}
			resolvedSession = sessID
			submittedTurn = true
		case opID != "":
			if s.ops == nil {
				return InteractResult{}, false, errorf(ErrorCodeUnavailable, "operation inspector is unavailable")
			}
			policy := s.ops.InspectOperation(opID)
			if !policy.Exists || !policy.ExposedOnChat {
				return InteractResult{}, false, errorf(ErrorCodeForbidden, "operation %q is not exposed for canvas callbacks", opID)
			}
			operationID = opID
			operationInput = json.RawMessage(canonicalPayload)
			if policy.RequiresUnlock {
				unlockRequired = true
			} else {
				opOut, execErr := s.ops.ExecuteChatOperation(ctx, trimmedOwner, resolvedSession, panel.AgentID, opID, operationInput)
				if execErr != nil {
					return InteractResult{}, false, execErr
				}
				operationResult = opOut
			}
		default:
			tainted = true
			taintSource = turn.TaintSourceCanvasInteraction
			taintDetail = panel.ID + ":" + actionID
			if s.turns == nil {
				return InteractResult{}, false, errorf(ErrorCodeUnavailable, "turn runtime is unavailable for canvas interactions")
			}
			prompt := formatInteractionPrompt(&panel, actionID, action.Prompt, canonicalPayload)
			sessID, submitErr := s.turns.SubmitPrompt(ctx, &PromptTurnRequest{
				OwnerID:          trimmedOwner,
				SessionID:        resolvedSession,
				AgentID:          panel.AgentID,
				Prompt:           prompt,
				InputTainted:     true,
				InputTaintSource: taintSource,
				InputTaintDetail: taintDetail,
			})
			if submitErr != nil {
				return InteractResult{}, false, submitErr
			}
			resolvedSession = sessID
			submittedTurn = true
		}

	case SchemaVersionMCPApp:
		if reqOpID != "" {
			return InteractResult{}, false, errorf(ErrorCodeTaintedOpDenied, "direct operation execution is denied on mcp_app panels")
		}
		if panel.MCPApp == nil {
			return InteractResult{}, false, errorf(ErrorCodeForbidden, "mcp app descriptor is missing")
		}
		expectedNonce := strings.TrimSpace(panel.MCPApp.BridgeNonce)
		providedNonce := strings.TrimSpace(req.BridgeNonce)
		if expectedNonce == "" || providedNonce == "" || subtle.ConstantTimeCompare([]byte(expectedNonce), []byte(providedNonce)) != 1 {
			return InteractResult{}, false, errorf(ErrorCodeForbidden, "missing or invalid mcp app bridge nonce")
		}
		if len(panel.MCPApp.AllowedActions) > 0 && !slices.Contains(panel.MCPApp.AllowedActions, actionID) {
			return InteractResult{}, false, errorf(ErrorCodeForbidden, "action %q is not declared in mcp app allowed_actions", actionID)
		}
		if !s.mcpLimiter.Allow(trimmedOwner+"\x00"+panel.ID, s.now().UTC()) {
			return InteractResult{}, false, errorf(ErrorCodeMCPBridgeRateLimited, "mcp app bridge rate limit exceeded")
		}
		tainted = true
		taintSource = turn.TaintSourceMCPApp
		taintDetail = panel.MCPServer + ":" + actionID
		if s.turns == nil {
			return InteractResult{}, false, errorf(ErrorCodeUnavailable, "turn runtime is unavailable for mcp app interactions")
		}
		prompt := formatInteractionPrompt(&panel, actionID, "", canonicalPayload)
		sessID, submitErr := s.turns.SubmitPrompt(ctx, &PromptTurnRequest{
			OwnerID:          trimmedOwner,
			SessionID:        resolvedSession,
			AgentID:          panel.AgentID,
			Prompt:           prompt,
			InputTainted:     true,
			InputTaintSource: taintSource,
			InputTaintDetail: taintDetail,
		})
		if submitErr != nil {
			return InteractResult{}, false, submitErr
		}
		resolvedSession = sessID
		submittedTurn = true

	default:
		return InteractResult{}, false, errorf(ErrorCodeInvalidSpec, "panel %q uses schema_version %q which does not support /interact", panel.ID, panel.SchemaVersion)
	}

	interactionID, err := generateInteractionID()
	if err != nil {
		return InteractResult{}, false, err
	}
	now := s.now().UTC()
	res := InteractResult{
		InteractionID:   interactionID,
		Panel:           panel,
		PanelVersion:    panel.Version,
		ActionID:        actionID,
		SubmittedTurn:   submittedTurn,
		SessionID:       resolvedSession,
		Tainted:         tainted,
		TaintSource:     taintSource,
		UnlockRequired:  unlockRequired,
		OperationID:     operationID,
		OperationInput:  operationInput,
		OperationResult: operationResult,
		CreatedAt:       now,
	}
	rawResult, err := json.Marshal(&res)
	if err != nil {
		return InteractResult{}, false, wrapError(ErrorCodeStorageFailed, "marshal canvas interaction result", err)
	}
	if err := s.store.RecordInteraction(ctx, &InteractionRecord{
		ID:             interactionID,
		PanelID:        panel.ID,
		OwnerID:        trimmedOwner,
		PanelVersion:   panel.Version,
		ActionID:       actionID,
		IdempotencyKey: idemKey,
		RequestDigest:  digest,
		PayloadJSON:    string(canonicalPayload),
		ResultJSON:     string(rawResult),
		Tainted:        tainted,
		TaintSource:    taintSource,
		CreatedAt:      now,
	}); err != nil {
		if idemKey != "" && fault.HasCode(err, sqlite.ErrorCodeConstraintUnique) {
			existing, found, lookupErr := s.store.GetInteractionByIdempotencyKey(ctx, trimmedOwner, idemKey)
			if lookupErr == nil && found {
				if existing.RequestDigest != digest {
					return InteractResult{}, false, errorf(ErrorCodeIdempotencyConflict, "idempotency key %q reused with different payload", idemKey)
				}
				var cached InteractResult
				if unmarshalErr := json.Unmarshal([]byte(existing.ResultJSON), &cached); unmarshalErr == nil {
					return cached, true, nil
				}
			}
		}
		return InteractResult{}, false, err
	}
	if s.events != nil && strings.TrimSpace(resolvedSession) != "" {
		if recErr := s.events.RecordCanvasInteraction(ctx, trimmedOwner, resolvedSession, &InteractionEvent{
			InteractionID: interactionID,
			PanelID:       panel.ID,
			PanelVersion:  panel.Version,
			ActionID:      actionID,
			Tainted:       tainted,
			TaintSource:   taintSource,
			SubmittedTurn: submittedTurn,
			OperationID:   operationID,
		}); recErr != nil {
			s.logger.WarnContext(ctx, "failed to record canvas interaction session event", "component", "canvas", "panel_id", panel.ID, "error", recErr)
		}
	}
	return res, false, nil
}

func formatInteractionPrompt(panel *Panel, actionID, customPrompt string, canonicalPayload []byte) string {
	if strings.TrimSpace(customPrompt) != "" {
		return fmt.Sprintf("%s\n[canvas panel=%s action=%s payload=%s]", customPrompt, panel.ID, actionID, string(canonicalPayload))
	}
	return fmt.Sprintf("Canvas interaction on panel %q (%s) action %q: %s", panel.Title, panel.ID, actionID, string(canonicalPayload))
}

func (s *Service) BroadcastInteractionRecorded(ctx context.Context, res *InteractResult) {
	if s == nil || s.broadcaster == nil || res == nil {
		return
	}
	raw, err := json.Marshal(struct {
		InteractionID  string           `json:"interaction_id"`
		PanelID        string           `json:"panel_id"`
		PanelVersion   int64            `json:"panel_version"`
		ActionID       string           `json:"action_id"`
		SessionID      string           `json:"session_id"`
		SubmittedTurn  bool             `json:"submitted_turn"`
		Tainted        bool             `json:"tainted"`
		TaintSource    turn.TaintSource `json:"taint_source,omitempty"`
		UnlockRequired bool             `json:"unlock_required,omitempty"`
		OperationID    string           `json:"operation_id,omitempty"`
		CreatedAt      time.Time        `json:"created_at"`
	}{
		InteractionID:  res.InteractionID,
		PanelID:        res.Panel.ID,
		PanelVersion:   res.PanelVersion,
		ActionID:       res.ActionID,
		SessionID:      res.SessionID,
		SubmittedTurn:  res.SubmittedTurn,
		Tainted:        res.Tainted,
		TaintSource:    res.TaintSource,
		UnlockRequired: res.UnlockRequired,
		OperationID:    res.OperationID,
		CreatedAt:      res.CreatedAt,
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to marshal canvas interaction frame", "component", "canvas", "error", err)
		return
	}
	s.broadcaster.Publish(res.Panel.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamCanvas,
		Type:      FrameTypeInteractionRecorded,
		SessionID: res.SessionID,
		Payload:   raw,
	})
}
