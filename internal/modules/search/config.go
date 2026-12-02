package search

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	ProviderDuckDuckGo = "duckduckgo"
	ProviderBrave      = "brave"
	ProviderTavily     = "tavily"
	ProviderSearXNG    = "searxng"

	endpointField             = "endpoint"
	allowPrivateEndpointField = "allow_private_endpoint"

	MaxProviders               = 4
	DefaultProviderTimeout     = 10 * time.Second
	MinProviderTimeout         = 1 * time.Second
	MaxProviderTimeout         = 30 * time.Second
	DefaultCircuitFailures     = 3
	DefaultCircuitOpenDuration = 30 * time.Second
	DefaultCircuitMaxOpen      = 5 * time.Minute
	MinCircuitFailures         = 1
	MaxCircuitFailures         = 20
	MinCircuitOpenDuration     = 5 * time.Second
	MaxCircuitOpenDuration     = 15 * time.Minute
	MaxCircuitMaxOpenDuration  = time.Hour
)

var (
	defaultBraveCredentialRef  = mustRef(fmt.Sprintf("env://%s_%s_%s_%s", "AURA", "BRAVE", "API", "KEY"))
	defaultTavilyCredentialRef = mustRef(fmt.Sprintf("env://%s_%s_%s_%s", "AURA", "TAVILY", "API", "KEY"))

	_ configkit.Defaulter = (*CircuitConfig)(nil)
)

type ProviderConfig struct {
	Provider             string             `json:"provider"`
	Endpoint             string             `json:"endpoint,omitempty"`
	CredentialRef        secret.Ref         `json:"credential_ref,omitzero"`
	Timeout              configkit.Duration `json:"timeout,omitempty"`
	AllowPrivateEndpoint bool               `json:"allow_private_endpoint,omitempty"`
}

type CircuitConfig struct {
	FailureThreshold int                `json:"failure_threshold"`
	OpenDuration     configkit.Duration `json:"open_duration"`
	MaxOpenDuration  configkit.Duration `json:"max_open_duration"`
}

type Config struct {
	Provider             string             `json:"provider"`
	CredentialRef        secret.Ref         `json:"credential_ref,omitzero"`
	Endpoint             string             `json:"endpoint,omitempty"`
	Timeout              configkit.Duration `json:"timeout,omitempty"`
	AllowPrivateEndpoint bool               `json:"allow_private_endpoint,omitempty"`
	Providers            []ProviderConfig   `json:"providers,omitempty"`
	Circuit              *CircuitConfig     `json:"circuit,omitempty"`
	MaxResults           int                `json:"max_results"`

	WebOnlyQueriesPerRun  int `json:"web_only_queries_per_run"`
	TaintedQueriesPerTurn int `json:"tainted_queries_per_turn"`
}

const (
	MaxQueryBytes            = 256
	MaxWebOnlyQueriesPerRun  = 20
	MaxTaintedQueriesPerTurn = 20
)

func Default() Config {
	return Config{
		Provider:   ProviderDuckDuckGo,
		MaxResults: 5,

		WebOnlyQueriesPerRun:  5,
		TaintedQueriesPerTurn: 5,
	}
}

func DefaultCircuitConfig() CircuitConfig {
	return CircuitConfig{
		FailureThreshold: DefaultCircuitFailures,
		OpenDuration:     configkit.Duration(DefaultCircuitOpenDuration),
		MaxOpenDuration:  configkit.Duration(DefaultCircuitMaxOpen),
	}
}

func (CircuitConfig) Default() any {
	return DefaultCircuitConfig()
}

func (c CircuitConfig) Validate() error {
	var problems []error
	if c.FailureThreshold < MinCircuitFailures || c.FailureThreshold > MaxCircuitFailures {
		problems = append(problems, configkit.Invalid("failure_threshold", fmt.Sprintf("must be between %d and %d", MinCircuitFailures, MaxCircuitFailures)))
	}
	openDur := time.Duration(c.OpenDuration)
	if openDur < MinCircuitOpenDuration || openDur > MaxCircuitOpenDuration {
		problems = append(problems, configkit.Invalid("open_duration", fmt.Sprintf("must be between %s and %s", MinCircuitOpenDuration, MaxCircuitOpenDuration)))
	}
	maxOpen := time.Duration(c.MaxOpenDuration)
	if maxOpen < openDur || maxOpen > MaxCircuitMaxOpenDuration {
		problems = append(problems, configkit.Invalid("max_open_duration", fmt.Sprintf("must be between open_duration and %s", MaxCircuitMaxOpenDuration)))
	}
	return errors.Join(problems...)
}

func Providers() []string {
	return []string{ProviderDuckDuckGo, ProviderBrave, ProviderTavily, ProviderSearXNG}
}

func DefaultCredentialRef(provider string) secret.Ref {
	switch provider {
	case ProviderBrave:
		return defaultBraveCredentialRef
	case ProviderTavily:
		return defaultTavilyCredentialRef
	}
	return secret.Ref{}
}

func (c *Config) EffectiveProviders() []ProviderConfig {
	if c == nil {
		return nil
	}
	if len(c.Providers) > 0 {
		return slices.Clone(c.Providers)
	}
	return []ProviderConfig{{
		Provider:             c.Provider,
		Endpoint:             c.Endpoint,
		CredentialRef:        c.CredentialRef,
		Timeout:              c.Timeout,
		AllowPrivateEndpoint: c.AllowPrivateEndpoint,
	}}
}

func (p *ProviderConfig) SearchEndpoint() (egress.ServiceEndpoint, error) {
	if p == nil {
		return egress.ServiceEndpoint{}, configkit.Invalid("", "is not configured")
	}
	return parseSearchEndpoint(p.Endpoint, p.AllowPrivateEndpoint)
}

func (c *Config) SearchEndpoint() (egress.ServiceEndpoint, error) {
	if c == nil {
		return egress.ServiceEndpoint{}, configkit.Invalid("", "is not configured")
	}
	return parseSearchEndpoint(c.Endpoint, c.AllowPrivateEndpoint)
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if len(c.Providers) > 0 {
		problems = append(problems, validateProviderChain(c)...)
	} else {
		entry := ProviderConfig{
			Provider:             c.Provider,
			Endpoint:             c.Endpoint,
			CredentialRef:        c.CredentialRef,
			Timeout:              c.Timeout,
			AllowPrivateEndpoint: c.AllowPrivateEndpoint,
		}
		problems = append(problems, validateProviderEntry(&entry)...)
	}
	if c.Circuit != nil {
		if err := configkit.Under("circuit", c.Circuit.Validate()); err != nil {
			problems = append(problems, err)
		}
	}
	if c.MaxResults < 1 || c.MaxResults > 20 {
		problems = append(problems, configkit.Invalid("max_results", "must be between 1 and 20"))
	}
	if c.WebOnlyQueriesPerRun < 0 || c.WebOnlyQueriesPerRun > MaxWebOnlyQueriesPerRun {
		problems = append(problems, configkit.Invalid("web_only_queries_per_run", "must be between 0 and 20"))
	}
	if c.TaintedQueriesPerTurn < 0 || c.TaintedQueriesPerTurn > MaxTaintedQueriesPerTurn {
		problems = append(problems, configkit.Invalid("tainted_queries_per_turn", "must be between 0 and 20"))
	}
	return errors.Join(problems...)
}

func validateProviderChain(c *Config) []error {
	var problems []error
	if len(c.Providers) > MaxProviders {
		problems = append(problems, configkit.Invalid("providers", fmt.Sprintf("must contain at most %d providers", MaxProviders)))
	}
	if c.Provider != "" && c.Provider != ProviderDuckDuckGo {
		problems = append(problems, configkit.Invalid("provider", "cannot be combined with providers; list all providers in providers[]"))
	}
	if c.Endpoint != "" {
		problems = append(problems, configkit.Invalid(endpointField, "cannot be combined with providers; configure endpoint per entry in providers[]"))
	}
	if !c.CredentialRef.IsZero() {
		problems = append(problems, configkit.Invalid("credential_ref", "cannot be combined with providers; configure credential_ref per entry in providers[]"))
	}
	if c.AllowPrivateEndpoint {
		problems = append(problems, configkit.Invalid(allowPrivateEndpointField, "cannot be combined with providers; configure allow_private_endpoint per entry in providers[]"))
	}
	if c.Timeout != 0 {
		problems = append(problems, configkit.Invalid("timeout", "cannot be combined with providers; configure timeout per entry in providers[]"))
	}

	type providerKey struct {
		provider string
		endpoint string
	}
	seen := make(map[providerKey]struct{}, len(c.Providers))
	for i := range c.Providers {
		entry := &c.Providers[i]
		path := fmt.Sprintf("providers[%d]", i)
		entryProblems := validateProviderEntry(entry)
		for _, err := range entryProblems {
			problems = append(problems, configkit.Under(path, err))
		}
		if len(entryProblems) > 0 {
			continue
		}
		normEndpoint := ""
		if entry.Provider == ProviderSearXNG {
			if ep, err := parseSearchEndpoint(entry.Endpoint, entry.AllowPrivateEndpoint); err == nil {
				normEndpoint = ep.URL()
			}
		}
		key := providerKey{provider: entry.Provider, endpoint: normEndpoint}
		if _, dup := seen[key]; dup {
			problems = append(problems, configkit.Invalid(path, "duplicate provider entry"))
			continue
		}
		seen[key] = struct{}{}
	}
	return problems
}

func validateProviderEntry(entry *ProviderConfig) []error {
	var problems []error
	switch entry.Provider {
	case ProviderDuckDuckGo:
		if !entry.CredentialRef.IsZero() {
			problems = append(problems, configkit.Invalid("credential_ref", "must be empty for provider duckduckgo"))
		}
		problems = append(problems, rejectEntryEndpoint(entry)...)
		problems = append(problems, rejectEntryPrivateEndpoint(entry)...)
	case ProviderBrave, ProviderTavily:
		problems = append(problems, validateEntryCredentialRef(entry.Provider, entry.CredentialRef, true)...)
		problems = append(problems, rejectEntryEndpoint(entry)...)
		problems = append(problems, rejectEntryPrivateEndpoint(entry)...)
	case ProviderSearXNG:
		problems = append(problems, validateEntryCredentialRef(entry.Provider, entry.CredentialRef, false)...)
		if _, err := parseSearchEndpoint(entry.Endpoint, entry.AllowPrivateEndpoint); err != nil {
			problems = append(problems, err)
		}
	default:
		problems = append(problems, configkit.Invalid("provider", "must be one of "+strings.Join(Providers(), ", ")))
	}
	if entry.Timeout != 0 {
		dur := time.Duration(entry.Timeout)
		if dur < MinProviderTimeout || dur > MaxProviderTimeout {
			problems = append(problems, configkit.Invalid("timeout", fmt.Sprintf("must be between %s and %s", MinProviderTimeout, MaxProviderTimeout)))
		}
	}
	return problems
}

func (c *Config) ConfiguredSecrets() []string {
	if c == nil {
		return nil
	}
	var secrets []string
	for _, entry := range c.EffectiveProviders() {
		if entry.CredentialRef.IsZero() {
			continue
		}
		value, err := entry.CredentialRef.Reference().Resolve()
		if err != nil || strings.TrimSpace(value) == "" {
			continue
		}
		if !slices.Contains(secrets, value) {
			secrets = append(secrets, value)
		}
	}
	return secrets
}

func parseSearchEndpoint(raw string, allowPrivate bool) (egress.ServiceEndpoint, error) {
	var (
		endpoint egress.ServiceEndpoint
		err      error
	)
	if allowPrivate {
		endpoint, err = egress.ParsePrivateServiceEndpoint(raw)
	} else {
		endpoint, err = egress.ParseServiceEndpoint(raw)
	}
	if err != nil {
		return egress.ServiceEndpoint{}, configkit.Invalid(endpointField, err.Error())
	}
	if endpoint.Path == "" {
		return egress.ServiceEndpoint{}, configkit.Invalid(endpointField, "must carry a non-empty path")
	}
	if endpoint.Loopback && endpoint.Scheme != "http" {
		return egress.ServiceEndpoint{}, configkit.Invalid(endpointField, "must use http for a loopback host")
	}
	return endpoint, nil
}

func rejectEntryEndpoint(entry *ProviderConfig) []error {
	if entry.Endpoint == "" {
		return nil
	}
	return []error{configkit.Invalid(endpointField, "is only supported for provider searxng, not "+entry.Provider)}
}

func rejectEntryPrivateEndpoint(entry *ProviderConfig) []error {
	if !entry.AllowPrivateEndpoint {
		return nil
	}
	return []error{configkit.Invalid(allowPrivateEndpointField, "is only supported for provider searxng, not "+entry.Provider)}
}

func validateEntryCredentialRef(provider string, ref secret.Ref, required bool) []error {
	if ref.IsZero() {
		if required {
			return []error{configkit.Invalid("credential_ref", "must use env:// or file:// with a name for provider "+provider)}
		}
		return nil
	}
	var problems []error
	for _, other := range Providers() {
		if other != provider && ref == DefaultCredentialRef(other) {
			problems = append(problems, configkit.Invalid("credential_ref", fmt.Sprintf("is the default reference of provider %s and cannot be used with provider %s", other, provider)))
		}
	}
	return problems
}

func mustRef(text string) secret.Ref {
	ref, err := secret.ParseRef(text)
	if err != nil {
		panic(err)
	}
	return ref
}
