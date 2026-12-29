package slack

import (
	"slices"
	"strings"
)

const (
	dropReasonTeamMismatch   = "team_mismatch"
	dropReasonBotMessage     = "bot_message"
	dropReasonUserDenied     = "user_denied"
	dropReasonChannelDenied  = "conversation_denied"
	dropReasonUnsupported    = "unsupported_event"
	dropReasonMalformed      = "malformed_event"
	dropReasonEmpty          = "empty_message"
	dropReasonPersonaRetired = "persona_retired"
)

func (a *Adapter) boundTeamID() string {
	if a.cfg.TeamID != "" {
		return a.cfg.TeamID
	}
	a.identityMu.RLock()
	defer a.identityMu.RUnlock()
	return a.teamID
}

func (a *Adapter) botUserID() string {
	a.identityMu.RLock()
	defer a.identityMu.RUnlock()
	return a.selfUserID
}

func (a *Adapter) setIdentity(teamID, userID string) {
	a.identityMu.Lock()
	defer a.identityMu.Unlock()
	if teamID != "" {
		a.teamID = teamID
	}
	if userID != "" {
		a.selfUserID = userID
	}
}

func (a *Adapter) authorizeMessage(teamID string, ev *messageEvent) (allowed bool, reason string) {
	if ev == nil {
		return false, dropReasonMalformed
	}
	if ev.BotID != "" || ev.Subtype == "bot_message" || (ev.User != "" && ev.User == a.botUserID()) {
		return false, dropReasonBotMessage
	}
	if ev.Subtype != "" && ev.Subtype != "file_share" {
		return false, dropReasonUnsupported
	}
	if ev.Type != "message" && ev.Type != "app_mention" {
		return false, dropReasonUnsupported
	}
	return a.authorizeScope(teamID, ev.User, ev.Channel, ev.ChannelType)
}

func (a *Adapter) authorizeScope(teamID, userID, conversationID, channelType string) (allowed bool, reason string) {
	expectedTeam := a.boundTeamID()
	if expectedTeam == "" || teamID == "" || teamID != expectedTeam {
		return false, dropReasonTeamMismatch
	}
	if userID == "" || !slices.Contains(a.cfg.AllowedUserIDs, userID) {
		return false, dropReasonUserDenied
	}
	if conversationID == "" {
		return false, dropReasonChannelDenied
	}
	if len(a.cfg.AllowedConversationIDs) > 0 {
		if !slices.Contains(a.cfg.AllowedConversationIDs, conversationID) {
			return false, dropReasonChannelDenied
		}
		return true, ""
	}
	if channelType == "im" || strings.HasPrefix(conversationID, "D") {
		return true, ""
	}
	return false, dropReasonChannelDenied
}
