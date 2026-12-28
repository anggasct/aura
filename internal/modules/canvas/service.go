package canvas

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	FrameTypePanelUpserted  = "canvas.panel.upserted"
	FrameTypePanelDismissed = "canvas.panel.dismissed"
	FrameTypeCanvasAction   = "canvas.action"
)

type Broadcaster interface {
	Publish(ownerID string, frame *turn.HubFrame) turn.HubFrame
}

type PromptTurnRequest struct {
	OwnerID          string
	SessionID        string
	AgentID          string
	Prompt           string
	InputTainted     bool
	InputTaintSource turn.TaintSource
	InputTaintDetail string
	// ResultTools are offered to the turn so it can report its result.
	ResultTools []string
	// TurnID is set by the submitter.
	TurnID string
}

type TurnSubmitter interface {
	SubmitPrompt(ctx context.Context, req *PromptTurnRequest) (resolvedSessionID string, err error)
}

type ServiceDeps struct {
	Store          *SQLiteStore
	Config         *Config
	Broadcaster    Broadcaster
	Turns          TurnSubmitter
	MCPApps        MCPAppProvider
	Operations     OperationInspector
	Events         InteractionEventRecorder
	Schedules      ViewSchedulePort
	RenewalExec    ViewRenewalExecutor
	Notifier       ViewNotifier
	AppReadOnly    AppReadOnlyChecker
	MonthlyBudget  OwnerMonthlyBudgetReader
	SessionCreator ViewSessionCreator
	ToolUse        ViewToolUseReader
	Now            func() time.Time
	Logger         *slog.Logger
}

type Service struct {
	store          *SQLiteStore
	cfg            Config
	broadcaster    Broadcaster
	turns          TurnSubmitter
	mcpApps        MCPAppProvider
	ops            OperationInspector
	events         InteractionEventRecorder
	schedules      ViewSchedulePort
	renewalExec    ViewRenewalExecutor
	notifier       ViewNotifier
	appReadOnly    AppReadOnlyChecker
	monthlyBudget  OwnerMonthlyBudgetReader
	sessionCreator ViewSessionCreator
	toolUse        ViewToolUseReader
	idemGate       idempotencyGate
	mcpLimiter     *mcpBridgeRateLimiter
	renewalMu      sync.Mutex
	activeRenewals map[string]renewalHandle
	changeMu       sync.Mutex
	pendingChanges map[string]viewChange
	proposalMu     sync.Mutex
	proposedPanels map[string]time.Time
	keepIdemMu     sync.Mutex
	keepIdem       map[string]string
	submitIdemMu   sync.Mutex
	submitIdem     map[string]SubmitViewActionResult
	now            func() time.Time
	logger         *slog.Logger
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "canvas service requires a store")
	}
	cfg := DefaultConfig()
	if deps.Config != nil {
		cfg = deps.Config.WithDefaults()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store:          deps.Store,
		cfg:            cfg,
		broadcaster:    deps.Broadcaster,
		turns:          deps.Turns,
		mcpApps:        deps.MCPApps,
		ops:            deps.Operations,
		events:         deps.Events,
		schedules:      deps.Schedules,
		renewalExec:    deps.RenewalExec,
		notifier:       deps.Notifier,
		appReadOnly:    deps.AppReadOnly,
		monthlyBudget:  deps.MonthlyBudget,
		sessionCreator: deps.SessionCreator,
		toolUse:        deps.ToolUse,
		mcpLimiter:     newMCPBridgeRateLimiter(serverMCPBridgeRateLimitPerMin, serverMCPBridgeRateWindowSeconds*time.Second),
		activeRenewals: make(map[string]renewalHandle),
		proposedPanels: make(map[string]time.Time),
		keepIdem:       make(map[string]string),
		submitIdem:     make(map[string]SubmitViewActionResult),
		now:            nowFn,
		logger:         logger,
	}, nil
}

func generatePanelID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", wrapError(ErrorCodeUnavailable, "generate canvas panel id", err)
	}
	return "pnl_" + hex.EncodeToString(buf[:]), nil
}

func (s *Service) PresentTx(ctx context.Context, in *PresentInput) (Panel, error) {
	if s == nil || s.store == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if in == nil {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "present input must not be nil")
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
		kind = PanelKindStatus
	}
	status := in.Status
	if status == "" {
		status = PanelStatusActive
	}
	now := s.now().UTC()
	panel := Panel{
		ID:         panelID,
		OwnerID:    strings.TrimSpace(in.OwnerID),
		SessionID:  sessionID,
		AgentID:    cmp.Or(strings.TrimSpace(in.AgentID), "main"),
		Kind:       kind,
		Title:      in.Title,
		Subtitle:   in.Subtitle,
		Status:     status,
		Pinned:     in.Pinned,
		Components: in.Components,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	return s.store.Upsert(ctx, &panel)
}

func (s *Service) Present(ctx context.Context, in *PresentInput) (Panel, error) {
	panel, err := s.PresentTx(ctx, in)
	if err != nil {
		return Panel{}, err
	}
	s.BroadcastPanel(ctx, &panel)
	return panel, nil
}

func (s *Service) UpdateTx(ctx context.Context, in *UpdateInput) (Panel, error) {
	if s == nil || s.store == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if in == nil {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "update input must not be nil")
	}
	panelID := strings.TrimSpace(in.PanelID)
	if err := ValidatePanelID(panelID); err != nil {
		return Panel{}, err
	}
	existing, err := s.store.Get(ctx, strings.TrimSpace(in.OwnerID), panelID)
	if err != nil {
		return Panel{}, err
	}
	if in.Title != nil {
		existing.Title = *in.Title
	}
	if in.Subtitle != nil {
		existing.Subtitle = *in.Subtitle
	}
	if in.Status != nil {
		existing.Status = *in.Status
	}
	if in.Pinned != nil {
		existing.Pinned = *in.Pinned
	}
	if in.HasComponents {
		existing.Components = in.Components
	}
	for i := range in.ChecklistUpdates {
		if err := applyChecklistPatch(existing.Components, &in.ChecklistUpdates[i]); err != nil {
			return Panel{}, err
		}
	}
	existing.UpdatedAt = s.now().UTC()
	return s.store.UpdateWithConfig(ctx, &existing, existing.Version, &s.cfg)
}

func (s *Service) Update(ctx context.Context, in *UpdateInput) (Panel, error) {
	panel, err := s.UpdateTx(ctx, in)
	if err != nil {
		return Panel{}, err
	}
	s.BroadcastPanel(ctx, &panel)
	return panel, nil
}

func (s *Service) DismissTx(ctx context.Context, ownerID, panelID string) (Panel, error) {
	if s == nil || s.store == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	return s.store.Dismiss(ctx, strings.TrimSpace(ownerID), strings.TrimSpace(panelID), s.now().UTC())
}

func (s *Service) Dismiss(ctx context.Context, ownerID, panelID string) (Panel, error) {
	panel, err := s.DismissTx(ctx, ownerID, panelID)
	if err != nil {
		return Panel{}, err
	}
	s.BroadcastDismissed(ctx, &panel)
	return panel, nil
}

func (s *Service) Store() *SQLiteStore {
	if s == nil {
		return nil
	}
	return s.store
}

func (s *Service) List(ctx context.Context, filter ListFilter) ([]Panel, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	return s.store.List(ctx, filter)
}

func (s *Service) Get(ctx context.Context, ownerID, panelID string) (Panel, error) {
	if s == nil || s.store == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	return s.store.Get(ctx, ownerID, panelID)
}

func (s *Service) HandleAction(ctx context.Context, ownerID, panelID string, req *ActionRequest) (ActionResult, error) {
	if s == nil || s.store == nil {
		return ActionResult{}, errorf(ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if req == nil {
		return ActionResult{}, errorf(ErrorCodeInvalidArgument, "canvas action request must not be nil")
	}
	trimmedOwner := strings.TrimSpace(ownerID)
	trimmedPanel := strings.TrimSpace(panelID)
	if trimmedOwner == "" || trimmedPanel == "" {
		return ActionResult{}, errorf(ErrorCodeInvalidArgument, "owner_id and panel_id are required")
	}
	switch req.ActionType {
	case ActionToggleChecklist:
		updated, err := s.store.ToggleChecklistItem(ctx, trimmedOwner, trimmedPanel, req.ChecklistID, req.ItemID, req.Checked, s.now().UTC())
		if err != nil {
			return ActionResult{}, err
		}
		s.BroadcastUpserted(ctx, &updated)
		return ActionResult{
			Panel:         updated,
			SubmittedTurn: false,
			SessionID:     updated.SessionID,
		}, nil
	case ActionPrompt:
		buttonID := strings.TrimSpace(req.ButtonID)
		if buttonID == "" {
			return ActionResult{}, errorf(ErrorCodeInvalidSpec, "button_id is required for prompt action")
		}
		panel, err := s.store.Get(ctx, trimmedOwner, trimmedPanel)
		if err != nil {
			return ActionResult{}, err
		}
		btn, found := findActionButton(panel.Components, buttonID)
		if !found {
			return ActionResult{}, errorf(ErrorCodeNotFound, "action button %q not found on panel %q", buttonID, trimmedPanel)
		}
		if btn.ActionType != ButtonActionPrompt || strings.TrimSpace(btn.Prompt) == "" {
			return ActionResult{}, errorf(ErrorCodeInvalidSpec, "action button %q is not a prompt action", buttonID)
		}
		if s.turns == nil {
			return ActionResult{}, errorf(ErrorCodeUnavailable, "turn runtime is unavailable for canvas prompt actions")
		}
		targetSession := cmp.Or(strings.TrimSpace(req.SessionID), panel.SessionID)
		resolvedSession, err := s.turns.SubmitPrompt(ctx, &PromptTurnRequest{
			OwnerID:   trimmedOwner,
			SessionID: targetSession,
			AgentID:   panel.AgentID,
			Prompt:    btn.Prompt,
		})
		if err != nil {
			return ActionResult{}, err
		}
		return ActionResult{
			Panel:         panel,
			SubmittedTurn: true,
			SessionID:     resolvedSession,
		}, nil
	case ActionDismiss:
		dismissed, err := s.Dismiss(ctx, trimmedOwner, trimmedPanel)
		if err != nil {
			return ActionResult{}, err
		}
		return ActionResult{
			Panel:         dismissed,
			SubmittedTurn: false,
			SessionID:     dismissed.SessionID,
		}, nil
	default:
		return ActionResult{}, errorf(ErrorCodeInvalidSpec, "unsupported canvas action_type %q", req.ActionType)
	}
}

func (s *Service) BroadcastPanel(ctx context.Context, panel *Panel) {
	if panel == nil {
		return
	}
	if panel.Status == PanelStatusDismissed {
		s.BroadcastDismissed(ctx, panel)
		return
	}
	s.BroadcastUpserted(ctx, panel)
}

func (s *Service) BroadcastUpserted(ctx context.Context, panel *Panel) {
	if s == nil || s.broadcaster == nil || panel == nil {
		return
	}
	raw, err := json.Marshal(struct {
		Panel Panel `json:"panel"`
	}{Panel: *panel})
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to marshal canvas upsert frame", "component", "canvas", "error", err)
		return
	}
	s.broadcaster.Publish(panel.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamCanvas,
		Type:      FrameTypePanelUpserted,
		SessionID: panel.SessionID,
		Payload:   raw,
	})
}

func (s *Service) BroadcastDismissed(ctx context.Context, panel *Panel) {
	if s == nil || s.broadcaster == nil || panel == nil {
		return
	}
	raw, err := json.Marshal(struct {
		PanelID   string `json:"panel_id"`
		SessionID string `json:"session_id"`
		Version   int64  `json:"version"`
	}{
		PanelID:   panel.ID,
		SessionID: panel.SessionID,
		Version:   panel.Version,
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to marshal canvas dismiss frame", "component", "canvas", "error", err)
		return
	}
	s.broadcaster.Publish(panel.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamCanvas,
		Type:      FrameTypePanelDismissed,
		SessionID: panel.SessionID,
		Payload:   raw,
	})
}

func findActionButton(components []Component, buttonID string) (ActionButton, bool) {
	for i := range components {
		comp := &components[i]
		if comp.Type != ComponentActions {
			continue
		}
		for j := range comp.Buttons {
			if comp.Buttons[j].ID == buttonID {
				return comp.Buttons[j], true
			}
		}
	}
	return ActionButton{}, false
}

func applyChecklistPatch(components []Component, patch *ChecklistUpdate) error {
	cid := strings.TrimSpace(patch.ChecklistID)
	iid := strings.TrimSpace(patch.ItemID)
	if cid == "" || iid == "" {
		return errorf(ErrorCodeInvalidSpec, "checklist_update requires checklist_id and item_id")
	}
	for i := range components {
		comp := &components[i]
		if comp.Type != ComponentChecklist || comp.ID != cid {
			continue
		}
		for j := range comp.ChecklistItems {
			item := &comp.ChecklistItems[j]
			if item.ID != iid {
				continue
			}
			if patch.Checked != nil {
				item.Checked = *patch.Checked
				if patch.Status == nil {
					if *patch.Checked {
						item.Status = ChecklistItemStatusDone
					} else {
						item.Status = ChecklistItemStatusTodo
					}
				}
			}
			if patch.Status != nil {
				if !ValidChecklistItemStatus(*patch.Status) {
					return errorf(ErrorCodeInvalidSpec, "invalid checklist item status %q", *patch.Status)
				}
				item.Status = *patch.Status
			}
			if patch.Detail != nil {
				item.Detail = *patch.Detail
			}
			return nil
		}
		return errorf(ErrorCodeNotFound, "checklist item %q not found in checklist %q", iid, cid)
	}
	return errorf(ErrorCodeNotFound, "checklist %q not found", cid)
}
