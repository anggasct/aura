package talk

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

type Connection struct {
	manager  *Manager
	ownerID  string
	deviceID string
	sink     FrameSink

	mu     sync.Mutex
	active *TalkSession
}

func (m *Manager) OpenConnection(ownerID, deviceID string, sink FrameSink) *Connection {
	return &Connection{
		manager:  m,
		ownerID:  ownerID,
		deviceID: deviceID,
		sink:     sink,
	}
}

func (c *Connection) HasActiveTalk() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active != nil
}

func (c *Connection) ActiveTalkID() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		return ""
	}
	return c.active.ID()
}

func (c *Connection) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	sess := c.active
	c.active = nil
	c.mu.Unlock()
	if sess != nil {
		sess.Stop()
	}
}

func (c *Connection) HandleAudio(ctx context.Context, pcm16 []byte, seq uint32, gap, endOfUtterance bool) error {
	if c == nil {
		return errorf(ErrorCodeUnavailable, "talk connection is unavailable")
	}
	c.mu.Lock()
	sess := c.active
	c.mu.Unlock()
	if sess == nil {
		return notFoundErr("no active talk session on connection")
	}
	return sess.PushAudio(ctx, pcm16, seq, gap, endOfUtterance)
}

func (c *Connection) HandleVideo(ctx context.Context, jpegBytes []byte, width, height uint16, seq uint32, snapshot, screenShare bool) error {
	if c == nil {
		return errorf(ErrorCodeUnavailable, "talk connection is unavailable")
	}
	c.mu.Lock()
	sess := c.active
	c.mu.Unlock()
	if sess == nil {
		return errorf(ErrorCodeVisionNotEnabled, "no active talk session on connection")
	}
	return sess.PushVideoFrame(ctx, jpegBytes, width, height, seq, snapshot, screenShare)
}

func (c *Connection) HandleJSON(ctx context.Context, frame *turn.HubFrame) error {
	if c == nil || c.manager == nil {
		return errorf(ErrorCodeUnavailable, "talk connection is unavailable")
	}
	if frame == nil {
		return validationErr("audio frame must not be nil")
	}
	switch frame.Type {
	case FrameTypeTalkStart:
		var body StartPayload
		if len(frame.Payload) > 0 {
			if err := json.Unmarshal(frame.Payload, &body); err != nil {
				c.emitConnError(ctx, "", string(ErrorCodeValidation), "invalid talk.start payload")
				return validationErr("invalid talk.start payload")
			}
		}
		if body.SessionID == "" && frame.SessionID != "" {
			body.SessionID = frame.SessionID
		}
		c.mu.Lock()
		prev := c.active
		c.active = nil
		c.mu.Unlock()
		if prev != nil {
			prev.Close(ctx, true)
		}
		sess, err := c.manager.StartSession(ctx, c.ownerID, c.deviceID, &body, c.sink)
		if err != nil {
			c.emitConnError(ctx, "", errorCodeString(err, string(ErrorCodeValidation)), err.Error())
			return err
		}
		c.mu.Lock()
		c.active = sess
		c.mu.Unlock()
		return nil

	case FrameTypeTalkUtterance:
		var body UtterancePayload
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			c.emitConnError(ctx, "", string(ErrorCodeValidation), "invalid talk.utterance payload")
			return validationErr("invalid talk.utterance payload")
		}
		sess, err := c.resolveSession(body.TalkID)
		if err != nil {
			c.emitConnError(ctx, body.TalkID, errorCodeString(err, string(ErrorCodeNotFound)), err.Error())
			return err
		}
		if err := sess.HandleUtterance(ctx, &body); err != nil {
			return err
		}
		return nil

	case FrameTypeTalkBargeIn:
		var body BargeInPayload
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			c.emitConnError(ctx, "", string(ErrorCodeValidation), "invalid talk.barge_in payload")
			return validationErr("invalid talk.barge_in payload")
		}
		sess, err := c.resolveSession(body.TalkID)
		if err != nil {
			c.emitConnError(ctx, body.TalkID, errorCodeString(err, string(ErrorCodeNotFound)), err.Error())
			return err
		}
		if err := sess.HandleBargeIn(ctx, &body); err != nil {
			c.emitConnError(ctx, sess.ID(), errorCodeString(err, string(ErrorCodeValidation)), err.Error())
			return err
		}
		return nil

	case FrameTypeTalkWorkerCancel:
		var body WorkerCancelPayload
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			c.emitConnError(ctx, "", string(ErrorCodeValidation), "invalid talk.worker_cancel payload")
			return validationErr("invalid talk.worker_cancel payload")
		}
		sess, err := c.resolveSession(body.TalkID)
		if err != nil {
			c.emitConnError(ctx, body.TalkID, errorCodeString(err, string(ErrorCodeNotFound)), err.Error())
			return err
		}
		if err := sess.HandleWorkerCancel(ctx, &body); err != nil {
			c.emitConnError(ctx, sess.ID(), errorCodeString(err, string(ErrorCodeValidation)), err.Error())
			return err
		}
		return nil

	case FrameTypeTalkEnd:
		var body EndPayload
		if len(frame.Payload) > 0 {
			if err := json.Unmarshal(frame.Payload, &body); err != nil {
				c.emitConnError(ctx, "", string(ErrorCodeValidation), "invalid talk.end payload")
				return validationErr("invalid talk.end payload")
			}
		}
		sess, err := c.resolveSession(body.TalkID)
		if err != nil {
			c.emitConnError(ctx, body.TalkID, errorCodeString(err, string(ErrorCodeNotFound)), err.Error())
			return err
		}
		c.mu.Lock()
		if c.active == sess {
			c.active = nil
		}
		c.mu.Unlock()
		sess.Close(ctx, true)
		return nil

	default:
		c.emitConnError(ctx, c.ActiveTalkID(), string(ErrorCodeValidation), "unsupported talk frame type")
		return validationErr("unsupported talk frame type %q", frame.Type)
	}
}

func (c *Connection) resolveSession(talkID string) (*TalkSession, error) {
	trimmed := strings.TrimSpace(talkID)
	c.mu.Lock()
	active := c.active
	c.mu.Unlock()
	if trimmed == "" {
		if active != nil {
			return active, nil
		}
		return nil, notFoundErr("talk session not found")
	}
	if active != nil && active.ID() == trimmed {
		return active, nil
	}
	return c.manager.GetSession(c.ownerID, trimmed)
}

func (c *Connection) emitConnError(ctx context.Context, talkID, code, message string) {
	if c.sink == nil {
		return
	}
	raw, err := json.Marshal(ErrorPayload{
		TalkID:   talkID,
		Code:     code,
		Message:  message,
		Fallback: FallbackTextOnly,
	})
	if err != nil {
		return
	}
	epoch := ""
	if c.manager != nil && c.manager.hub != nil {
		epoch = c.manager.hub.Epoch()
	}
	_ = c.sink.SendJSON(ctx, &turn.HubFrame{
		HubEpoch: epoch,
		Stream:   turn.HubStreamAudio,
		Type:     FrameTypeTalkError,
		Payload:  raw,
	})
}

func errorCodeString(err error, fallback string) string {
	if code, ok := fault.CodeString(err); ok && code != "" {
		return code
	}
	return fallback
}
