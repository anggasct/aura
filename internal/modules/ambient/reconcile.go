package ambient

import (
	"context"
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/effect"
)

type Reconciler struct {
	dispatcher ActuatorDispatcher
}

var _ effect.Reconciler = (*Reconciler)(nil)

func NewReconciler(dispatcher ActuatorDispatcher) *Reconciler {
	return &Reconciler{dispatcher: dispatcher}
}

func (r *Reconciler) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	if r == nil || r.dispatcher == nil {
		return effect.Evidence{Definitive: false}, errorf(ErrorCodeUnavailable, "ambient reconciler is not initialized")
	}
	if intent == nil || len(intent.RequestJSON) == 0 {
		return effect.Evidence{Definitive: false}, nil
	}
	var req struct {
		NodeID     string `json:"node_id"`
		ActuatorID string `json:"actuator_id"`
	}
	if err := json.Unmarshal(intent.RequestJSON, &req); err != nil {
		return effect.Evidence{Definitive: false}, wrapError(ErrorCodeInvalidArgument, "decode ambient reconciliation payload", err)
	}
	if req.NodeID == "" || req.ActuatorID == "" {
		return effect.Evidence{Definitive: false}, nil
	}
	if !r.dispatcher.IsReachable(ctx, req.NodeID) {
		return effect.Evidence{Definitive: false}, nil
	}
	res, err := r.dispatcher.QueryActuatorState(ctx, req.NodeID, req.ActuatorID)
	if err != nil {
		return effect.Evidence{Definitive: false}, err
	}
	if res == nil {
		return effect.Evidence{Definitive: false}, nil
	}
	if res.IntentID != "" && res.IntentID != intent.ID {
		return effect.Evidence{Definitive: false}, nil
	}
	if res.IntentID == "" {
		return effect.Evidence{Definitive: false}, nil
	}
	if res.ExecutedAt.IsZero() || res.ExecutedAt.Before(intent.PreparedAt) {
		return effect.Evidence{Definitive: false}, nil
	}
	switch res.Status {
	case "executed", "succeeded":
		receipt, marshalErr := json.Marshal(map[string]any{
			"intent_id":   res.IntentID,
			"node_id":     req.NodeID,
			"actuator_id": req.ActuatorID,
			"status":      res.Status,
			"state":       res.State,
			"reconciled":  true,
		})
		if marshalErr != nil {
			return effect.Evidence{Definitive: false}, marshalErr
		}
		return effect.Evidence{
			Definitive: true,
			Succeeded:  true,
			Receipt:    receipt,
		}, nil
	case "failed", "rejected", "denied":
		return effect.Evidence{
			Definitive:    true,
			Succeeded:     false,
			SafeErrorCode: res.Status,
		}, nil
	default:
		return effect.Evidence{Definitive: false}, nil
	}
}
