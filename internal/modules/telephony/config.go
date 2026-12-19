package telephony

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
)

const (
	DefaultAppCallRingTimeout = 25 * time.Second
	DefaultMinOwnerCallGap    = 5 * time.Minute
	DefaultMaxCallDuration    = 10 * time.Minute
	DefaultMaxCallUSD         = 2.00
	DefaultMonthlyBudgetUSD   = 20.00
	DefaultMicrosPerSecond    = int64(250)
	MaxApprovalPreviewRunes   = 4096
)

type Config struct {
	Enabled              bool               `json:"enabled"`
	AppCallRingTimeout   configkit.Duration `json:"app_call_ring_timeout"`
	MinOwnerCallGap      configkit.Duration `json:"min_owner_call_gap"`
	PublicWebhookBaseURL string             `json:"public_webhook_base_url"`
	BlockedPrefixes      []string           `json:"blocked_prefixes"`
	BlockedNumbers       []string           `json:"blocked_numbers"`
	MaxCallDuration      configkit.Duration `json:"max_call_duration"`
	MaxCallUSD           float64            `json:"max_call_usd"`
	MonthlyBudgetUSD     float64            `json:"monthly_budget_usd"`
	Provider             ProviderConfig     `json:"provider"`
}

type ProviderConfig struct {
	Kind                    string     `json:"kind"`
	AccountIDRef            secret.Ref `json:"account_id_ref"`
	AuthTokenRef            secret.Ref `json:"auth_token_ref"`
	CallerIDE164            string     `json:"caller_id_e164"`
	WebhookSigningSecretRef secret.Ref `json:"webhook_signing_secret_ref"`
}

func Default() Config {
	return Config{
		Enabled:            false,
		AppCallRingTimeout: configkit.Duration(DefaultAppCallRingTimeout),
		MinOwnerCallGap:    configkit.Duration(DefaultMinOwnerCallGap),
		MaxCallDuration:    configkit.Duration(DefaultMaxCallDuration),
		MaxCallUSD:         DefaultMaxCallUSD,
		MonthlyBudgetUSD:   DefaultMonthlyBudgetUSD,
		BlockedPrefixes:    []string{},
		BlockedNumbers:     []string{},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var errs []error
	ringTimeout := time.Duration(c.AppCallRingTimeout)
	if ringTimeout < 10*time.Second || ringTimeout > 60*time.Second {
		errs = append(errs, configkit.Field("app_call_ring_timeout", errors.New("must be between 10s and 60s")))
	}
	if time.Duration(c.MinOwnerCallGap) < 0 {
		errs = append(errs, configkit.Field("min_owner_call_gap", errors.New("must not be negative")))
	}
	maxDur := time.Duration(c.MaxCallDuration)
	if maxDur < 30*time.Second || maxDur > time.Hour {
		errs = append(errs, configkit.Field("max_call_duration", errors.New("must be between 30s and 1h")))
	}
	if c.MaxCallUSD <= 0 {
		errs = append(errs, configkit.Field("max_call_usd", errors.New("must be positive")))
	}
	if c.MonthlyBudgetUSD <= 0 {
		errs = append(errs, configkit.Field("monthly_budget_usd", errors.New("must be positive")))
	}
	if base := strings.TrimSpace(c.PublicWebhookBaseURL); base != "" {
		u, err := url.Parse(base)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
			errs = append(errs, configkit.Field("public_webhook_base_url", errors.New("must be a valid https:// URL")))
		} else if err := egress.ValidateBaseURL(base); err != nil {
			errs = append(errs, configkit.Field("public_webhook_base_url", err))
		}
	}
	if _, err := platformtelephony.NewNumberGuard(c.BlockedPrefixes, nil); err != nil {
		errs = append(errs, configkit.Field("blocked_prefixes", err))
	}
	if _, err := platformtelephony.NewNumberGuard(nil, c.BlockedNumbers); err != nil {
		errs = append(errs, configkit.Field("blocked_numbers", err))
	}
	errs = append(errs, configkit.Under("provider", c.Provider.Validate()))
	return errors.Join(errs...)
}

func (p *ProviderConfig) Validate() error {
	var errs []error
	kind := strings.TrimSpace(p.Kind)
	switch kind {
	case "", "twilio", "telnyx", "sip_ws":
	default:
		errs = append(errs, configkit.Field("kind", errors.New("must be empty or one of twilio, telnyx, sip_ws")))
	}
	if callerID := strings.TrimSpace(p.CallerIDE164); callerID != "" {
		if err := platformtelephony.ValidateE164(callerID); err != nil {
			errs = append(errs, configkit.Field("caller_id_e164", err))
		}
	}
	return errors.Join(errs...)
}
