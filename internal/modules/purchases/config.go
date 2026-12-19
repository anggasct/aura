package purchases

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	IssuerProviderStripeIssuing = "stripe_issuing"
	IssuerProviderPrivacy       = "privacy"
	IssuerProviderLithic        = "lithic"

	minCardTTL             = 5 * time.Minute
	maxCardTTL             = 30 * time.Minute
	minReconcileGrace      = time.Minute
	maxReconcileGrace      = 30 * time.Minute
	minIssuerTimeout       = 5 * time.Second
	maxIssuerTimeout       = 60 * time.Second
	minOrderTTL            = 5 * time.Minute
	maxOrderTTL            = 2 * time.Hour
	minVerificationTimeout = time.Minute
	maxVerificationTimeout = 15 * time.Minute
	minSweepInterval       = 30 * time.Second
	maxSweepInterval       = 15 * time.Minute
)

var validIssuerProviders = []string{
	IssuerProviderStripeIssuing,
	IssuerProviderPrivacy,
	IssuerProviderLithic,
}

type IssuerConfig struct {
	Provider       string             `json:"provider"`
	APIKeyRef      secret.Ref         `json:"api_key_ref"`
	BaseURL        string             `json:"base_url"`
	CardTTL        configkit.Duration `json:"card_ttl"`
	ReconcileGrace configkit.Duration `json:"reconcile_grace"`
	Timeout        configkit.Duration `json:"timeout"`
}

type Config struct {
	Enabled                     bool               `json:"enabled"`
	RequireBiometricAppApproval bool               `json:"require_biometric_app_approval"`
	Issuer                      IssuerConfig       `json:"issuer"`
	OrderTTL                    configkit.Duration `json:"order_ttl"`
	VerificationTimeout         configkit.Duration `json:"verification_timeout"`
	AllowedPSPHosts             []string           `json:"allowed_psp_hosts"`
	SweepInterval               configkit.Duration `json:"sweep_interval"`
}

func Default() Config {
	return Config{
		Enabled:                     false,
		RequireBiometricAppApproval: true,
		Issuer: IssuerConfig{
			Provider:       "",
			BaseURL:        "",
			CardTTL:        configkit.Duration(15 * time.Minute),
			ReconcileGrace: configkit.Duration(5 * time.Minute),
			Timeout:        configkit.Duration(15 * time.Second),
		},
		OrderTTL:            configkit.Duration(30 * time.Minute),
		VerificationTimeout: configkit.Duration(5 * time.Minute),
		AllowedPSPHosts: []string{
			"js.stripe.com",
			"checkout.stripe.com",
			"hooks.stripe.com",
		},
		SweepInterval: configkit.Duration(2 * time.Minute),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("purchases", "must not be nil")
	}
	var errs []error
	if d := time.Duration(c.Issuer.CardTTL); d < minCardTTL || d > maxCardTTL {
		errs = append(errs, configkit.Invalid("issuer.card_ttl", "must be between 5m and 30m"))
	}
	if d := time.Duration(c.Issuer.ReconcileGrace); d < minReconcileGrace || d > maxReconcileGrace {
		errs = append(errs, configkit.Invalid("issuer.reconcile_grace", "must be between 1m and 30m"))
	}
	if d := time.Duration(c.Issuer.Timeout); d < minIssuerTimeout || d > maxIssuerTimeout {
		errs = append(errs, configkit.Invalid("issuer.timeout", "must be between 5s and 60s"))
	}
	if d := time.Duration(c.OrderTTL); d < minOrderTTL || d > maxOrderTTL {
		errs = append(errs, configkit.Invalid("order_ttl", "must be between 5m and 2h"))
	}
	if d := time.Duration(c.VerificationTimeout); d < minVerificationTimeout || d > maxVerificationTimeout {
		errs = append(errs, configkit.Invalid("verification_timeout", "must be between 1m and 15m"))
	}
	if d := time.Duration(c.SweepInterval); d < minSweepInterval || d > maxSweepInterval {
		errs = append(errs, configkit.Invalid("sweep_interval", "must be between 30s and 15m"))
	}
	for _, host := range c.AllowedPSPHosts {
		trimmed := strings.TrimSpace(host)
		if trimmed == "" || strings.ContainsAny(trimmed, " /:@\\") {
			errs = append(errs, configkit.Invalid("allowed_psp_hosts", "must contain valid bare hostnames"))
			break
		}
	}
	provider := strings.TrimSpace(c.Issuer.Provider)
	if provider != "" && !slices.Contains(validIssuerProviders, provider) {
		errs = append(errs, configkit.Invalid("issuer.provider", "must be one of stripe_issuing, privacy, lithic"))
	}
	if baseURL := strings.TrimSpace(c.Issuer.BaseURL); baseURL != "" {
		if err := egress.ValidateBaseURL(baseURL); err != nil {
			errs = append(errs, configkit.Invalid("issuer.base_url", "must be a valid HTTPS base URL"))
		}
	}
	if c.Enabled {
		if provider == "" {
			errs = append(errs, configkit.Invalid("issuer.provider", "is required when purchases is enabled"))
		}
		if c.Issuer.APIKeyRef.IsZero() {
			errs = append(errs, configkit.Invalid("issuer.api_key_ref", "is required when purchases is enabled"))
		}
	}
	return errors.Join(errs...)
}
