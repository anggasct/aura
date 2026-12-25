package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	maxErrorBodyBytes    = 64 << 10
	maxErrorTypeRunes    = 64
	maxErrorMessageRunes = 240
)

var (
	genericAPIKeyPattern = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`)
	bearerTokenPattern   = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

type RetryConfig struct {
	MaxRetries int
	BaseDelay  time.Duration
	MaxDelay   time.Duration
	Jitter     float64
	Sleep      func(context.Context, time.Duration) error
	RetryCount *int
	Budget     *InvocationBudget
}

func defaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxRetries: 3,
		BaseDelay:  time.Second,
		MaxDelay:   60 * time.Second,
		Jitter:     0.25,
		Sleep:      sleepWithContext,
	}
}

func (c RetryConfig) normalized() RetryConfig {
	if c.MaxRetries < 0 {
		c.MaxRetries = 0
	}
	if c.BaseDelay <= 0 {
		c.BaseDelay = time.Second
	}
	if c.MaxDelay <= 0 {
		c.MaxDelay = 60 * time.Second
	}
	if c.Jitter < 0 {
		c.Jitter = 0
	}
	if c.Sleep == nil {
		c.Sleep = sleepWithContext
	}
	return c
}

func retryHTTP(ctx context.Context, cfg RetryConfig, do func() (*http.Response, error)) (*http.Response, error) {
	cfg = cfg.normalized()
	for retry := 0; ; retry++ {
		if cfg.Budget != nil {
			if err := cfg.Budget.RecordAttempt(ctx); err != nil {
				return nil, err
			}
		}
		resp, err := do()
		if err != nil {
			if !isTransientError(err) || ctx.Err() != nil || retry >= cfg.MaxRetries {
				return nil, err
			}
			delay := exponentialDelay(cfg, retry)
			if cfg.Budget != nil {
				var bErr error
				delay, bErr = cfg.Budget.ReserveDelay(ctx, delay)
				if bErr != nil {
					return nil, bErr
				}
			}
			if err := cfg.Sleep(ctx, delay); err != nil {
				return nil, err
			}
			if cfg.RetryCount != nil {
				*cfg.RetryCount = retry + 1
			}
			continue
		}
		if !isRetryableStatus(resp.StatusCode) || retry >= cfg.MaxRetries {
			return resp, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && resp.Body != nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes+1))
			_ = resp.Body.Close()
			if readErr == nil && len(body) <= maxErrorBodyBytes {
				if pe := parseProviderErrorBody(resp.StatusCode, body); pe != nil && pe.IsQuotaError() {
					resp.Body = io.NopCloser(bytes.NewReader(body))
					return resp, nil
				}
			}
			resp.Body = nil
		}

		delay, hasRetryAfter := retryAfter(resp.Header.Get("Retry-After"))
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		if !hasRetryAfter {
			delay = exponentialDelay(cfg, retry)
		} else if delay > cfg.MaxDelay {
			delay = cfg.MaxDelay
		}
		if cfg.Budget != nil {
			var bErr error
			delay, bErr = cfg.Budget.ReserveDelay(ctx, delay)
			if bErr != nil {
				return nil, bErr
			}
		}
		if err := cfg.Sleep(ctx, delay); err != nil {
			return nil, err
		}
		if cfg.RetryCount != nil {
			*cfg.RetryCount = retry + 1
		}
	}
}

func isRetryableStatus(status int) bool {
	switch {
	case status == http.StatusRequestTimeout, status == 425, status == http.StatusTooManyRequests:
		return true
	case status >= 500 && status <= 599:
		return true
	}
	return false
}

type providerErrorDetail struct {
	Reason string `json:"reason"`
}

type providerErrorObject struct {
	Code    json.RawMessage       `json:"code"`
	Type    string                `json:"type"`
	Status  string                `json:"status"`
	Message string                `json:"message"`
	Details []providerErrorDetail `json:"details"`
}

type providerErrorEnvelope struct {
	Error   json.RawMessage `json:"error"`
	Message string          `json:"message"`
}

func decodeRawErrorCode(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return strconv.FormatInt(n, 10)
	}
	return ""
}

func parseProviderErrorBody(status int, body []byte) *ProviderError {
	pe := &ProviderError{Status: status}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return pe
	}
	var env providerErrorEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return pe
	}
	if len(bytes.TrimSpace(env.Error)) > 0 {
		var errStr string
		if err := json.Unmarshal(env.Error, &errStr); err == nil {
			pe.Message = sanitizeProviderErrorText(errStr, maxErrorMessageRunes)
			return pe
		}
		var obj providerErrorObject
		if err := json.Unmarshal(env.Error, &obj); err == nil {
			pe.Code = sanitizeProviderErrorText(decodeRawErrorCode(obj.Code), maxErrorTypeRunes)
			for _, d := range obj.Details {
				if reason := strings.TrimSpace(d.Reason); reason != "" {
					if pe.Code == "" || isDigitsOnly(pe.Code) {
						pe.Code = sanitizeProviderErrorText(reason, maxErrorTypeRunes)
					}
					break
				}
			}
			rawType := strings.TrimSpace(obj.Type)
			if rawType == "" {
				rawType = strings.TrimSpace(obj.Status)
			}
			pe.Type = sanitizeProviderErrorText(rawType, maxErrorTypeRunes)
			pe.Message = sanitizeProviderErrorText(obj.Message, maxErrorMessageRunes)
			return pe
		}
	}
	if strings.TrimSpace(env.Message) != "" {
		pe.Message = sanitizeProviderErrorText(env.Message, maxErrorMessageRunes)
	}
	return pe
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isTransientError(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

func classifyHTTPResponse(resp *http.Response, provider string) error {
	if resp == nil || resp.StatusCode < http.StatusBadRequest {
		return nil
	}
	var pe *ProviderError
	if resp.Body != nil {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes+1))
		if err == nil && len(body) <= maxErrorBodyBytes {
			pe = parseProviderErrorBody(resp.StatusCode, body)
		}
	}
	if pe == nil {
		pe = &ProviderError{Status: resp.StatusCode}
	}

	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
		return classifyHTTPStatusWithProviderError(resp.StatusCode, provider, pe)
	}

	code := strings.ToLower(pe.Code)
	typ := strings.ToLower(pe.Type)
	message := strings.ToLower(pe.Message)
	switch {
	case strings.Contains(code, "content_filter"), strings.Contains(typ, "content_filter"), strings.Contains(typ, "blocked"), strings.Contains(message, "content filter"), strings.Contains(message, "safety settings"), strings.Contains(code, "policy"), strings.Contains(typ, "policy"), strings.Contains(message, "safety policy"):
		return codedError(ErrorCodeContentFiltered, errors.Join(ErrContentFiltered, pe), fmt.Sprintf("%s: http %d", provider, resp.StatusCode))
	case strings.Contains(code, "context_length"), strings.Contains(typ, "context_length"), strings.Contains(message, "context_length"), strings.Contains(message, "too long"):
		return codedError(ErrorCodeContextTooLong, errors.Join(ErrContextTooLong, pe), fmt.Sprintf("%s: http %d", provider, resp.StatusCode))
	}
	return fmt.Errorf("%s: %w", provider, pe)
}

func sanitizeProviderErrorText(raw string, maxRunes int) string {
	if raw == "" || maxRunes <= 0 {
		return ""
	}
	redacted := secret.RedactSensitive(raw, nil)
	redacted = genericAPIKeyPattern.ReplaceAllString(redacted, "[REDACTED]")
	redacted = bearerTokenPattern.ReplaceAllString(redacted, "Bearer [REDACTED]")
	var b strings.Builder
	b.Grow(len(redacted))
	prevSpace := true
	for _, r := range redacted {
		if r < 0x20 || r == 0x7f || r == '\u0085' || r == '\u2028' || r == '\u2029' {
			r = ' '
		}
		if r == ' ' {
			if prevSpace {
				continue
			}
			prevSpace = true
			b.WriteByte(' ')
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return strings.TrimSpace(string(runes[:maxRunes])) + "..."
}

func exponentialDelay(cfg RetryConfig, retry int) time.Duration {
	delay := cfg.BaseDelay
	for i := 0; i < retry && delay < cfg.MaxDelay; i++ {
		if delay > cfg.MaxDelay/2 {
			delay = cfg.MaxDelay
			break
		}
		delay *= 2
	}
	if delay > cfg.MaxDelay {
		delay = cfg.MaxDelay
	}
	if cfg.Jitter > 0 {
		factor := 1 + (rand.Float64()*2-1)*cfg.Jitter
		delay = time.Duration(float64(delay) * factor)
		if delay < 0 {
			delay = 0
		}
		if delay > cfg.MaxDelay {
			delay = cfg.MaxDelay
		}
	}
	return delay
}

func retryAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	delay := time.Until(when)
	if delay < 0 {
		delay = 0
	}
	return delay, true
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
