package turn

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type DeliveryMode string

const (
	DeliveryModeDefault   DeliveryMode = ""
	DeliveryModeQueue     DeliveryMode = "queue"
	DeliveryModeSteer     DeliveryMode = "steer"
	DeliveryModeInterrupt DeliveryMode = "interrupt"
)

const (
	DefaultMaxPendingSteers = 8
	MaxPendingSteersLimit   = 64
	MaxSteerIDLength        = 50
)

func IsValidDeliveryMode(mode DeliveryMode) bool {
	switch mode {
	case DeliveryModeQueue, DeliveryModeSteer, DeliveryModeInterrupt:
		return true
	default:
		return false
	}
}

func IsValidSessionDeliveryMode(mode DeliveryMode) bool {
	return mode == DeliveryModeDefault || IsValidDeliveryMode(mode)
}

func ParseDeliveryMode(raw string) (DeliveryMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(DeliveryModeQueue):
		return DeliveryModeQueue, true
	case string(DeliveryModeSteer):
		return DeliveryModeSteer, true
	case string(DeliveryModeInterrupt):
		return DeliveryModeInterrupt, true
	default:
		return DeliveryModeDefault, false
	}
}

func ParseSessionDeliveryMode(raw string) (DeliveryMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default":
		return DeliveryModeDefault, true
	default:
		return ParseDeliveryMode(raw)
	}
}

func ResolveDeliveryMode(sessionOverride, globalDefault DeliveryMode) DeliveryMode {
	if IsValidDeliveryMode(sessionOverride) {
		return sessionOverride
	}
	if IsValidDeliveryMode(globalDefault) {
		return globalDefault
	}
	return DeliveryModeQueue
}

func (o Origin) InteractiveSteerable() bool {
	if o == OriginApp || o == OriginTerminal {
		return true
	}
	return o.OnChannel("telegram") || o.OnChannel("discord")
}

func IsReservedSessionID(sessionID string) bool {
	return strings.HasPrefix(sessionID, "wf-") ||
		strings.HasPrefix(sessionID, "cron:") ||
		strings.HasPrefix(sessionID, "child:") ||
		strings.HasPrefix(sessionID, "child/") ||
		strings.HasPrefix(sessionID, "broadcast:")
}

type SteerPayload struct {
	SteerID        string `json:"steer_id"`
	TargetTurnID   string `json:"target_turn_id"`
	PrincipalID    string `json:"principal_id"`
	Origin         string `json:"origin"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	TextPreview    string `json:"text_preview,omitempty"`
	PartCount      int    `json:"part_count"`
	InputTainted   bool   `json:"input_tainted,omitempty"`
}

func EncodeSteerPayload(p *SteerPayload) ([]byte, error) {
	if p == nil {
		return json.Marshal(SteerPayload{})
	}
	return json.Marshal(*p)
}

func DecodeSteerPayload(raw json.RawMessage) (SteerPayload, bool) {
	var p SteerPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return SteerPayload{}, false
	}
	return p, true
}

func SteerTextPreview(parts []runtimeingress.InputPart) string {
	var b strings.Builder
	for i := range parts {
		text := strings.TrimSpace(parts[i].Text)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(text)
		if b.Len() >= 200 {
			break
		}
	}
	runes := []rune(b.String())
	if len(runes) > 160 {
		return string(runes[:160])
	}
	return string(runes)
}

type SteerInput struct {
	SteerID          string                     `json:"steer_id"`
	Sequence         uint64                     `json:"sequence"`
	PrincipalID      string                     `json:"principal_id"`
	PrincipalClass   principal.Class            `json:"principal_class,omitempty"`
	Origin           Origin                     `json:"origin"`
	Parts            []runtimeingress.InputPart `json:"parts"`
	InputTainted     bool                       `json:"input_tainted,omitempty"`
	InputTaintSource TaintSource                `json:"input_taint_source,omitempty"`
	CreatedAt        time.Time                  `json:"created_at,omitempty"`
}

type SteerSource interface {
	ConsumePending(ctx context.Context, sessionID, turnID string, step, limit int) ([]SteerInput, error)
}

type steerSourceContextKey struct{}

func WithSteerSource(ctx context.Context, src SteerSource) context.Context {
	if ctx == nil || src == nil {
		return ctx
	}
	return context.WithValue(ctx, steerSourceContextKey{}, src)
}

func SteerSourceFrom(ctx context.Context) SteerSource {
	if ctx == nil {
		return nil
	}
	src, _ := ctx.Value(steerSourceContextKey{}).(SteerSource)
	return src
}
