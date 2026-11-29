package telegram

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	menuScopeDefault = "default"
	menuScopeChat    = "chat"

	maxMenuCommands = 100
)

func wireCommandName(name string) string {
	return strings.ReplaceAll(name, "-", "_")
}

func restoreCommandName(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return text
	}
	wire := strings.ToLower(fields[0][1:])
	for _, name := range command.MessengerNames() {
		if name != wire && wireCommandName(name) == wire {
			start := strings.Index(text, fields[0])
			return text[:start] + "/" + name + text[start+len(fields[0]):]
		}
	}
	return text
}

func sanitizeMenuText(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, raw)
	return strings.TrimSpace(cleaned)
}

func fitMenuDescription(summary, fallbackSummary, wireName string) string {
	text := sanitizeMenuText(summary)
	if utf8.RuneCountInString(text) < auraagent.MinCommandSummaryRunes {
		text = sanitizeMenuText(fallbackSummary)
	}
	if utf8.RuneCountInString(text) < auraagent.MinCommandSummaryRunes {
		text = "Run /" + wireName
	}
	if utf8.RuneCountInString(text) > auraagent.MaxCommandSummaryRunes {
		runes := []rune(text)
		text = string(runes[:auraagent.MaxCommandSummaryRunes-1]) + "…"
	}
	return text
}

func menuCommands(bound []command.Definition, describe func(*command.Definition) string, audiences ...command.Audience) []botCommand {
	var menu []botCommand
	for i := range bound {
		def := &bound[i]
		if def.Kind != command.KindTerminalOnly && slices.Contains(audiences, def.Audience) {
			raw := def.Summary
			if describe != nil {
				raw = describe(def)
			}
			wire := wireCommandName(def.Name)
			menu = append(menu, botCommand{
				Command:     wire,
				Description: fitMenuDescription(raw, def.Summary, wire),
			})
		}
	}
	return menu[:min(len(menu), maxMenuCommands)]
}

func (a *Adapter) menuDefaultPersona() string {
	if a.account == nil {
		return auraagent.DefaultID
	}
	if a.router != nil {
		if match, ok := a.router.Resolve(&auraagent.RouteScope{
			Channel: auraagent.BindingChannelTelegram,
			Account: a.account.Name,
		}); ok && match.Persona != "" {
			return match.Persona
		}
	}
	return cmp.Or(a.account.Persona, auraagent.DefaultID)
}

func (a *Adapter) menuOwnerPersona(ownerChat int64) string {
	if a.router != nil && a.account != nil {
		if match, ok := a.router.Resolve(&auraagent.RouteScope{
			Channel: auraagent.BindingChannelTelegram,
			Account: a.account.Name,
			UserID:  strconv.FormatInt(ownerChat, 10),
		}); ok && match.Persona != "" {
			return match.Persona
		}
	}
	return a.menuDefaultPersona()
}

func (a *Adapter) publishCommandMenu(ctx context.Context) {
	if a.commands == nil {
		return
	}
	token, ok := a.botToken()
	if !ok {
		a.logger.WarnContext(ctx, "telegram command menu token unavailable", "component", "telegram", "account", a.account.Name)
		return
	}
	bound := a.commands.Registry().Definitions(principal.ChannelTelegram)
	defaultPersona := a.menuDefaultPersona()
	requests := []setMyCommandsRequest{{
		Commands: menuCommands(bound, func(def *command.Definition) string {
			return a.commands.Summary(defaultPersona, def)
		}, command.AudienceAny, command.AudienceGuests),
		Scope: botCommandScope{Type: menuScopeDefault},
	}}
	if ownerChat, known := a.ownerChatID(); known {
		ownerPersona := a.menuOwnerPersona(ownerChat)
		requests = append(requests, setMyCommandsRequest{
			Commands: menuCommands(bound, func(def *command.Definition) string {
				return a.commands.Summary(ownerPersona, def)
			}, command.AudienceOwner, command.AudienceAny),
			Scope: botCommandScope{Type: menuScopeChat, ChatID: ownerChat},
		})
	}
	for i := range requests {
		call, cancel := context.WithTimeout(ctx, sendTimeout)
		err := a.bot.setMyCommands(call, token, &requests[i])
		cancel()
		if err != nil {
			a.logger.WarnContext(ctx, "telegram command menu not registered", "component", "telegram", "account", a.account.Name, "scope", requests[i].Scope.Type, "error", err)
		}
	}
}
