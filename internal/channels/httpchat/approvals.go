package httpchat

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	routeApprovals       = "/v1/approvals"
	routeApprovalsPrefix = "/v1/approvals/"

	defaultApprovalsLimit = 50
	maxApprovalsLimit     = 100
)

type DurableApprovalsHandler interface {
	ServeList(w http.ResponseWriter, r *http.Request, caller *Principal)
	ServeShow(w http.ResponseWriter, r *http.Request, caller *Principal, tokenID string)
	ServeResolve(w http.ResponseWriter, r *http.Request, caller *Principal, tokenID string)
}

type DurableApprovalsOptions struct {
	Store        durable.ApprovalCardStore
	Resolver     durable.ApprovalResolver
	MaxBodyBytes int64
	Logger       *slog.Logger
}

type DurableApprovals struct {
	store        durable.ApprovalCardStore
	resolver     durable.ApprovalResolver
	maxBodyBytes int64
	logger       *slog.Logger
}

func NewDurableApprovals(opts *DurableApprovalsOptions) (*DurableApprovals, error) {
	switch {
	case opts == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "durable approvals options must not be nil")
	case opts.Store == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "approval card store must not be nil")
	case opts.Resolver == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "approval resolver must not be nil")
	case opts.MaxBodyBytes < 1:
		return nil, fault.New(ErrorCodeInvalidArgument, "body bound must be positive")
	case opts.Logger == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "logger must not be nil")
	}
	return &DurableApprovals{
		store:        opts.Store,
		resolver:     opts.Resolver,
		maxBodyBytes: opts.MaxBodyBytes,
		logger:       opts.Logger,
	}, nil
}

type approvalListResponse struct {
	Object string                `json:"object"`
	Data   []approvalSummaryItem `json:"data"`
}

type approvalSummaryItem struct {
	TokenID          string `json:"token_id"`
	ApprovalID       string `json:"approval_id"`
	SessionID        string `json:"session_id"`
	TurnID           string `json:"turn_id"`
	ToolName         string `json:"tool_name"`
	ToolVersion      string `json:"tool_version,omitempty"`
	ArgumentsDigest  string `json:"arguments_digest"`
	PreviewDigest    string `json:"preview_digest,omitempty"`
	Channel          string `json:"channel"`
	ReasonCode       string `json:"reason_code,omitempty"`
	TaintSource      string `json:"taint_source,omitempty"`
	StandingAllowed  bool   `json:"standing_allowed"`
	ScopedGrantLabel string `json:"scoped_grant_label,omitempty"`
	FullViewRequired bool   `json:"full_view_required"`
	State            string `json:"state"`
	CreatedAt        string `json:"created_at"`
	ExpiresAt        string `json:"expires_at"`
}

type approvalDetailResponse struct {
	approvalSummaryItem
	CardText      string  `json:"card_text"`
	FullArguments *string `json:"full_arguments,omitempty"`
	Decision      string  `json:"decision,omitempty"`
	ResolvedBy    string  `json:"resolved_by,omitempty"`
	ResolvedAt    string  `json:"resolved_at,omitempty"`
}

type resolveApprovalBody struct {
	Decision        string `json:"decision"`
	ArgumentsDigest string `json:"arguments_digest"`
	PreviewDigest   string `json:"preview_digest,omitempty"`
}

type resolveApprovalResponse struct {
	TokenID    string `json:"token_id"`
	ApprovalID string `json:"approval_id"`
	State      string `json:"state"`
	Decision   string `json:"decision"`
	ResolvedAt string `json:"resolved_at"`
}

func (a *DurableApprovals) ServeList(w http.ResponseWriter, r *http.Request, caller *Principal) {
	if caller == nil || caller.Class != principal.ClassOwner {
		writeError(w, &errPolicyDenied)
		return
	}
	limit := defaultApprovalsLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxApprovalsLimit {
			writeError(w, &errApprovalLimitInvalid)
			return
		}
		limit = parsed
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	cards, err := a.store.ListOpenCards(r.Context(), sessionID, limit)
	if err != nil {
		a.logger.ErrorContext(r.Context(), "list durable approval cards failed", "component", "durable_approval", "error", err)
		writeError(w, &errInternal)
		return
	}
	items := make([]approvalSummaryItem, 0, len(cards))
	for i := range cards {
		items = append(items, toApprovalSummary(&cards[i]))
	}
	writeJSON(w, http.StatusOK, approvalListResponse{
		Object: "list",
		Data:   items,
	})
}

func (a *DurableApprovals) ServeShow(w http.ResponseWriter, r *http.Request, caller *Principal, tokenID string) {
	if caller == nil || caller.Class != principal.ClassOwner {
		writeError(w, &errPolicyDenied)
		return
	}
	if !approval.IsValidDurableTokenID(tokenID) {
		writeError(w, &errApprovalTokenInvalid)
		return
	}
	card, found, err := a.store.GetCardByToken(r.Context(), tokenID)
	if err != nil {
		a.logger.ErrorContext(r.Context(), "get durable approval card failed", "component", "durable_approval", "token_id", tokenID, "error", err)
		writeError(w, &errInternal)
		return
	}
	if !found {
		writeError(w, &errApprovalNotFound)
		return
	}
	resp := approvalDetailResponse{
		approvalSummaryItem: toApprovalSummary(card),
		CardText:            card.CardText,
		Decision:            card.Decision,
		ResolvedBy:          card.ResolvedBy,
	}
	if !card.ResolvedAt.IsZero() {
		resp.ResolvedAt = card.ResolvedAt.UTC().Format(time.RFC3339Nano)
	}
	if card.FullArgumentsText != nil && (card.State == durable.ApprovalCardStateOpening || card.State == durable.ApprovalCardStatePending) {
		full := *card.FullArgumentsText
		resp.FullArguments = &full
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *DurableApprovals) ServeResolve(w http.ResponseWriter, r *http.Request, caller *Principal, tokenID string) {
	if caller == nil || caller.Class != principal.ClassOwner {
		writeError(w, &errPolicyDenied)
		return
	}
	if !approval.IsValidDurableTokenID(tokenID) {
		writeError(w, &errApprovalTokenInvalid)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		writeError(w, &errUnsupportedMediaType)
		return
	}
	if r.ContentLength > a.maxBodyBytes {
		writeError(w, &errRequestTooLarge)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, a.maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, &errRequestTooLarge)
			return
		}
		writeError(w, &errInvalidRequest)
		return
	}
	var body resolveApprovalBody
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeError(w, &errBodyNotJSON)
		return
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		writeError(w, &errBodyNotJSON)
		return
	}
	if !isValidResolveAction(body.Decision) || !approval.IsValidDigest(body.ArgumentsDigest) || (body.PreviewDigest != "" && !approval.IsValidDigest(body.PreviewDigest)) {
		writeError(w, &errApprovalResolveInvalid)
		return
	}

	res, err := a.resolver.Resolve(r.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         tokenID,
		Action:          body.Decision,
		ArgumentsDigest: body.ArgumentsDigest,
		PreviewDigest:   body.PreviewDigest,
		ResolvedBy:      caller.ID,
		CheckDigest:     true,
	})
	if err != nil {
		writeError(w, approvalErrorSpec(err))
		return
	}
	writeJSON(w, http.StatusOK, resolveApprovalResponse{
		TokenID:    res.Card.TokenID,
		ApprovalID: res.Card.ApprovalID,
		State:      durable.ApprovalCardStateResolved,
		Decision:   res.Decision,
		ResolvedAt: res.ResolvedAt.UTC().Format(time.RFC3339Nano),
	})
}

func isValidResolveAction(action string) bool {
	switch action {
	case durable.ApprovalActionApprove,
		durable.ApprovalActionReject,
		durable.ApprovalActionAllowStanding,
		durable.ApprovalActionAllowScoped:
		return true
	default:
		return false
	}
}

func approvalErrorSpec(err error) *errorSpec {
	code, ok := fault.CodeString(err)
	if !ok {
		return &errInternal
	}
	switch code {
	case "approval_not_found":
		return &errApprovalNotFound
	case "policy_denied", "approval_denied":
		return &errApprovalActionDenied
	case "approval_consumed":
		return &errApprovalConsumed
	case "approval_expired":
		return &errApprovalExpired
	case "approval_digest_mismatch":
		return &errApprovalDigestMismatch
	case "run_terminal":
		return &errRunTerminal
	default:
		return &errInternal
	}
}

func toApprovalSummary(card *durable.ApprovalCard) approvalSummaryItem {
	return approvalSummaryItem{
		TokenID:          card.TokenID,
		ApprovalID:       card.ApprovalID,
		SessionID:        card.SessionID,
		TurnID:           card.TurnID,
		ToolName:         card.ToolName,
		ToolVersion:      card.ToolVersion,
		ArgumentsDigest:  card.ArgumentsDigest,
		PreviewDigest:    card.PreviewDigest,
		Channel:          card.Channel,
		ReasonCode:       card.ReasonCode,
		TaintSource:      card.TaintSource,
		StandingAllowed:  card.StandingAllowed,
		ScopedGrantLabel: card.ScopedGrantLabel,
		FullViewRequired: card.FullArgumentsText != nil,
		State:            card.State,
		CreatedAt:        card.CreatedAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt:        card.ExpiresAt.UTC().Format(time.RFC3339Nano),
	}
}
