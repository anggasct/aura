package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	broadcastpkg "github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/platform/configkit"
)

func writeBroadcastConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestLoad_BroadcastDefaults(t *testing.T) {
	path := writeBroadcastConfig(t, "version: 1\n")
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	broadcast := res.Config.Broadcast
	if broadcast.Timezone != "UTC" {
		t.Errorf("timezone = %q, want UTC", broadcast.Timezone)
	}
	if !broadcast.QuietHours.Enabled || broadcast.QuietHours.Start != "23:00" || broadcast.QuietHours.End != "07:00" {
		t.Errorf("quiet_hours = %+v", broadcast.QuietHours)
	}
	if broadcast.MaxDigestItems != 20 || broadcast.MaxDigestBytes != 12000 {
		t.Errorf("digest bounds = %d/%d", broadcast.MaxDigestItems, broadcast.MaxDigestBytes)
	}
	if broadcast.MaxAttempts != 3 {
		t.Errorf("max_attempts = %d, want 3", broadcast.MaxAttempts)
	}
	if broadcast.MaxDeliveryAge != configkit.Duration(24*time.Hour) {
		t.Errorf("max_delivery_age = %v", broadcast.MaxDeliveryAge)
	}
	if broadcast.MinDispatchGap != configkit.Duration(5*time.Second) {
		t.Errorf("min_dispatch_gap = %v", broadcast.MinDispatchGap)
	}
	if len(broadcast.Destinations) != 0 || len(broadcast.Fallback) != 0 {
		t.Errorf("routes default = %+v/%+v, want deny-all empty", broadcast.Destinations, broadcast.Fallback)
	}
	if broadcast.AgentNoticesPerHour != 10 || broadcast.AgentNoticesPerSessionHour != 3 {
		t.Errorf("agent notice limits = %d/%d, want 10/3", broadcast.AgentNoticesPerHour, broadcast.AgentNoticesPerSessionHour)
	}
}

func TestLoad_BroadcastValidRoutes(t *testing.T) {
	path := writeBroadcastConfig(t, `version: 1
channels:
  discord:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://DISCORD_BOT_TOKEN
        allowed_user_ids: ["123456789012345678"]
  telegram:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://TELEGRAM_BOT_TOKEN
        allowed_user_ids: ["1065778107"]
broadcast:
  timezone: America/New_York
  destinations:
    default: discord:123456789012345678
    me: telegram:owner
    group: telegram:-1001234567890
  fallback:
    default: telegram:owner
    empty: ""
`)
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	broadcast := res.Config.Broadcast
	if broadcast.Timezone != "America/New_York" {
		t.Errorf("timezone = %q", broadcast.Timezone)
	}
	if broadcast.Destinations["default"] != "discord:123456789012345678" || broadcast.Destinations["me"] != "telegram:owner" {
		t.Errorf("destinations = %+v", broadcast.Destinations)
	}
}

func TestLoad_BroadcastRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"bad timezone", "  timezone: Mars/Olympus\n"},
		{"bad quiet start", "  quiet_hours: {enabled: true, start: \"25:00\", end: \"07:00\"}\n"},
		{"bad quiet end", "  quiet_hours: {enabled: true, start: \"23:00\", end: \"7am\"}\n"},
		{"zero digest items", "  max_digest_items: 0\n"},
		{"zero attempts", "  max_attempts: 0\n"},
		{"negative dispatch gap", "  min_dispatch_gap: -5s\n"},
		{"bad alias", "  destinations: {\"BAD ALIAS\": discord}\n"},
		{"credential route", "  destinations: {default: \"https://evil.example/hook\"}\n"},
		{"empty source", "  destinations: {default: \":owner\"}\n"},
		{"slash instance", "  destinations: {default: \"discord:foo/bar\"}\n"},
		{"space instance", "  destinations: {default: \"discord:has space\"}\n"},
		{"long instance", "  destinations: {default: \"discord:" + strings.Repeat("a", 200) + "\"}\n"},
		{"bad fallback", "  fallback: {default: \"a:b:c\"}\n"},
		{"zero agent notices per hour", "  agent_notices_per_hour: 0\n"},
		{"agent notices per hour over 60", "  agent_notices_per_hour: 61\n"},
		{"zero agent notices per session hour", "  agent_notices_per_session_hour: 0\n"},
		{"agent notices per session hour over 60", "  agent_notices_per_session_hour: 61\n"},
		{"session limit above global limit", "  agent_notices_per_hour: 4\n  agent_notices_per_session_hour: 5\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeBroadcastConfig(t, "version: 1\nbroadcast:\n"+tc.body)
			if _, err := Load(path); err == nil {
				t.Errorf("invalid broadcast accepted:\n%s", tc.body)
			}
		})
	}
}

func TestLoad_BroadcastOwnerDestination(t *testing.T) {
	const enabledTelegram = `channels:
  telegram:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://TELEGRAM_BOT_TOKEN
        allowed_user_ids: ["1065778107"]
`
	t.Run("a key of the destinations is accepted", func(t *testing.T) {
		path := writeBroadcastConfig(t, "version: 1\n"+enabledTelegram+"broadcast:\n  owner_destination: me\n  destinations:\n    me: telegram:owner\n")
		res, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if alias, route := res.Config.Broadcast.OwnerRoute(); alias != "me" || route != "telegram:owner" {
			t.Fatalf("OwnerRoute() = (%q, %q), want (me, telegram:owner)", alias, route)
		}
	})
	t.Run("the default is empty", func(t *testing.T) {
		res, err := Load(writeBroadcastConfig(t, "version: 1\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if alias, route := res.Config.Broadcast.OwnerRoute(); alias != "" || route != "" {
			t.Fatalf("OwnerRoute() = (%q, %q), want empty", alias, route)
		}
	})
	t.Run("a key that names no destination is refused with its path and without its value", func(t *testing.T) {
		path := writeBroadcastConfig(t, "version: 1\n"+enabledTelegram+"broadcast:\n  owner_destination: stranger\n  destinations:\n    me: telegram:owner\n")
		_, err := Load(path)
		if err == nil {
			t.Fatal("an owner destination outside the destinations was accepted")
		}
		if !strings.Contains(err.Error(), "broadcast.owner_destination") || strings.Contains(err.Error(), "stranger") {
			t.Fatalf("err = %q, want the field path and no value", err)
		}
	})
}

func TestLoad_BroadcastRejectsBadShapes(t *testing.T) {
	path := writeBroadcastConfig(t, "version: 1\nbroadcast:\n  max_attempts: three\n")
	if _, err := Load(path); err == nil {
		t.Error("non-integer max_attempts accepted")
	}
	path = writeBroadcastConfig(t, "version: 1\nbroadcast:\n  quiet_hours: yes\n")
	if _, err := Load(path); err == nil {
		t.Error("non-mapping quiet_hours accepted")
	}
	path = writeBroadcastConfig(t, "version: 1\nbroadcast:\n  destinations: [discord]\n")
	if _, err := Load(path); err == nil {
		t.Error("non-mapping destinations accepted")
	}
	path = writeBroadcastConfig(t, "version: 1\nbroadcast:\n  bogus_key: 1\n")
	if _, err := Load(path); err == nil {
		t.Error("unknown broadcast key accepted")
	}
}

func TestLoad_BroadcastRouteParity(t *testing.T) {
	syntactic := []struct {
		route string
		want  bool
	}{
		{"discord:owner", true},
		{"discord", true},
		{"discord2:owner", true},
		{"discord:foo/bar", false},
		{"discord:has space", false},
		{"discord:" + strings.Repeat("a", 200), false},
	}
	for _, tc := range syntactic {
		_, _, err := broadcastpkg.ParseRoute(tc.route)
		if got := err == nil; got != tc.want {
			t.Errorf("ParseRoute(%q) = %v, want accept=%v", tc.route, got, tc.want)
		}
		if got := broadcastpkg.ValidRoute(tc.route); got != tc.want {
			t.Errorf("ValidRoute(%q) = %v, want %v", tc.route, got, tc.want)
		}
	}

	const enabledChannels = `channels:
  discord:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://DISCORD_BOT_TOKEN
        allowed_user_ids: ["123456789012345678"]
  telegram:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://TELEGRAM_BOT_TOKEN
        allowed_user_ids: ["1065778107"]
`
	crossSection := []struct {
		route string
		want  bool
	}{
		{"discord:123456789012345678", true},
		{"telegram:owner", true},
		{"telegram:1065778107", true},
		{"telegram:-1001234567890", true},
		{"discord:owner", false},
		{"discord", false},
		{"discord2:owner", false},
		{"slack:ops", false},
		{"telegram", false},
		{"telegram:unknown", false},
	}
	for _, tc := range crossSection {
		path := writeBroadcastConfig(t, "version: 1\n"+enabledChannels+"broadcast:\n  destinations: {default: \""+tc.route+"\"}\n")
		_, err := Load(path)
		if got := err == nil; got != tc.want {
			t.Errorf("Load(%q) accepted = %v (err=%v), want %v", tc.route, got, err, tc.want)
		}
	}
}

func TestLoad_BroadcastRejectsUnroutableChannels(t *testing.T) {
	cases := []struct {
		name      string
		yaml      string
		wantField string
	}{
		{
			name: "disabled telegram channel",
			yaml: `version: 1
broadcast:
  destinations:
    me: telegram:owner
`,
			wantField: "broadcast.destinations[me]",
		},
		{
			name: "disabled discord channel",
			yaml: `version: 1
broadcast:
  destinations:
    ops: discord:123456789012345678
`,
			wantField: "broadcast.destinations[ops]",
		},
		{
			name: "unsupported channel in fallback",
			yaml: `version: 1
channels:
  telegram:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://TELEGRAM_BOT_TOKEN
        allowed_user_ids: ["1065778107"]
broadcast:
  destinations:
    me: telegram:owner
  fallback:
    me: slack:ops
`,
			wantField: "broadcast.fallback[me]",
		},
		{
			name: "telegram alias with accept_private_chats disabled",
			yaml: `version: 1
channels:
  telegram:
    enabled: true
    accounts:
      - name: owner
        bot_token_ref: env://TELEGRAM_BOT_TOKEN
        accept_private_chats: false
        allowed_user_ids: ["1065778107"]
broadcast:
  destinations:
    me: telegram:owner
`,
			wantField: "broadcast.destinations[me]",
		},
		{
			name: "multi-account telegram unallowlisted chat id",
			yaml: `version: 1
channels:
  telegram:
    enabled: true
    accounts:
      - name: first
        bot_token_ref: env://TELEGRAM_BOT_TOKEN_1
        allowed_user_ids: ["1001"]
      - name: second
        bot_token_ref: env://TELEGRAM_BOT_TOKEN_2
        allowed_user_ids: ["2002"]
broadcast:
  destinations:
    me: telegram:3003
`,
			wantField: "broadcast.destinations[me]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeBroadcastConfig(t, tc.yaml))
			if err == nil {
				t.Fatalf("Load() succeeded, want error citing %s", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Errorf("err = %q, want field %q", err.Error(), tc.wantField)
			}
			if strings.Contains(err.Error(), "TELEGRAM_BOT_TOKEN") {
				t.Errorf("err leaked token reference: %q", err.Error())
			}
		})
	}
}

func TestLoad_BroadcastAppChannelRoutes(t *testing.T) {
	const enabledApp = `channels:
  app:
    enabled: true
    public_base_url: http://127.0.0.1:8285
`
	t.Run("accepts app and app:owner when channels.app.enabled is true", func(t *testing.T) {
		path := writeBroadcastConfig(t, "version: 1\n"+enabledApp+`broadcast:
  owner_destination: default
  destinations:
    default: app
    mobile: app:owner
  fallback:
    default: app:owner
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if res.Config.Broadcast.Destinations["default"] != "app" || res.Config.Broadcast.Destinations["mobile"] != "app:owner" {
			t.Fatalf("destinations = %+v", res.Config.Broadcast.Destinations)
		}
	})

	t.Run("rejects app destination when channels.app.enabled is false", func(t *testing.T) {
		path := writeBroadcastConfig(t, `version: 1
broadcast:
  destinations:
    default: app
`)
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "broadcast.destinations[default]") {
			t.Fatalf("Load() err = %v, want broadcast.destinations[default] failure", err)
		}
	})

	t.Run("rejects unsupported app route instance", func(t *testing.T) {
		path := writeBroadcastConfig(t, "version: 1\n"+enabledApp+`broadcast:
  destinations:
    default: app:stranger
`)
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "broadcast.destinations[default]") {
			t.Fatalf("Load() err = %v, want broadcast.destinations[default] failure", err)
		}
	})
}
