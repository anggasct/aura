package voice

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/speech"
)

type SessionInfo struct {
	SessionID string
	GuildID   string
	ChannelID string
	Status    string
}

type Manager struct {
	cfg      speech.DiscordLiveConfig
	logger   *slog.Logger
	mu       sync.Mutex
	sessions map[string]*Session
	joining  map[string]struct{}
}

func NewManager(cfg *speech.DiscordLiveConfig, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	var liveCfg speech.DiscordLiveConfig
	if cfg != nil {
		liveCfg = *cfg
	}
	return &Manager{
		cfg:      liveCfg,
		logger:   logger,
		sessions: make(map[string]*Session),
		joining:  make(map[string]struct{}),
	}
}

func (m *Manager) ValidateTarget(guildID, channelID string) error {
	if m == nil || !m.cfg.Enabled {
		return errorf(ErrorCodeCapabilityUnavailable, "discord live voice is disabled")
	}
	gid := strings.TrimSpace(guildID)
	cid := strings.TrimSpace(channelID)
	if gid == "" || cid == "" {
		return errorf(ErrorCodeInvalidArgument, "guild_id and channel_id are required")
	}
	if !slices.Contains(m.cfg.AllowedGuildIDs, gid) {
		return errorf(ErrorCodeNotAllowed, "guild is not allowlisted for live voice")
	}
	if !slices.Contains(m.cfg.AllowedChannelIDs, cid) {
		return errorf(ErrorCodeNotAllowed, "voice channel is not allowlisted for live voice")
	}
	return nil
}

func (m *Manager) IsActiveOrJoining(guildID string) bool {
	if m == nil {
		return false
	}
	gid := strings.TrimSpace(guildID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, active := m.sessions[gid]; active {
		return true
	}
	_, joining := m.joining[gid]
	return joining
}

func (m *Manager) Join(ctx context.Context, deps *SessionDeps) (SessionInfo, error) {
	if m == nil {
		return SessionInfo{}, errorf(ErrorCodeCapabilityUnavailable, "discord live voice manager is unavailable")
	}
	if deps == nil {
		return SessionInfo{}, errorf(ErrorCodeInvalidArgument, "voice session deps must not be nil")
	}
	if err := m.ValidateTarget(deps.GuildID, deps.ChannelID); err != nil {
		return SessionInfo{}, err
	}
	gid := strings.TrimSpace(deps.GuildID)
	m.mu.Lock()
	if _, exists := m.sessions[gid]; exists {
		m.mu.Unlock()
		return SessionInfo{}, errorf(ErrorCodeAlreadyJoined, "a live voice session is already active for this guild")
	}
	if _, inFlight := m.joining[gid]; inFlight {
		m.mu.Unlock()
		return SessionInfo{}, errorf(ErrorCodeAlreadyJoined, "a live voice join is already in progress for this guild")
	}
	m.joining[gid] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.joining, gid)
		m.mu.Unlock()
	}()

	copyDeps := *deps
	copyDeps.LiveConfig = m.cfg
	origTeardown := copyDeps.OnTeardown
	copyDeps.OnTeardown = func(guildID, sessionID, reason string) {
		m.mu.Lock()
		if cur, ok := m.sessions[guildID]; ok && cur.ID() == sessionID {
			delete(m.sessions, guildID)
		}
		m.mu.Unlock()
		if origTeardown != nil {
			origTeardown(guildID, sessionID, reason)
		}
	}

	sess, err := StartSession(ctx, &copyDeps)
	if err != nil {
		return SessionInfo{}, err
	}

	m.mu.Lock()
	if sess.CloseReason() != "" {
		m.mu.Unlock()
		return SessionInfo{}, errorf(ErrorCodeSessionClosed, "voice session closed during startup")
	}
	select {
	case <-sess.Done():
		m.mu.Unlock()
		return SessionInfo{}, errorf(ErrorCodeSessionClosed, "voice session closed during startup")
	default:
	}
	if _, exists := m.sessions[gid]; exists {
		m.mu.Unlock()
		sess.Close("duplicate_join")
		return SessionInfo{}, errorf(ErrorCodeAlreadyJoined, "a live voice session is already active for this guild")
	}
	m.sessions[gid] = sess
	m.mu.Unlock()

	return SessionInfo{
		SessionID: sess.ID(),
		GuildID:   sess.GuildID(),
		ChannelID: sess.ChannelID(),
		Status:    "joined",
	}, nil
}

func (m *Manager) Leave(guildID string) (SessionInfo, error) {
	if m == nil {
		return SessionInfo{}, errorf(ErrorCodeCapabilityUnavailable, "discord live voice manager is unavailable")
	}
	gid := strings.TrimSpace(guildID)
	m.mu.Lock()
	var target *Session
	if gid != "" {
		target = m.sessions[gid]
	} else {
		for _, sess := range m.sessions {
			target = sess
			break
		}
	}
	m.mu.Unlock()
	if target == nil {
		return SessionInfo{GuildID: gid, Status: "not_joined"}, nil
	}
	info := SessionInfo{
		SessionID: target.ID(),
		GuildID:   target.GuildID(),
		ChannelID: target.ChannelID(),
		Status:    "left",
	}
	target.Close("owner_leave")
	return info, nil
}

func (m *Manager) Session(guildID string) (*Session, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[strings.TrimSpace(guildID)]
	return s, ok
}

func (m *Manager) ActiveCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *Manager) NotifyVoiceStateUpdate(guildID, userID, channelID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	sess := m.sessions[strings.TrimSpace(guildID)]
	m.mu.Unlock()
	if sess != nil {
		sess.NotifyOwnerVoiceState(userID, channelID)
	}
}

func (m *Manager) CloseAll(reason string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	active := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		active = append(active, s)
	}
	m.mu.Unlock()
	for _, s := range active {
		s.Close(reason)
	}
}
