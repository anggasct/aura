package model

import (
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

type providerErrorBody struct {
	Error struct {
		Code    string `json:"code"`
		Type    string `json:"type"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"error"`
}

func isTransientError(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

func classifyHTTPResponse(resp *http.Response, provider string) error {
	if resp == nil || resp.StatusCode < http.StatusBadRequest {
		return nil
	}
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
		return classifyHTTPStatus(resp.StatusCode, provider)
	}
	if resp.Body == nil {
		return fmt.Errorf("%s: http %d", provider, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes+1))
	if err != nil || len(body) > maxErrorBodyBytes {
		return fmt.Errorf("%s: http %d", provider, resp.StatusCode)
	}
	var payload providerErrorBody
	_ = json.Unmarshal(body, &payload)
	code := strings.ToLower(payload.Error.Code)
	typ := strings.ToLower(payload.Error.Type)
	status := strings.ToLower(payload.Error.Status)
	message := strings.ToLower(payload.Error.Message)
	switch {
	case strings.Contains(code, "content_filter"), strings.Contains(typ, "content_filter"), strings.Contains(status, "blocked"), strings.Contains(message, "content filter"), strings.Contains(message, "safety settings"), strings.Contains(code, "policy"), strings.Contains(typ, "policy"), strings.Contains(message, "safety policy"):
		return codedError(ErrorCodeContentFiltered, ErrContentFiltered, fmt.Sprintf("%s: http %d", provider, resp.StatusCode))
	case strings.Contains(code, "context_length"), strings.Contains(typ, "context_length"), strings.Contains(message, "context_length"), strings.Contains(message, "too long"):
		return codedError(ErrorCodeContextTooLong, ErrContextTooLong, fmt.Sprintf("%s: http %d", provider, resp.StatusCode))
	}
	errType := sanitizeProviderErrorText(payload.Error.Type, maxErrorTypeRunes)
	if errType == "" {
		errType = sanitizeProviderErrorText(payload.Error.Code, maxErrorTypeRunes)
	}
	errMsg := sanitizeProviderErrorText(payload.Error.Message, maxErrorMessageRunes)
	switch {
	case errType != "" && errMsg != "":
		return fmt.Errorf("%s: http %d (%s): %s", provider, resp.StatusCode, errType, errMsg)
	case errType != "":
		return fmt.Errorf("%s: http %d (%s)", provider, resp.StatusCode, errType)
	case errMsg != "":
		return fmt.Errorf("%s: http %d: %s", provider, resp.StatusCode, errMsg)
	default:
		return fmt.Errorf("%s: http %d", provider, resp.StatusCode)
	}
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
