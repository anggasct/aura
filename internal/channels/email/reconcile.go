package email

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
)

type SendToolReconciler struct {
	journal *effect.Journal
}

func NewSendToolReconciler(journal *effect.Journal) (*SendToolReconciler, error) {
	if journal == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "email send reconciler requires a journal")
	}
	return &SendToolReconciler{journal: journal}, nil
}

func parseSendArguments(raw json.RawMessage) (sendArguments, bool) {
	var envelope struct {
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Arguments) == 0 {
		return sendArguments{}, false
	}
	var args sendArguments
	if json.Unmarshal(envelope.Arguments, &args) != nil {
		return sendArguments{}, false
	}
	return args, true
}

func parseStoredInnerKey(raw json.RawMessage) string {
	var stored struct {
		InnerIdempotencyKey string `json:"inner_idempotency_key"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return ""
	}
	return strings.TrimSpace(stored.InnerIdempotencyKey)
}

func (r *SendToolReconciler) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	if r == nil || intent == nil {
		return effect.Evidence{}, fault.New(ErrorCodeInvalidArgument, "email send reconciler requires an intent")
	}
	if intent.SessionID == "" || intent.IdempotencyKey == "" || len(intent.RequestJSON) == 0 {
		return effect.Evidence{Definitive: false}, nil
	}
	innerKey := parseStoredInnerKey(intent.RequestJSON)
	if innerKey == "" {
		args, ok := parseSendArguments(intent.RequestJSON)
		if !ok {
			return effect.Evidence{Definitive: false}, nil
		}
		body := cleanBody(args.Body)
		to := normalizeEmailAddress(args.To)
		if to == "" || body == "" {
			return effect.Evidence{Definitive: false}, nil
		}
		base := freshKeyPrefix + intent.IdempotencyKey
		op := sendOperation{
			To:      to,
			Subject: freshSubject(args.Subject),
			Body:    body,
		}
		innerKey = idempotencyKey(base, intent.SessionID, "|"+op.To+"|"+op.Subject, &op)
	}
	inner, found, err := r.journal.GetByKey(ctx, ProviderName, OpSendMessage, innerKey)
	if err != nil {
		return effect.Evidence{}, err
	}
	if !found || inner.SessionID != intent.SessionID {
		return effect.Evidence{Definitive: false}, nil
	}
	switch inner.State {
	case effect.StateSucceeded:
		return effect.Evidence{
			Definitive: true,
			Succeeded:  true,
			Receipt:    inner.ProviderReceipt,
		}, nil
	case effect.StateFailed:
		return effect.Evidence{
			Definitive:    true,
			Succeeded:     false,
			SafeErrorCode: inner.SafeErrorCode,
		}, nil
	default:
		return effect.Evidence{Definitive: false}, nil
	}
}
