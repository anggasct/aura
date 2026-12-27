package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	botAPIBase                 = "https://api.telegram.org"
	maxResponseBytes           = 4 << 20
	deleteNotFoundDescription  = "message to delete not found"
	editNotFoundDescription    = "message to edit not found"
	editNotModifiedDescription = "message is not modified"
)

type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type APIError struct {
	Method          string
	Status          int
	RetryAfter      time.Duration
	DeleteNotFound  bool
	EditNotFound    bool
	EditNotModified bool
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram bot api %s returned status %d", e.Method, e.Status)
}

type redactedError struct {
	text  string
	cause error
}

func (e *redactedError) Error() string {
	return e.text
}

func (e *redactedError) Unwrap() error {
	return e.cause
}

type botClient struct {
	base string
	http *http.Client
}

func newBotClient() *botClient {
	return &botClient{
		base: botAPIBase,
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *botClient) call(ctx context.Context, token, method string, payload, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, fmt.Sprintf("bot api %s payload is not serializable", method))
	}
	return c.doRequest(ctx, token, method, "application/json", body, result)
}

func (c *botClient) doRequest(ctx context.Context, token, method, contentType string, body []byte, result any) error {
	return c.doRequestReader(ctx, token, method, contentType, bytes.NewReader(body), result)
}

func (c *botClient) doRequestReader(ctx context.Context, token, method, contentType string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+token+"/"+method, body)
	if err != nil {
		return fault.New(ErrorCodeConnectionFailed, fmt.Sprintf("bot api %s request is not constructible", method))
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return fault.Wrap(ErrorCodeConnectionFailed, "bot api "+method+" request failed", redact(err, token))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fault.Wrap(ErrorCodeConnectionFailed, "bot api "+method+" response is not readable", redact(err, token))
	}
	if len(raw) > maxResponseBytes {
		return fault.New(ErrorCodeProtocolInvalid, fmt.Sprintf("bot api %s response exceeds the size bound", method))
	}
	var envelope apiResponse
	if err := json.Unmarshal(raw, &envelope); err != nil {
		if resp.StatusCode != http.StatusOK {
			return fault.Wrap(ErrorCodeBotAPIRejected, "bot api "+method+" failed", &APIError{Method: method, Status: resp.StatusCode})
		}
		return fault.New(ErrorCodeProtocolInvalid, fmt.Sprintf("bot api %s response is not decodable", method))
	}
	if !envelope.OK || resp.StatusCode != http.StatusOK {
		desc := strings.ToLower(envelope.Description)
		apiErr := &APIError{
			Method:          method,
			Status:          envelope.ErrorCode,
			DeleteNotFound:  strings.Contains(desc, deleteNotFoundDescription),
			EditNotFound:    strings.Contains(desc, editNotFoundDescription),
			EditNotModified: strings.Contains(desc, editNotModifiedDescription),
		}
		if apiErr.Status == 0 {
			apiErr.Status = resp.StatusCode
		}
		if envelope.Parameters != nil && envelope.Parameters.RetryAfter > 0 {
			apiErr.RetryAfter = time.Duration(envelope.Parameters.RetryAfter) * time.Second
		}
		return fault.Wrap(ErrorCodeBotAPIRejected, "bot api "+method+" failed", apiErr)
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return fault.New(ErrorCodeProtocolInvalid, fmt.Sprintf("bot api %s result is not decodable", method))
	}
	return nil
}

func redact(err error, token string) error {
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		cause = urlErr.Err
	}
	text := cause.Error()
	if token != "" {
		text = strings.ReplaceAll(text, token, "[redacted]")
	}
	return &redactedError{text: text, cause: cause}
}

func apiErrorOf(err error) (*APIError, bool) {
	var target *APIError
	if !errors.As(err, &target) {
		return nil, false
	}
	return target, true
}

func isDialError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

type update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *message       `json:"message"`
	CallbackQuery *callbackQuery `json:"callback_query,omitempty"`
}

type callbackQuery struct {
	ID      string   `json:"id"`
	From    *user    `json:"from"`
	Message *message `json:"message,omitempty"`
	Data    string   `json:"data"`
}

type message struct {
	MessageID         int64               `json:"message_id"`
	From              *user               `json:"from"`
	Chat              chat                `json:"chat"`
	Text              string              `json:"text"`
	Entities          []messageEntity     `json:"entities,omitempty"`
	Caption           string              `json:"caption,omitempty"`
	CaptionEntities   []messageEntity     `json:"caption_entities,omitempty"`
	Photo             []mediaFile         `json:"photo,omitempty"`
	Document          *mediaFile          `json:"document,omitempty"`
	Audio             *mediaFile          `json:"audio,omitempty"`
	Voice             *mediaFile          `json:"voice,omitempty"`
	Video             *mediaFile          `json:"video,omitempty"`
	VideoNote         *mediaFile          `json:"video_note,omitempty"`
	Animation         *mediaFile          `json:"animation,omitempty"`
	ReplyTo           *message            `json:"reply_to_message,omitempty"`
	ThreadID          int64               `json:"message_thread_id,omitempty"`
	IsTopicMessage    bool                `json:"is_topic_message,omitempty"`
	ForumTopicCreated *forumTopicCreation `json:"forum_topic_created,omitempty"`
	ForwardOrigin     json.RawMessage     `json:"forward_origin,omitempty"`
	ForwardDate       int64               `json:"forward_date,omitempty"`
	ViaBot            *user               `json:"via_bot,omitempty"`
	AutomaticForward  bool                `json:"is_automatic_forward,omitempty"`
}

func (m *message) relayed() bool {
	return len(m.ForwardOrigin) > 0 || m.ForwardDate != 0 || m.ViaBot != nil || m.AutomaticForward
}

func (m *message) relayedDetail() string {
	if !m.relayed() {
		return ""
	}
	if m.ViaBot != nil {
		return "telegram inline bot"
	}
	return "telegram forward"
}

type forumTopicCreation struct{}

type mediaFile struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileName string `json:"file_name,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Duration int    `json:"duration,omitempty"`
}

type messageEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	User   *user  `json:"user,omitempty"`
}

type user struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

type chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type setWebhookRequest struct {
	URL            string   `json:"url"`
	SecretToken    string   `json:"secret_token"`
	AllowedUpdates []string `json:"allowed_updates"`
	MaxConnections int      `json:"max_connections"`
}

type webhookInfo struct {
	URL           string `json:"url"`
	LastErrorDate int64  `json:"last_error_date"`
}

type getUpdatesRequest struct {
	Offset         int64    `json:"offset,omitempty"`
	Timeout        int      `json:"timeout"`
	AllowedUpdates []string `json:"allowed_updates"`
}

type replyParameters struct {
	MessageID                int64 `json:"message_id"`
	AllowSendingWithoutReply bool  `json:"allow_sending_without_reply"`
}

func previewsDisabledUnlessOptedIn(linkPreviews bool) *linkPreviewOptions {
	if linkPreviews {
		return nil
	}
	return previewsDisabled()
}

func previewsDisabled() *linkPreviewOptions {
	return &linkPreviewOptions{IsDisabled: true}
}

type linkPreviewOptions struct {
	IsDisabled bool `json:"is_disabled"`
}

type sendMessageRequest struct {
	ChatID             int64               `json:"chat_id"`
	Text               string              `json:"text"`
	Entities           []messageEntity     `json:"entities,omitempty"`
	ParseMode          string              `json:"parse_mode,omitempty"`
	ReplyParameters    *replyParameters    `json:"reply_parameters,omitempty"`
	MessageThreadID    int64               `json:"message_thread_id,omitempty"`
	ReplyMarkup        *inlineKeyboard     `json:"reply_markup,omitempty"`
	LinkPreviewOptions *linkPreviewOptions `json:"link_preview_options,omitempty"`
}

type inlineKeyboard struct {
	Rows [][]inlineButton `json:"inline_keyboard"`
}

type inlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type getFileRequest struct {
	FileID string `json:"file_id"`
}

type fileInfo struct {
	FileSize int64  `json:"file_size"`
	FilePath string `json:"file_path"`
}

type answerCallbackRequest struct {
	CallbackQueryID string `json:"callback_query_id"`
	Text            string `json:"text,omitempty"`
}

type clearKeyboardRequest struct {
	ChatID      int64          `json:"chat_id"`
	MessageID   int64          `json:"message_id"`
	ReplyMarkup inlineKeyboard `json:"reply_markup"`
}

type editMessageTextRequest struct {
	ChatID             int64               `json:"chat_id"`
	MessageID          int64               `json:"message_id"`
	Text               string              `json:"text"`
	Entities           []messageEntity     `json:"entities,omitempty"`
	ReplyMarkup        *inlineKeyboard     `json:"reply_markup,omitempty"`
	LinkPreviewOptions *linkPreviewOptions `json:"link_preview_options,omitempty"`
}

type sendDocumentRequest struct {
	ChatID          int64
	MessageThreadID int64
	Caption         string
	CaptionEntities []messageEntity
	ReplyMarkup     *inlineKeyboard
	FileName        string
	FileBody        []byte
}

type sendAudioMediaRequest struct {
	ChatID          int64
	MessageThreadID int64
	Caption         string
	Duration        int
	ReplyTo         int64
	FileName        string
	Audio           io.Reader
}

type editMessageCaptionRequest struct {
	ChatID          int64           `json:"chat_id"`
	MessageID       int64           `json:"message_id"`
	Caption         string          `json:"caption"`
	CaptionEntities []messageEntity `json:"caption_entities,omitempty"`
	ReplyMarkup     *inlineKeyboard `json:"reply_markup,omitempty"`
}

type chatActionRequest struct {
	ChatID          int64  `json:"chat_id"`
	MessageThreadID int64  `json:"message_thread_id,omitempty"`
	Action          string `json:"action"`
}

type sentMessage struct {
	MessageID int64 `json:"message_id"`
}

func (c *botClient) getUpdates(ctx context.Context, token string, offset int64, timeout time.Duration) ([]update, error) {
	var updates []update
	err := c.call(ctx, token, "getUpdates", getUpdatesRequest{
		Offset:         offset,
		Timeout:        int(timeout / time.Second),
		AllowedUpdates: allowedUpdates(),
	}, &updates)
	return updates, err
}

func allowedUpdates() []string {
	return []string{"message", "callback_query"}
}

func (c *botClient) setWebhook(ctx context.Context, token string, req *setWebhookRequest) error {
	return c.call(ctx, token, "setWebhook", req, nil)
}

func (c *botClient) getWebhookInfo(ctx context.Context, token string) (webhookInfo, error) {
	var info webhookInfo
	err := c.call(ctx, token, "getWebhookInfo", struct{}{}, &info)
	return info, err
}

func (c *botClient) sendMessage(ctx context.Context, token string, req *sendMessageRequest) (sentMessage, error) {
	var sent sentMessage
	err := c.call(ctx, token, "sendMessage", req, &sent)
	return sent, err
}

func (c *botClient) editMessageText(ctx context.Context, token string, req *editMessageTextRequest) (sentMessage, error) {
	var result json.RawMessage
	if err := c.call(ctx, token, "editMessageText", req, &result); err != nil {
		return sentMessage{}, err
	}
	var edited sentMessage
	if len(result) > 0 && result[0] == '{' {
		if err := json.Unmarshal(result, &edited); err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api editMessageText result is not decodable")
		}
	}
	return edited, nil
}

func (c *botClient) sendDocument(ctx context.Context, token string, req *sendDocumentRequest) (sentMessage, error) {
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	if err := writer.WriteField("chat_id", strconv.FormatInt(req.ChatID, 10)); err != nil {
		return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument payload is not serializable")
	}
	if req.MessageThreadID != 0 {
		if err := writer.WriteField("message_thread_id", strconv.FormatInt(req.MessageThreadID, 10)); err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument payload is not serializable")
		}
	}
	if req.Caption != "" {
		if err := writer.WriteField("caption", req.Caption); err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument payload is not serializable")
		}
	}
	if len(req.CaptionEntities) > 0 {
		raw, err := json.Marshal(req.CaptionEntities)
		if err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument caption_entities is not serializable")
		}
		if err := writer.WriteField("caption_entities", string(raw)); err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument payload is not serializable")
		}
	}
	if req.ReplyMarkup != nil {
		raw, err := json.Marshal(req.ReplyMarkup)
		if err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument reply_markup is not serializable")
		}
		if err := writer.WriteField("reply_markup", string(raw)); err != nil {
			return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument payload is not serializable")
		}
	}
	part, err := writer.CreateFormFile("document", req.FileName)
	if err != nil {
		return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument part is not writable")
	}
	if _, err := part.Write(req.FileBody); err != nil {
		return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument part is not writable")
	}
	if err := writer.Close(); err != nil {
		return sentMessage{}, fault.New(ErrorCodeProtocolInvalid, "bot api sendDocument body is not serializable")
	}
	var sent sentMessage
	err = c.doRequest(ctx, token, "sendDocument", writer.FormDataContentType(), upload.Bytes(), &sent)
	return sent, err
}

func (c *botClient) sendVoice(ctx context.Context, token string, req *sendAudioMediaRequest) (sentMessage, error) {
	return c.sendAudioMedia(ctx, token, "sendVoice", "voice", req)
}

func (c *botClient) sendAudio(ctx context.Context, token string, req *sendAudioMediaRequest) (sentMessage, error) {
	return c.sendAudioMedia(ctx, token, "sendAudio", "audio", req)
}

func (c *botClient) sendAudioMedia(ctx context.Context, token, method, field string, req *sendAudioMediaRequest) (sentMessage, error) {
	if req == nil || req.Audio == nil {
		return sentMessage{}, fault.New(ErrorCodeInvalidArgument, "bot api "+method+" audio stream must not be nil")
	}
	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)
	contentType := writer.FormDataContentType()
	go func() {
		if err := writeAudioMediaMultipart(writer, field, req); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.CloseWithError(writer.Close())
	}()
	var sent sentMessage
	err := c.doRequestReader(ctx, token, method, contentType, pr, &sent)
	_ = pr.Close()
	return sent, err
}

func writeAudioMediaMultipart(writer *multipart.Writer, field string, req *sendAudioMediaRequest) error {
	if err := writer.WriteField("chat_id", strconv.FormatInt(req.ChatID, 10)); err != nil {
		return err
	}
	if req.MessageThreadID != 0 {
		if err := writer.WriteField("message_thread_id", strconv.FormatInt(req.MessageThreadID, 10)); err != nil {
			return err
		}
	}
	if req.Duration > 0 {
		if err := writer.WriteField("duration", strconv.Itoa(req.Duration)); err != nil {
			return err
		}
	}
	if req.Caption != "" {
		if err := writer.WriteField("caption", req.Caption); err != nil {
			return err
		}
	}
	if req.ReplyTo != 0 {
		raw, err := json.Marshal(replyParameters{MessageID: req.ReplyTo, AllowSendingWithoutReply: true})
		if err != nil {
			return err
		}
		if err := writer.WriteField("reply_parameters", string(raw)); err != nil {
			return err
		}
	}
	fileName := req.FileName
	if strings.TrimSpace(fileName) == "" {
		fileName = field + ".ogg"
	}
	part, err := writer.CreateFormFile(field, fileName)
	if err != nil {
		return err
	}
	_, err = io.Copy(part, req.Audio)
	return err
}

func (c *botClient) editMessageCaption(ctx context.Context, token string, req *editMessageCaptionRequest) error {
	var result json.RawMessage
	if err := c.call(ctx, token, "editMessageCaption", req, &result); err != nil {
		return err
	}
	var edited sentMessage
	if len(result) > 0 && result[0] == '{' {
		if err := json.Unmarshal(result, &edited); err != nil {
			return fault.New(ErrorCodeProtocolInvalid, "bot api editMessageCaption result is not decodable")
		}
	}
	return nil
}

func (c *botClient) sendChatAction(ctx context.Context, token string, target destination, action string) error {
	return c.call(ctx, token, "sendChatAction", chatActionRequest{ChatID: target.chatID, MessageThreadID: target.threadID, Action: action}, nil)
}

func (c *botClient) answerCallbackQuery(ctx context.Context, token, callbackQueryID string) error {
	return c.call(ctx, token, "answerCallbackQuery", answerCallbackRequest{CallbackQueryID: callbackQueryID}, nil)
}

func (c *botClient) answerCallbackQueryWithText(ctx context.Context, token, callbackQueryID, text string) error {
	return c.call(ctx, token, "answerCallbackQuery", struct {
		CallbackQueryID string `json:"callback_query_id"`
		Text            string `json:"text,omitempty"`
	}{CallbackQueryID: callbackQueryID, Text: text}, nil)
}

func (c *botClient) answerCallbackQueryText(ctx context.Context, token, callbackQueryID, text string) error {
	return c.call(ctx, token, "answerCallbackQuery", answerCallbackRequest{CallbackQueryID: callbackQueryID, Text: text}, nil)
}

type deleteMessageRequest struct {
	ChatID    int64 `json:"chat_id"`
	MessageID int64 `json:"message_id"`
}

func (c *botClient) deleteMessage(ctx context.Context, token string, chatID, messageID int64) error {
	return c.call(ctx, token, "deleteMessage", deleteMessageRequest{ChatID: chatID, MessageID: messageID}, nil)
}

func (c *botClient) clearKeyboard(ctx context.Context, token string, chatID, messageID int64) error {
	return c.call(ctx, token, "editMessageReplyMarkup", clearKeyboardRequest{
		ChatID:      chatID,
		MessageID:   messageID,
		ReplyMarkup: inlineKeyboard{Rows: [][]inlineButton{}},
	}, nil)
}

type botIdentity struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func (c *botClient) getMe(ctx context.Context, token string) (botIdentity, error) {
	var self botIdentity
	if err := c.call(ctx, token, "getMe", struct{}{}, &self); err != nil {
		return botIdentity{}, err
	}
	if self.ID <= 0 || self.Username == "" {
		return botIdentity{}, fault.New(ErrorCodeProtocolInvalid, "bot api getMe result carries no bot identity")
	}
	return self, nil
}

type botCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type botCommandScope struct {
	Type   string `json:"type"`
	ChatID int64  `json:"chat_id,omitempty"`
}

type setMyCommandsRequest struct {
	Commands []botCommand    `json:"commands"`
	Scope    botCommandScope `json:"scope"`
}

func (c *botClient) setMyCommands(ctx context.Context, token string, req *setMyCommandsRequest) error {
	return c.call(ctx, token, "setMyCommands", req, nil)
}
