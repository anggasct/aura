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
	ClarificationStateOpening   = "opening"
	ClarificationStatePending   = "pending"
	ClarificationStateAnswered  = "answered"
	ClarificationStateFreeText  = "free_text"
	ClarificationStateCancelled = "cancelled"
	ClarificationStateExpired   = "expired"

	ClarificationChannelTelegram = "telegram"
	ClarificationChannelDiscord  = "discord"
	ClarificationChannelHTTP     = "http"
	ClarificationChannelApp      = "app"

	ClarificationOpSelect = "select"
	ClarificationOpToggle = "toggle"
	ClarificationOpDone   = "done"
	ClarificationOpOther  = "other"
	ClarificationOpCancel = "cancel"

	MaxClarificationQuestionsBytes = 16384
	MaxClarificationDraftBytes     = 32768
	MaxClarificationFreeTextRunes  = 2000
)

type ClarificationOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

type ClarificationQuestion struct {
	ID          string                `json:"id"`
	Prompt      string                `json:"prompt"`
	MultiSelect bool                  `json:"multi_select,omitempty"`
	Options     []ClarificationOption `json:"options"`
}

type ClarificationAnswer struct {
	ID        string   `json:"id"`
	Prompt    string   `json:"prompt"`
	Selected  []string `json:"selected"`
	OtherText string   `json:"other_text"`
}

type ClarificationResolution struct {
	Status     string                `json:"status"`
	Answers    []ClarificationAnswer `json:"answers"`
	FreeText   string                `json:"free_text"`
	ResolvedBy string                `json:"resolved_by,omitempty"`
	ResolvedAt time.Time             `json:"resolved_at,omitempty"`
}

func (r *ClarificationResolution) Encode() ([]byte, error) {
	return json.Marshal(r)
}

func IsTerminalClarificationState(state string) bool {
	switch state {
	case ClarificationStateAnswered, ClarificationStateFreeText, ClarificationStateCancelled, ClarificationStateExpired:
		return true
	default:
		return false
	}
}

func DecodeClarificationResolution(raw []byte) (ClarificationResolution, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var res ClarificationResolution
	if err := decoder.Decode(&res); err != nil {
		return ClarificationResolution{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return ClarificationResolution{}, false
	}
	if !IsTerminalClarificationState(res.Status) {
		return ClarificationResolution{}, false
	}
	if res.Answers == nil {
		res.Answers = []ClarificationAnswer{}
	}
	return res, true
}

type ClarificationPrompt struct {
	Questions []ClarificationQuestion
	Timeout   time.Duration
}

type ClarificationBridge interface {
	Ask(ctx context.Context, prompt ClarificationPrompt) (ClarificationResolution, error)
}

type PendingClarification struct {
	TokenID             string
	ClarificationID     string
	RunKey              string
	SignalName          string
	SessionID           string
	TurnID              string
	PersonaID           string
	Channel             string
	AccountName         string
	OwnerActor          string
	ScopeA              string
	ScopeB              string
	DeliveryChannel     string
	DeliveryMessageID   string
	DeliveryClosed      bool
	QuestionsJSON       string
	DraftAnswersJSON    string
	CurrentIndex        int
	AwaitingFreeText    bool
	State               string
	ResolutionJSON      string
	ResolvedBy          string
	ResolvedSurface     string
	ResolvedDeviceLabel string
	CreatedAt           time.Time
	ExpiresAt           time.Time
	ResolvedAt          time.Time
}

type ClarificationDelivery struct {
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

type ClarificationOpener interface {
	OpenPrompt(ctx context.Context, rec *PendingClarification) (deliveryChannel, deliveryMessageID string, err error)
}

type ClarificationEditor interface {
	EditPrompt(ctx context.Context, rec *PendingClarification) error
}

type ClarificationCloser interface {
	ClosePrompt(ctx context.Context, rec *PendingClarification) error
}

type PendingWaitSource interface {
	HasPendingForRun(ctx context.Context, runKey string) (bool, error)
	CompletedWaitIntervals(ctx context.Context, runKey string) ([]ApprovalWaitInterval, error)
}

type compositePendingWaitSource struct {
	sources []PendingWaitSource
}

func CompositePendingWaitSource(sources ...PendingWaitSource) PendingWaitSource {
	filtered := make([]PendingWaitSource, 0, len(sources))
	for _, s := range sources {
		if s != nil {
			filtered = append(filtered, s)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	if len(filtered) == 1 {
		return filtered[0]
	}
	return &compositePendingWaitSource{sources: filtered}
}

func (c *compositePendingWaitSource) HasPendingForRun(ctx context.Context, runKey string) (bool, error) {
	for _, s := range c.sources {
		pending, err := s.HasPendingForRun(ctx, runKey)
		if err != nil {
			return false, err
		}
		if pending {
			return true, nil
		}
	}
	return false, nil
}

func (c *compositePendingWaitSource) CompletedWaitIntervals(ctx context.Context, runKey string) ([]ApprovalWaitInterval, error) {
	var all []ApprovalWaitInterval
	for _, s := range c.sources {
		intervals, err := s.CompletedWaitIntervals(ctx, runKey)
		if err != nil {
			return nil, err
		}
		all = append(all, intervals...)
	}
	return all, nil
}

type ClarificationStore interface {
	GetByToken(ctx context.Context, tokenID string) (*PendingClarification, bool, error)
	GetByClarificationID(ctx context.Context, clarificationID string) (*PendingClarification, bool, error)
	GetActiveBySession(ctx context.Context, sessionID string) (*PendingClarification, bool, error)
	Create(ctx context.Context, rec *PendingClarification) error
	MarkPending(ctx context.Context, tokenID, deliveryChannel, deliveryMessageID string) error
	DeleteOpening(ctx context.Context, tokenID string) error
	TransitionTerminal(ctx context.Context, tokenID, state, resolvedBy string, resolvedAt time.Time) (bool, *PendingClarification, error)
	MarkDeliveryClosed(ctx context.Context, tokenID string) error
	UpsertDelivery(ctx context.Context, delivery *ClarificationDelivery) error
	ListDeliveries(ctx context.Context, tokenID string) ([]ClarificationDelivery, error)
	ListUnclosedDeliveries(ctx context.Context, tokenID string) ([]ClarificationDelivery, error)
	MarkDeliveryRowClosed(ctx context.Context, deliveryID string, closedAt time.Time) error
	HasPendingForRun(ctx context.Context, runKey string) (bool, error)
	CompletedWaitIntervals(ctx context.Context, runKey string) ([]ApprovalWaitInterval, error)
	ListOpen(ctx context.Context, sessionID string, limit int) ([]PendingClarification, error)
	ListUnclosedTerminal(ctx context.Context, limit int) ([]PendingClarification, error)
	ListOrphanedOpen(ctx context.Context, now time.Time, limit int) ([]PendingClarification, error)
}

type HandleClarificationCallbackRequest struct {
	TokenID           string
	Op                string
	QuestionIndex     int
	OptionIndex       int
	Channel           string
	AccountName       string
	Actor             string
	Scope             [2]string
	DeliveryMessageID string
	ResolvedBy        string
	DeviceLabel       string
	CheckChannelAuth  bool
}

type AnswerClarificationFreeTextRequest struct {
	SessionID        string
	Channel          string
	AccountName      string
	Actor            string
	Scope            [2]string
	Text             string
	ResolvedBy       string
	DeviceLabel      string
	CheckChannelAuth bool
}

type ResolveClarificationRequest struct {
	TokenID     string
	Status      string
	Answers     []ClarificationAnswer
	FreeText    string
	ResolvedBy  string
	Surface     string
	DeviceLabel string
}

type ClarificationActionResult struct {
	Record     *PendingClarification
	Terminal   bool
	Resolution *ClarificationResolution
}

type ClarificationResolver interface {
	HandleCallback(ctx context.Context, req *HandleClarificationCallbackRequest) (ClarificationActionResult, error)
	AnswerFreeText(ctx context.Context, req *AnswerClarificationFreeTextRequest) (ClarificationActionResult, error)
	ResolveComplete(ctx context.Context, req *ResolveClarificationRequest) (ClarificationActionResult, error)
}
