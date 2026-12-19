package imagegen

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/model"
)

const (
	maxErrorBodyBytes     = 64 * 1024
	responseHeadroomBytes = 1 << 20
)

type providerHTTPError struct {
	StatusCode  int
	Code        ErrorCode
	RetryAfter  time.Duration
	Retryable   bool
	AuthFailure bool
	Detail      string
}

func (e *providerHTTPError) Error() string {
	return e.Detail
}

func newProviderHTTPClient(baseURL, egressZone string, allowLAN bool, resolver egress.Resolver) (*http.Client, error) {
	if egressZone == model.EgressZoneLocal || egress.IsLoopbackBaseURL(baseURL) {
		if err := egress.ValidateLocalBaseURL(baseURL, allowLAN); err != nil {
			return nil, wrapError(ErrorCodeCapabilityUnsupported, "invalid local imagegen endpoint", err)
		}
		transport := &http.Transport{
			DialContext:           egress.NewLocalDialContext(allowLAN, resolver),
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          16,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 0,
		}
		return &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}, nil
	}
	if err := egress.ValidateBaseURL(baseURL); err != nil {
		return nil, wrapError(ErrorCodeCapabilityUnsupported, "invalid imagegen endpoint", err)
	}
	return egress.NewAPIClient(resolver), nil
}

func readBoundedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes + responseHeadroomBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errorf(ErrorCodeOutputInvalid, "provider response exceeds maximum allowed size")
	}
	return data, nil
}

func parseRetryAfter(h http.Header) time.Duration {
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func classifyHTTPStatus(statusCode int, headers http.Header, isSafetyRefusal bool) error {
	if isSafetyRefusal {
		return SanitizeProviderRefusal()
	}
	retryAfter := parseRetryAfter(headers)
	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return &providerHTTPError{
			StatusCode:  statusCode,
			Code:        ErrorCodeAuthFailed,
			AuthFailure: true,
			Detail:      fmt.Sprintf("image provider authentication failed (status %d)", statusCode),
		}
	case statusCode == http.StatusTooManyRequests:
		return &providerHTTPError{
			StatusCode: statusCode,
			Code:       ErrorCodeRateLimited,
			RetryAfter: retryAfter,
			Retryable:  true,
			Detail:     "image provider rate limited the request",
		}
	case statusCode == http.StatusRequestTimeout || statusCode == http.StatusTooEarly || statusCode >= 500:
		return &providerHTTPError{
			StatusCode: statusCode,
			Code:       ErrorCodeOverloaded,
			RetryAfter: retryAfter,
			Retryable:  true,
			Detail:     fmt.Sprintf("image provider transient error (status %d)", statusCode),
		}
	default:
		return &providerHTTPError{
			StatusCode: statusCode,
			Code:       ErrorCodeProviderFailed,
			Detail:     fmt.Sprintf("image provider rejected request (status %d)", statusCode),
		}
	}
}

func isContextCancellation(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func parseSizeDimensions(size string) (width, height int) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(size)), "x")
	if len(parts) != 2 {
		return 1024, 1024
	}
	w, err1 := strconv.Atoi(parts[0])
	h, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 1024, 1024
	}
	return w, h
}

func aspectRatioFromSize(size, explicit string) string {
	if ar := strings.TrimSpace(explicit); ar != "" {
		return ar
	}
	w, h := parseSizeDimensions(size)
	if w == h {
		return "1:1"
	}
	if w*9 == h*16 {
		return "16:9"
	}
	if w*16 == h*9 {
		return "9:16"
	}
	if w*3 == h*4 {
		return "4:3"
	}
	if w*4 == h*3 {
		return "3:4"
	}
	return "1:1"
}
