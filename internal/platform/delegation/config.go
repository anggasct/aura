package delegation

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	GroupName = "delegation"

	SigAlgEd25519   = "ed25519"
	SigAlgECDSAP256 = "ecdsa_p256"
	SigAlgMLDSA65   = "ml_dsa_65"

	DefaultTokenTTL      = 15 * time.Minute
	MinTokenTTL          = time.Minute
	DefaultMaxTokenTTL   = time.Hour
	MinMaxTokenTTL       = 5 * time.Minute
	HardMaxTokenTTL      = time.Hour
	DefaultUpstreamTTL   = 5 * time.Minute
	MinUpstreamTTL       = 30 * time.Second
	HardMaxUpstreamTTL   = 5 * time.Minute
	DefaultMaxDepth      = 3
	MinMaxDepth          = 1
	HardMaxDepth         = 3
	DefaultKeyRotation   = 90
	MinKeyRotationDays   = 7
	MaxKeyRotationDays   = 365
	DefaultRFC7009TO     = 5 * time.Second
	MinRFC7009Timeout    = time.Second
	MaxRFC7009Timeout    = 15 * time.Second
	ReceiptVersionV1     = "aura-receipt.v1"
	CapabilityPrefix     = "aura_cap_v1."
	AttenuationMode8693  = "rfc8693"
	AttenuationModeProxy = "proxy_enforced"
)

func validSigAlgs() []string {
	return []string{SigAlgEd25519, SigAlgECDSAP256, SigAlgMLDSA65}
}

type Config struct {
	Enabled              bool               `json:"enabled"`
	DefaultTokenTTL      configkit.Duration `json:"default_token_ttl"`
	MaxTokenTTL          configkit.Duration `json:"max_token_ttl"`
	UpstreamMaxTTL       configkit.Duration `json:"upstream_max_ttl"`
	MaxDepth             int                `json:"max_depth"`
	SigningKeyAlg        string             `json:"signing_key_alg"`
	KeyRotationDays      int                `json:"key_rotation_days"`
	ReceiptRetentionDays int                `json:"receipt_retention_days"`
	RFC7009Timeout       configkit.Duration `json:"rfc7009_timeout"`
}

func Default() Config {
	return Config{
		Enabled:              false,
		DefaultTokenTTL:      configkit.Duration(DefaultTokenTTL),
		MaxTokenTTL:          configkit.Duration(DefaultMaxTokenTTL),
		UpstreamMaxTTL:       configkit.Duration(DefaultUpstreamTTL),
		MaxDepth:             DefaultMaxDepth,
		SigningKeyAlg:        SigAlgEd25519,
		KeyRotationDays:      DefaultKeyRotation,
		ReceiptRetentionDays: 0,
		RFC7009Timeout:       configkit.Duration(DefaultRFC7009TO),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	maxTTL := time.Duration(c.MaxTokenTTL)
	if maxTTL < MinMaxTokenTTL || maxTTL > HardMaxTokenTTL {
		problems = append(problems, configkit.Invalid("max_token_ttl", fmt.Sprintf("must be between %s and %s", MinMaxTokenTTL, HardMaxTokenTTL)))
	}
	defTTL := time.Duration(c.DefaultTokenTTL)
	upperDef := maxTTL
	if upperDef < MinTokenTTL || upperDef > HardMaxTokenTTL {
		upperDef = HardMaxTokenTTL
	}
	if defTTL < MinTokenTTL || defTTL > upperDef {
		problems = append(problems, configkit.Invalid("default_token_ttl", fmt.Sprintf("must be between %s and %s", MinTokenTTL, upperDef)))
	}
	upTTL := time.Duration(c.UpstreamMaxTTL)
	if upTTL < MinUpstreamTTL || upTTL > HardMaxUpstreamTTL {
		problems = append(problems, configkit.Invalid("upstream_max_ttl", fmt.Sprintf("must be between %s and %s", MinUpstreamTTL, HardMaxUpstreamTTL)))
	}
	if c.MaxDepth < MinMaxDepth || c.MaxDepth > HardMaxDepth {
		problems = append(problems, configkit.Invalid("max_depth", fmt.Sprintf("must be between %d and %d", MinMaxDepth, HardMaxDepth)))
	}
	if !slices.Contains(validSigAlgs(), c.SigningKeyAlg) {
		problems = append(problems, configkit.Invalid("signing_key_alg", "must be one of ed25519, ecdsa_p256, ml_dsa_65"))
	}
	if c.KeyRotationDays < MinKeyRotationDays || c.KeyRotationDays > MaxKeyRotationDays {
		problems = append(problems, configkit.Invalid("key_rotation_days", fmt.Sprintf("must be between %d and %d", MinKeyRotationDays, MaxKeyRotationDays)))
	}
	if c.ReceiptRetentionDays < 0 {
		problems = append(problems, configkit.Invalid("receipt_retention_days", "must be zero or positive"))
	}
	revTO := time.Duration(c.RFC7009Timeout)
	if revTO < MinRFC7009Timeout || revTO > MaxRFC7009Timeout {
		problems = append(problems, configkit.Invalid("rfc7009_timeout", fmt.Sprintf("must be between %s and %s", MinRFC7009Timeout, MaxRFC7009Timeout)))
	}
	return errors.Join(problems...)
}
