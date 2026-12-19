package slack

import "encoding/json"

type socketEnvelope struct {
	EnvelopeID             string          `json:"envelope_id"`
	Type                   string          `json:"type"`
	Payload                json.RawMessage `json:"payload"`
	AcceptsResponsePayload bool            `json:"accepts_response_payload"`
	RetryAttempt           int             `json:"retry_attempt"`
	RetryReason            string          `json:"retry_reason"`
	Reason                 string          `json:"reason,omitempty"`
}

type socketAck struct {
	EnvelopeID string `json:"envelope_id"`
}

type httpEventHeader struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge,omitempty"`
}

type eventCallback struct {
	Type     string        `json:"type"`
	TeamID   string        `json:"team_id"`
	APIAppID string        `json:"api_app_id"`
	EventID  string        `json:"event_id"`
	EventTS  int64         `json:"event_time"`
	Event    *messageEvent `json:"event"`
}

type messageEvent struct {
	Type        string      `json:"type"`
	Subtype     string      `json:"subtype,omitempty"`
	Channel     string      `json:"channel"`
	ChannelType string      `json:"channel_type,omitempty"`
	User        string      `json:"user"`
	BotID       string      `json:"bot_id,omitempty"`
	Text        string      `json:"text"`
	TS          string      `json:"ts"`
	ThreadTS    string      `json:"thread_ts,omitempty"`
	Files       []slackFile `json:"files,omitempty"`
}

type slackFile struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Title              string `json:"title,omitempty"`
	MIMEType           string `json:"mimetype"`
	Filetype           string `json:"filetype,omitempty"`
	Size               int64  `json:"size"`
	URLPrivate         string `json:"url_private"`
	URLPrivateDownload string `json:"url_private_download"`
}

type interactivePayload struct {
	Type      string              `json:"type"`
	TriggerID string              `json:"trigger_id"`
	Team      interactiveEntity   `json:"team"`
	User      interactiveEntity   `json:"user"`
	Channel   interactiveEntity   `json:"channel"`
	Message   interactiveMessage  `json:"message"`
	Actions   []interactiveAction `json:"actions"`
}

type interactiveEntity struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type interactiveMessage struct {
	TS       string `json:"ts"`
	ThreadTS string `json:"thread_ts,omitempty"`
}

type interactiveAction struct {
	ActionID string `json:"action_id"`
	BlockID  string `json:"block_id,omitempty"`
	Value    string `json:"value"`
	ActionTS string `json:"action_ts"`
}

type replyReference struct {
	TeamID    string `json:"team_id"`
	Channel   string `json:"channel"`
	ThreadTS  string `json:"thread_ts"`
	MessageTS string `json:"message_ts,omitempty"`
	UserID    string `json:"user_id,omitempty"`
}

type Block struct {
	Type     string      `json:"type"`
	BlockID  string      `json:"block_id,omitempty"`
	Text     *TextObject `json:"text,omitempty"`
	Elements []any       `json:"elements,omitempty"`
}

type TextObject struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Emoji bool   `json:"emoji,omitempty"`
}

type ButtonElement struct {
	Type     string      `json:"type"`
	ActionID string      `json:"action_id"`
	Text     *TextObject `json:"text"`
	Value    string      `json:"value"`
	Style    string      `json:"style,omitempty"`
}
