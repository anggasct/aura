package delegation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

func (s *Store) Bindings() []operation.Binding {
	return []operation.Binding{
		{
			ID:     OperationGrantsList,
			Handle: s.handleGrantsList,
		},
		{
			ID:      OperationGrantIssue,
			Handle:  s.handleGrantIssue,
			Preview: s.previewGrantIssue,
		},
		{
			ID:     OperationRevoke,
			Handle: s.handleRevoke,
		},
		{
			ID:     OperationReceiptsList,
			Handle: s.handleReceiptsList,
		},
		{
			ID:     OperationReceiptVerify,
			Handle: s.handleReceiptVerify,
		},
	}
}

type grantsListInput struct {
	IncludeRevoked bool `json:"include_revoked"`
	Limit          int  `json:"limit"`
}

func (s *Store) handleGrantsList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in grantsListInput
	if len(call.Input) > 0 {
		if err := call.Decode(&in); err != nil {
			return operation.Result{}, err
		}
	}
	ownerID := cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID)
	grants, err := s.ListGrants(ctx, ListGrantsFilter{
		OwnerID:        ownerID,
		IncludeRevoked: in.IncludeRevoked,
		Limit:          in.Limit,
	})
	if err != nil {
		return operation.Result{}, err
	}
	if grants == nil {
		grants = []Grant{}
	}
	return operation.JSONResult(map[string]any{"rows": grants})
}

type grantIssueInput struct {
	ActorID       string   `json:"actor_id"`
	Audience      string   `json:"audience"`
	Scopes        []string `json:"scopes"`
	TaskID        string   `json:"task_id"`
	ParentGrantID string   `json:"parent_grant_id"`
	TTL           string   `json:"ttl"`
}

func (s *Store) previewGrantIssue(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in grantIssueInput
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	lines := []string{
		fmt.Sprintf("Issue delegated grant to actor %q for audience %q", in.ActorID, in.Audience),
		"Scopes: " + strings.Join(in.Scopes, ", "),
		"Task: " + in.TaskID,
	}
	if in.ParentGrantID != "" {
		lines = append(lines, "Parent grant: "+in.ParentGrantID)
	}
	sum := sha256.Sum256(call.Input)
	return operation.Preview{
		Lines:  lines,
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (s *Store) handleGrantIssue(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in grantIssueInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var ttl time.Duration
	if strings.TrimSpace(in.TTL) != "" {
		parsed, err := time.ParseDuration(in.TTL)
		if err != nil {
			return operation.Result{}, errorf(ErrorCodeInvalidArgument, "invalid ttl duration")
		}
		ttl = parsed
	}
	ownerID := cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID)
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		grant, err := s.IssueGrant(txCtx, &IssueGrantRequest{
			OwnerID:       ownerID,
			ParentGrantID: in.ParentGrantID,
			ActorID:       in.ActorID,
			Audience:      in.Audience,
			Scopes:        in.Scopes,
			TaskID:        in.TaskID,
			Tainted:       call.Caller.Tainted,
			TaintSource:   call.Caller.TaintSource,
			TTL:           ttl,
		})
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(grant)
	})
}

type revokeInput struct {
	GrantID string `json:"grant_id"`
}

func (s *Store) handleRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in revokeInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var (
		revoked RevokeResult
		ownerID string
		applied bool
	)
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var txErr error
		revoked, ownerID, txErr = s.revokeGrantTx(txCtx, in.GrantID)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		applied = true
		return operation.JSONResult(revoked)
	})
	if err != nil {
		return res, err
	}
	if applied {
		s.notifyRevokedGrants(ctx, ownerID, revoked.GrantID, revoked.RevokedGrantIDs, revoked.RevokedAt)
	}
	return res, nil
}

type receiptsListInput struct {
	GrantID string `json:"grant_id"`
	Limit   int    `json:"limit"`
}

func (s *Store) handleReceiptsList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in receiptsListInput
	if len(call.Input) > 0 {
		if err := call.Decode(&in); err != nil {
			return operation.Result{}, err
		}
	}
	ownerID := cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID)
	receipts, err := s.ListReceipts(ctx, ListReceiptsFilter{
		OwnerID: ownerID,
		GrantID: in.GrantID,
		Limit:   in.Limit,
	})
	if err != nil {
		return operation.Result{}, err
	}
	if receipts == nil {
		receipts = []ActionReceipt{}
	}
	return operation.JSONResult(map[string]any{"rows": receipts})
}

type receiptVerifyInput struct {
	ReceiptID   string          `json:"receipt_id"`
	ReceiptJSON json.RawMessage `json:"receipt_json"`
	KeyRingJSON json.RawMessage `json:"key_ring_json"`
}

type receiptVerifyOutput struct {
	Valid          bool   `json:"valid"`
	ReceiptID      string `json:"receipt_id"`
	EffectIntentID string `json:"effect_intent_id"`
	SigAlg         string `json:"sig_alg"`
	SignerKeyID    string `json:"signer_key_id"`
}

func (s *Store) handleReceiptVerify(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in receiptVerifyInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var receipt ActionReceipt
	switch {
	case len(in.ReceiptJSON) > 0:
		if err := json.Unmarshal(in.ReceiptJSON, &receipt); err != nil {
			return operation.Result{}, wrapError(ErrorCodeReceiptInvalid, "invalid receipt_json", err)
		}
	case strings.TrimSpace(in.ReceiptID) != "":
		var err error
		receipt, err = s.GetReceipt(ctx, in.ReceiptID)
		if err != nil {
			return operation.Result{}, err
		}
	default:
		return operation.Result{}, errorf(ErrorCodeInvalidArgument, "receipt_id or receipt_json is required")
	}

	var ring *KeyRing
	if len(in.KeyRingJSON) > 0 {
		var parsed KeyRing
		if err := json.Unmarshal(in.KeyRingJSON, &parsed); err != nil {
			return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "invalid key_ring_json", err)
		}
		ring = &parsed
	} else {
		ring = s.signer.ExportKeyRing()
	}

	if err := VerifyReceiptOffline(&receipt, ring); err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(receiptVerifyOutput{
		Valid:          true,
		ReceiptID:      receipt.ID,
		EffectIntentID: receipt.EffectIntentID,
		SigAlg:         receipt.SigAlg,
		SignerKeyID:    receipt.SignerKeyID,
	})
}
