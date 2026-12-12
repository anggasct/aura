package discord

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	OpSendMessage             = "send_message"
	opEditMessage             = "edit_message"
	opDeleteMessage           = "delete_message"
	discordCodeUnknownMessage = 10008
	defaultDeleteTimeout      = restTimeout
)

const (
	discordMessageLimit = 2000
	maxTextMessages     = 3
	sendMaxAttempts     = 3
	sendTimeout         = 30 * time.Second
	rateLimitCap        = time.Minute
	maxRestErrorBytes   = 1 << 16
)

type EffectRunner interface {
	Execute(ctx context.Context, req *effect.PrepareRequest, provider effect.Provider) (*effect.Intent, error)
}

type SendOperation struct {
	ChannelID    string             `json:"channel_id"`
	Text         string             `json:"text"`
	ReplyTo      string             `json:"reply_to_message_id,omitempty"`
	FileName     string             `json:"file_name,omitempty"`
	FileBody     []byte             `json:"file_body,omitempty"`
	ArtifactID   string             `json:"artifact_id,omitempty"`
	FileMIMEType string             `json:"file_mime_type,omitempty"`
	Components   []componentPayload `json:"components,omitempty"`
	Previews     bool               `json:"previews,omitempty"`
}

type editOperation struct {
	ChannelID       string `json:"channel_id"`
	MessageID       string `json:"message_id"`
	Text            string `json:"text"`
	ClearComponents bool   `json:"clear_components,omitempty"`
	Previews        bool   `json:"previews,omitempty"`
}

type deleteOperation struct {
	ChannelID string `json:"channel_id"`
	MessageID string `json:"message_id"`
}

type discordAPIError struct {
	Code int `json:"code"`
}

type messageReceipt struct {
	MessageID string `json:"message_id"`
	ChannelID string `json:"channel_id"`
}

func neutralizeMentions(text string) string {
	replacer := strings.NewReplacer("@everyone", "@\u200beveryone", "@here", "@\u200bhere")
	return replacer.Replace(text)
}

func splitMessage(text string) []string {
	if len([]rune(text)) <= discordMessageLimit {
		return []string{text}
	}
	var chunks []string
	var current strings.Builder
	currentRunes := 0
	flush := func() {
		if currentRunes > 0 {
			chunks = append(chunks, current.String())
			current.Reset()
			currentRunes = 0
		}
	}
	for _, line := range strings.SplitAfter(text, "\n") {
		runes := []rune(line)
		for len(runes) > 0 {
			room := discordMessageLimit - currentRunes
			if room <= 0 {
				flush()
				room = discordMessageLimit
			}
			take := room
			if len(runes) < take {
				take = len(runes)
			}
			current.WriteString(string(runes[:take]))
			currentRunes += take
			runes = runes[take:]
		}
	}
	flush()
	return chunks
}

func idempotencyKey(effectID, channelID, chunk, text string) string {
	sum := sha256.Sum256([]byte(effectID + "|" + channelID + "|" + chunk + "|" + text))
	return "discord:" + effectID + ":" + chunk + ":" + hex.EncodeToString(sum[:])[:16]
}

func deleteKey(turnID, messageID string) string {
	sum := sha256.Sum256([]byte(messageID))
	return "discord:" + turnID + ":d:" + hex.EncodeToString(sum[:])[:16]
}

func (a *Adapter) SupportsIdempotency() bool {
	return false
}

func (a *Adapter) Invoke(ctx context.Context, invocation *effect.Invocation) (effect.Outcome, error) {
	if invocation == nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "invocation must not be nil")
	}
	switch invocation.Operation {
	case OpSendMessage:
		return a.invokeSend(ctx, invocation)
	case opEditMessage:
		return a.invokeEdit(ctx, invocation)
	case opDeleteMessage:
		return a.invokeDelete(ctx, invocation)
	case OpCreateThread:
		return a.invokeCreateThread(ctx, invocation)
	default:
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "unsupported effect operation")
	}
}

func (a *Adapter) invokeSend(ctx context.Context, invocation *effect.Invocation) (effect.Outcome, error) {
	var operation SendOperation
	if err := json.Unmarshal(invocation.Request, &operation); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "send request is not decodable")
	}
	if operation.ChannelID == "" || (operation.Text == "" && operation.ArtifactID == "" && len(operation.FileBody) == 0) {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "send request is missing channel or text")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	messageID, outcome, err := a.postMessage(ctx, token, &operation)
	if err != nil {
		return effect.Outcome{}, err
	}
	if !outcome.Succeeded {
		return outcome, nil
	}
	receipt, err := json.Marshal(messageReceipt{MessageID: messageID, ChannelID: operation.ChannelID})
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeProtocolInvalid, "receipt is not serializable")
	}
	outcome.Receipt = receipt
	return outcome, nil
}

func (a *Adapter) invokeEdit(ctx context.Context, invocation *effect.Invocation) (effect.Outcome, error) {
	var operation editOperation
	if err := json.Unmarshal(invocation.Request, &operation); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "edit request is not decodable")
	}
	if operation.ChannelID == "" || operation.MessageID == "" || operation.Text == "" {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "edit request is missing channel, message, or text")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	outcome, err := a.patchMessage(ctx, token, &operation)
	if err != nil {
		return effect.Outcome{}, err
	}
	if !outcome.Succeeded {
		return outcome, nil
	}
	receipt, err := json.Marshal(messageReceipt{MessageID: operation.MessageID, ChannelID: operation.ChannelID})
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeProtocolInvalid, "receipt is not serializable")
	}
	outcome.Receipt = receipt
	return outcome, nil
}

func (a *Adapter) invokeDelete(ctx context.Context, invocation *effect.Invocation) (effect.Outcome, error) {
	var operation deleteOperation
	if err := json.Unmarshal(invocation.Request, &operation); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "delete request is not decodable")
	}
	if !isChannelID(operation.ChannelID) || operation.MessageID == "" {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "delete request is missing channel or message")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	outcome, err := a.deleteMessage(ctx, token, &operation)
	if err != nil {
		return effect.Outcome{}, err
	}
	if !outcome.Succeeded {
		return outcome, nil
	}
	receipt, err := json.Marshal(messageReceipt{MessageID: operation.MessageID, ChannelID: operation.ChannelID})
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeProtocolInvalid, "receipt is not serializable")
	}
	outcome.Receipt = receipt
	return outcome, nil
}

func (a *Adapter) deleteTimeoutOrDefault() time.Duration {
	if a.deleteTimeout > 0 {
		return a.deleteTimeout
	}
	return defaultDeleteTimeout
}

func (a *Adapter) deleteMessage(ctx context.Context, token string, operation *deleteOperation) (effect.Outcome, error) {
	endpoint := a.restBase + "/channels/" + operation.ChannelID + "/messages/" + operation.MessageID
	timeout := a.deleteTimeoutOrDefault()
	for range sendMaxAttempts {
		status, response, retryAfter, err := a.restCallWithTimeout(ctx, timeout, http.MethodDelete, endpoint, token, nil, "")
		if err != nil {
			if ctx.Err() != nil {
				return effect.Outcome{}, ctx.Err()
			}
			if isDialError(err) {
				continue
			}
			return effect.Outcome{Ambiguous: true}, nil
		}
		switch {
		case status >= 200 && status < 300:
			return effect.Outcome{Succeeded: true}, nil
		case status == http.StatusNotFound:
			var apiErr discordAPIError
			if json.Unmarshal(response, &apiErr) == nil && apiErr.Code == discordCodeUnknownMessage {
				return effect.Outcome{Succeeded: true}, nil
			}
			return effect.Outcome{Succeeded: false, SafeErrorCode: "discord_not_found"}, nil
		case status == http.StatusTooManyRequests:
			if retryAfter > 0 {
				a.holdChannel(operation.ChannelID, min(retryAfter, a.rateCap))
			}
			return effect.Outcome{Succeeded: false, SafeErrorCode: "discord_rate_limited"}, nil
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return effect.Outcome{Succeeded: false, SafeErrorCode: "discord_unauthorized"}, nil
		case status >= 400 && status < 500:
			return effect.Outcome{Succeeded: false, SafeErrorCode: "discord_rejected"}, nil
		default:
			return effect.Outcome{Ambiguous: true}, nil
		}
	}
	return effect.Outcome{Ambiguous: true}, nil
}

func (a *Adapter) invokeCreateThread(ctx context.Context, invocation *effect.Invocation) (effect.Outcome, error) {
	var operation createThreadOperation
	if err := json.Unmarshal(invocation.Request, &operation); err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "thread request is not decodable")
	}
	if operation.ParentID == "" || operation.MessageID == "" || operation.Name == "" {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "thread request is missing parent, message, or name")
	}
	if !isChannelID(operation.ParentID) || !isChannelID(operation.MessageID) {
		return effect.Outcome{}, fault.New(ErrorCodeInvalidArgument, "thread request carries no channel id")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeConnectionFailed, "bot token is unavailable")
	}
	threadID, err := a.createThreadREST(ctx, token, operation.ParentID, operation.MessageID, operation.Name)
	if err != nil {
		if fault.HasCode(err, ErrorCodeThreadCreateFailed) {
			return effect.Outcome{Succeeded: false, SafeErrorCode: "discord_thread_rejected"}, nil
		}
		return effect.Outcome{}, err
	}
	receipt, err := json.Marshal(threadReceipt{ThreadID: threadID, ParentID: operation.ParentID})
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeProtocolInvalid, "receipt is not serializable")
	}
	return effect.Outcome{Succeeded: true, Receipt: receipt}, nil
}

func (a *Adapter) postMessage(ctx context.Context, token string, operation *SendOperation) (string, effect.Outcome, error) {
	endpoint := a.restBase + "/channels/" + operation.ChannelID + "/messages"
	var response []byte
	var outcome effect.Outcome
	var err error
	if operation.ArtifactID != "" {
		response, outcome, err = a.postArtifactMessage(ctx, endpoint, token, operation)
	} else {
		body, contentType, bodyErr := sendBody(operation, a.account.LinkPreviews && operation.Previews)
		if bodyErr != nil {
			return "", effect.Outcome{}, bodyErr
		}
		response, outcome, err = a.requestWithRetry(ctx, http.MethodPost, endpoint, token, body, contentType)
	}
	if err != nil || !outcome.Succeeded {
		return "", outcome, err
	}
	var message struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(response, &message)
	if message.ID == "" {
		return "", effect.Outcome{Ambiguous: true}, nil
	}
	return message.ID, outcome, nil
}

func (a *Adapter) postArtifactMessage(ctx context.Context, endpoint, token string, operation *SendOperation) ([]byte, effect.Outcome, error) {
	if a.speech == nil || a.speech.Artifacts == nil {
		return nil, effect.Outcome{}, fault.New(ErrorCodeDeliveryFailed, "artifact store is not configured for audio delivery")
	}
	limited := 0
	for range sendMaxAttempts {
		reader, _, err := a.speech.Artifacts.Open(ctx, operation.ArtifactID)
		if err != nil {
			return nil, effect.Outcome{}, fault.Wrap(ErrorCodeDeliveryFailed, "audio artifact is not readable", err)
		}
		pr, pw := io.Pipe()
		writer := multipart.NewWriter(pw)
		contentType := writer.FormDataContentType()
		go func() {
			defer func() { _ = reader.Close() }()
			if writeErr := writeArtifactMultipart(writer, operation, a.account.LinkPreviews && operation.Previews, reader); writeErr != nil {
				_ = pw.CloseWithError(writeErr)
				return
			}
			_ = pw.CloseWithError(writer.Close())
		}()
		status, response, retryAfter, callErr := a.restCallReaderWithTimeout(ctx, sendTimeout, http.MethodPost, endpoint, token, pr, contentType)
		_ = pr.Close()
		if callErr != nil {
			if ctx.Err() != nil {
				return nil, effect.Outcome{}, ctx.Err()
			}
			if isDialError(callErr) {
				continue
			}
			return nil, effect.Outcome{Ambiguous: true}, nil
		}
		switch {
		case status >= 200 && status < 300:
			return response, effect.Outcome{Succeeded: true}, nil
		case status == http.StatusTooManyRequests:
			limited++
			if limited >= sendMaxAttempts {
				return nil, effect.Outcome{Ambiguous: true}, nil
			}
			delay := retryAfter
			if delay <= 0 || delay > a.rateCap {
				delay = a.rateCap
			}
			if !sleepContext(ctx, delay) {
				return nil, effect.Outcome{}, ctx.Err()
			}
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return nil, effect.Outcome{Succeeded: false, SafeErrorCode: "discord_unauthorized"}, nil
		case status == http.StatusNotFound:
			return nil, effect.Outcome{Succeeded: false, SafeErrorCode: "discord_not_found"}, nil
		case status >= 400 && status < 500:
			return nil, effect.Outcome{Succeeded: false, SafeErrorCode: "discord_rejected"}, nil
		default:
			return nil, effect.Outcome{Ambiguous: true}, nil
		}
	}
	return nil, effect.Outcome{Ambiguous: true}, nil
}

func writeArtifactMultipart(writer *multipart.Writer, operation *SendOperation, linkPreviews bool, content io.Reader) error {
	message := map[string]any{
		"content":          operation.Text,
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	suppressEmbedsUnlessOptedIn(message, linkPreviews)
	if operation.ReplyTo != "" {
		message["message_reference"] = map[string]any{"message_id": operation.ReplyTo}
	}
	if len(operation.Components) > 0 {
		message["components"] = operation.Components
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if err := writer.WriteField("payload_json", string(payload)); err != nil {
		return err
	}
	fileName := operation.FileName
	if strings.TrimSpace(fileName) == "" {
		fileName = "reply.ogg"
	}
	part, err := writer.CreateFormFile("files[0]", fileName)
	if err != nil {
		return err
	}
	_, err = io.Copy(part, content)
	return err
}

func (a *Adapter) patchMessage(ctx context.Context, token string, operation *editOperation) (effect.Outcome, error) {
	edit := map[string]any{
		"content":          operation.Text,
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	if operation.ClearComponents {
		edit["components"] = []componentPayload{}
	}
	suppressEmbedsUnlessOptedIn(edit, a.account.LinkPreviews && operation.Previews)
	payload, err := json.Marshal(edit)
	if err != nil {
		return effect.Outcome{}, fault.New(ErrorCodeProtocolInvalid, "edit payload is not serializable")
	}
	endpoint := a.restBase + "/channels/" + operation.ChannelID + "/messages/" + operation.MessageID
	_, outcome, err := a.requestWithRetry(ctx, http.MethodPatch, endpoint, token, payload, "application/json")
	return outcome, err
}

func (a *Adapter) requestWithRetry(ctx context.Context, method, endpoint, token string, body []byte, contentType string) ([]byte, effect.Outcome, error) {
	limited := 0
	for range sendMaxAttempts {
		status, response, retryAfter, err := a.restCall(ctx, method, endpoint, token, body, contentType)
		if err != nil {
			if isDialError(err) {
				continue
			}
			return nil, effect.Outcome{Ambiguous: true}, nil
		}
		switch {
		case status >= 200 && status < 300:
			return response, effect.Outcome{Succeeded: true}, nil
		case status == http.StatusTooManyRequests:
			limited++
			if limited >= sendMaxAttempts {
				return nil, effect.Outcome{Ambiguous: true}, nil
			}
			delay := retryAfter
			if delay <= 0 || delay > a.rateCap {
				delay = a.rateCap
			}
			if !sleepContext(ctx, delay) {
				return nil, effect.Outcome{}, ctx.Err()
			}
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return nil, effect.Outcome{Succeeded: false, SafeErrorCode: "discord_unauthorized"}, nil
		case status == http.StatusNotFound:
			return nil, effect.Outcome{Succeeded: false, SafeErrorCode: "discord_not_found"}, nil
		case status >= 400 && status < 500:
			return nil, effect.Outcome{Succeeded: false, SafeErrorCode: "discord_rejected"}, nil
		default:
			return nil, effect.Outcome{Ambiguous: true}, nil
		}
	}
	return nil, effect.Outcome{Ambiguous: true}, nil
}

func isDialError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

func suppressEmbedsUnlessOptedIn(message map[string]any, linkPreviews bool) {
	if !linkPreviews {
		message["flags"] = suppressEmbedsFlags
	}
}

func sendBody(operation *SendOperation, linkPreviews bool) (body []byte, contentType string, err error) {
	message := map[string]any{
		"content":          operation.Text,
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	suppressEmbedsUnlessOptedIn(message, linkPreviews)
	if operation.ReplyTo != "" {
		message["message_reference"] = map[string]any{"message_id": operation.ReplyTo}
	}
	if len(operation.Components) > 0 {
		message["components"] = operation.Components
	}
	if len(operation.FileBody) == 0 {
		raw, err := json.Marshal(message)
		if err != nil {
			return nil, "", fault.New(ErrorCodeProtocolInvalid, "send payload is not serializable")
		}
		return raw, "application/json", nil
	}
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, "", fault.New(ErrorCodeProtocolInvalid, "send payload is not serializable")
	}
	if err := writer.WriteField("payload_json", string(payload)); err != nil {
		return nil, "", fault.New(ErrorCodeProtocolInvalid, "send payload is not serializable")
	}
	part, err := writer.CreateFormFile("files[0]", operation.FileName)
	if err != nil {
		return nil, "", fault.New(ErrorCodeProtocolInvalid, "upload part is not writable")
	}
	if _, err := part.Write(operation.FileBody); err != nil {
		return nil, "", fault.New(ErrorCodeProtocolInvalid, "upload part is not writable")
	}
	if err := writer.Close(); err != nil {
		return nil, "", fault.New(ErrorCodeProtocolInvalid, "upload body is not serializable")
	}
	return upload.Bytes(), writer.FormDataContentType(), nil
}

func (a *Adapter) restCall(ctx context.Context, method, endpoint, token string, body []byte, contentType string) (status int, response []byte, retryAfter time.Duration, err error) {
	return a.restCallWithTimeout(ctx, sendTimeout, method, endpoint, token, body, contentType)
}

func (a *Adapter) restCallWithTimeout(ctx context.Context, timeout time.Duration, method, endpoint, token string, body []byte, contentType string) (status int, response []byte, retryAfter time.Duration, err error) {
	var reader io.Reader = http.NoBody
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	return a.restCallReaderWithTimeout(ctx, timeout, method, endpoint, token, reader, contentType)
}

func (a *Adapter) restCallReaderWithTimeout(ctx context.Context, timeout time.Duration, method, endpoint, token string, reader io.Reader, contentType string) (status int, response []byte, retryAfter time.Duration, err error) {
	call, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if reader == nil {
		reader = http.NoBody
	}
	req, err := http.NewRequestWithContext(call, method, endpoint, reader)
	if err != nil {
		return 0, nil, 0, err
	}
	req.Header.Set("Authorization", "Bot "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return 0, nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	read, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRestErrorBytes))
	if readErr != nil {
		return 0, nil, 0, readErr
	}
	response = read
	if resp.StatusCode == http.StatusTooManyRequests {
		return resp.StatusCode, nil, parseRetryAfter(resp.Header.Get("Retry-After")), nil
	}
	return resp.StatusCode, response, 0, nil
}

func parseRetryAfter(raw string) time.Duration {
	seconds, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

type uploadChunk struct {
	name string
	text string
}

func splitUploads(chunks []string, fileCap int64) ([]string, []uploadChunk, error) {
	if len(chunks) <= maxTextMessages {
		return chunks, nil, nil
	}
	texts := chunks[:maxTextMessages]
	remainder := strings.Join(chunks[maxTextMessages:], "")
	if int64(len(remainder)) > fileCap {
		return nil, nil, fault.New(ErrorCodeMessageTooLarge, "message exceeds the text and file budget")
	}
	return texts, []uploadChunk{{name: "message.txt", text: remainder}}, nil
}

type deliveryDestination struct {
	target           string
	parent           string
	messageID        string
	guildID          string
	authorID         string
	liveVoiceGuildID string
}

func parseDeliveryContext(raw json.RawMessage, channel string) (deliveryDestination, error) {
	if len(raw) == 0 {
		if !isChannelID(channel) {
			return deliveryDestination{}, fault.New(ErrorCodeInvalidArgument, "delivery channel is not a discord channel id")
		}
		return deliveryDestination{target: channel}, nil
	}
	var reference replyReference
	if err := json.Unmarshal(raw, &reference); err != nil {
		return deliveryDestination{}, fault.New(ErrorCodeInvalidArgument, "reply context is not decodable")
	}
	if !isChannelID(reference.ChannelID) {
		return deliveryDestination{}, fault.New(ErrorCodeInvalidArgument, "reply context carries no channel id")
	}
	if reference.ThreadID != "" && !isChannelID(reference.ThreadID) {
		return deliveryDestination{}, fault.New(ErrorCodeInvalidArgument, "reply context carries no thread id")
	}
	target, parent, message := deliveryTarget(&reference)
	return deliveryDestination{
		target:           target,
		parent:           parent,
		messageID:        message,
		guildID:          reference.GuildID,
		authorID:         reference.AuthorID,
		liveVoiceGuildID: reference.LiveVoiceGuildID,
	}, nil
}

func isChannelID(id string) bool {
	if id == "" {
		return false
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

func marshalOperation(operation any) (json.RawMessage, error) {
	raw, err := json.Marshal(operation)
	if err != nil {
		return nil, fault.New(ErrorCodeProtocolInvalid, "effect request is not serializable")
	}
	return raw, nil
}

func unmarshalReceipt(raw json.RawMessage, receipt *messageReceipt) error {
	if len(raw) == 0 {
		return deliveryAmbiguous("delivery receipt is empty")
	}
	return json.Unmarshal(raw, receipt)
}
