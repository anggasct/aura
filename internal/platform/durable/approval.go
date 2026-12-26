package durable

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const (
	ApprovalCardStateOpening   = "opening"
	ApprovalCardStatePending   = "pending"
	ApprovalCardStateResolved  = "resolved"
	ApprovalCardStateExpired   = "expired"
	ApprovalCardStateCancelled = "cancelled"

	ApprovalDecisionApproved      = "approved"
	ApprovalDecisionAllowedFor    = "allowed_for"
	ApprovalDecisionAllowedScoped = "allowed_scoped"
	ApprovalDecisionRejected      = "rejected"

	ApprovalActionApprove       = "approve"
	ApprovalActionReject        = "reject"
	ApprovalActionAllowStanding = "allow_standing"
	ApprovalActionAllowScoped   = "allow_scoped"

	ApprovalChannelDiscord  = "discord"
	ApprovalChannelTelegram = "telegram"
	ApprovalChannelHTTP     = "http"
	ApprovalChannelApp      = "app"

	ApprovalKindTurn        = "turn"
	ApprovalKindPairing     = "pairing"
	ApprovalKindDeviceGrant = "device_grant"
	ApprovalKindSelfImprove = "self_improve"
	ApprovalKindPurchase    = "purchase"

	ApprovalRiskRead        = "read"
	ApprovalRiskChange      = "change"
	ApprovalRiskTrustGrant  = "trust_grant"
	ApprovalRiskDestructive = "destructive"
)

const (
	MaxApprovalFullArgumentsBytes = 262144
	MaxApprovalAskJSONBytes       = 32768
)

type ApprovalDecisionPayload struct {
	Decision        string    `json:"decision"`
	ArgumentsDigest string    `json:"arguments_digest"`
	PreviewDigest   string    `json:"preview_digest,omitempty"`
	ResolvedBy      string    `json:"resolved_by"`
	ResolvedAt      time.Time `json:"resolved_at"`
	Note            string    `json:"note,omitempty"`
}

func (p *ApprovalDecisionPayload) Encode() ([]byte, error) {
	return json.Marshal(p)
}

func DecodeApprovalDecisionPayload(raw []byte) (ApprovalDecisionPayload, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var payload ApprovalDecisionPayload
	if err := decoder.Decode(&payload); err != nil {
		return ApprovalDecisionPayload{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return ApprovalDecisionPayload{}, false
	}
	if !IsValidApprovalDecision(payload.Decision) || len(payload.ArgumentsDigest) != 64 || payload.ResolvedAt.IsZero() {
		return ApprovalDecisionPayload{}, false
	}
	if payload.PreviewDigest != "" && len(payload.PreviewDigest) != 64 {
		return ApprovalDecisionPayload{}, false
	}
	return payload, true
}

func IsValidApprovalDecision(decision string) bool {
	switch decision {
	case ApprovalDecisionApproved, ApprovalDecisionAllowedFor, ApprovalDecisionAllowedScoped, ApprovalDecisionRejected:
		return true
	default:
		return false
	}
}

func IsApprovedDecision(decision string) bool {
	switch decision {
	case ApprovalDecisionApproved, ApprovalDecisionAllowedFor, ApprovalDecisionAllowedScoped:
		return true
	default:
		return false
	}
}

type ApprovalCard struct {
	TokenID                string
	ApprovalID             string
	Kind                   string
	RiskClass              string
	FreshApproval          bool
	RunKey                 string
	SignalName             string
	SessionID              string
	TurnID                 string
	ToolName               string
	ToolVersion            string
	ArgumentsDigest        string
	PreviewDigest          string
	Requester              string
	RequesterClass         string
	PersonaID              string
	Channel                string
	AccountName            string
	OwnerActor             string
	ScopeA                 string
	ScopeB                 string
	RequesterDestJSON      string
	DeliveryChannel        string
	DeliveryMessageID      string
	DeliveryClosed         bool
	IsDocument             bool
	CardText               string
	CardEntitiesJSON       string
	FullArgumentsText      *string
	ReasonCode             string
	TaintSource            string
	StandingAllowed        bool
	StandingTTL            time.Duration
	ScopedGrantKey         string
	ScopedGrantLabel       string
	State                  string
	Decision               string
	ResolvedBy             string
	ResolvedSurface        string
	ResolvedDeviceLabel    string
	ReviewerAssessmentJSON string
	PurchasePayloadJSON    string
	PairingPayloadJSON     string
	AskJSON                string
	CreatedAt              time.Time
	ExpiresAt              time.Time
	ResolvedAt             time.Time
}

func (c *ApprovalCard) EffectiveKind() string {
	if c == nil || c.Kind == "" {
		return ApprovalKindTurn
	}
	return c.Kind
}

func (c *ApprovalCard) RequiresAppUnlock() bool {
	if c == nil {
		return false
	}
	return c.Kind == ApprovalKindPurchase || c.FreshApproval || c.RiskClass == ApprovalRiskTrustGrant || c.RiskClass == ApprovalRiskDestructive
}

type ApprovalDelivery struct {
	ID          string
	TokenID     string
	Surface     string
	AccountName string
	OwnerActor  string
	ScopeA      string
	ScopeB      string
	MessageID   string
	Closed      bool
	CreatedAt   time.Time
	ClosedAt    time.Time
}

type ApprovalWebAuthnAssertion struct {
	CredentialID      string `json:"credential_id"`
	ClientDataJSON    string `json:"client_data_json"`
	AuthenticatorData string `json:"authenticator_data"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"user_handle,omitempty"`
}

type ApprovalUnlockProof struct {
	Nonce        string                     `json:"nonce"`
	SigFormat    string                     `json:"sig_format,omitempty"`
	SignatureB64 string                     `json:"signature_b64,omitempty"`
	WebAuthn     *ApprovalWebAuthnAssertion `json:"webauthn,omitempty"`
}

type ApprovalUnlockVerifyRequest struct {
	TokenID         string
	DeviceID        string
	Action          string
	ArgumentsDigest string
	PreviewDigest   string
	Proof           *ApprovalUnlockProof
}

type ApprovalUnlockVerifier interface {
	VerifyAndConsume(ctx context.Context, req *ApprovalUnlockVerifyRequest) error
}

type ApprovalSettlementHook interface {
	OnResolved(ctx context.Context, card *ApprovalCard, decision string) error
	OnTerminal(ctx context.Context, card *ApprovalCard, state string) error
}

type ApprovalWaitInterval struct {
	OpenedAt time.Time
	EndedAt  time.Time
}

type StandingGrantRecordRequest struct {
	SessionID  string
	AgentID    string
	ToolName   string
	Principal  string
	OwnerID    string
	TTL        time.Duration
	ExpiresAt  time.Time
	ReasonCode string
}

type ScopedGrantRecordRequest struct {
	Card *ApprovalCard
}

type ApprovalStandingGrantRecorder interface {
	RecordStandingGrant(ctx context.Context, req *StandingGrantRecordRequest) error
}

type ApprovalScopedGrantRecorder interface {
	RecordScopedGrant(ctx context.Context, req ScopedGrantRecordRequest) error
}

type ApprovalCardCloser interface {
	CloseCard(ctx context.Context, card *ApprovalCard) error
}

type ResolveApprovalCardRequest struct {
	TokenID           string
	Action            string
	Channel           string
	AccountName       string
	Actor             string
	Scope             [2]string
	ArgumentsDigest   string
	PreviewDigest     string
	DeliveryMessageID string
	ResolvedBy        string
	DeviceID          string
	DeviceLabel       string
	UnlockProof       *ApprovalUnlockProof
	Note              string
	CheckChannelAuth  bool
	CheckDigest       bool
}

type ResolveApprovalCardResult struct {
	Card       *ApprovalCard
	Decision   string
	ResolvedAt time.Time
	Degraded   bool
}

type ApprovalCardStore interface {
	GetCardByToken(ctx context.Context, tokenID string) (*ApprovalCard, bool, error)
	GetCardByApprovalID(ctx context.Context, approvalID string) (*ApprovalCard, bool, error)
	CreateCard(ctx context.Context, card *ApprovalCard) error
	MarkCardPending(ctx context.Context, tokenID, deliveryChannel, deliveryMessageID string) error
	DeleteOpeningCard(ctx context.Context, tokenID string) error
	TransitionCardTerminal(ctx context.Context, tokenID, state string, resolvedAt time.Time) (bool, *ApprovalCard, error)
	MarkDeliveryClosed(ctx context.Context, tokenID string) error
	UpsertDelivery(ctx context.Context, delivery *ApprovalDelivery) error
	ListDeliveries(ctx context.Context, tokenID string) ([]ApprovalDelivery, error)
	ListUnclosedDeliveries(ctx context.Context, tokenID string) ([]ApprovalDelivery, error)
	MarkDeliveryRowClosed(ctx context.Context, deliveryID string, closedAt time.Time) error
	HasPendingForRun(ctx context.Context, runKey string) (bool, error)
	CompletedWaitIntervals(ctx context.Context, runKey string) ([]ApprovalWaitInterval, error)
	ListOpenCards(ctx context.Context, sessionID string, limit int) ([]ApprovalCard, error)
	ListUnclosedTerminalCards(ctx context.Context, limit int) ([]ApprovalCard, error)
	ListOrphanedOpenCards(ctx context.Context, now time.Time, limit int) ([]ApprovalCard, error)
}

type ApprovalResolver interface {
	Resolve(ctx context.Context, req *ResolveApprovalCardRequest) (ResolveApprovalCardResult, error)
}
