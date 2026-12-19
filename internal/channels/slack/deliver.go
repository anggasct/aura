package slack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

const (
	OpPostMessage   = "post_message"
	OpUpdateMessage = "update_message"
	OpUploadFile    = "upload_file"

	sendMaxAttempts = 3
)

type PostOperation struct {
	Channel  string  `json:"channel"`
	ThreadTS string  `json:"thread_ts,omitempty"`
	Text     string  `json:"text"`
	Blocks   []Block `json:"blocks,omitempty"`
}

type UpdateOperation struct {
	Channel string  `json:"channel"`
	TS      string  `json:"ts"`
	Text    string  `json:"text"`
	Blocks  []Block `json:"blocks,omitempty"`
}

type UploadOperation struct {
	Channel    string `json:"channel"`
	ThreadTS   string `json:"thread_ts,omitempty"`
	ArtifactID string `json:"artifact_id"`
	FileName   string `json:"file_name"`
	Title      string `json:"title,omitempty"`
}

type slackReceipt struct {
	Channel string `json:"channel"`
	TS      string `json:"ts,omitempty"`
	FileID  string `json:"file_id,omitempty"`
}

func (a *Adapter) Deliver(ctx context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	if req == nil {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request must not be nil")
	}
	if req.Channel == "" || req.ConversationID == "" {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request is missing channel or conversation")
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
	var target replyReference
	if err := json.Unmarshal(req.ReplyContext, &target); err != nil || target.Channel == "" {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery reply context carries no channel")
	}
	messages, err := FormatMessages(strings.Join(texts, "\n"))
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	select {
	case a.deliverSem <- struct{}{}:
	case <-ctx.Done():
		return runtimechannelhost.ProviderReceipt{}, ctx.Err()
	}
	defer func() { <-a.deliverSem }()

	base := keyBase(req)
	var receipt runtimechannelhost.ProviderReceipt
	for idx, msg := range messages {
		op := &PostOperation{
			Channel:  target.Channel,
			ThreadTS: target.ThreadTS,
			Text:     msg.FallbackText,
			Blocks:   msg.Blocks,
		}
		posted, err := a.executePost(ctx, req.ConversationID, postIdempotencyKey(base, target.Channel, idx, msg.FallbackText), op)
		if err != nil {
			return runtimechannelhost.ProviderReceipt{}, err
		}
		receipt = runtimechannelhost.ProviderReceipt{
			ProviderID: ProviderName,
			ExternalID: posted.TS,
			At:         a.now().UTC(),
		}
	}
	return receipt, nil
}

func (a *Adapter) UploadArtifact(ctx context.Context, sessionID, idempotencyKey string, op *UploadOperation) (string, error) {
	if op == nil || op.Channel == "" || op.ArtifactID == "" {
		return "", fault.New(ErrorCodeInvalidArgument, "upload operation requires channel and artifact id")
	}
	raw, err := json.Marshal(op)
	if err != nil {
		return "", fault.New(ErrorCodeProtocolInvalid, "upload operation is not serializable")
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      sessionID,
		IdempotencyKey: idempotencyKey,
		Provider:       ProviderName,
		Operation:      OpUploadFile,
		Classification: effect.ClassificationEffectful,
		Request:        raw,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if intent != nil {
			if _, stateErr := receiptFromIntent(intent, true); stateErr != nil {
				return "", stateErr
			}
		}
		return "", err
	}
	rec, err := receiptFromIntent(intent, true)
	if err != nil {
		return "", err
	}
	return rec.FileID, nil
}

func (a *Adapter) executePost(ctx context.Context, sessionID, idempotencyKey string, op *PostOperation) (slackReceipt, error) {
	raw, err := json.Marshal(op)
	if err != nil {
		return slackReceipt{}, fault.New(ErrorCodeProtocolInvalid, "post request is not serializable")
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      sessionID,
		IdempotencyKey: idempotencyKey,
		Provider:       ProviderName,
		Operation:      OpPostMessage,
		Classification: effect.ClassificationEffectful,
		Request:        raw,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		if ctx.Err() != nil {
			return slackReceipt{}, ctx.Err()
		}
		if intent != nil {
			if _, stateErr := receiptFromIntent(intent, false); stateErr != nil {
				return slackReceipt{}, stateErr
			}
		}
		return slackReceipt{}, err
	}
	return receiptFromIntent(intent, false)
}

func (a *Adapter) executeUpdate(ctx context.Context, sessionID, idempotencyKey string, op *UpdateOperation) (slackReceipt, error) {
	raw, err := json.Marshal(op)
	if err != nil {
		return slackReceipt{}, fault.New(ErrorCodeProtocolInvalid, "update request is not serializable")
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      sessionID,
		IdempotencyKey: idempotencyKey,
		Provider:       ProviderName,
		Operation:      OpUpdateMessage,
		Classification: effect.ClassificationEffectful,
		Request:        raw,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		if ctx.Err() != nil {
			return slackReceipt{}, ctx.Err()
		}
		if intent != nil {
			if _, stateErr := receiptFromIntent(intent, false); stateErr != nil {
				return slackReceipt{}, stateErr
			}
		}
		return slackReceipt{}, err
	}
	return receiptFromIntent(intent, false)
}

func (a *Adapter) SupportsIdempotency() bool {
	return false
}

func (a *Adapter) Invoke(ctx context.Context, invocation *effect.Invocation) (effect.Outcome, error) {
	if invocation == nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "invocation must not be nil")
	}
	switch invocation.Operation {
	case OpPostMessage:
		return a.invokePost(ctx, invocation.Request)
	case OpUpdateMessage:
		return a.invokeUpdate(ctx, invocation.Request)
	case OpUploadFile:
		return a.invokeUpload(ctx, invocation.Request)
	default:
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "unsupported slack effect operation")
	}
}

func (a *Adapter) invokePost(ctx context.Context, raw json.RawMessage) (effect.Outcome, error) {
	var op PostOperation
	if err := json.Unmarshal(raw, &op); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "post request is not decodable")
	}
	if op.Channel == "" || strings.TrimSpace(op.Text) == "" {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "post request is missing channel or text")
	}
	return a.dispatchWithRetry(ctx, func(callCtx context.Context, token string) (slackReceipt, error) {
		resp, err := a.client.postMessage(callCtx, token, &postMessageRequest{
			Channel:  op.Channel,
			Text:     op.Text,
			Blocks:   op.Blocks,
			ThreadTS: op.ThreadTS,
		})
		if err != nil {
			return slackReceipt{}, err
		}
		return slackReceipt{Channel: resp.Channel, TS: resp.TS}, nil
	})
}

func (a *Adapter) invokeUpdate(ctx context.Context, raw json.RawMessage) (effect.Outcome, error) {
	var op UpdateOperation
	if err := json.Unmarshal(raw, &op); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "update request is not decodable")
	}
	if op.Channel == "" || op.TS == "" || strings.TrimSpace(op.Text) == "" {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "update request is missing channel, ts, or text")
	}
	return a.dispatchWithRetry(ctx, func(callCtx context.Context, token string) (slackReceipt, error) {
		resp, err := a.client.updateMessage(callCtx, token, &updateMessageRequest{
			Channel: op.Channel,
			TS:      op.TS,
			Text:    op.Text,
			Blocks:  op.Blocks,
		})
		if err != nil {
			return slackReceipt{}, err
		}
		ts := resp.TS
		if ts == "" {
			ts = op.TS
		}
		return slackReceipt{Channel: op.Channel, TS: ts}, nil
	})
}

func (a *Adapter) invokeUpload(ctx context.Context, raw json.RawMessage) (effect.Outcome, error) {
	var op UploadOperation
	if err := json.Unmarshal(raw, &op); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "upload request is not decodable")
	}
	if op.Channel == "" || op.ArtifactID == "" {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "upload request is missing channel or artifact")
	}
	if a.artifacts == nil {
		return effect.Outcome{}, fault.New(ErrorCodeDeliveryFailed, "artifact store is not configured")
	}
	return a.dispatchWithRetry(ctx, func(callCtx context.Context, token string) (slackReceipt, error) {
		reader, meta, err := a.artifacts.Open(callCtx, op.ArtifactID)
		if err != nil {
			return slackReceipt{}, fault.Wrap(ErrorCodeDeliveryFailed, "artifact is not readable", err)
		}
		defer func() { _ = reader.Close() }()
		spooled, err := media.Spool(reader, a.cfg.MaxFileBytes)
		if err != nil {
			return slackReceipt{}, fault.Wrap(ErrorCodeAttachmentRejected, "artifact size is out of bounds", err)
		}
		defer media.Discard(spooled)
		info, err := spooled.Stat()
		if err != nil || info.Size() <= 0 || info.Size() > a.cfg.MaxFileBytes {
			return slackReceipt{}, fault.New(ErrorCodeAttachmentRejected, "artifact size is out of bounds")
		}
		filename := op.FileName
		if filename == "" {
			filename = meta.Filename
		}
		fileID, err := a.client.uploadFile(callCtx, token, op.Channel, op.ThreadTS, filename, op.Title, spooled, info.Size())
		if err != nil {
			return slackReceipt{}, err
		}
		return slackReceipt{Channel: op.Channel, FileID: fileID}, nil
	})
}

func (a *Adapter) dispatchWithRetry(ctx context.Context, call func(ctx context.Context, token string) (slackReceipt, error)) (effect.Outcome, error) {
	token, ok := a.botToken()
	if !ok {
		return effect.Outcome{SafeErrorCode: string(ErrorCodeDeliveryUnavailable)}, fault.New(ErrorCodeDeliveryUnavailable, "bot token is unavailable")
	}
	for attempt := range sendMaxAttempts {
		callCtx, cancel := context.WithTimeout(ctx, maxFileUploadTimeout)
		receipt, err := call(callCtx, token)
		cancel()
		if err == nil {
			encoded, marshalErr := json.Marshal(receipt)
			if marshalErr != nil {
				return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeDeliveryAmbiguous)}, deliveryAmbiguous("delivery receipt could not be serialized")
			}
			return effect.Outcome{
				Succeeded: true,
				Receipt:   encoded,
			}, nil
		}
		if ctx.Err() != nil {
			return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeDeliveryAmbiguous)}, deliveryAmbiguous("delivery outcome is unknown after cancellation")
		}
		apiErr, isAPI := apiErrorOf(err)
		if isAPI && apiErr.Status == http.StatusTooManyRequests && attempt+1 < sendMaxAttempts {
			delay := apiErr.RetryAfter
			if delay <= 0 {
				delay = time.Second
			}
			if !a.sleep(ctx, delay) {
				return effect.Outcome{SafeErrorCode: string(ErrorCodeDeliveryUnavailable)}, ctx.Err()
			}
			continue
		}
		if isAPI && apiErr.Ambiguous {
			return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeDeliveryAmbiguous)}, deliveryAmbiguous("slack delivery outcome is unknown")
		}
		if isAPI && apiErr.Status == http.StatusTooManyRequests {
			return effect.Outcome{SafeErrorCode: string(ErrorCodeDeliveryUnavailable)}, fault.New(ErrorCodeDeliveryUnavailable, "slack rate limit exhausted")
		}
		return effect.Outcome{SafeErrorCode: string(ErrorCodeDeliveryFailed)}, fault.Wrap(ErrorCodeDeliveryFailed, "slack delivery failed", err)
	}
	return effect.Outcome{SafeErrorCode: string(ErrorCodeDeliveryUnavailable)}, fault.New(ErrorCodeDeliveryUnavailable, "slack delivery attempts exhausted")
}

func receiptFromIntent(intent *effect.Intent, expectFile bool) (slackReceipt, error) {
	if intent == nil {
		return slackReceipt{}, deliveryAmbiguous("delivery outcome is unknown")
	}
	switch intent.State {
	case effect.StateSucceeded:
		var rec slackReceipt
		if err := json.Unmarshal(intent.ProviderReceipt, &rec); err != nil {
			return slackReceipt{}, deliveryAmbiguous("delivery receipt is unreadable")
		}
		if expectFile && rec.FileID == "" {
			return slackReceipt{}, deliveryAmbiguous("delivery receipt is missing file id")
		}
		if !expectFile && rec.TS == "" {
			return slackReceipt{}, deliveryAmbiguous("delivery receipt is missing message timestamp")
		}
		return rec, nil
	case effect.StateUnknown, effect.StateStarted:
		return slackReceipt{}, deliveryAmbiguous("delivery outcome is unknown")
	default:
		return slackReceipt{}, fault.New(ErrorCodeDeliveryFailed, "delivery settled without success")
	}
}

func keyBase(req *runtimechannelhost.DeliveryRequest) string {
	if req.EffectID != "" {
		return req.EffectID
	}
	return "anon:" + req.IdempotencyKey
}

func postIdempotencyKey(base, channel string, index int, text string) string {
	sum := sha256.Sum256([]byte(base + "|" + channel + "|" + strconv.Itoa(index) + "|" + text))
	return ProviderName + ":" + base + ":p" + strconv.Itoa(index) + ":" + hex.EncodeToString(sum[:])[:16]
}

func approvalCardKey(tokenID, kind string) string {
	return ProviderName + ":approval:" + tokenID + ":" + kind
}

func (a *Adapter) sleep(ctx context.Context, d time.Duration) bool {
	if a.sleepFn != nil {
		return a.sleepFn(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
