package smarthome

import (
	"context"
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/effect"
)

type Reconciler struct {
	store     *SQLiteStore
	bridge    HomeBridge
	getBridge func() HomeBridge
}

var _ effect.Reconciler = (*Reconciler)(nil)

func NewReconciler(store *SQLiteStore, bridge HomeBridge) (*Reconciler, error) {
	if store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome reconciler requires store")
	}
	if bridge == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome reconciler requires bridge")
	}
	return &Reconciler{store: store, bridge: bridge}, nil
}

func NewDynamicReconciler(store *SQLiteStore, getBridge func() HomeBridge) (*Reconciler, error) {
	if store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome reconciler requires store")
	}
	if getBridge == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome reconciler requires bridge getter")
	}
	return &Reconciler{store: store, getBridge: getBridge}, nil
}

func (r *Reconciler) activeBridge() HomeBridge {
	if r == nil {
		return nil
	}
	if r.getBridge != nil {
		return r.getBridge()
	}
	return r.bridge
}

func (r *Reconciler) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	bridge := r.activeBridge()
	if r == nil || r.store == nil || bridge == nil {
		return effect.Evidence{Definitive: false}, errorf(ErrorCodeInvalidArgument, "smarthome reconciler is not initialized")
	}
	if intent == nil || intent.IdempotencyKey == "" {
		return effect.Evidence{Definitive: false}, nil
	}
	receipt, found, err := r.store.GetActionReceipt(ctx, intent.IdempotencyKey)
	if err != nil {
		return effect.Evidence{Definitive: false}, err
	}
	if !found {
		return effect.Evidence{Definitive: false}, nil
	}
	if receipt.ExpectedState == "" || receipt.PreCallState == receipt.ExpectedState {
		return effect.Evidence{Definitive: false}, nil
	}

	live, err := bridge.GetEntityState(ctx, receipt.EntityID)
	if err != nil {
		return effect.Evidence{Definitive: false}, err
	}
	if live.State == receipt.ExpectedState && live.LastChangedAt.After(receipt.PreCallLastChanged) {
		evidencePayload, marshalErr := json.Marshal(map[string]any{
			"entity_id":       receipt.EntityID,
			"verified_state":  live.State,
			"last_changed_at": formatTime(live.LastChangedAt),
			"reconciled":      true,
		})
		if marshalErr != nil {
			return effect.Evidence{Definitive: false}, marshalErr
		}
		return effect.Evidence{
			Definitive: true,
			Succeeded:  true,
			Receipt:    evidencePayload,
		}, nil
	}
	return effect.Evidence{Definitive: false}, nil
}
