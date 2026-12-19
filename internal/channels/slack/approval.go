package slack

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	approvalTokenBytes     = 16
	approvalMACBytes       = 16
	approvalMaxPending     = 512
	approvalFallbackTTL    = 5 * time.Minute
	approvalDedupeTTL      = 24 * time.Hour
	approvalActionApprove  = "approve"
	approvalActionReject   = "reject"
	approvalActionIDPrefix = "aura_approval_"
)

type approvalEntry struct {
	approvalID     string
	tokenID        string
	principalID    string
	teamID         string
	conversationID string
	sessionID      string
	messageTS      string
	threadTS       string
	toolName       string
	expiresAt      time.Time
	decided        bool
	decision       string
	result         chan bool
}

type approvalManager struct {
	key     [32]byte
	mu      sync.Mutex
	pending map[string]*approvalEntry
}

func newApprovalManager() (*approvalManager, error) {
	m := &approvalManager{
		pending: make(map[string]*approvalEntry),
	}
	if _, err := rand.Read(m.key[:]); err != nil {
		return nil, fault.Wrap(ErrorCodeApprovalUnavailable, "approval token key generation failed", err)
	}
	return m, nil
}

func (m *approvalManager) issue(approvalID, principalID, teamID, conversationID, sessionID, threadTS, toolName string, now, expiresAt time.Time) (entry *approvalEntry, approveVal, rejectVal string, err error) {
	var raw [approvalTokenBytes]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return nil, "", "", fault.Wrap(ErrorCodeApprovalUnavailable, "approval token generation failed", err)
	}
	tokenID := hex.EncodeToString(raw[:])
	entry = &approvalEntry{
		approvalID:     approvalID,
		tokenID:        tokenID,
		principalID:    principalID,
		teamID:         teamID,
		conversationID: conversationID,
		sessionID:      sessionID,
		threadTS:       threadTS,
		toolName:       toolName,
		expiresAt:      expiresAt.UTC(),
		result:         make(chan bool, 1),
	}
	m.mu.Lock()
	if len(m.pending) >= approvalMaxPending {
		nowUTC := now.UTC()
		for id, existing := range m.pending {
			if existing.decided || !existing.expiresAt.After(nowUTC) {
				delete(m.pending, id)
			}
		}
		if len(m.pending) >= approvalMaxPending {
			m.mu.Unlock()
			return nil, "", "", approvalUnavailable("approval queue is full")
		}
	}
	m.pending[tokenID] = entry
	m.mu.Unlock()
	approveVal = m.encodeValue(entry, approvalActionApprove)
	rejectVal = m.encodeValue(entry, approvalActionReject)
	return entry, approveVal, rejectVal, nil
}

func (m *approvalManager) setMessageTS(tokenID, ts string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.pending[tokenID]; ok {
		entry.messageTS = ts
	}
}

func (m *approvalManager) drop(tokenID string, entry *approvalEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.pending[tokenID]; ok && current == entry {
		delete(m.pending, tokenID)
	}
}

func (m *approvalManager) encodeValue(entry *approvalEntry, action string) string {
	sig := m.sign(entry.tokenID, entry.approvalID, action, entry.principalID, entry.teamID, entry.conversationID, entry.expiresAt.Unix())
	return entry.tokenID + ":" + action + ":" + sig
}

func (m *approvalManager) sign(tokenID, approvalID, action, principalID, teamID, conversationID string, expiryUnix int64) string {
	mac := hmac.New(sha256.New, m.key[:])
	_, _ = mac.Write([]byte(
		tokenID + "|" +
			approvalID + "|" +
			action + "|" +
			principalID + "|" +
			teamID + "|" +
			conversationID + "|" +
			strconv.FormatInt(expiryUnix, 10),
	))
	return hex.EncodeToString(mac.Sum(nil)[:approvalMACBytes])
}

func parseApprovalValue(raw string) (tokenID, action, sig string, ok bool) {
	parts := strings.Split(raw, ":")
	if len(parts) != 3 {
		return "", "", "", false
	}
	tokenID, action, sig = parts[0], parts[1], parts[2]
	if len(tokenID) != approvalTokenBytes*2 || len(sig) != approvalMACBytes*2 {
		return "", "", "", false
	}
	if action != approvalActionApprove && action != approvalActionReject {
		return "", "", "", false
	}
	if _, err := hex.DecodeString(tokenID); err != nil {
		return "", "", "", false
	}
	if _, err := hex.DecodeString(sig); err != nil {
		return "", "", "", false
	}
	return tokenID, action, sig, true
}

func (m *approvalManager) resolve(rawValue, actorUserID, teamID, conversationID string, now time.Time) (*approvalEntry, string, error) {
	tokenID, action, sig, ok := parseApprovalValue(rawValue)
	if !ok {
		return nil, "", fault.New(ErrorCodeApprovalRejected, "approval token is malformed")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, exists := m.pending[tokenID]
	if !exists {
		return nil, "", fault.New(ErrorCodeApprovalRejected, "approval token is unknown or already consumed")
	}
	if entry.decided {
		return nil, "", fault.New(ErrorCodeApprovalRejected, "approval decision already recorded")
	}
	if !entry.expiresAt.After(now.UTC()) {
		delete(m.pending, tokenID)
		return nil, "", fault.New(ErrorCodeApprovalRejected, "approval token has expired")
	}
	if entry.principalID != actorUserID || entry.teamID != teamID || entry.conversationID != conversationID {
		return nil, "", fault.New(ErrorCodeApprovalRejected, "approval actor or scope mismatch")
	}
	expected := m.sign(entry.tokenID, entry.approvalID, action, entry.principalID, entry.teamID, entry.conversationID, entry.expiresAt.Unix())
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return nil, "", fault.New(ErrorCodeApprovalRejected, "approval token signature mismatch")
	}
	entry.decided = true
	entry.decision = action
	approved := action == approvalActionApprove
	select {
	case entry.result <- approved:
	default:
	}
	copied := *entry
	return &copied, action, nil
}

func (a *Adapter) HoldsApprovalTarget(sessionID string) bool {
	_, ok := a.lookupTarget(sessionID)
	return ok
}

func (a *Adapter) ServesPersona(persona string) bool {
	if a.cfg.Persona == "" {
		return true
	}
	return a.cfg.Persona == persona
}

func (a *Adapter) Decide(ctx context.Context, prompt *approval.Prompt) (bool, error) {
	if ctx == nil || prompt == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "approval context and prompt must not be nil")
	}
	target, ok := a.lookupTarget(prompt.SessionID)
	if !ok {
		return false, approvalUnavailable("no slack conversation target for session")
	}
	return a.runApproval(ctx, prompt, &target)
}

func (a *Adapter) DecideForOwner(ctx context.Context, prompt *approval.Prompt, requester *approval.Requester) (bool, error) {
	if ctx == nil || prompt == nil || requester == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "approval context, prompt, and requester must not be nil")
	}
	target, ok := a.lookupTarget(prompt.SessionID)
	if !ok {
		target, ok = a.latestTarget()
	}
	if !ok {
		return false, approvalUnavailable("no slack owner conversation target available")
	}
	return a.runApproval(ctx, prompt, &target)
}

func (a *Adapter) NotifyOwnerHandoff(_ context.Context, _ *approval.Requester, _, _ string) error {
	return nil
}

func (a *Adapter) runApproval(ctx context.Context, prompt *approval.Prompt, target *replyReference) (bool, error) {
	if target == nil || target.Channel == "" || target.TeamID == "" || target.UserID == "" {
		return false, approvalUnavailable("slack approval target is incomplete")
	}
	now := a.now().UTC()
	expiresAt := prompt.ExpiresAt
	if expiresAt.IsZero() {
		expiresAt = now.Add(approvalFallbackTTL)
	}
	approvalID := prompt.TurnID
	if approvalID == "" {
		approvalID = prompt.SessionID + ":" + prompt.ToolName
	}
	entry, approveVal, rejectVal, err := a.approvals.issue(
		approvalID,
		target.UserID,
		target.TeamID,
		target.Channel,
		prompt.SessionID,
		target.ThreadTS,
		prompt.ToolName,
		now,
		expiresAt,
	)
	if err != nil {
		return false, err
	}
	defer a.approvals.drop(entry.tokenID, entry)

	card := buildApprovalCard(prompt, approveVal, rejectVal)
	if err := ValidateFormattedMessage(&card); err != nil {
		return false, err
	}
	receipt, err := a.executePost(ctx, prompt.SessionID, approvalCardKey(entry.tokenID, "post"), &PostOperation{
		Channel:  target.Channel,
		ThreadTS: target.ThreadTS,
		Text:     card.FallbackText,
		Blocks:   card.Blocks,
	})
	if err != nil {
		return false, approvalUnavailable("approval card post failed")
	}
	a.approvals.setMessageTS(entry.tokenID, receipt.TS)

	remaining := expiresAt.Sub(a.now().UTC())
	if remaining <= 0 {
		return false, approvalTimeout("approval expired before decision")
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case approved := <-entry.result:
		return approved, nil
	case <-timer.C:
		return false, approvalTimeout("approval timed out")
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (a *Adapter) handleInteractive(ctx context.Context, payload *interactivePayload) error {
	if payload == nil || payload.Type != "block_actions" || len(payload.Actions) == 0 {
		return fault.New(ErrorCodeProtocolInvalid, "unsupported interactive payload")
	}
	if allowed, _ := a.authorizeScope(payload.Team.ID, payload.User.ID, payload.Channel.ID, ""); !allowed {
		return fault.New(ErrorCodeUnauthorized, "interactive actor or scope is not authorized")
	}
	action := payload.Actions[0]
	if !strings.HasPrefix(action.ActionID, approvalActionIDPrefix) {
		return fault.New(ErrorCodeProtocolInvalid, "unsupported interactive action")
	}
	if a.dedupe != nil {
		dedupeKey := interactiveDedupeKey(payload.Team.ID, payload.TriggerID, action.ActionTS, action.Value)
		actionSource := "slack-action:" + a.cfg.Instance
		actionSessionID := actionSource + ":" + payload.Channel.ID
		if a.sessions != nil {
			if err := a.sessions.EnsureSession(ctx, actionSessionID, slackPrincipalID(payload.Team.ID, payload.User.ID), a.resolveAgentID(payload.User.ID, payload.Channel.ID)); err != nil {
				return err
			}
		}
		now := a.now().UTC()
		_, created, err := a.dedupe.Accept(ctx, actionSource, dedupeKey, now.Add(approvalDedupeTTL), &turn.Event{
			ID:            "evt-" + dedupeKey[:min(len(dedupeKey), 24)],
			SessionID:     actionSessionID,
			TurnID:        "action-" + dedupeKey[:min(len(dedupeKey), 24)],
			Kind:          "slack_interactive_action",
			SchemaVersion: 1,
			Payload:       []byte(`{}`),
			CreatedAt:     now,
		})
		if err != nil {
			return err
		}
		if !created {
			return nil
		}
	}
	entry, decision, err := a.approvals.resolve(action.Value, payload.User.ID, payload.Team.ID, payload.Channel.ID, a.now())
	if err != nil {
		return err
	}
	messageTS := entry.messageTS
	if messageTS == "" {
		messageTS = payload.Message.TS
	}
	if messageTS != "" {
		updated := buildResolvedApprovalCard(entry.toolName, decision)
		if _, updateErr := a.executeUpdate(ctx, entry.sessionID, approvalCardKey(entry.tokenID, "resolved"), &UpdateOperation{
			Channel: entry.conversationID,
			TS:      messageTS,
			Text:    updated.FallbackText,
			Blocks:  updated.Blocks,
		}); updateErr != nil {
			a.logger.WarnContext(ctx, "slack approval card update failed", "component", "slack", "instance", a.cfg.Instance, "error", updateErr)
		}
	}
	return nil
}

func interactiveDedupeKey(teamID, triggerID, actionTS, value string) string {
	sum := sha256.Sum256([]byte(teamID + "|" + triggerID + "|" + actionTS + "|" + value))
	return hex.EncodeToString(sum[:])[:32]
}

func buildApprovalCard(prompt *approval.Prompt, approveVal, rejectVal string) FormattedMessage {
	summary := fmt.Sprintf("Approval requested for tool `%s`", sanitizeOutboundText(prompt.ToolName))
	if strings.TrimSpace(prompt.Arguments) != "" {
		summary += "\n```" + truncateRunes(sanitizeOutboundText(prompt.Arguments), 1500) + "```"
	}
	return FormattedMessage{
		FallbackText: truncateRunes(summary, maxFallbackTextRunes),
		Blocks: []Block{
			{
				Type: "section",
				Text: &TextObject{
					Type: "mrkdwn",
					Text: truncateRunes(summary, maxSectionTextRunes),
				},
			},
			{
				Type:    "actions",
				BlockID: "aura_approval_actions",
				Elements: []any{
					ButtonElement{
						Type:     "button",
						ActionID: approvalActionIDPrefix + approvalActionApprove,
						Text:     &TextObject{Type: "plain_text", Text: "Approve"},
						Value:    approveVal,
						Style:    "primary",
					},
					ButtonElement{
						Type:     "button",
						ActionID: approvalActionIDPrefix + approvalActionReject,
						Text:     &TextObject{Type: "plain_text", Text: "Reject"},
						Value:    rejectVal,
						Style:    "danger",
					},
				},
			},
		},
	}
}

func buildResolvedApprovalCard(toolName, decision string) FormattedMessage {
	status := "Rejected"
	if decision == approvalActionApprove {
		status = "Approved"
	}
	text := fmt.Sprintf("Approval %s for tool `%s`.", status, sanitizeOutboundText(toolName))
	return FormattedMessage{
		FallbackText: text,
		Blocks: []Block{
			{
				Type: "section",
				Text: &TextObject{
					Type: "mrkdwn",
					Text: text,
				},
			},
		},
	}
}
