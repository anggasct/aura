package delegation

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ActionReceipt struct {
	ID              string    `json:"id"`
	ReceiptVersion  string    `json:"receipt_version"`
	OwnerID         string    `json:"owner_id"`
	EffectIntentID  string    `json:"effect_intent_id"`
	GrantID         string    `json:"grant_id"`
	ActorChain      []string  `json:"actor_chain"`
	RequestDigest   string    `json:"request_digest"`
	Outcome         string    `json:"outcome"`
	SettledAt       time.Time `json:"settled_at"`
	SigAlg          string    `json:"sig_alg"`
	SignerKeyID     string    `json:"signer_key_id"`
	SignerPubKeyB64 string    `json:"signer_pubkey_b64"`
	SignatureB64    string    `json:"signature_b64"`
	CreatedAt       time.Time `json:"created_at"`
}

type canonicalReceiptPayload struct {
	ReceiptVersion string   `json:"receipt_version"`
	EffectIntentID string   `json:"effect_intent_id"`
	GrantID        string   `json:"grant_id"`
	ActorChain     []string `json:"actor_chain"`
	RequestDigest  string   `json:"request_digest"`
	Outcome        string   `json:"outcome"`
	SettledAt      string   `json:"settled_at"`
}

type EmitReceiptRequest struct {
	OwnerID        string
	EffectIntentID string
	GrantID        string
	ActorChain     []string
	RequestDigest  string
	Outcome        string
	SettledAt      time.Time
}

type ListReceiptsFilter struct {
	OwnerID string
	GrantID string
	Limit   int
}

func canonicalReceiptBytes(r *ActionReceipt) ([]byte, error) {
	if r == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "receipt must not be nil")
	}
	chain := r.ActorChain
	if chain == nil {
		chain = []string{}
	}
	payload := canonicalReceiptPayload{
		ReceiptVersion: r.ReceiptVersion,
		EffectIntentID: r.EffectIntentID,
		GrantID:        r.GrantID,
		ActorChain:     chain,
		RequestDigest:  r.RequestDigest,
		Outcome:        r.Outcome,
		SettledAt:      formatTime(r.SettledAt),
	}
	return CanonicalizeJCS(payload)
}

func (s *Store) EmitReceipt(ctx context.Context, req *EmitReceiptRequest) (ActionReceipt, error) {
	if s == nil {
		return ActionReceipt{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if req == nil {
		return ActionReceipt{}, errorf(ErrorCodeInvalidArgument, "emit receipt request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	intentID := strings.TrimSpace(req.EffectIntentID)
	digest := strings.TrimSpace(req.RequestDigest)
	outcome := strings.TrimSpace(req.Outcome)
	if ownerID == "" || intentID == "" || digest == "" || outcome == "" {
		return ActionReceipt{}, errorf(ErrorCodeInvalidArgument, "owner_id, effect_intent_id, request_digest, and outcome are required")
	}
	now := s.clock().UTC()
	settledAt := req.SettledAt.UTC()
	if settledAt.IsZero() {
		settledAt = now
	}
	chain := req.ActorChain
	if chain == nil {
		chain = []string{}
	}

	receipt := ActionReceipt{
		ID:             newRandomID("rcpt"),
		ReceiptVersion: ReceiptVersionV1,
		OwnerID:        ownerID,
		EffectIntentID: intentID,
		GrantID:        strings.TrimSpace(req.GrantID),
		ActorChain:     chain,
		RequestDigest:  digest,
		Outcome:        outcome,
		SettledAt:      settledAt,
		CreatedAt:      now,
	}
	canonical, err := canonicalReceiptBytes(&receipt)
	if err != nil {
		return ActionReceipt{}, err
	}
	sig, keyID, alg, pubB64, err := s.signer.Sign(canonical)
	if err != nil {
		return ActionReceipt{}, err
	}
	receipt.SigAlg = alg
	receipt.SignerKeyID = keyID
	receipt.SignerPubKeyB64 = pubB64
	receipt.SignatureB64 = base64.RawURLEncoding.EncodeToString(sig)

	chainJSON, err := json.Marshal(chain)
	if err != nil {
		return ActionReceipt{}, wrapError(ErrorCodeInvalidArgument, "cannot encode actor_chain", err)
	}

	err = sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		_, execErr := q.ExecContext(ctx, `
INSERT INTO action_receipt (
    id, receipt_version, owner_id, effect_intent_id, grant_id, actor_chain_json,
    request_digest, outcome, settled_at, sig_alg, signer_key_id, signer_pubkey_b64,
    signature_b64, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			receipt.ID, receipt.ReceiptVersion, receipt.OwnerID, receipt.EffectIntentID,
			receipt.GrantID, string(chainJSON), receipt.RequestDigest, receipt.Outcome,
			formatTime(receipt.SettledAt), receipt.SigAlg, receipt.SignerKeyID,
			receipt.SignerPubKeyB64, receipt.SignatureB64, formatTime(receipt.CreatedAt),
		)
		if execErr != nil {
			return classifyStorageError(execErr, "insert action receipt")
		}
		return nil
	})
	if err != nil {
		return ActionReceipt{}, err
	}
	return receipt, nil
}

func (s *Store) GetReceipt(ctx context.Context, id string) (ActionReceipt, error) {
	if s == nil {
		return ActionReceipt{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ActionReceipt{}, errorf(ErrorCodeInvalidArgument, "receipt id must not be empty")
	}
	q := sqlite.Conn(ctx, s.db)
	row := q.QueryRowContext(ctx, `
SELECT id, receipt_version, owner_id, effect_intent_id, grant_id, actor_chain_json,
       request_digest, outcome, settled_at, sig_alg, signer_key_id, signer_pubkey_b64,
       signature_b64, created_at
FROM action_receipt
WHERE id = ? OR effect_intent_id = ?`, id, id)
	r, err := scanReceipt(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ActionReceipt{}, errorf(ErrorCodeNotFound, "action receipt %q not found", id)
		}
		return ActionReceipt{}, err
	}
	return r, nil
}

func (s *Store) ListReceipts(ctx context.Context, filter ListReceiptsFilter) ([]ActionReceipt, error) {
	if s == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if filter.Limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	limit := filter.Limit
	if limit == 0 {
		limit = 100
	}
	var (
		clauses []string
		args    []any
	)
	if owner := strings.TrimSpace(filter.OwnerID); owner != "" {
		clauses = append(clauses, "owner_id = ?")
		args = append(args, owner)
	}
	if grant := strings.TrimSpace(filter.GrantID); grant != "" {
		clauses = append(clauses, "grant_id = ?")
		args = append(args, grant)
	}
	query := `
SELECT id, receipt_version, owner_id, effect_intent_id, grant_id, actor_chain_json,
       request_digest, outcome, settled_at, sig_alg, signer_key_id, signer_pubkey_b64,
       signature_b64, created_at
FROM action_receipt`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY settled_at DESC LIMIT ?"
	args = append(args, limit)

	q := sqlite.Conn(ctx, s.db)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classifyStorageError(err, "list action receipts")
	}
	defer func() { _ = rows.Close() }()

	out := make([]ActionReceipt, 0)
	for rows.Next() {
		r, scanErr := scanReceipt(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "iterate action receipts")
	}
	return out, nil
}

func VerifyReceiptOffline(receipt *ActionReceipt, ring *KeyRing) error {
	return VerifyReceiptOfflineWithVerifier(receipt, ring, nil)
}

func VerifyReceiptOfflineWithVerifier(receipt *ActionReceipt, ring *KeyRing, customVerifier func(pubKey, payload, sig []byte) error) error {
	if receipt == nil {
		return errorf(ErrorCodeReceiptInvalid, "receipt must not be nil")
	}
	if receipt.ReceiptVersion != ReceiptVersionV1 {
		return errorf(ErrorCodeReceiptInvalid, "unsupported receipt_version %q", receipt.ReceiptVersion)
	}
	if receipt.EffectIntentID == "" || receipt.RequestDigest == "" || receipt.Outcome == "" || receipt.SettledAt.IsZero() {
		return errorf(ErrorCodeReceiptInvalid, "receipt is missing required fields")
	}
	if receipt.SignerKeyID == "" || receipt.SigAlg == "" || receipt.SignatureB64 == "" {
		return errorf(ErrorCodeReceiptInvalid, "receipt is missing signature metadata")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(receipt.SignatureB64)
	if err != nil {
		return wrapError(ErrorCodeSignatureInvalid, "invalid receipt signature encoding", err)
	}
	canonical, err := canonicalReceiptBytes(receipt)
	if err != nil {
		return err
	}
	settled := receipt.SettledAt.UTC()
	return verifyWithRing(ring, receipt.SignerKeyID, receipt.SigAlg, canonical, sigBytes, &settled, customVerifier)
}

func scanReceipt(row rowScanner) (ActionReceipt, error) {
	var (
		r          ActionReceipt
		chainJSON  string
		settledStr string
		createdStr string
	)
	if err := row.Scan(
		&r.ID, &r.ReceiptVersion, &r.OwnerID, &r.EffectIntentID, &r.GrantID, &chainJSON,
		&r.RequestDigest, &r.Outcome, &settledStr, &r.SigAlg, &r.SignerKeyID,
		&r.SignerPubKeyB64, &r.SignatureB64, &createdStr,
	); err != nil {
		return ActionReceipt{}, err
	}
	if err := json.Unmarshal([]byte(chainJSON), &r.ActorChain); err != nil {
		return ActionReceipt{}, wrapError(ErrorCodeStorage, "corrupt actor_chain_json in action_receipt", err)
	}
	var err error
	if r.SettledAt, err = sqlite.ParseTime(settledStr); err != nil {
		return ActionReceipt{}, wrapError(ErrorCodeStorage, "corrupt settled_at in action_receipt", err)
	}
	if r.CreatedAt, err = sqlite.ParseTime(createdStr); err != nil {
		return ActionReceipt{}, wrapError(ErrorCodeStorage, "corrupt created_at in action_receipt", err)
	}
	return r, nil
}

type delegationContextKey struct{}

type DelegationContext struct {
	OwnerID    string
	GrantID    string
	ActorChain []string
	Scopes     []string
}

func WithDelegationContext(ctx context.Context, info *DelegationContext) context.Context {
	if info == nil {
		return ctx
	}
	return context.WithValue(ctx, delegationContextKey{}, *info)
}

func DelegationContextFrom(ctx context.Context) (DelegationContext, bool) {
	info, ok := ctx.Value(delegationContextKey{}).(DelegationContext)
	return info, ok
}

func (s *Store) EmitReceiptForSettlement(ctx context.Context, ownerID, intentID, requestDigest, outcome string, settledAt time.Time) (ActionReceipt, error) {
	info, _ := DelegationContextFrom(ctx)
	resolvedOwner := cmp.Or(strings.TrimSpace(info.OwnerID), strings.TrimSpace(ownerID), "owner")
	return s.EmitReceipt(ctx, &EmitReceiptRequest{
		OwnerID:        resolvedOwner,
		EffectIntentID: intentID,
		GrantID:        info.GrantID,
		ActorChain:     info.ActorChain,
		RequestDigest:  requestDigest,
		Outcome:        outcome,
		SettledAt:      settledAt,
	})
}
