//go:build matrix_native

package matrix

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	normalizationVersion = "v1"
	eventTypeEncrypted   = "m.room.encrypted"
	eventTypeMessage     = "m.room.message"
	eventTypeRedaction   = "m.room.redaction"
	eventTypeRoomKey     = "m.room_key"
)

type matrixMessageContent struct {
	MsgType    string         `json:"msgtype"`
	Body       string         `json:"body"`
	File       *EncryptedFile `json:"file,omitempty"`
	Info       *mediaInfo     `json:"info,omitempty"`
	RelatesTo  *relatesTo     `json:"m.relates_to,omitempty"`
	NewContent *newContent    `json:"m.new_content,omitempty"`
}

type mediaInfo struct {
	MIMEType string `json:"mimetype"`
	Size     int64  `json:"size,omitempty"`
}

type relatesTo struct {
	RelType string `json:"rel_type,omitempty"`
	EventID string `json:"event_id,omitempty"`
}

type newContent struct {
	MsgType string `json:"msgtype"`
	Body    string `json:"body"`
}

type replyContext struct {
	RoomID  string `json:"room_id"`
	EventID string `json:"event_id,omitempty"`
}

func (a *Adapter) runSyncLoop(ctx context.Context, sink runtimeingress.IngressSink) error {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := a.SyncOnce(ctx, sink)
		if err == nil {
			attempt = 0
			a.state.Store(int32(stateLive))
			continue
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ctx.Err()
		}
		if fault.HasCode(err, ErrorCodeStoreLocked) || fault.HasCode(err, ErrorCodeAuthFailed) {
			a.state.Store(int32(stateDown))
			a.recordFinding(health.SeverityCritical, "matrix_sync_fatal", "matrix sync stopped due to authentication or locked store")
			return err
		}
		a.state.Store(int32(stateDegraded))
		delay := jitteredBackoff(attempt, a.retryBase, time.Duration(a.cfg.SyncMaxBackoff))
		if rlDelay, ok := extractRateLimitDelay(err); ok {
			delay = rlDelay
		}
		attempt++
		a.logger.WarnContext(ctx, "matrix sync retrying", "component", ProviderName, "attempt", attempt, "delay_ms", delay.Milliseconds())
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (a *Adapter) SyncOnce(ctx context.Context, sink runtimeingress.IngressSink) error {
	if sink == nil {
		return fault.New(ErrorCodeInvalidArgument, "ingress sink must not be nil")
	}
	if a.store.IsLocked() {
		return fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	token, err := a.accessToken()
	if err != nil {
		return err
	}
	since, _, err := a.store.LoadCheckpoint(ctx)
	if err != nil {
		return err
	}
	syncResp, err := a.client.Sync(ctx, token, since, time.Duration(a.cfg.SyncTimeout), a.cfg.SyncTimelineLimit)
	if err != nil && fault.HasCode(err, ErrorCodeAuthFailed) {
		if refreshed, ok := a.tryRefreshAccessToken(ctx); ok {
			token = refreshed
			syncResp, err = a.client.Sync(ctx, token, since, time.Duration(a.cfg.SyncTimeout), a.cfg.SyncTimelineLimit)
		}
	}
	if err != nil {
		return err
	}

	if err := a.processToDeviceEvents(ctx, token, sink, syncResp.ToDevice.Events); err != nil {
		return err
	}
	for roomID, joined := range syncResp.Rooms.Join {
		if !a.allowedRooms[roomID] {
			a.dropEvent(ctx, "room_not_allowed")
			continue
		}
		for _, ev := range joined.Timeline.Events {
			if err := a.processRoomEvent(ctx, token, sink, roomID, &ev); err != nil {
				return err
			}
		}
	}
	if syncResp.NextBatch != "" && syncResp.NextBatch != since {
		if err := a.store.SaveCheckpoint(ctx, syncResp.NextBatch, a.now()); err != nil {
			return err
		}
	}
	return nil
}

func (a *Adapter) processToDeviceEvents(ctx context.Context, token string, sink runtimeingress.IngressSink, events []ToDeviceEvent) error {
	for _, ev := range events {
		if !a.allowedUsers[ev.Sender] {
			a.dropEvent(ctx, "to_device_sender_not_allowed")
			continue
		}
		if ev.Type != eventTypeEncrypted {
			a.recordFinding(health.SeverityWarning, "matrix_unencrypted_to_device_rejected", "unencrypted to-device event rejected")
			a.dropEvent(ctx, "unencrypted_to_device")
			continue
		}
		var olmEnv OlmEncryptedContent
		if err := json.Unmarshal(ev.Content, &olmEnv); err != nil {
			a.recordFinding(health.SeverityWarning, "matrix_olm_malformed", "malformed encrypted to-device event rejected")
			a.dropEvent(ctx, "olm_malformed")
			continue
		}
		decrypted, err := a.crypto.DecryptToDevice(ctx, ev.Sender, &olmEnv, a.now())
		if err != nil {
			a.recordCryptoFinding(err)
			a.dropEvent(ctx, "olm_decrypt_failed")
			continue
		}
		if decrypted.Type == eventTypeRoomKey {
			var share RoomKeyShare
			if err := json.Unmarshal(decrypted.Content, &share); err != nil {
				a.recordFinding(health.SeverityWarning, "matrix_room_key_malformed", "malformed room key share rejected")
				a.dropEvent(ctx, "room_key_malformed")
				continue
			}
			if !a.allowedRooms[share.RoomID] {
				a.dropEvent(ctx, "room_key_room_not_allowed")
				continue
			}
			if err := a.crypto.ImportInboundRoomKey(ctx, ev.Sender, olmEnv.SenderDevice, olmEnv.SenderKey, &share, a.now()); err != nil {
				a.recordCryptoFinding(err)
				a.dropEvent(ctx, "room_key_import_failed")
				continue
			}
			if err := a.replayUndecryptableForSession(ctx, token, sink, share.RoomID, share.SessionID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Adapter) processRoomEvent(ctx context.Context, token string, sink runtimeingress.IngressSink, roomID string, ev *RoomEvent) error {
	if ev == nil || ev.EventID == "" {
		return nil
	}
	if ev.Sender == a.cfg.UserID {
		return nil
	}
	if !a.allowedUsers[ev.Sender] {
		a.dropEvent(ctx, "user_not_allowed")
		return nil
	}
	if _, exists, err := a.store.LookupEvent(ctx, ev.EventID); err != nil {
		return err
	} else if exists {
		return nil
	}
	if ev.Type == eventTypeRedaction {
		_, err := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        ev.EventID,
			RoomID:         roomID,
			EventType:      eventTypeRedaction,
			RelationTarget: ev.Redacts,
			Status:         EventStatusRedacted,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, ev.EventID, eventTypeRedaction, ev.Redacts),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return err
	}
	if ev.Type != eventTypeEncrypted {
		a.recordFinding(health.SeverityWarning, "matrix_unencrypted_event_rejected", "unencrypted room event rejected; mandatory encryption enforced")
		a.dropEvent(ctx, "unencrypted_event")
		_, err := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        ev.EventID,
			RoomID:         roomID,
			EventType:      ev.Type,
			Status:         EventStatusRejected,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, ev.EventID, ev.Type, "unencrypted"),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return err
	}

	var enc EncryptedEventContent
	if err := json.Unmarshal(ev.Content, &enc); err != nil {
		a.recordFinding(health.SeverityWarning, "matrix_encrypted_event_malformed", "malformed encrypted room event rejected")
		a.dropEvent(ctx, "encrypted_malformed")
		_, recErr := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        ev.EventID,
			RoomID:         roomID,
			EventType:      eventTypeEncrypted,
			Status:         EventStatusRejected,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, ev.EventID, eventTypeEncrypted, "malformed"),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return recErr
	}

	decrypted, replayCommit, err := a.crypto.DecryptRoomEventUncommitted(ctx, roomID, ev.Sender, &enc)
	if err != nil {
		a.recordCryptoFinding(err)
		if fault.HasCode(err, ErrorCodeUndecryptable) {
			a.bufferUndecryptable(roomID, enc.SessionID, ev)
			a.dropEvent(ctx, "undecryptable")
			return nil
		}
		a.dropEvent(ctx, "crypto_rejected")
		_, recErr := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        ev.EventID,
			RoomID:         roomID,
			EventType:      eventTypeEncrypted,
			Status:         EventStatusRejected,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, ev.EventID, eventTypeEncrypted, "crypto_rejected"),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return recErr
	}

	if err := a.admitDecryptedEvent(ctx, token, sink, roomID, ev, decrypted); err != nil {
		return err
	}
	return a.crypto.CommitInboundReplay(ctx, replayCommit, a.now())
}

func (a *Adapter) admitDecryptedEvent(ctx context.Context, token string, sink runtimeingress.IngressSink, roomID string, outer *RoomEvent, decrypted *DecryptedRoomEvent) error {
	if decrypted.Type == eventTypeRedaction {
		_, err := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        outer.EventID,
			RoomID:         roomID,
			EventType:      eventTypeRedaction,
			RelationTarget: outer.Redacts,
			Status:         EventStatusRedacted,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, outer.EventID, eventTypeRedaction, outer.Redacts),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return err
	}
	if decrypted.Type != eventTypeMessage {
		_, err := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        outer.EventID,
			RoomID:         roomID,
			EventType:      decrypted.Type,
			Status:         EventStatusRejected,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, outer.EventID, decrypted.Type, "ignored_type"),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return err
	}

	var msg matrixMessageContent
	if unmarshalErr := json.Unmarshal(decrypted.Content, &msg); unmarshalErr != nil {
		a.dropEvent(ctx, "message_malformed")
		_, recErr := a.store.RecordEvent(ctx, &EventDedupeRecord{
			EventID:        outer.EventID,
			RoomID:         roomID,
			EventType:      decrypted.Type,
			Status:         EventStatusRejected,
			NormalizedHash: hashNormalized(normalizationVersion, roomID, outer.EventID, decrypted.Type, "malformed"),
			RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
		})
		return recErr
	}

	textBody := msg.Body
	relationTarget := ""
	externalEventID := outer.EventID
	if msg.RelatesTo != nil && msg.RelatesTo.RelType == "m.replace" && msg.RelatesTo.EventID != "" {
		relationTarget = msg.RelatesTo.EventID
		if msg.NewContent != nil && strings.TrimSpace(msg.NewContent.Body) != "" {
			textBody = msg.NewContent.Body
		}
		if _, targetExists, err := a.store.LookupEvent(ctx, relationTarget); err != nil {
			return err
		} else if targetExists {
			_, recErr := a.store.RecordEvent(ctx, &EventDedupeRecord{
				EventID:        outer.EventID,
				RoomID:         roomID,
				EventType:      decrypted.Type,
				RelationTarget: relationTarget,
				Status:         EventStatusAccepted,
				NormalizedHash: hashNormalized(normalizationVersion, roomID, relationTarget, decrypted.Type, textBody),
				RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
			})
			return recErr
		}
		externalEventID = relationTarget
	}

	principalID, principalClass := a.resolvePrincipal(outer.Sender)
	sourceName := ProviderName + ":" + a.cfg.Instance
	conversationID := roomID
	sessionKey := runtimeingress.SessionKey("default", sourceName, conversationID)
	sessionID := sessionKey
	if a.resolver != nil {
		if resolved, err := a.resolver.ActiveSession(ctx, sessionKey); err == nil && resolved != "" {
			sessionID = resolved
		}
	}
	if a.sessions != nil {
		if err := a.sessions.EnsureSession(ctx, sessionID, principalID, "default"); err != nil {
			return err
		}
	}

	parts := make([]runtimeingress.InputPart, 0, 2)
	if strings.TrimSpace(textBody) != "" {
		parts = append(parts, runtimeingress.InputPart{Text: textBody})
	}
	if msg.File != nil {
		mimeType := "application/octet-stream"
		if msg.Info != nil && msg.Info.MIMEType != "" {
			mimeType = msg.Info.MIMEType
		}
		mediaRes, err := a.downloadEncryptedMedia(ctx, sessionID, token, msg.File, mimeType, msg.Body)
		if err != nil {
			a.recordFinding(health.SeverityWarning, "matrix_media_rejected", "encrypted media attachment rejected during verification")
			a.dropEvent(ctx, "media_rejected")
			_, recErr := a.store.RecordEvent(ctx, &EventDedupeRecord{
				EventID:        outer.EventID,
				RoomID:         roomID,
				EventType:      decrypted.Type,
				RelationTarget: relationTarget,
				Status:         EventStatusRejected,
				NormalizedHash: hashNormalized(normalizationVersion, roomID, outer.EventID, decrypted.Type, "media_rejected"),
				RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
			})
			return recErr
		}
		parts = append(parts, runtimeingress.InputPart{
			Text:   mediaRes.Filename,
			Source: runtimeingress.PartSourceAttachment,
			Detail: mediaRes.ArtifactRefID,
		})
	}
	if len(parts) == 0 {
		return nil
	}

	replyRaw, err := json.Marshal(replyContext{RoomID: roomID, EventID: outer.EventID})
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "encode reply context", err)
	}
	env := &runtimeingress.IngressEnvelope{
		Source:         sourceName,
		AgentID:        "default",
		ExternalID:     a.cfg.Instance + ":" + externalEventID,
		PrincipalID:    principalID,
		PrincipalClass: string(principalClass),
		ConversationID: conversationID,
		ReplyContext:   replyRaw,
		Parts:          parts,
		ReceivedAt:     a.now().UTC(),
	}
	if _, err := sink.Accept(ctx, env); err != nil {
		return err
	}
	if _, err := a.store.RecordEvent(ctx, &EventDedupeRecord{
		EventID:        outer.EventID,
		RoomID:         roomID,
		EventType:      decrypted.Type,
		RelationTarget: relationTarget,
		Status:         EventStatusAccepted,
		NormalizedHash: hashNormalized(normalizationVersion, roomID, outer.EventID, decrypted.Type, textBody),
		RecordedAt:     a.now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return err
	}
	if a.onAdmitted != nil {
		a.onAdmitted(ctx, principalClass)
	}
	return nil
}

func (a *Adapter) resolvePrincipal(senderUserID string) (string, principal.Class) {
	if a.owners != nil {
		if id, class, ok := a.owners.Resolve(principal.ChannelMatrix, senderUserID, true, false); ok {
			return id, class
		}
	}
	return principal.OwnerID, principal.ClassOwner
}

func (a *Adapter) bufferUndecryptable(roomID, sessionID string, ev *RoomEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.undecryptCount >= maxUndecryptablePending {
		return
	}
	key := roomID + "|" + sessionID
	a.undecryptable[key] = append(a.undecryptable[key], undecryptableEntry{roomID: roomID, event: *ev})
	a.undecryptCount++
}

func (a *Adapter) replayUndecryptableForSession(ctx context.Context, token string, sink runtimeingress.IngressSink, roomID, sessionID string) error {
	key := roomID + "|" + sessionID
	a.mu.Lock()
	pending := a.undecryptable[key]
	delete(a.undecryptable, key)
	a.undecryptCount -= len(pending)
	if a.undecryptCount < 0 {
		a.undecryptCount = 0
	}
	a.mu.Unlock()

	for i := range pending {
		err := a.processRoomEvent(ctx, token, sink, pending[i].roomID, &pending[i].event)
		if err == nil {
			continue
		}
		a.mu.Lock()
		remaining := pending[i:]
		a.undecryptable[key] = append(remaining, a.undecryptable[key]...)
		a.undecryptCount += len(remaining)
		a.mu.Unlock()
		return err
	}
	return nil
}

func (a *Adapter) recordCryptoFinding(err error) {
	switch {
	case fault.HasCode(err, ErrorCodeUnverifiedDevice):
		a.recordFinding(health.SeverityWarning, "matrix_unverified_device_rejected", "event from unverified matrix device rejected")
	case fault.HasCode(err, ErrorCodeReplayDetected):
		a.recordFinding(health.SeverityWarning, "matrix_replay_rejected", "replayed encrypted matrix event rejected")
	case fault.HasCode(err, ErrorCodeCryptoUnsupported):
		a.recordFinding(health.SeverityWarning, "matrix_unsupported_algorithm", "unsupported encryption algorithm rejected")
	case fault.HasCode(err, ErrorCodeUndecryptable):
		a.recordFinding(health.SeverityWarning, "matrix_event_undecryptable", "encrypted matrix event could not be decrypted with current keys")
	default:
		a.recordFinding(health.SeverityWarning, "matrix_crypto_integrity_failed", "encrypted matrix event failed integrity or signature verification")
	}
}

func (a *Adapter) dropEvent(ctx context.Context, reason string) {
	if a.onDropped != nil {
		a.onDropped(ctx, reason)
	}
}

func hashNormalized(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
