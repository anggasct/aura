package discord

import (
	"context"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type ReminderAnswerer func(ctx context.Context, occurrenceID, answer string) (string, error)

const reminderCustomIDPrefix = "rmd:"

func reminderCustomID(occurrenceID, answer string) string {
	code := "d"
	if answer == "later" {
		code = "l"
	}
	return reminderCustomIDPrefix + occurrenceID + ":" + code
}

func parseReminderCustomID(customID string) (occurrenceID, answer string, ok bool) {
	if !strings.HasPrefix(customID, reminderCustomIDPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(customID, reminderCustomIDPrefix)
	idx := strings.LastIndexByte(rest, ':')
	if idx <= 0 || idx+1 >= len(rest) {
		return "", "", false
	}
	occurrenceID = strings.TrimSpace(rest[:idx])
	switch rest[idx+1:] {
	case "d", "done":
		return occurrenceID, "done", occurrenceID != ""
	case "l", "later":
		return occurrenceID, "later", occurrenceID != ""
	default:
		return "", "", false
	}
}

func (a *Adapter) SendReminder(ctx context.Context, targetChannelID, text, occurrenceID string, canSnooze bool) (channelRef, messageRef string, err error) {
	if a == nil || a.account == nil {
		return "", "", fault.New(ErrorCodeDeliveryFailed, "discord adapter is not configured")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return "", "", fault.New(ErrorCodeConnectionFailed, "discord bot token is unavailable")
	}
	channelID := strings.TrimSpace(targetChannelID)
	if channelID == "" {
		owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
		if len(owners) == 0 {
			return "", "", fault.New(ErrorCodeDeliveryFailed, "owner has no discord identity")
		}
		channelID, err = a.ownerDMChannel(ctx, token, owners[0])
		if err != nil {
			return "", "", fault.Wrap(ErrorCodeDeliveryFailed, "owner dm channel is unavailable", err)
		}
	}
	buttons := []buttonPayload{{
		Type:     componentButton,
		Style:    buttonStylePrimary,
		Label:    "Done",
		CustomID: reminderCustomID(occurrenceID, "done"),
	}}
	if canSnooze {
		buttons = append(buttons, buttonPayload{
			Type:     componentButton,
			Style:    buttonStyleSecondary,
			Label:    "10 more minutes",
			CustomID: reminderCustomID(occurrenceID, "later"),
		})
	}
	components := []componentPayload{{Type: componentActionRow, Components: buttons}}
	content := neutralizeMentions(strings.TrimSpace(text))
	msgID, postErr := a.postDurableApprovalCard(ctx, token, channelID, content, components, "", nil)
	if postErr != nil {
		return "", "", postErr
	}
	return channelID, msgID, nil
}

func (a *Adapter) ClearReminderButtons(ctx context.Context, channelRef, messageRef string) error {
	if a == nil || a.account == nil {
		return fault.New(ErrorCodeDeliveryFailed, "discord adapter is not configured")
	}
	if strings.TrimSpace(channelRef) == "" || strings.TrimSpace(messageRef) == "" {
		return nil
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return fault.Wrap(ErrorCodeConnectionFailed, "discord bot token is unavailable", err)
	}
	a.disableApprovalCard(ctx, token, strings.TrimSpace(channelRef), strings.TrimSpace(messageRef))
	return nil
}

func (a *Adapter) handleReminderComponent(ctx context.Context, interaction *interactionPayload) bool {
	if interaction == nil {
		return false
	}
	occID, answer, ok := parseReminderCustomID(interaction.Data.CustomID)
	if !ok {
		return false
	}
	defer a.ackInteraction(ctx, interaction)
	if a.reminderAnswer == nil {
		return true
	}
	actorID := interaction.actorID()
	if a.owners == nil || !slices.Contains(a.owners.OwnerExternalIDs(principal.ChannelDiscord), actorID) {
		return true
	}
	_, err := a.reminderAnswer(ctx, occID, answer)
	shouldClear := err == nil
	if err != nil {
		if code, ok := fault.CodeString(err); ok && (code == "reminder_answered" || code == "reminder_expired") {
			shouldClear = true
		}
	}
	if shouldClear && interaction.Message != nil && interaction.Message.ID != "" && interaction.ChannelID != "" {
		_ = a.ClearReminderButtons(ctx, interaction.ChannelID, interaction.Message.ID)
	}
	return true
}
