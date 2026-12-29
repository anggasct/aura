package slack

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	ChannelNamePrefix = "slack"
	ProviderName      = "slack"

	ModeSocket = "socket"
	ModeHTTP   = "http"

	DefaultInstance      = "owner"
	DefaultWebhookListen = "127.0.0.1:8285"
	DefaultWebhookRoute  = "/webhooks/slack/owner"
	DefaultMaxBodyBytes  = 1048576
	MaxBodyCeiling       = 10485760
	DefaultMaxFileBytes  = 20971520
	MaxFileCeiling       = 20971520

	maxWebhookRouteLen = 256
	minSlackIDLen      = 7
	maxSlackIDLen      = 32
)

type Config struct {
	Enabled                bool       `json:"enabled"`
	Instance               string     `json:"instance"`
	Mode                   string     `json:"mode"`
	TeamID                 string     `json:"team_id,omitempty"`
	BotTokenRef            secret.Ref `json:"bot_token_ref,omitzero"`
	AppTokenRef            secret.Ref `json:"app_token_ref,omitzero"`
	SigningSecretRef       secret.Ref `json:"signing_secret_ref,omitzero"`
	AllowedUserIDs         []string   `json:"allowed_user_ids"`
	AllowedConversationIDs []string   `json:"allowed_conversation_ids"`
	WebhookListenAddress   string     `json:"webhook_listen_address"`
	WebhookRoute           string     `json:"webhook_route"`
	MaxBodyBytes           int64      `json:"max_body_bytes"`
	MaxFileBytes           int64      `json:"max_file_bytes"`
	Persona                string     `json:"persona,omitempty"`
}

func Default() Config {
	return Config{
		Instance:             DefaultInstance,
		Mode:                 ModeSocket,
		WebhookListenAddress: DefaultWebhookListen,
		WebhookRoute:         DefaultWebhookRoute,
		MaxBodyBytes:         DefaultMaxBodyBytes,
		MaxFileBytes:         DefaultMaxFileBytes,
	}
}

func (c *Config) HTTPMode() bool {
	return c != nil && c.Mode == ModeHTTP
}

func (c *Config) SocketMode() bool {
	return c != nil && (c.Mode == "" || c.Mode == ModeSocket)
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if err := configkit.ValidateAccountName("instance", c.Instance); err != nil {
		problems = append(problems, err)
	}
	switch c.Mode {
	case ModeSocket, ModeHTTP:
	default:
		problems = append(problems, configkit.Invalid("mode", fmt.Sprintf("must be %s or %s", ModeSocket, ModeHTTP)))
	}
	if c.Persona == auraagent.GeneralID {
		problems = append(problems, configkit.Invalid("persona", "General cannot answer on a channel"))
	}
	if c.TeamID != "" && !IsSlackTeamID(c.TeamID) {
		problems = append(problems, configkit.Invalid("team_id", "must be a valid Slack workspace or enterprise id"))
	}
	problems = append(problems, slackIDListProblems("allowed_user_ids", c.AllowedUserIDs, IsSlackUserID, "user")...)
	problems = append(problems, slackIDListProblems("allowed_conversation_ids", c.AllowedConversationIDs, IsSlackConversationID, "conversation")...)
	problems = append(problems, validateSecretRefs(c)...)
	if err := configkit.ValidateListenAddress("webhook_listen_address", c.WebhookListenAddress); err != nil {
		problems = append(problems, err)
	}
	if err := validateWebhookRoute(c.WebhookRoute); err != nil {
		problems = append(problems, err)
	}
	if c.MaxBodyBytes < 1 || c.MaxBodyBytes > MaxBodyCeiling {
		problems = append(problems, configkit.Invalid("max_body_bytes", fmt.Sprintf("must be between 1 and %d", MaxBodyCeiling)))
	}
	if c.MaxFileBytes < 1 || c.MaxFileBytes > MaxFileCeiling {
		problems = append(problems, configkit.Invalid("max_file_bytes", fmt.Sprintf("must be between 1 and %d", MaxFileCeiling)))
	}
	if c.Enabled && len(c.AllowedUserIDs) == 0 {
		problems = append(problems, configkit.Invalid("allowed_user_ids", "requires at least one allowed user id when channels.slack is enabled"))
	}
	return errors.Join(problems...)
}

func validateSecretRefs(c *Config) []error {
	var problems []error
	if c.Enabled && c.BotTokenRef.IsZero() {
		problems = append(problems, configkit.Invalid("bot_token_ref", "must not be empty when channels.slack is enabled"))
	}
	if c.Enabled {
		switch c.Mode {
		case ModeSocket:
			if c.AppTokenRef.IsZero() {
				problems = append(problems, configkit.Invalid("app_token_ref", "must not be empty in socket mode"))
			}
		case ModeHTTP:
			if c.SigningSecretRef.IsZero() {
				problems = append(problems, configkit.Invalid("signing_secret_ref", "must not be empty in http mode"))
			}
		}
	}
	if !c.BotTokenRef.IsZero() && !c.AppTokenRef.IsZero() && c.BotTokenRef == c.AppTokenRef {
		problems = append(problems, configkit.Invalid("app_token_ref", "must differ from bot_token_ref"))
	}
	if !c.BotTokenRef.IsZero() && !c.SigningSecretRef.IsZero() && c.BotTokenRef == c.SigningSecretRef {
		problems = append(problems, configkit.Invalid("signing_secret_ref", "must differ from bot_token_ref"))
	}
	if !c.AppTokenRef.IsZero() && !c.SigningSecretRef.IsZero() && c.AppTokenRef == c.SigningSecretRef {
		problems = append(problems, configkit.Invalid("signing_secret_ref", "must differ from app_token_ref"))
	}
	return problems
}

func validateWebhookRoute(route string) error {
	if route == "" || len(route) > maxWebhookRouteLen {
		return configkit.Invalid("webhook_route", fmt.Sprintf("must be between 1 and %d bytes", maxWebhookRouteLen))
	}
	if !strings.HasPrefix(route, "/") {
		return configkit.Invalid("webhook_route", "must start with /")
	}
	if strings.ContainsAny(route, "?#\\") || strings.Contains(route, "..") {
		return configkit.Invalid("webhook_route", "must be a clean path without query, fragment, or traversal")
	}
	if strings.IndexFunc(route, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return configkit.Invalid("webhook_route", "must not contain whitespace or control characters")
	}
	return nil
}

func slackIDListProblems(field string, ids []string, valid func(string) bool, kind string) []error {
	var problems []error
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		switch {
		case id == "":
			problems = append(problems, configkit.Invalid(field, "must not contain empty ids"))
		case !valid(id):
			problems = append(problems, configkit.Invalid(field, fmt.Sprintf("id %q is not a valid Slack %s id", id, kind)))
		case seen[id]:
			problems = append(problems, configkit.Invalid(field, fmt.Sprintf("id %q is configured more than once", id)))
		default:
			seen[id] = true
		}
	}
	return problems
}

func IsSlackTeamID(id string) bool {
	return hasSlackIDFormat(id, 'T', 'E')
}

func IsSlackUserID(id string) bool {
	return hasSlackIDFormat(id, 'U', 'W')
}

func IsSlackConversationID(id string) bool {
	return hasSlackIDFormat(id, 'C', 'D', 'G')
}

func hasSlackIDFormat(id string, prefixes ...byte) bool {
	if len(id) < minSlackIDLen || len(id) > maxSlackIDLen {
		return false
	}
	matchedPrefix := false
	for _, prefix := range prefixes {
		if id[0] == prefix {
			matchedPrefix = true
			break
		}
	}
	if !matchedPrefix {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
