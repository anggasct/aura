package mcpserver

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	DefaultDaemonURL            = "http://127.0.0.1:8284/v1/mcp"
	DefaultMaxRequestsPerMinute = 60
	MaxRequestsPerMinuteCeiling = 6000
)

func DefaultAllowOperations() []string {
	return []string{"memory.search", "goals.list", "kb.list", "kb.show"}
}

type Config struct {
	Enabled              bool     `json:"enabled"`
	HTTPEnabled          bool     `json:"http_enabled"`
	AllowNonLoopback     bool     `json:"allow_non_loopback"`
	DaemonURL            string   `json:"daemon_url"`
	AllowOperations      []string `json:"allow_operations"`
	AllowApprovalGated   bool     `json:"allow_approval_gated"`
	MaxRequestsPerMinute int      `json:"max_requests_per_minute"`
}

func Default() Config {
	return Config{
		Enabled:              false,
		HTTPEnabled:          false,
		AllowNonLoopback:     false,
		DaemonURL:            DefaultDaemonURL,
		AllowOperations:      DefaultAllowOperations(),
		AllowApprovalGated:   false,
		MaxRequestsPerMinute: DefaultMaxRequestsPerMinute,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.MaxRequestsPerMinute < 1 || c.MaxRequestsPerMinute > MaxRequestsPerMinuteCeiling {
		problems = append(problems, configkit.Invalid("max_requests_per_minute", fmt.Sprintf("must be between 1 and %d", MaxRequestsPerMinuteCeiling)))
	}
	if strings.TrimSpace(c.DaemonURL) != "" {
		if err := validateLoopbackHTTPURL(c.DaemonURL); err != nil {
			problems = append(problems, configkit.Invalid("daemon_url", err.Error()))
		}
	}
	seen := make(map[string]struct{}, len(c.AllowOperations))
	for i, op := range c.AllowOperations {
		trimmed := strings.TrimSpace(op)
		if trimmed == "" || trimmed != op {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("allow_operations[%d]", i), "must be a non-empty operation id without surrounding whitespace"))
			continue
		}
		if _, dup := seen[op]; dup {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("allow_operations[%d]", i), fmt.Sprintf("duplicate operation %q", op)))
			continue
		}
		seen[op] = struct{}{}
	}
	return errors.Join(problems...)
}

func ValidateAllowOperations(allow []string, descriptors map[string]operation.Descriptor) error {
	var problems []error
	for i, id := range allow {
		field := fmt.Sprintf("allow_operations[%d]", i)
		desc, ok := descriptors[id]
		if !ok {
			problems = append(problems, configkit.Field(field, fault.New(ErrorCodeOperationForbidden, fmt.Sprintf("operation %q is unknown or not exposable over mcp", id))))
			continue
		}
		if reason := OperationForbiddenReason(&desc); reason != "" {
			problems = append(problems, configkit.Field(field, fault.New(ErrorCodeOperationForbidden, reason)))
		}
	}
	return errors.Join(problems...)
}

func OperationForbiddenReason(desc *operation.Descriptor) string {
	if desc == nil {
		return "operation descriptor is missing"
	}
	if desc.Exposure == operation.ExposureHost {
		return fmt.Sprintf("operation %q has host exposure and cannot be exposed over mcp", desc.ID)
	}
	if strings.HasPrefix(desc.ID, "projects.") && desc.ID != "projects.list" {
		return fmt.Sprintf("mutating project operation %q cannot be exposed over mcp", desc.ID)
	}
	if slices.ContainsFunc(desc.Params, func(p operation.Param) bool { return p.Secret }) {
		return fmt.Sprintf("operation %q has secret parameters and cannot be exposed over mcp", desc.ID)
	}
	if slices.ContainsFunc(desc.Output.Fields, func(f operation.OutputField) bool { return f.Secret }) {
		return fmt.Sprintf("operation %q has secret output fields and cannot be exposed over mcp", desc.ID)
	}
	return ""
}

func IsLoopbackListenAddress(listen string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return false
	}
	return IsLoopbackHost(host)
}

func IsLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func validateLoopbackHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("must be a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must use http or https scheme")
	}
	if u.User != nil {
		return errors.New("must not contain credentials")
	}
	if !IsLoopbackHost(u.Hostname()) {
		return errors.New("must target a loopback host")
	}
	return nil
}
