package sqlite

import (
	"context"
	"database/sql"

	"github.com/anggasct/aura/internal/platform/durable"
)

type ClarificationReconciler struct {
	store  *ClarificationStore
	closer durable.ClarificationCloser
	clock  durable.Clock
}

func NewClarificationReconciler(db *sql.DB, closer durable.ClarificationCloser, clock durable.Clock) *ClarificationReconciler {
	if clock == nil {
		clock = durable.RealClock()
	}
	return &ClarificationReconciler{
		store:  NewClarificationStore(db),
		closer: closer,
		clock:  clock,
	}
}

func (r *ClarificationReconciler) ReconcileOnce(ctx context.Context) (orphansClosed, unclosedClosed int, err error) {
	if r == nil || r.store == nil {
		return 0, 0, invalidArgument("clarification reconciler requires a store")
	}
	now := r.clock.Now().UTC()
	orphans, err := r.store.ListOrphanedOpen(ctx, now, 100)
	if err != nil {
		return 0, 0, err
	}
	for i := range orphans {
		if ctx.Err() != nil {
			return orphansClosed, unclosedClosed, ctx.Err()
		}
		rec := &orphans[i]
		targetState := durable.ClarificationStateCancelled
		if !now.Before(rec.ExpiresAt) {
			targetState = durable.ClarificationStateExpired
		}
		transitioned, updated, tErr := r.store.TransitionTerminal(ctx, rec.TokenID, targetState, "", now)
		if tErr != nil {
			continue
		}
		if transitioned {
			orphansClosed++
		}
		if updated != nil && !updated.DeliveryClosed && r.closer != nil {
			hasUnclosed, _ := r.store.HasUnclosedDeliveries(ctx, updated.TokenID)
			if updated.DeliveryMessageID != "" || hasUnclosed {
				if closeErr := r.closer.ClosePrompt(ctx, updated); closeErr == nil {
					_ = r.store.MarkDeliveryClosed(ctx, updated.TokenID)
				}
			}
		}
	}

	unclosed, err := r.store.ListUnclosedTerminal(ctx, 100)
	if err != nil {
		return orphansClosed, 0, err
	}
	for i := range unclosed {
		if ctx.Err() != nil {
			return orphansClosed, unclosedClosed, ctx.Err()
		}
		rec := &unclosed[i]
		if r.closer == nil {
			continue
		}
		if closeErr := r.closer.ClosePrompt(ctx, rec); closeErr == nil {
			if markErr := r.store.MarkDeliveryClosed(ctx, rec.TokenID); markErr == nil {
				unclosedClosed++
			}
		}
	}
	return orphansClosed, unclosedClosed, nil
}
