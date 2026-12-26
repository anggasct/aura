package smarthome

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	wsReadLimitBytes = 1 << 20
	wsInitialBackoff = time.Second
)

func (b *HomeAssistantBridge) wsURL() string {
	httpURL := b.EndpointURL("/api/websocket")
	if rest, ok := strings.CutPrefix(httpURL, "https://"); ok {
		return "wss://" + rest
	}
	if rest, ok := strings.CutPrefix(httpURL, "http://"); ok {
		return "ws://" + rest
	}
	return httpURL
}

func (b *HomeAssistantBridge) Subscribe(ctx context.Context, onEvent func(context.Context, *StateChangeEvent), onState func(online bool, reason string)) error {
	if b == nil {
		return errorf(ErrorCodeUnavailable, "smarthome bridge is unavailable")
	}
	backoff := wsInitialBackoff
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		authFailed, connected, reason := b.runWSSession(ctx, onEvent, onState)
		if authFailed {
			if onState != nil {
				onState(false, "auth_failed")
			}
			return errorf(ErrorCodeAuthFailed, "home assistant websocket authentication failed")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if onState != nil {
			onState(false, reason)
		}
		if connected {
			backoff = wsInitialBackoff
		}
		delay := jitteredBackoff(backoff, b.wsReconnectMax)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, b.wsReconnectMax)
	}
}

func (b *HomeAssistantBridge) runWSSession(ctx context.Context, onEvent func(context.Context, *StateChangeEvent), onState func(online bool, reason string)) (authFailed, connected bool, reason string) {
	dialCtx, dialCancel := context.WithTimeout(ctx, b.requestTimeout)
	conn, resp, err := websocket.Dial(dialCtx, b.wsURL(), &websocket.DialOptions{
		HTTPClient: b.httpClient,
	})
	dialCancel()
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return false, false, "dial_failed"
	}
	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "closing")
	}()
	conn.SetReadLimit(wsReadLimitBytes)

	if isAuthInvalid, authErr := b.wsAuthenticate(ctx, conn); authErr != nil {
		return isAuthInvalid, false, "auth_error"
	}

	nextID := int64(1)
	if err := b.wsHydrateAndSubscribe(ctx, conn, &nextID, onEvent); err != nil {
		return false, false, "hydrate_failed"
	}
	if onState != nil {
		onState(true, "connected")
	}

	readCh := make(chan wsReadResult, 1)
	readCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()

	go func() {
		defer close(readCh)
		for {
			_, data, readErr := conn.Read(readCtx)
			select {
			case readCh <- wsReadResult{data: data, err: readErr}:
			case <-readCtx.Done():
				return
			}
			if readErr != nil {
				return
			}
		}
	}()

	pingTicker := time.NewTicker(b.wsPingInterval)
	defer pingTicker.Stop()

	var pongTimer *time.Timer
	var pongCh <-chan time.Time
	var pendingPingID int64
	stopPong := func() {
		if pongTimer != nil {
			if !pongTimer.Stop() {
				select {
				case <-pongTimer.C:
				default:
				}
			}
			pongTimer = nil
			pongCh = nil
			pendingPingID = 0
		}
	}
	defer stopPong()

	for {
		select {
		case <-ctx.Done():
			return false, true, "context_canceled"
		case <-pongCh:
			return false, true, "pong_timeout"
		case <-pingTicker.C:
			if pendingPingID != 0 {
				return false, true, "pong_timeout"
			}
			pingID := nextID
			nextID++
			writeCtx, writeCancel := context.WithTimeout(ctx, b.requestTimeout)
			writeErr := b.wsWriteJSON(writeCtx, conn, map[string]any{
				"id":   pingID,
				"type": "ping",
			})
			writeCancel()
			if writeErr != nil {
				return false, true, "ping_write_failed"
			}
			pendingPingID = pingID
			pongTimer = time.NewTimer(b.wsPongTimeout)
			pongCh = pongTimer.C
		case res, ok := <-readCh:
			if !ok || res.err != nil {
				return false, true, "read_closed"
			}
			var env haWSEnvelope
			if err := json.Unmarshal(res.data, &env); err != nil {
				continue
			}
			switch env.Type {
			case "pong":
				if pendingPingID == 0 || env.ID == pendingPingID {
					stopPong()
				}
			case "event":
				if onEvent != nil {
					if evt, ok := b.decodeWSEvent(env.Event); ok {
						onEvent(ctx, evt)
					}
				}
			}
		}
	}
}

type wsReadResult struct {
	data []byte
	err  error
}

type haWSEnvelope struct {
	ID      int64           `json:"id,omitempty"`
	Type    string          `json:"type"`
	Success *bool           `json:"success,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Event   json.RawMessage `json:"event,omitempty"`
}

func (b *HomeAssistantBridge) wsAuthenticate(ctx context.Context, conn *websocket.Conn) (authInvalid bool, err error) {
	readCtx, cancel := context.WithTimeout(ctx, b.requestTimeout)
	_, data, err := conn.Read(readCtx)
	cancel()
	if err != nil {
		return false, err
	}
	var env haWSEnvelope
	if err := json.Unmarshal(data, &env); err != nil || env.Type != "auth_required" {
		return false, errorf(ErrorCodeUnavailable, "unexpected home assistant websocket greeting")
	}

	writeCtx, wCancel := context.WithTimeout(ctx, b.requestTimeout)
	err = b.wsWriteJSON(writeCtx, conn, map[string]string{
		"type":         "auth",
		"access_token": b.token,
	})
	wCancel()
	if err != nil {
		return false, err
	}

	respCtx, rCancel := context.WithTimeout(ctx, b.requestTimeout)
	_, respData, err := conn.Read(respCtx)
	rCancel()
	if err != nil {
		return false, err
	}
	var respEnv haWSEnvelope
	if err := json.Unmarshal(respData, &respEnv); err != nil {
		return false, err
	}
	switch respEnv.Type {
	case "auth_ok":
		return false, nil
	case "auth_invalid":
		return true, errorf(ErrorCodeAuthFailed, "home assistant rejected websocket auth")
	default:
		return false, errorf(ErrorCodeUnavailable, "unexpected home assistant auth response")
	}
}

func (b *HomeAssistantBridge) wsHydrateAndSubscribe(ctx context.Context, conn *websocket.Conn, nextID *int64, onEvent func(context.Context, *StateChangeEvent)) error {
	areas := make(map[string]string)
	entAreas := make(map[string]string)

	if res, ok, err := b.wsCommand(ctx, conn, nextID, map[string]any{"type": "config/area_registry/list"}); err != nil {
		return err
	} else if ok {
		var rawAreas []struct {
			AreaID string `json:"area_id"`
			Name   string `json:"name"`
		}
		if json.Unmarshal(res, &rawAreas) == nil {
			for _, a := range rawAreas {
				id := SanitizeUntrustedText(a.AreaID, 64)
				if id != "" {
					areas[id] = SanitizeUntrustedText(a.Name, 128)
				}
			}
		}
	}

	if res, ok, err := b.wsCommand(ctx, conn, nextID, map[string]any{"type": "config/entity_registry/list"}); err != nil {
		return err
	} else if ok {
		var rawEnts []struct {
			EntityID string `json:"entity_id"`
			AreaID   string `json:"area_id"`
		}
		if json.Unmarshal(res, &rawEnts) == nil {
			for _, e := range rawEnts {
				if IsValidEntityID(e.EntityID) && strings.TrimSpace(e.AreaID) != "" {
					entAreas[e.EntityID] = SanitizeUntrustedText(e.AreaID, 64)
				}
			}
		}
	}
	b.updateAreaRegistry(areas, entAreas)

	if res, ok, err := b.wsCommand(ctx, conn, nextID, map[string]any{"type": "get_states"}); err != nil {
		return err
	} else if ok && onEvent != nil {
		var rawStates []haStateObject
		if json.Unmarshal(res, &rawStates) == nil {
			now := b.now().UTC()
			for i := range rawStates {
				snap, valid := b.decodeStateObject(&rawStates[i])
				if !valid {
					continue
				}
				onEvent(ctx, &StateChangeEvent{
					EntityID:    snap.EntityID,
					NewState:    &snap,
					OccurredAt:  now,
					InitialSync: true,
				})
			}
		}
	}

	_, ok, err := b.wsCommand(ctx, conn, nextID, map[string]any{
		"type":       "subscribe_events",
		"event_type": "state_changed",
	})
	if err != nil {
		return err
	}
	if !ok {
		return errorf(ErrorCodeUnavailable, "home assistant subscribe_events rejected")
	}
	return nil
}

func (b *HomeAssistantBridge) wsCommand(ctx context.Context, conn *websocket.Conn, nextID *int64, payload map[string]any) (json.RawMessage, bool, error) {
	id := *nextID
	*nextID++
	payload["id"] = id

	writeCtx, wCancel := context.WithTimeout(ctx, b.requestTimeout)
	err := b.wsWriteJSON(writeCtx, conn, payload)
	wCancel()
	if err != nil {
		return nil, false, err
	}

	deadlineCtx, rCancel := context.WithTimeout(ctx, b.requestTimeout)
	defer rCancel()
	for {
		_, data, readErr := conn.Read(deadlineCtx)
		if readErr != nil {
			return nil, false, readErr
		}
		var env haWSEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		if env.Type == "result" && env.ID == id {
			ok := env.Success != nil && *env.Success
			return env.Result, ok, nil
		}
	}
}

func (b *HomeAssistantBridge) wsWriteJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, raw)
}

func (b *HomeAssistantBridge) decodeWSEvent(raw json.RawMessage) (*StateChangeEvent, bool) {
	var evt struct {
		EventType string           `json:"event_type"`
		TimeFired string           `json:"time_fired"`
		Context   *haContextObject `json:"context,omitempty"`
		Data      struct {
			EntityID string         `json:"entity_id"`
			OldState *haStateObject `json:"old_state"`
			NewState *haStateObject `json:"new_state"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &evt); err != nil {
		return nil, false
	}
	if evt.EventType != "" && evt.EventType != "state_changed" {
		return nil, false
	}
	if !IsValidEntityID(evt.Data.EntityID) {
		return nil, false
	}
	occurredAt, err := time.Parse(time.RFC3339Nano, evt.TimeFired)
	if err != nil || occurredAt.IsZero() {
		occurredAt = b.now().UTC()
	}
	var oldSnap, newSnap *EntitySnapshot
	if evt.Data.OldState != nil {
		if s, ok := b.decodeStateObject(evt.Data.OldState); ok {
			oldSnap = &s
		}
	}
	if evt.Data.NewState != nil {
		if s, ok := b.decodeStateObject(evt.Data.NewState); ok {
			newSnap = &s
		}
	}
	if newSnap == nil {
		return nil, false
	}
	evCtx := newSnap.Context
	if evt.Context != nil {
		if id := SanitizeUntrustedText(evt.Context.ID, 128); id != "" {
			evCtx.ID = id
		}
		if uid := SanitizeUntrustedText(evt.Context.UserID, 128); uid != "" {
			evCtx.UserID = uid
		}
		if pid := SanitizeUntrustedText(evt.Context.ParentID, 128); pid != "" {
			evCtx.ParentID = pid
		}
	}
	return &StateChangeEvent{
		EntityID:   evt.Data.EntityID,
		OldState:   oldSnap,
		NewState:   newSnap,
		Context:    evCtx,
		OccurredAt: occurredAt.UTC(),
	}, true
}

func jitteredBackoff(base, maxBackoff time.Duration) time.Duration {
	if base <= 0 {
		base = wsInitialBackoff
	}
	if maxBackoff < base {
		maxBackoff = base
	}
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return min(base, maxBackoff)
	}
	ratio := float64(uint16(b[0])<<8|uint16(b[1])) / 65535.0
	jitter := time.Duration(float64(base) * 0.25 * ratio)
	return min(base+jitter, maxBackoff)
}
