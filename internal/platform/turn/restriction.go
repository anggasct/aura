package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strings"
)

type allowedDomainsContextKey struct{}

type toolRestrictionContextKey struct{}

func WithToolRestriction(ctx context.Context, r *ToolRestriction) context.Context {
	if r == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	copied := &ToolRestriction{
		Allowed:                   slices.Clone(r.Allowed),
		AllowedRecipients:         slices.Clone(r.AllowedRecipients),
		AllowedDomains:            slices.Clone(r.AllowedDomains),
		DenyDestructive:           r.DenyDestructive,
		DenyTrustGrant:            r.DenyTrustGrant,
		AccessLook:                r.AccessLook,
		AccessAsk:                 r.AccessAsk,
		DisableBoundedQueryRelief: r.DisableBoundedQueryRelief,
		DenyAutomationMutations:   r.DenyAutomationMutations,
		DryRunCapture:             r.DryRunCapture,
		AllowReadOnlyExec:         r.AllowReadOnlyExec,
		ParkedWaitUntil:           r.ParkedWaitUntil,
		MaxParkedRunsPerOwner:     r.MaxParkedRunsPerOwner,
		ResultTools:               slices.Clone(r.ResultTools),
	}
	return context.WithValue(ctx, toolRestrictionContextKey{}, copied)
}

func ToolRestrictionFrom(ctx context.Context) *ToolRestriction {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(toolRestrictionContextKey{}).(*ToolRestriction)
	if r == nil {
		return nil
	}
	return &ToolRestriction{
		Allowed:                   slices.Clone(r.Allowed),
		AllowedRecipients:         slices.Clone(r.AllowedRecipients),
		AllowedDomains:            slices.Clone(r.AllowedDomains),
		DenyDestructive:           r.DenyDestructive,
		DenyTrustGrant:            r.DenyTrustGrant,
		AccessLook:                r.AccessLook,
		AccessAsk:                 r.AccessAsk,
		DisableBoundedQueryRelief: r.DisableBoundedQueryRelief,
		DenyAutomationMutations:   r.DenyAutomationMutations,
		DryRunCapture:             r.DryRunCapture,
		AllowReadOnlyExec:         r.AllowReadOnlyExec,
		ParkedWaitUntil:           r.ParkedWaitUntil,
		MaxParkedRunsPerOwner:     r.MaxParkedRunsPerOwner,
		ResultTools:               slices.Clone(r.ResultTools),
	}
}

func WithAllowedDomains(ctx context.Context, domains []string) context.Context {
	if len(domains) == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cleaned := NormalizeDomains(domains)
	if len(cleaned) == 0 {
		return ctx
	}
	return context.WithValue(ctx, allowedDomainsContextKey{}, cleaned)
}

func AllowedDomainsFrom(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	domains, _ := ctx.Value(allowedDomainsContextKey{}).([]string)
	return slices.Clone(domains)
}

func NormalizeDomains(domains []string) []string {
	out := make([]string, 0, len(domains))
	for _, raw := range domains {
		d := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "."), ".")
		if d == "" || strings.ContainsAny(d, " /\\:@") {
			continue
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}

func NormalizeRecipients(recipients []string) ([]string, error) {
	out := make([]string, 0, len(recipients))
	for _, raw := range recipients {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		parsed, err := mail.ParseAddress(trimmed)
		if err != nil || strings.TrimSpace(parsed.Address) == "" {
			return nil, fmt.Errorf("invalid recipient address %q", trimmed)
		}
		addr := strings.ToLower(strings.TrimSpace(parsed.Address))
		if !slices.Contains(out, addr) {
			out = append(out, addr)
		}
	}
	slices.Sort(out)
	return out, nil
}

func DomainAllowed(host string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	for _, entry := range allowed {
		d := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(entry)), "."), ".")
		if d == "" {
			continue
		}
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

func CheckToolRestrictionArgs(toolName string, args json.RawMessage, restriction *ToolRestriction, tainted bool) error {
	if restriction == nil {
		return nil
	}
	name := strings.ToLower(strings.TrimSpace(toolName))
	if len(restriction.AllowedDomains) > 0 && name == "web_search" && tainted {
		return fmt.Errorf("tool %q is denied under domain-restricted tainted execution", toolName)
	}
	if len(restriction.AllowedRecipients) == 0 && len(restriction.AllowedDomains) == 0 {
		return nil
	}
	var payload map[string]any
	if len(args) > 0 {
		if err := json.Unmarshal(args, &payload); err != nil {
			return fmt.Errorf("cannot verify arguments for restricted tool %q", toolName)
		}
	}
	if len(restriction.AllowedRecipients) > 0 && isRecipientRestrictedTool(name) {
		if err := checkRecipientArgs(toolName, payload, restriction.AllowedRecipients); err != nil {
			return err
		}
	}
	if len(restriction.AllowedDomains) > 0 && (isDomainRestrictedTool(name) || hasURLArgumentKey(payload)) {
		if err := checkDomainArgs(toolName, payload, restriction.AllowedDomains); err != nil {
			return err
		}
	}
	return nil
}

func hasURLArgumentKey(payload map[string]any) bool {
	if len(payload) == 0 {
		return false
	}
	for _, key := range []string{"url", "urls", "uri", "endpoint"} {
		if val, ok := payload[key]; ok && val != nil {
			return true
		}
	}
	return false
}

func isRecipientRestrictedTool(name string) bool {
	return name == "email_send" ||
		strings.HasPrefix(name, "email_") ||
		strings.HasPrefix(name, "gmail_") ||
		strings.HasPrefix(name, "plugin_gmail_") ||
		strings.HasPrefix(name, "broadcast_") ||
		strings.Contains(name, "_email_") ||
		strings.HasSuffix(name, "_email")
}

func isDomainRestrictedTool(name string) bool {
	return name == "web_fetch" ||
		strings.HasPrefix(name, "http_") ||
		strings.HasPrefix(name, "fetch_") ||
		strings.HasPrefix(name, "plugin_web_") ||
		strings.HasPrefix(name, "plugin_http_")
}

func checkRecipientArgs(toolName string, payload map[string]any, allowed []string) error {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		if parsed, err := mail.ParseAddress(strings.TrimSpace(a)); err == nil {
			allowedSet[strings.ToLower(strings.TrimSpace(parsed.Address))] = struct{}{}
		} else if trimmed := strings.ToLower(strings.TrimSpace(a)); trimmed != "" {
			allowedSet[trimmed] = struct{}{}
		}
	}
	keys := []string{"to", "cc", "bcc", "recipient", "recipients", "email"}
	foundAny := false
	for _, key := range keys {
		val, exists := payload[key]
		if !exists || val == nil {
			continue
		}
		rawItems, err := extractStringValues(val)
		if err != nil {
			return fmt.Errorf("tool %q field %q has unsupported recipient format", toolName, key)
		}
		for _, item := range rawItems {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			addrs, err := mail.ParseAddressList(trimmed)
			if err != nil || len(addrs) == 0 {
				return fmt.Errorf("tool %q field %q has unparseable recipient", toolName, key)
			}
			for _, addr := range addrs {
				foundAny = true
				norm := strings.ToLower(strings.TrimSpace(addr.Address))
				if _, ok := allowedSet[norm]; !ok {
					return fmt.Errorf("tool %q recipient %q is outside allowed goal envelope", toolName, norm)
				}
			}
		}
	}
	if !foundAny {
		return fmt.Errorf("tool %q requires an approved recipient inside goal envelope", toolName)
	}
	return nil
}

func checkDomainArgs(toolName string, payload map[string]any, allowed []string) error {
	keys := []string{"url", "urls", "uri", "endpoint"}
	foundAny := false
	for _, key := range keys {
		val, exists := payload[key]
		if !exists || val == nil {
			continue
		}
		rawItems, err := extractStringValues(val)
		if err != nil {
			return fmt.Errorf("tool %q field %q has unsupported URL format", toolName, key)
		}
		for _, rawURL := range rawItems {
			trimmed := strings.TrimSpace(rawURL)
			if trimmed == "" {
				continue
			}
			parsed, err := url.Parse(trimmed)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
				return fmt.Errorf("tool %q field %q must be a valid HTTP(S) URL", toolName, key)
			}
			foundAny = true
			if !DomainAllowed(parsed.Hostname(), allowed) {
				return fmt.Errorf("tool %q host %q is outside allowed goal envelope", toolName, parsed.Hostname())
			}
		}
	}
	if !foundAny {
		return fmt.Errorf("tool %q requires a URL inside allowed goal envelope", toolName)
	}
	return nil
}

func extractStringValues(val any) ([]string, error) {
	switch v := val.(type) {
	case string:
		return []string{v}, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("non-string array element")
			}
			out = append(out, s)
		}
		return out, nil
	case []string:
		return v, nil
	default:
		return nil, errors.New("unsupported value type")
	}
}
