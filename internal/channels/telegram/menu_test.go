package telegram

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/principal"
)

const menuWarning = "telegram command menu not registered"

var telegramCommandName = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

type menuEntry struct {
	scope   string
	chatID  float64
	command []string
}

func menuCalls(t *testing.T, rig *commandRig) []menuEntry {
	t.Helper()
	var entries []menuEntry
	for _, body := range rig.h.api.bodies("setMyCommands") {
		scope, _ := body["scope"].(map[string]any)
		entry := menuEntry{}
		entry.scope, _ = scope["type"].(string)
		entry.chatID, _ = scope["chat_id"].(float64)
		items, _ := body["commands"].([]any)
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			name, _ := item["command"].(string)
			description, _ := item["description"].(string)
			if !telegramCommandName.MatchString(name) {
				t.Errorf("command %q is not a valid Telegram command name", name)
			}
			if n := utf8.RuneCountInString(description); n < 3 || n > 256 {
				t.Errorf("description of %q has %d characters, want 3 to 256", name, n)
			}
			entry.command = append(entry.command, name)
		}
		entries = append(entries, entry)
	}
	return entries
}

func startAndAwaitPoll(t *testing.T, rig *commandRig) {
	t.Helper()
	rig.h.api.hold = true
	stop := startAdapter(t, rig.adapter, rig.sink)
	defer stop()
	rig.h.api.awaitPoll(t)
}

func TestStartRegistersTheCommandMenuPerAudience(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	startAndAwaitPoll(t, rig)
	want := []menuEntry{
		{scope: "default", command: []string{"help", "forgetme"}},
		{scope: "chat", chatID: ownerUserID, command: []string{"help", "status", "session", "new", "cancel", "rewind", "stop", "skill", "fast", "deep", "effort"}},
	}
	got := menuCalls(t, rig)
	if len(got) != len(want) {
		t.Fatalf("setMyCommands calls = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].scope != want[i].scope || got[i].chatID != want[i].chatID || !slices.Equal(got[i].command, want[i].command) {
			t.Errorf("setMyCommands call %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCommandMenuFailureDoesNotStopTheAdapter(t *testing.T) {
	t.Run("a rejected call logs one warning and polling starts", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.h.api.replies = append(rig.h.api.replies, scriptedReply{method: "setMyCommands", reply: apiFailure(400, 0)})
		startAndAwaitPoll(t, rig)
		if warnings := strings.Count(rig.h.logs.String(), menuWarning); warnings != 1 {
			t.Errorf("menu warnings = %d, want 1: %s", warnings, rig.h.logs.String())
		}
		if got := rig.h.api.count("setMyCommands"); got != 2 {
			t.Errorf("setMyCommands calls = %d, want both scopes attempted", got)
		}
	})
	t.Run("without an owner identity only the default scope is sent", func(t *testing.T) {
		owners, err := principal.NewResolver([]string{"discord:777"})
		if err != nil {
			t.Fatalf("NewResolver: %v", err)
		}
		rig := newCommandRig(t, accessOpts{owners: owners})
		startAndAwaitPoll(t, rig)
		got := menuCalls(t, rig)
		if len(got) != 1 || got[0].scope != "default" || !slices.Equal(got[0].command, []string{"help", "forgetme"}) {
			t.Errorf("setMyCommands calls = %+v, want only the default scope", got)
		}
		if strings.Contains(rig.h.logs.String(), menuWarning) {
			t.Errorf("logged a menu warning without a failure: %s", rig.h.logs.String())
		}
	})
}

type menuRegistryTexts struct {
	registry *auraagent.Registry
}

func (t menuRegistryTexts) Message(agentID, key string) string {
	if t.registry != nil && agentID != "" {
		if def, ok := t.registry.Lookup(agentID); ok {
			return def.Message(key)
		}
	}
	return auraagent.DefaultMessage(key)
}

func (t menuRegistryTexts) Persona(agentID string) string {
	if t.registry != nil && agentID != "" {
		if def, ok := t.registry.Lookup(agentID); ok && def.Name != "" {
			return def.Name
		}
	}
	return agentID
}

type scopedMenuRouter struct {
	registry     *auraagent.Registry
	ownerUserID  string
	ownerPersona string
	guestPersona string
}

func (r scopedMenuRouter) Resolve(scope *auraagent.RouteScope) (auraagent.RouteMatch, bool) {
	if scope != nil && scope.UserID == r.ownerUserID && r.ownerPersona != "" {
		return auraagent.RouteMatch{Persona: r.ownerPersona}, true
	}
	if r.guestPersona != "" {
		return auraagent.RouteMatch{Persona: r.guestPersona}, true
	}
	return auraagent.RouteMatch{Persona: auraagent.DefaultID}, true
}

func (r scopedMenuRouter) Persona(id string) (auraagent.Definition, bool) {
	return r.registry.Lookup(id)
}

func (r scopedMenuRouter) ServesPublic(string, string) bool { return true }

func (r scopedMenuRouter) ServesPersona(string, string, string) bool { return true }

func TestStartRegistersLocalizedCommandMenu(t *testing.T) {
	cronDef := command.Definition{
		Name:     "cron",
		Usage:    "<verb> [arguments]",
		Summary:  "Manage scheduled recurring jobs",
		Audience: command.AudienceOwner,
		Kind:     command.KindOperation,
		MaxArgs:  command.Variadic,
	}

	buildRig := func(t *testing.T, lang string, overrides []auraagent.Persona, router PersonaRouter, accountPersona string) *commandRig {
		t.Helper()
		registry, err := auraagent.Build(overrides, nil, nil, nil, lang)
		if err != nil {
			t.Fatalf("agent.Build(%q): %v", lang, err)
		}
		binding := CommandBinding()
		binding.Names = append(binding.Names, cronDef.Name)
		cmdReg, err := command.NewRegistry(append(command.Catalog(), cronDef), binding)
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		sessions := &commandSessions{}
		dispatcher, err := command.NewDispatcher(cmdReg, &command.Ports{
			Sessions: sessions,
			Skills:   pinningSkills{},
			Texts:    menuRegistryTexts{registry: registry},
		}, nil)
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}
		rig := newAccessRig(t, accessOpts{commands: dispatcher})
		rig.adapter.sink = rig.sink
		if accountPersona != "" {
			rig.adapter.account.Persona = accountPersona
		}
		if router != nil {
			rig.adapter.router = router
		} else {
			rig.adapter.router = scopedMenuRouter{registry: registry, guestPersona: accountPersona}
		}
		return &commandRig{accessRig: rig, sessions: sessions}
	}

	readDescriptions := func(t *testing.T, rig *commandRig) map[string]map[string]string {
		t.Helper()
		byScope := map[string]map[string]string{}
		for _, body := range rig.h.api.bodies("setMyCommands") {
			if _, hasLang := body["language_code"]; hasLang {
				t.Errorf("setMyCommands payload unexpectedly includes language_code: %+v", body)
			}
			scope, _ := body["scope"].(map[string]any)
			scopeType, _ := scope["type"].(string)
			items, _ := body["commands"].([]any)
			if len(items) > maxMenuCommands {
				t.Errorf("scope %q has %d commands, want <= %d", scopeType, len(items), maxMenuCommands)
			}
			descs := map[string]string{}
			for _, raw := range items {
				item, _ := raw.(map[string]any)
				name, _ := item["command"].(string)
				desc, _ := item["description"].(string)
				if n := utf8.RuneCountInString(desc); n < auraagent.MinCommandSummaryRunes || n > auraagent.MaxCommandSummaryRunes {
					t.Errorf("scope %q command %q description rune count = %d, want [3, 256]", scopeType, name, n)
				}
				descs[name] = desc
			}
			byScope[scopeType] = descs
		}
		return byScope
	}

	t.Run("en deployment", func(t *testing.T) {
		rig := buildRig(t, auraagent.DefaultMessageLanguage, nil, nil, "")
		startAndAwaitPoll(t, rig)
		byScope := readDescriptions(t, rig)
		if got := byScope[menuScopeDefault]["help"]; got != "Show available commands" {
			t.Errorf("default help = %q", got)
		}
		if got := byScope[menuScopeDefault]["forgetme"]; got != "Erase your conversations and data with this bot" {
			t.Errorf("default forgetme = %q", got)
		}
		if got := byScope[menuScopeChat]["cron"]; got != "Manage scheduled recurring jobs" {
			t.Errorf("owner cron = %q", got)
		}
		if got := byScope[menuScopeChat]["new"]; got != "Start a new conversation" {
			t.Errorf("owner new = %q", got)
		}
	})

	t.Run("id deployment", func(t *testing.T) {
		rig := buildRig(t, auraagent.MessageLanguageID, nil, nil, "")
		startAndAwaitPoll(t, rig)
		byScope := readDescriptions(t, rig)
		if got := byScope[menuScopeDefault]["help"]; got != "Tampilkan daftar perintah" {
			t.Errorf("default help = %q", got)
		}
		if got := byScope[menuScopeDefault]["forgetme"]; got != "Hapus percakapan dan datamu dengan bot ini" {
			t.Errorf("default forgetme = %q", got)
		}
		if got := byScope[menuScopeChat]["cron"]; got != "Kelola tugas terjadwal berulang" {
			t.Errorf("owner cron = %q", got)
		}
		if got := byScope[menuScopeChat]["status"]; got != "Tampilkan status percakapan saat ini" {
			t.Errorf("owner status = %q", got)
		}
	})

	t.Run("distinct guest and owner persona overrides per scope", func(t *testing.T) {
		overrides := []auraagent.Persona{
			{
				ID:           "guestbot",
				Name:         "GuestBot",
				Description:  "Guest",
				Instructions: "Help guests.",
				Messages: map[string]string{
					auraagent.MessageCommandSummaryHelp: "Bantuan tamu",
				},
			},
			{
				ID:           "ownerbot",
				Name:         "OwnerBot",
				Description:  "Owner",
				Instructions: "Help owner.",
				Messages: map[string]string{
					auraagent.MessageCommandSummaryHelp: "Bantuan pemilik",
					auraagent.MessageCommandSummaryCron: "Jadwal pemilik",
				},
			},
		}
		registry, err := auraagent.Build(overrides, nil, nil, nil, auraagent.MessageLanguageID)
		if err != nil {
			t.Fatalf("agent.Build: %v", err)
		}
		router := scopedMenuRouter{
			registry:     registry,
			ownerUserID:  strconv.FormatInt(ownerUserID, 10),
			ownerPersona: "ownerbot",
			guestPersona: "guestbot",
		}
		rig := buildRig(t, auraagent.MessageLanguageID, overrides, router, "guestbot")
		startAndAwaitPoll(t, rig)
		byScope := readDescriptions(t, rig)
		if got := byScope[menuScopeDefault]["help"]; got != "Bantuan tamu" {
			t.Errorf("default scope help = %q, want Bantuan tamu", got)
		}
		if got := byScope[menuScopeChat]["help"]; got != "Bantuan pemilik" {
			t.Errorf("owner scope help = %q, want Bantuan pemilik", got)
		}
		if got := byScope[menuScopeChat]["cron"]; got != "Jadwal pemilik" {
			t.Errorf("owner scope cron = %q, want Jadwal pemilik", got)
		}
	})
}

func TestFitMenuDescriptionEnforcesTelegramBounds(t *testing.T) {
	t.Run("short summary falls back to def.Summary then Run /wire", func(t *testing.T) {
		if got := fitMenuDescription("ok", "Fallback description", "help"); got != "Fallback description" {
			t.Errorf("got %q, want Fallback description", got)
		}
		if got := fitMenuDescription("ok", "no", "help"); got != "Run /help" {
			t.Errorf("got %q, want Run /help", got)
		}
	})

	t.Run("oversized ASCII and multi-byte UTF-8 truncate safely to 256 runes", func(t *testing.T) {
		for _, input := range []string{
			strings.Repeat("a", 300),
			strings.Repeat("é", 300),
			strings.Repeat("あ", 300),
		} {
			got := fitMenuDescription(input, "fallback", "help")
			if !utf8.ValidString(got) {
				t.Errorf("truncated output is not valid UTF-8")
			}
			if n := utf8.RuneCountInString(got); n != auraagent.MaxCommandSummaryRunes {
				t.Errorf("rune count = %d, want %d", n, auraagent.MaxCommandSummaryRunes)
			}
			if !strings.HasSuffix(got, "…") {
				t.Errorf("truncated output does not end with ellipsis: %q", got)
			}
		}
	})

	t.Run("newlines and control characters are sanitized", func(t *testing.T) {
		got := fitMenuDescription("  Show\ncommands\tnow\x00  ", "fallback", "help")
		if got != "Show commands now" {
			t.Errorf("sanitized = %q, want %q", got, "Show commands now")
		}
	})
}
