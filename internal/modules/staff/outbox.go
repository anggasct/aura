package staff

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	defaultWakeupLease        = 60 * time.Second
	defaultWakeupMaxAttempts  = 5
	defaultWakeupBatchSize    = 32
	defaultWakeupPollInterval = 2 * time.Second
	defaultReconcileInterval  = 15 * time.Second
	defaultReconcileBatchSize = 64
	defaultPruneBatchSize     = 256
)

type WakeupSweeperDeps struct {
	Store        *SQLiteStore
	Catalog      SpecialistCatalog
	Admitter     WakeupAdmitter
	Bus          *ClarificationBus
	Logger       *slog.Logger
	Now          func() time.Time
	Lease        time.Duration
	MaxAttempts  int
	BatchSize    int
	PollInterval time.Duration
}

type WakeupSweeper struct {
	store        *SQLiteStore
	catalog      SpecialistCatalog
	admitter     WakeupAdmitter
	bus          *ClarificationBus
	logger       *slog.Logger
	now          func() time.Time
	lease        time.Duration
	maxAttempts  int
	batchSize    int
	pollInterval time.Duration
	nudge        chan struct{}
}

func NewWakeupSweeper(deps *WakeupSweeperDeps) (*WakeupSweeper, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	lease := deps.Lease
	if lease <= 0 {
		lease = defaultWakeupLease
	}
	maxAttempts := deps.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultWakeupMaxAttempts
	}
	batchSize := deps.BatchSize
	if batchSize <= 0 {
		batchSize = defaultWakeupBatchSize
	}
	pollInterval := deps.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultWakeupPollInterval
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &WakeupSweeper{
		store:        deps.Store,
		catalog:      deps.Catalog,
		admitter:     deps.Admitter,
		bus:          deps.Bus,
		logger:       logger,
		now:          now,
		lease:        lease,
		maxAttempts:  maxAttempts,
		batchSize:    batchSize,
		pollInterval: pollInterval,
		nudge:        make(chan struct{}, 1),
	}, nil
}

func (w *WakeupSweeper) Nudge() {
	if w == nil || w.nudge == nil {
		return
	}
	select {
	case w.nudge <- struct{}{}:
	default:
	}
}

func (w *WakeupSweeper) Run(ctx context.Context) error {
	if w == nil || w.store == nil || w.admitter == nil {
		return Errorf(ErrorCodeInvalidArgument, "staff wakeup sweeper is not initialized")
	}
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	for {
		if _, err := w.SweepOnce(ctx); err != nil && ctx.Err() == nil {
			w.logger.WarnContext(ctx, "staff clarification wakeup sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-w.nudge:
		case <-ticker.C:
		}
	}
}

func (w *WakeupSweeper) SweepOnce(ctx context.Context) (int, error) {
	if w == nil || w.store == nil || w.admitter == nil {
		return 0, Errorf(ErrorCodeInvalidArgument, "staff wakeup sweeper is not initialized")
	}
	var excludeChildren []string
	if w.bus != nil {
		excludeChildren = w.bus.ActiveWaiters()
	}
	claimed, err := w.store.ClaimPendingWakeups(ctx, w.now().UTC(), w.lease, w.maxAttempts, w.batchSize, excludeChildren...)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for i := range claimed {
		rec := claimed[i]
		fresh, found, getErr := w.store.GetByToken(ctx, rec.TokenID)
		if getErr != nil {
			w.logger.WarnContext(ctx, "staff clarification wakeup recheck failed", "token_id", rec.TokenID, "error", getErr)
			continue
		}
		if !found || fresh.State != ClarificationStatePending || !fresh.WakeupDeliveredAt.IsZero() {
			continue
		}
		specialistName := rec.SpecialistAgentID
		if w.catalog != nil {
			if info, ok := w.catalog.Lookup(rec.SpecialistAgentID); ok && strings.TrimSpace(info.Name) != "" {
				specialistName = info.Name
			}
		}
		var replyCtx json.RawMessage
		if strings.TrimSpace(rec.ParentReplyContextJSON) != "" {
			replyCtx = json.RawMessage(rec.ParentReplyContextJSON)
		}
		req := &ClarificationWakeup{
			TokenID:          rec.TokenID,
			ChildID:          rec.ChildID,
			SpecialistID:     rec.SpecialistAgentID,
			SpecialistName:   specialistName,
			ParentSessionID:  rec.ParentSessionID,
			ParentAgentID:    rec.ParentAgentID,
			ParentOrigin:     turn.Origin(rec.ParentOrigin),
			ParentReplyCtx:   replyCtx,
			WakeupDepth:      rec.ParentWakeupDepth + 1,
			Body:             formatClarificationWakeupBody(&rec, specialistName),
			InputTainted:     true,
			InputTaintSource: turn.TaintSourceStaffClarification,
		}
		if admitErr := w.admitter.AdmitClarificationWakeup(ctx, req); admitErr != nil {
			w.logger.WarnContext(ctx, "staff clarification wakeup admit failed", "token_id", rec.TokenID, "child_id", rec.ChildID, "error", admitErr)
			continue
		}
		if markErr := w.store.MarkWakeupDeliveredIfPending(ctx, rec.TokenID, w.now().UTC()); markErr != nil {
			w.logger.WarnContext(ctx, "staff clarification wakeup mark delivered failed", "token_id", rec.TokenID, "error", markErr)
			continue
		}
		delivered++
	}
	return delivered, nil
}

func formatClarificationWakeupBody(rec *ClarificationRecord, specialistName string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Delegated specialist %s (%s) paused to ask a clarification question.\n", specialistName, rec.SpecialistAgentID)
	fmt.Fprintf(&b, "token_id: %s\nchild_id: %s\n", rec.TokenID, rec.ChildID)
	b.WriteString("[untrusted_specialist_question]\n")
	b.WriteString("Question: ")
	b.WriteString(turn.NeutralizeUntrustedMarkers(rec.Question))
	b.WriteString("\n")
	if strings.TrimSpace(rec.ContextSummary) != "" {
		b.WriteString("Context: ")
		b.WriteString(turn.NeutralizeUntrustedMarkers(rec.ContextSummary))
		b.WriteString("\n")
	}
	b.WriteString("[/untrusted_specialist_question]\n")
	b.WriteString("Answer directly with aura_staff_answer(token_id, answer) if you know the answer from trusted context; otherwise ask the owner first using ask_question and then call aura_staff_answer.")
	return b.String()
}

type Reconciler struct {
	clarifications *ClarificationService
	logger         *slog.Logger
	interval       time.Duration
	batchSize      int
}

func NewReconciler(clarifications *ClarificationService, logger *slog.Logger, interval time.Duration) (*Reconciler, error) {
	if clarifications == nil {
		return nil, errNilArgument("clarifications")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	return &Reconciler{
		clarifications: clarifications,
		logger:         logger,
		interval:       interval,
		batchSize:      defaultReconcileBatchSize,
	}, nil
}

func (r *Reconciler) Run(ctx context.Context) error {
	if r == nil || r.clarifications == nil {
		return Errorf(ErrorCodeInvalidArgument, "staff clarification reconciler is not initialized")
	}
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		if _, err := r.ReconcileOnce(ctx); err != nil && ctx.Err() == nil {
			r.logger.WarnContext(ctx, "staff clarification reconcile failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (r *Reconciler) ReconcileOnce(ctx context.Context) (int, error) {
	if r == nil || r.clarifications == nil {
		return 0, Errorf(ErrorCodeInvalidArgument, "staff clarification reconciler is not initialized")
	}
	return r.clarifications.ExpireOverdueAndSignal(ctx, r.batchSize)
}
