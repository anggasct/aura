package voice

import "context"

type LiveVoiceJoinRequest struct {
	GuildID       string
	ChannelID     string
	TextChannelID string
	AgentID       string
}

type LiveVoiceSessionInfo struct {
	SessionID string
	GuildID   string
	ChannelID string
	Status    string
}

type LiveVoiceController interface {
	Join(ctx context.Context, req *LiveVoiceJoinRequest) (LiveVoiceSessionInfo, error)
	Leave(ctx context.Context, guildID string) (LiveVoiceSessionInfo, error)
	ActiveCount() int
}
