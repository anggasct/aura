package purchases

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

type EphemeralCardCredentials struct {
	PAN            []byte `json:"-"`
	CVV            []byte `json:"-"`
	ExpMonth       int    `json:"-"`
	ExpYear        int    `json:"-"`
	CardholderName string `json:"-"`
}

func (c *EphemeralCardCredentials) Zero() {
	if c == nil {
		return
	}
	clear(c.PAN)
	clear(c.CVV)
	c.PAN = nil
	c.CVV = nil
	c.ExpMonth = 0
	c.ExpYear = 0
	c.CardholderName = ""
}

type IssueCardRequest struct {
	IdempotencyKey     string
	OrderID            string
	Currency           string
	SpendingLimitMinor int64
	MaxAuthorizations  int
	AllowedMCCs        []string
	BlockedMCCs        []string
	MerchantDomain     string
	MerchantName       string
	ExpiresAt          time.Time
}

type IssuedCard struct {
	Provider         string
	ExternalCardID   string
	Brand            string
	Last4            string
	ExpMonth         int
	ExpYear          int
	Currency         string
	SpendingLimitMin int64
	ExpiresAt        time.Time
	Credentials      *EphemeralCardCredentials
}

type CardTransaction struct {
	ExternalTxID       string    `json:"external_tx_id"`
	ExternalCardID     string    `json:"external_card_id"`
	AmountMinor        int64     `json:"amount_minor"`
	Currency           string    `json:"currency"`
	Status             string    `json:"status"`
	MerchantDescriptor string    `json:"merchant_descriptor,omitempty"`
	MerchantMCC        string    `json:"merchant_mcc,omitempty"`
	OccurredAt         time.Time `json:"occurred_at"`
}

type VirtualCardIssuerPort interface {
	ProviderName() string
	IssueCard(ctx context.Context, req *IssueCardRequest) (*IssuedCard, error)
	CloseCard(ctx context.Context, externalCardID, reason string) error
	ListCardTransactions(ctx context.Context, externalCardID string) ([]CardTransaction, error)
}

type MerchantCheckoutPort interface {
	ConnectorID() string
	SupportsDomain(domain string) bool
	VerifyQuote(ctx context.Context, order *Order) (*QuoteVerification, error)
	SubmitPayment(ctx context.Context, order *Order, card *IssuedCard) (*CheckoutConfirmation, error)
	FetchDeliveryStatus(ctx context.Context, merchantOrderRef string) (*DeliveryUpdate, error)
}

type DisputeSubmitPort interface {
	SubmitDispute(ctx context.Context, order *Order, dispute *Dispute) (string, error)
}

type ReceiptEmitterPort interface {
	EmitPurchaseReceipt(ctx context.Context, ownerID, intentID, requestDigest, outcome string, settledAt time.Time) (string, error)
}

type EffectReconcilerPort interface {
	ResolveEffect(ctx context.Context, intentID string, succeeded bool, receipt json.RawMessage, safeErrorCode string) error
}

type OwnerNotification struct {
	IdempotencyKey string
	Priority       string
	Title          string
	Body           string
	OrderID        string
	Kind           string
}

type OwnerNotifierPort interface {
	NotifyOwner(ctx context.Context, note *OwnerNotification) error
}

type BrowserCheckoutSnapshot struct {
	Origin             string
	Currency           string
	TotalMinor         int64
	OutOfStock         bool
	VerificationNeeded bool
	VerificationKind   string
	MerchantOrderRef   string
	SummaryText        string
	ScreenshotPNG      []byte
}

type IsolatedBrowserSession interface {
	Navigate(ctx context.Context, targetURL string) error
	ReadCheckoutSnapshot(ctx context.Context) (*BrowserCheckoutSnapshot, error)
	InjectPaymentFields(ctx context.Context, creds *EphemeralCardCredentials) error
	SubmitCheckout(ctx context.Context) (*BrowserCheckoutSnapshot, error)
	WaitForVerification(ctx context.Context, timeout time.Duration) (*BrowserCheckoutSnapshot, error)
	Close() error
}

type IsolatedBrowserPort interface {
	OpenIsolatedCheckout(ctx context.Context, allowedHosts []string) (IsolatedBrowserSession, error)
}

type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time {
	return time.Now().UTC()
}

const maxIssuerResponseBytes = 1 << 20

type HTTPVirtualCardIssuer struct {
	provider string
	baseURL  string
	apiKey   string
	timeout  time.Duration
	client   *http.Client
}

func NewHTTPVirtualCardIssuer(provider, baseURL, apiKey string, timeout time.Duration, client *http.Client) (*HTTPVirtualCardIssuer, error) {
	p := strings.TrimSpace(provider)
	if p == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "issuer provider is required")
	}
	trimmedBase := strings.TrimSpace(baseURL)
	if err := egress.ValidateBaseURL(trimmedBase); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "issuer base_url is invalid", err)
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "issuer api key is required")
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if client == nil {
		client = &http.Client{}
	}
	return &HTTPVirtualCardIssuer{
		provider: p,
		baseURL:  strings.TrimRight(trimmedBase, "/"),
		apiKey:   apiKey,
		timeout:  timeout,
		client:   client,
	}, nil
}

func (h *HTTPVirtualCardIssuer) ProviderName() string {
	return h.provider
}

func (h *HTTPVirtualCardIssuer) IssueCard(ctx context.Context, req *IssueCardRequest) (*IssuedCard, error) {
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "issue card request is required")
	}
	callCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	bodyPayload := struct {
		OrderID            string   `json:"order_id"`
		Currency           string   `json:"currency"`
		SpendingLimitMinor int64    `json:"spending_limit_minor"`
		MaxAuthorizations  int      `json:"max_authorizations"`
		AllowedMCCs        []string `json:"allowed_mccs,omitempty"`
		BlockedMCCs        []string `json:"blocked_mccs,omitempty"`
		MerchantDomain     string   `json:"merchant_domain,omitempty"`
		MerchantName       string   `json:"merchant_name,omitempty"`
		ExpiresAt          string   `json:"expires_at"`
	}{
		OrderID:            req.OrderID,
		Currency:           req.Currency,
		SpendingLimitMinor: req.SpendingLimitMinor,
		MaxAuthorizations:  req.MaxAuthorizations,
		AllowedMCCs:        req.AllowedMCCs,
		BlockedMCCs:        req.BlockedMCCs,
		MerchantDomain:     req.MerchantDomain,
		MerchantName:       req.MerchantName,
		ExpiresAt:          req.ExpiresAt.UTC().Format(time.RFC3339),
	}
	encoded, err := json.Marshal(bodyPayload)
	if err != nil {
		return nil, wrapError(ErrorCodeCardIssueFailed, "encode issue card request", err)
	}
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, h.baseURL+"/v1/cards", bytes.NewReader(encoded))
	if err != nil {
		return nil, wrapError(ErrorCodeCardIssueFailed, "build issue card request", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+h.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}

	resp, err := h.client.Do(httpReq)
	if err != nil {
		return nil, wrapError(ErrorCodeCardIssueFailed, "virtual card issuer request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxIssuerResponseBytes+1))
	if readErr != nil {
		return nil, wrapError(ErrorCodeCardIssueFailed, "read virtual card issuer response", readErr)
	}
	if len(raw) > maxIssuerResponseBytes {
		return nil, errorf(ErrorCodeCardIssueFailed, "virtual card issuer response exceeded size cap")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errorf(ErrorCodeCardIssueFailed, "virtual card issuer returned status %d", resp.StatusCode)
	}

	var decoded struct {
		ExternalCardID   string `json:"external_card_id"`
		Brand            string `json:"brand"`
		Last4            string `json:"last4"`
		ExpMonth         int    `json:"exp_month"`
		ExpYear          int    `json:"exp_year"`
		Currency         string `json:"currency"`
		SpendingLimitMin int64  `json:"spending_limit_minor"`
		ExpiresAt        string `json:"expires_at"`
		PAN              string `json:"pan"`
		CVV              string `json:"cvv"`
		CardholderName   string `json:"cardholder_name"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		clear(raw)
		return nil, wrapError(ErrorCodeCardIssueFailed, "decode virtual card issuer response", err)
	}
	clear(raw)

	expiresAt := req.ExpiresAt.UTC()
	if decoded.ExpiresAt != "" {
		if parsed, pErr := time.Parse(time.RFC3339Nano, decoded.ExpiresAt); pErr == nil {
			expiresAt = parsed.UTC()
		}
	}
	creds := &EphemeralCardCredentials{
		PAN:            []byte(decoded.PAN),
		CVV:            []byte(decoded.CVV),
		ExpMonth:       decoded.ExpMonth,
		ExpYear:        decoded.ExpYear,
		CardholderName: decoded.CardholderName,
	}
	return &IssuedCard{
		Provider:         h.provider,
		ExternalCardID:   decoded.ExternalCardID,
		Brand:            decoded.Brand,
		Last4:            decoded.Last4,
		ExpMonth:         decoded.ExpMonth,
		ExpYear:          decoded.ExpYear,
		Currency:         decoded.Currency,
		SpendingLimitMin: decoded.SpendingLimitMin,
		ExpiresAt:        expiresAt,
		Credentials:      creds,
	}, nil
}

func (h *HTTPVirtualCardIssuer) CloseCard(ctx context.Context, externalCardID, reason string) error {
	if strings.TrimSpace(externalCardID) == "" {
		return errorf(ErrorCodeInvalidArgument, "external_card_id is required")
	}
	callCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	encoded, err := json.Marshal(struct {
		Reason string `json:"reason"`
	}{Reason: reason})
	if err != nil {
		return wrapError(ErrorCodeCardIssueFailed, "encode close card request", err)
	}
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, fmt.Sprintf("%s/v1/cards/%s/close", h.baseURL, url.PathEscape(externalCardID)), bytes.NewReader(encoded))
	if err != nil {
		return wrapError(ErrorCodeCardIssueFailed, "build close card request", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+h.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := h.client.Do(httpReq)
	if err != nil {
		return wrapError(ErrorCodeCardIssueFailed, "close virtual card request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxIssuerResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errorf(ErrorCodeCardIssueFailed, "close virtual card returned status %d", resp.StatusCode)
	}
	return nil
}

func (h *HTTPVirtualCardIssuer) ListCardTransactions(ctx context.Context, externalCardID string) ([]CardTransaction, error) {
	if strings.TrimSpace(externalCardID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "external_card_id is required")
	}
	callCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodGet, fmt.Sprintf("%s/v1/cards/%s/transactions", h.baseURL, url.PathEscape(externalCardID)), http.NoBody)
	if err != nil {
		return nil, wrapError(ErrorCodeCheckoutFailed, "build list card transactions request", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+h.apiKey)

	resp, err := h.client.Do(httpReq)
	if err != nil {
		return nil, wrapError(ErrorCodeCheckoutFailed, "list card transactions request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxIssuerResponseBytes+1))
	if readErr != nil {
		return nil, wrapError(ErrorCodeCheckoutFailed, "read card transactions response", readErr)
	}
	if len(raw) > maxIssuerResponseBytes {
		return nil, errorf(ErrorCodeCheckoutFailed, "card transactions response exceeded size cap")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errorf(ErrorCodeCheckoutFailed, "list card transactions returned status %d", resp.StatusCode)
	}
	var decoded struct {
		Transactions []struct {
			ExternalTxID       string `json:"external_tx_id"`
			ExternalCardID     string `json:"external_card_id"`
			AmountMinor        int64  `json:"amount_minor"`
			Currency           string `json:"currency"`
			Status             string `json:"status"`
			MerchantDescriptor string `json:"merchant_descriptor"`
			MerchantMCC        string `json:"merchant_mcc"`
			OccurredAt         string `json:"occurred_at"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, wrapError(ErrorCodeCheckoutFailed, "decode card transactions response", err)
	}
	out := make([]CardTransaction, 0, len(decoded.Transactions))
	for _, tx := range decoded.Transactions {
		occurredAt := time.Now().UTC()
		if tx.OccurredAt != "" {
			if parsed, pErr := time.Parse(time.RFC3339Nano, tx.OccurredAt); pErr == nil {
				occurredAt = parsed.UTC()
			}
		}
		out = append(out, CardTransaction{
			ExternalTxID:       tx.ExternalTxID,
			ExternalCardID:     tx.ExternalCardID,
			AmountMinor:        tx.AmountMinor,
			Currency:           tx.Currency,
			Status:             tx.Status,
			MerchantDescriptor: tx.MerchantDescriptor,
			MerchantMCC:        tx.MerchantMCC,
			OccurredAt:         occurredAt,
		})
	}
	return out, nil
}
