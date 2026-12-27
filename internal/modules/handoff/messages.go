package handoff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	VisitorEventPrefix = "handoff-visitor-"
	visitorEventAuthor = "user"
)

type VisitorEventStore interface {
	UpsertEvent(ctx context.Context, e *turn.Event) (uint64, bool, error)
}

type VisitorMessage struct {
	SessionID      string
	PrincipalID    string
	AgentID        string
	Account        string
	Channel        string
	DisplayName    string
	Text           string
	IdempotencyKey string
	ReceivedAt     time.Time
}

type MessageRecorderDeps struct {
	Events           VisitorEventStore
	Handoffs         Store
	OnVisitorMessage func(ctx context.Context, msg *VisitorMessage, handoff *Handoff)
	HasConnectedApp  func(ctx context.Context) bool
	Now              func() time.Time
}

type MessageRecorder struct {
	events           VisitorEventStore
	handoffs         Store
	onVisitorMessage func(ctx context.Context, msg *VisitorMessage, handoff *Handoff)
	hasConnectedApp  func(ctx context.Context) bool
	now              func() time.Time
}

func NewMessageRecorder(deps *MessageRecorderDeps) (*MessageRecorder, error) {
	if deps == nil || deps.Events == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff message recorder requires an event store")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &MessageRecorder{
		events:           deps.Events,
		handoffs:         deps.Handoffs,
		onVisitorMessage: deps.OnVisitorMessage,
		hasConnectedApp:  deps.HasConnectedApp,
		now:              now,
	}, nil
}

func VisitorEventID(sessionID, idempotencyKey string, at time.Time) (string, error) {
	if trimmedKey := strings.TrimSpace(idempotencyKey); trimmedKey != "" {
		sum := sha256.Sum256([]byte(sessionID + "\x00" + trimmedKey))
		return VisitorEventPrefix + hex.EncodeToString(sum[:16]), nil
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate handoff visitor event id: %w", err)
	}
	return VisitorEventPrefix + strconv.FormatInt(at.UTC().UnixNano(), 10) + "-" + hex.EncodeToString(buf[:]), nil
}

func (r *MessageRecorder) RecordVisitorMessage(ctx context.Context, msg *VisitorMessage) (recorded, hasApp bool, err error) {
	if r == nil || r.events == nil {
		return false, false, fault.New(ErrorCodeUnavailable, "handoff message recorder is unavailable")
	}
	if msg == nil {
		return false, false, fault.New(ErrorCodeInvalidArgument, "visitor message must not be nil")
	}
	sessionID := strings.TrimSpace(msg.SessionID)
	text := strings.TrimSpace(msg.Text)
	if sessionID == "" || text == "" {
		return false, false, fault.New(ErrorCodeInvalidArgument, "visitor message requires session id and text")
	}
	at := msg.ReceivedAt.UTC()
	if at.IsZero() {
		at = r.now().UTC()
	}
	eventID, err := VisitorEventID(sessionID, msg.IdempotencyKey, at)
	if err != nil {
		return false, false, err
	}
	llmEv := &llm.Event{
		ID:           eventID,
		InvocationID: eventID,
		Author:       visitorEventAuthor,
		Timestamp:    at,
	}
	llmEv.Content = llm.NewContentFromText(text, llm.RoleUser)
	ev, err := turnstore.RuntimeEventFromLLM(sessionID, "", llmEv)
	if err != nil {
		return false, false, fmt.Errorf("encode handoff visitor event: %w", err)
	}
	_, existed, err := r.events.UpsertEvent(ctx, &ev)
	if err != nil {
		return false, false, fmt.Errorf("persist handoff visitor event: %w", err)
	}
	if !existed && r.onVisitorMessage != nil {
		var hPtr *Handoff
		if r.handoffs != nil {
			if h, found, hErr := r.handoffs.Get(ctx, sessionID); hErr == nil && found {
				hPtr = &h
			}
		}
		cp := *msg
		cp.SessionID = sessionID
		cp.Text = text
		cp.ReceivedAt = at
		r.onVisitorMessage(ctx, &cp, hPtr)
	}
	appConnected := r.hasConnectedApp != nil && r.hasConnectedApp(ctx)
	return !existed, appConnected, nil
}
