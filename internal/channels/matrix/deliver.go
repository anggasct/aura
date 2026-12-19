//go:build matrix_native

package matrix

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

type SendOperation struct {
	RoomID        string `json:"room_id"`
	TxnID         string `json:"txn_id"`
	Body          string `json:"body"`
	FormattedBody string `json:"formatted_body,omitempty"`
	Format        string `json:"format,omitempty"`
	ReplyToEvent  string `json:"reply_to_event,omitempty"`
}

type SendReceipt struct {
	RoomID  string `json:"room_id"`
	EventID string `json:"event_id"`
	TxnID   string `json:"txn_id"`
}

func DeterministicTxnID(instance, effectIdentity string, chunkIndex int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "aura-matrix-txn-v1|%s|%s|%d", instance, effectIdentity, chunkIndex))
	return "mtx-" + hex.EncodeToString(sum[:16])
}

func (a *Adapter) Deliver(ctx context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	if req == nil {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request must not be nil")
	}
	if a.store.IsLocked() {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	var target replyContext
	if err := json.Unmarshal(req.ReplyContext, &target); err != nil || !IsMatrixRoomID(target.RoomID) {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery reply context must include a valid room id")
	}
	if !a.allowedRooms[target.RoomID] {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeRoomNotAllowed, "target matrix room is not in allowlist")
	}
	var texts []string
	for _, part := range req.Parts {
		if strings.TrimSpace(part.Text) != "" {
			texts = append(texts, part.Text)
		}
	}
	if len(texts) == 0 {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request carries no text")
	}

	select {
	case a.deliverSem <- struct{}{}:
	case <-ctx.Done():
		return runtimechannelhost.ProviderReceipt{}, ctx.Err()
	}
	a.mu.Lock()
	if a.stopping || a.closed || a.store.IsLocked() {
		a.mu.Unlock()
		<-a.deliverSem
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeStoreLocked, "matrix gateway is shutting down")
	}
	a.deliverWG.Add(1)
	a.mu.Unlock()
	defer func() {
		a.deliverWG.Done()
		<-a.deliverSem
	}()

	effectIdentity := cmp.Or(req.IdempotencyKey, req.EffectID, req.ConversationID)
	chunks := SplitMessage(strings.Join(texts, "\n"))
	var lastReceipt runtimechannelhost.ProviderReceipt

	for idx, chunk := range chunks {
		formatted := FormatMessage(chunk)
		txnID := DeterministicTxnID(a.cfg.Instance, effectIdentity, idx)
		op := &SendOperation{
			RoomID:        target.RoomID,
			TxnID:         txnID,
			Body:          formatted.Body,
			FormattedBody: formatted.FormattedBody,
			Format:        formatted.Format,
		}
		if idx == 0 {
			op.ReplyToEvent = target.EventID
		}
		eventID, err := a.executeEncryptedSend(ctx, req, idx, op)
		if err != nil {
			return runtimechannelhost.ProviderReceipt{}, err
		}
		lastReceipt = runtimechannelhost.ProviderReceipt{
			ProviderID: ProviderName,
			ExternalID: eventID,
			At:         a.now().UTC(),
		}
	}
	return lastReceipt, nil
}

func (a *Adapter) executeEncryptedSend(ctx context.Context, req *runtimechannelhost.DeliveryRequest, chunkIndex int, op *SendOperation) (string, error) {
	if a.effects == nil {
		return a.sendEncryptedChunk(ctx, op)
	}
	rawReq, err := json.Marshal(op)
	if err != nil {
		return "", fault.Wrap(ErrorCodeInvalidArgument, "marshal send operation", err)
	}
	idempKey := op.TxnID
	intent, err := a.effects.Execute(ctx, newSendPrepareRequest(
		cmp.Or(req.ConversationID, op.RoomID),
		req.EffectID,
		idempKey,
		rawReq,
	), &matrixEffectProvider{adapter: a})
	if err != nil {
		if errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) || fault.HasCode(err, ErrorCodeDeliveryAmbiguous) {
			return "", runtimechannelhost.ErrDeliveryAmbiguous
		}
		return "", err
	}
	if intent == nil || len(intent.ProviderReceipt) == 0 {
		return "", runtimechannelhost.ErrDeliveryAmbiguous
	}
	var rec SendReceipt
	if err := json.Unmarshal(intent.ProviderReceipt, &rec); err != nil || rec.EventID == "" {
		return "", runtimechannelhost.ErrDeliveryAmbiguous
	}
	_ = chunkIndex
	return rec.EventID, nil
}

func (a *Adapter) sendEncryptedChunk(ctx context.Context, op *SendOperation) (string, error) {
	token, err := a.accessToken()
	if err != nil {
		return "", err
	}
	msgBody := map[string]any{
		"msgtype": "m.text",
		"body":    op.Body,
	}
	if op.Format != "" && op.FormattedBody != "" {
		msgBody["format"] = op.Format
		msgBody["formatted_body"] = op.FormattedBody
	}
	if op.ReplyToEvent != "" {
		msgBody["m.relates_to"] = map[string]any{
			"m.in_reply_to": map[string]any{
				"event_id": op.ReplyToEvent,
			},
		}
	}
	keyShare, needShare, err := a.crypto.PendingOutboundKeyShare(ctx, op.RoomID, a.now())
	if err != nil {
		return "", err
	}
	if needShare && keyShare != nil {
		if err := a.shareRoomKeyWithVerifiedDevices(ctx, token, op.TxnID, keyShare); err != nil {
			return "", err
		}
		if err := a.crypto.MarkOutboundSessionShared(ctx, op.RoomID, keyShare.SessionID, a.now()); err != nil {
			return "", err
		}
	}
	enc, _, err := a.crypto.EncryptRoomEvent(ctx, op.RoomID, eventTypeMessage, msgBody, a.now())
	if err != nil {
		return "", err
	}
	resp, err := a.client.SendEncryptedRoomEvent(ctx, token, op.RoomID, op.TxnID, enc)
	if err != nil {
		return "", err
	}
	if resp.EventID == "" {
		return "", fault.New(ErrorCodeDeliveryAmbiguous, "matrix homeserver returned empty event id")
	}
	return resp.EventID, nil
}

func (a *Adapter) shareRoomKeyWithVerifiedDevices(ctx context.Context, token, txnBase string, share *RoomKeyShare) error {
	messages := make(map[string]map[string]any)
	for _, userID := range a.cfg.AllowedUserIDs {
		verified, err := a.store.ListVerifiedDevices(ctx, userID)
		if err != nil {
			return err
		}
		if len(verified) == 0 {
			continue
		}
		perUser := make(map[string]any, len(verified))
		for i := range verified {
			dev := &verified[i]
			olmEnv, err := a.crypto.EncryptToDevice(ctx, userID, dev.DeviceID, eventTypeRoomKey, share, a.now())
			if err != nil {
				return err
			}
			perUser[dev.DeviceID] = olmEnv
		}
		messages[userID] = perUser
	}
	if len(messages) == 0 {
		return nil
	}
	return a.client.SendToDevice(ctx, token, eventTypeEncrypted, txnBase+"-keyshare", messages)
}

func (a *Adapter) EffectProvider() effect.Provider {
	return &matrixEffectProvider{adapter: a}
}

type matrixEffectProvider struct {
	adapter *Adapter
}

func (*matrixEffectProvider) SupportsIdempotency() bool {
	return true
}

func (p *matrixEffectProvider) Invoke(ctx context.Context, inv *effect.Invocation) (effect.Outcome, error) {
	if inv == nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "effect invocation must not be nil")
	}
	var op SendOperation
	if err := json.Unmarshal(inv.Request, &op); err != nil {
		return effect.Outcome{SafeErrorCode: string(ErrorCodeInvalidArgument)}, fault.Wrap(ErrorCodeInvalidArgument, "decode send operation", err)
	}
	eventID, err := p.adapter.sendEncryptedChunk(ctx, &op)
	if err != nil {
		if fault.HasCode(err, ErrorCodeRateLimited) {
			return effect.Outcome{
				Ambiguous:     false,
				Succeeded:     false,
				SafeErrorCode: string(ErrorCodeRateLimited),
			}, err
		}
		if fault.HasCode(err, ErrorCodeTransportFailed) || fault.HasCode(err, ErrorCodeDeliveryAmbiguous) {
			return effect.Outcome{
				Ambiguous:     true,
				SafeErrorCode: string(ErrorCodeDeliveryAmbiguous),
			}, nil
		}
		return effect.Outcome{
			Succeeded:     false,
			SafeErrorCode: string(ErrorCodeTransportFailed),
		}, err
	}
	rawReceipt, err := json.Marshal(SendReceipt{
		RoomID:  op.RoomID,
		EventID: eventID,
		TxnID:   op.TxnID,
	})
	if err != nil {
		return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeStorageFailed)}, err
	}
	return effect.Outcome{
		Succeeded: true,
		Receipt:   rawReceipt,
	}, nil
}

func (a *Adapter) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	if intent == nil {
		return effect.Evidence{}, fault.New(ErrorCodeInvalidArgument, "effect intent must not be nil")
	}
	if intent.Provider != ProviderName || intent.Operation != OpSendEncryptedMessage {
		return effect.Evidence{}, nil
	}
	var op SendOperation
	if unmarshalErr := json.Unmarshal(intent.RequestJSON, &op); unmarshalErr != nil {
		return effect.Evidence{Definitive: true, Succeeded: false, SafeErrorCode: string(ErrorCodeInvalidArgument)}, fault.Wrap(ErrorCodeInvalidArgument, "decode matrix send operation", unmarshalErr)
	}
	if op.RoomID == "" || op.TxnID == "" {
		return effect.Evidence{Definitive: true, Succeeded: false, SafeErrorCode: string(ErrorCodeInvalidArgument)}, nil
	}
	token, err := a.accessToken()
	if err != nil {
		return effect.Evidence{}, err
	}
	msgs, err := a.client.RoomMessages(ctx, token, op.RoomID, 50)
	if err != nil {
		return effect.Evidence{}, err
	}
	for _, ev := range msgs.Chunk {
		if ev.Unsigned != nil && ev.Unsigned.TransactionID == op.TxnID && ev.EventID != "" {
			rawReceipt, marshalErr := json.Marshal(SendReceipt{
				RoomID:  op.RoomID,
				EventID: ev.EventID,
				TxnID:   op.TxnID,
			})
			if marshalErr != nil {
				return effect.Evidence{}, marshalErr
			}
			return effect.Evidence{
				Definitive: true,
				Succeeded:  true,
				Receipt:    rawReceipt,
			}, nil
		}
	}
	return effect.Evidence{Definitive: false}, nil
}
