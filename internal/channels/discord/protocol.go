package discord

import "encoding/json"

const (
	opDispatch         = 0
	opHeartbeat        = 1
	opIdentify         = 2
	opVoiceStateUpdate = 4
	opResume           = 6
	opReconnect        = 7
	opInvalidSession   = 9
	opHello            = 10
	opHeartbeatACK     = 11
)

const (
	intentGuilds           = 1 << 0
	intentGuildVoiceStates = 1 << 7
	intentGuildMessages    = 1 << 9
	intentDirectMessages   = 1 << 12
	intentMessageContent   = 1 << 15
)

const requiredIntents = intentGuilds | intentGuildMessages | intentDirectMessages | intentMessageContent

const (
	eventReady             = "READY"
	eventResumed           = "RESUMED"
	eventMessageCreate     = "MESSAGE_CREATE"
	eventInteractionCreate = "INTERACTION_CREATE"
	eventGuildCreate       = "GUILD_CREATE"
	eventVoiceStateUpdate  = "VOICE_STATE_UPDATE"
	eventVoiceServerUpdate = "VOICE_SERVER_UPDATE"
)

const gatewayURL = "wss://gateway.discord.gg/?v=10&encoding=json"

type gatewayEnvelope struct {
	Op   int             `json:"op"`
	Data json.RawMessage `json:"d"`
	Seq  *int64          `json:"s"`
	Type string          `json:"t"`
}

type helloPayload struct {
	HeartbeatIntervalMs int64 `json:"heartbeat_interval"`
}

type readyPayload struct {
	SessionID        string      `json:"session_id"`
	ResumeGatewayURL string      `json:"resume_gateway_url"`
	User             userPayload `json:"user"`
}

type userPayload struct {
	ID         string         `json:"id"`
	Bot        bool           `json:"bot"`
	Username   string         `json:"username,omitempty"`
	GlobalName string         `json:"global_name,omitempty"`
	Member     *memberPayload `json:"member,omitempty"`
}

type memberPayload struct {
	Nick string `json:"nick,omitempty"`
}

const (
	referenceTypeForward    = 1
	messageFlagVoiceMessage = 1 << 13
)

type messageReferencePayload struct {
	Type      int    `json:"type,omitempty"`
	MessageID string `json:"message_id"`
	ChannelID string `json:"channel_id,omitempty"`
	GuildID   string `json:"guild_id,omitempty"`
}

type messageSnapshotPayload struct {
	Message snapshotMessagePayload `json:"message"`
}

type snapshotMessagePayload struct {
	Content     string              `json:"content"`
	Attachments []attachmentPayload `json:"attachments"`
}

type messagePayload struct {
	ID               string                   `json:"id"`
	ChannelID        string                   `json:"channel_id"`
	GuildID          string                   `json:"guild_id"`
	Author           userPayload              `json:"author"`
	Member           *memberPayload           `json:"member,omitempty"`
	Content          string                   `json:"content"`
	Mentions         []userPayload            `json:"mentions"`
	Attachments      []attachmentPayload      `json:"attachments"`
	Type             int                      `json:"type"`
	MessageReference *messageReferencePayload `json:"message_reference,omitempty"`
	MessageSnapshots []messageSnapshotPayload `json:"message_snapshots,omitempty"`
	ChannelType      *int                     `json:"channel_type,omitempty"`
	Flags            int                      `json:"flags,omitempty"`
}

func (m *messagePayload) isForward() bool {
	return m != nil && m.MessageReference != nil && m.MessageReference.Type == referenceTypeForward
}

func (m *messagePayload) isVoiceMessage() bool {
	return m != nil && m.Flags&messageFlagVoiceMessage != 0 && len(m.Attachments) > 0
}

func (m *messagePayload) hasForwardContent() bool {
	if !m.isForward() {
		return false
	}
	for i := range m.MessageSnapshots {
		if m.MessageSnapshots[i].Message.Content != "" || len(m.MessageSnapshots[i].Message.Attachments) > 0 {
			return true
		}
	}
	return false
}

func (m *messagePayload) allAttachments() []attachmentPayload {
	if !m.isForward() || len(m.MessageSnapshots) == 0 {
		return m.Attachments
	}
	all := make([]attachmentPayload, 0, len(m.Attachments))
	all = append(all, m.Attachments...)
	for i := range m.MessageSnapshots {
		all = append(all, m.MessageSnapshots[i].Message.Attachments...)
	}
	return all
}

type identifyPayload struct {
	Token      string             `json:"token"`
	Intents    int                `json:"intents"`
	Properties identifyProperties `json:"properties"`
}

type identifyProperties struct {
	OS      string `json:"os"`
	Browser string `json:"browser"`
	Device  string `json:"device"`
}

type resumePayload struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}

type sendEnvelope struct {
	Op   int `json:"op"`
	Data any `json:"d"`
}

const (
	interactionMessageComponent = 3
)

const (
	componentActionRow = 1
	componentButton    = 2
)

const (
	buttonStylePrimary   = 1
	buttonStyleSecondary = 2
	buttonStyleDanger    = 4
)

const (
	callbackDeferredUpdate = 6
	callbackUpdateMessage  = 7
)

type interactionPayload struct {
	ID        string                 `json:"id"`
	Token     string                 `json:"token"`
	Type      int                    `json:"type"`
	GuildID   string                 `json:"guild_id"`
	ChannelID string                 `json:"channel_id"`
	Member    *interactionMember     `json:"member"`
	User      *userPayload           `json:"user"`
	Message   *interactionMessageRef `json:"message"`
	Data      interactionData        `json:"data"`
}

type interactionMember struct {
	User userPayload `json:"user"`
}

type interactionMessageRef struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
}

type interactionData struct {
	CustomID      string `json:"custom_id"`
	ComponentType int    `json:"component_type"`
}

func (p *interactionPayload) actorID() string {
	if p.Member != nil && p.Member.User.ID != "" {
		return p.Member.User.ID
	}
	if p.User != nil {
		return p.User.ID
	}
	return ""
}

type componentPayload struct {
	Type       int             `json:"type"`
	Components []buttonPayload `json:"components,omitempty"`
}

type buttonPayload struct {
	Type     int    `json:"type"`
	Style    int    `json:"style"`
	Label    string `json:"label"`
	CustomID string `json:"custom_id"`
}

type voiceStateUpdateSend struct {
	GuildID   string  `json:"guild_id"`
	ChannelID *string `json:"channel_id"`
	SelfMute  bool    `json:"self_mute"`
	SelfDeaf  bool    `json:"self_deaf"`
}

type voiceStateUpdatePayload struct {
	GuildID   string `json:"guild_id"`
	ChannelID string `json:"channel_id"`
	UserID    string `json:"user_id"`
	SessionID string `json:"session_id"`
}

type voiceServerUpdatePayload struct {
	Token    string `json:"token"`
	GuildID  string `json:"guild_id"`
	Endpoint string `json:"endpoint"`
}
