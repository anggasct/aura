package runtimeengine

import (
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

func partialModelText(ev *turn.Event) (text string, partial bool) {
	if ev.Kind != turnstore.EventKindMessage {
		return "", false
	}
	var decoded struct {
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(ev.Payload, &decoded); err != nil || !decoded.Partial {
		return "", false
	}
	return turnstore.ModelText(ev.Payload, true), true
}

type deltaTracker struct {
	next uint64
	step int
}

func (d *deltaTracker) currentStep() int {
	if d.step <= 0 {
		return 1
	}
	return d.step
}

func (d *deltaTracker) observeCommitted(ev *turn.Event) {
	if ev == nil || ev.Kind != turnstore.EventKindMessage {
		return
	}
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				FunctionResponse *struct{} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(ev.Payload, &decoded); err != nil || decoded.Partial || decoded.Content == nil {
		return
	}
	if decoded.Content.Role == "user" {
		return
	}
	for _, part := range decoded.Content.Parts {
		if part.FunctionResponse != nil {
			return
		}
	}
	if d.step <= 0 {
		d.step = 1
	}
	d.step++
}

func (e *Engine) deltaFromPartial(t *turnState, tracker *deltaTracker, ev *turn.Event) (delta *turn.Event, partial bool, err error) {
	text, partial := partialModelText(ev)
	if !partial || text == "" {
		return nil, partial, nil
	}
	payload, err := turn.EncodeModelDelta(turn.ModelDelta{
		Text:  text,
		Index: tracker.next,
		Step:  tracker.currentStep(),
	})
	if err != nil {
		return nil, true, codedError(turn.ErrorCodeRuntimeInternal, "failed to encode model delta", err)
	}
	tracker.next++
	return &turn.Event{
		ID:            NewTurnID(),
		SessionID:     t.req.SessionID,
		TurnID:        t.turnID,
		Author:        ev.Author,
		Kind:          turn.EventKindModelDelta,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     time.Now().UTC(),
	}, true, nil
}
