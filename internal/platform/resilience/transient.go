package resilience

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"

	"github.com/anggasct/aura/internal/platform/fault"
)

type TransientError interface {
	error
	IsTransient() bool
}

type HTTPStatusError interface {
	error
	HTTPStatusCode() int
}

func IsTransientHTTPStatus(statusCode int) (transient bool, reason string) {
	switch statusCode {
	case http.StatusTooManyRequests:
		return true, "http_429"
	case http.StatusBadGateway:
		return true, "http_502"
	case http.StatusServiceUnavailable:
		return true, "http_503"
	case http.StatusGatewayTimeout:
		return true, "http_504"
	default:
		return false, ""
	}
}

func ClassifyTransient(err error) (transient bool, reason string) {
	if err == nil || errors.Is(err, context.Canceled) {
		return false, ""
	}
	if fault.HasCode(err, ErrCircuitOpen) || fault.HasCode(err, ErrQuarantined) {
		return false, ""
	}
	var te TransientError
	if errors.As(err, &te) {
		if !te.IsTransient() {
			return false, ""
		}
		if reason := transientReason(err); reason != "" {
			return true, reason
		}
		return true, "transient"
	}
	var he HTTPStatusError
	if errors.As(err, &he) {
		return IsTransientHTTPStatus(he.HTTPStatusCode())
	}
	if reason := transientReason(err); reason != "" {
		return true, reason
	}
	return false, ""
}

func transientReason(err error) string {
	var he HTTPStatusError
	if errors.As(err, &he) {
		if ok, reason := IsTransientHTTPStatus(he.HTTPStatusCode()); ok {
			return reason
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "upstream_disconnect"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "network_timeout"
	}
	if errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT) {
		return "network_reset"
	}
	return ""
}
