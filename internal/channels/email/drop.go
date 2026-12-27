package email

import (
	"context"
	"log/slog"

	"github.com/anggasct/aura/internal/channels/kit/access"
)

type dropReason string

const (
	dropAutomatedMail         dropReason = "automated_mail"
	dropSenderInvalid         dropReason = "sender_invalid"
	dropSenderUnauthenticated dropReason = "sender_unauthenticated"
	dropMessageTooLarge       dropReason = "message_too_large"
	dropMessageMalformed      dropReason = "message_malformed"
	dropMessageUnavailable    dropReason = "message_unavailable"
	dropIntakeRejected        dropReason = "intake_rejected"
	dropAttachmentFailed      dropReason = "attachment_failed"
	dropHandoffHeld           dropReason = "handoff_held"
	dropHandoffCheckFailed    dropReason = "handoff_check_failed"
	dropHandoffPersistFailed  dropReason = access.DropHandoffPersistFailed
	dropBlocked               dropReason = access.DropBlocked
	dropBotDisabled           dropReason = "bot_disabled"
	dropSilent                dropReason = access.DropSilent
	dropAuthorNotAllowed      dropReason = access.DropAuthorNotAllowed
	dropEmptyContent          dropReason = access.DropEmptyContent
	dropPersonaUnrouted       dropReason = access.DropPersonaUnrouted
	dropAudience              dropReason = access.DropAudience
	dropPersonaEvalMissing    dropReason = access.DropPersonaEvalMissing
	dropRateLimited           dropReason = access.DropRateLimited
	dropBudgetExhausted       dropReason = access.DropBudgetExhausted
	dropBudgetCheckFailed     dropReason = access.DropBudgetCheckFailed
)

func (a *Adapter) drop(ctx context.Context, uid uint32, reason dropReason, known bool) {
	level := slog.LevelDebug
	if known {
		level = slog.LevelInfo
	}
	a.logger.Log(ctx, level, "email message dropped", "component", "email", "account", a.account.Name, "reason", string(reason), "uid", uid)
	if a.dropped != nil {
		a.dropped(ctx, string(reason))
	}
}
