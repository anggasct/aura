package operation

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
)

type Reconciler struct {
	receipts    receiptStore
	clock       durable.Clock
	descriptors map[string]Descriptor
}

func NewReconciler(db *sql.DB, catalogs []Catalog, clock durable.Clock) (*Reconciler, error) {
	if db == nil {
		return nil, nilArgument("database")
	}
	if clock == nil {
		clock = durable.RealClock()
	}
	descriptors := make(map[string]Descriptor)
	for i := range catalogs {
		list := catalogs[i].Descriptors
		for j := range list {
			desc := &list[j]
			if desc.ID == "" {
				continue
			}
			descriptors[desc.ID] = *desc
			descriptors[ToolName(desc.ID)] = *desc
			if desc.ModuleTool != "" {
				descriptors[desc.ModuleTool] = *desc
			}
		}
	}
	return &Reconciler{
		receipts:    receiptStore{db: db},
		clock:       clock,
		descriptors: descriptors,
	}, nil
}

func (r *Reconciler) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	if r == nil || intent == nil {
		return effect.Evidence{}, nilArgument("reconciler and intent")
	}
	desc, ok := r.descriptors[intent.Operation]
	if !ok || desc.Commit != CommitTransactional {
		return effect.Evidence{Definitive: false}, nil
	}
	stored, found, err := r.receipts.lookup(ctx, intent.IdempotencyKey)
	if err != nil {
		return effect.Evidence{}, err
	}
	if found {
		if stored.operation != desc.ID {
			return effect.Evidence{}, NewError(ErrorCodeFailed, "operation: receipt operation does not match intent")
		}
		receiptJSON, err := json.Marshal(map[string]string{
			"operation_id": desc.ID,
			"surface":      string(stored.surface),
		})
		if err != nil {
			return effect.Evidence{}, wrapError(ErrorCodeFailed, "operation: encode reconciliation receipt", err)
		}
		return effect.Evidence{
			Definitive: true,
			Succeeded:  true,
			Receipt:    receiptJSON,
		}, nil
	}
	if !intent.PreparedAt.IsZero() && r.clock.Now().UTC().Sub(intent.PreparedAt.UTC()) < ReceiptRetention {
		return effect.Evidence{
			Definitive:    true,
			Succeeded:     false,
			SafeErrorCode: string(ErrorCodeNotCommitted),
		}, nil
	}
	return effect.Evidence{Definitive: false}, nil
}
