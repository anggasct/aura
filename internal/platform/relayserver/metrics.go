package relayserver

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	RejectMissingSubprotocol = "missing_subprotocol"
	RejectQueryRouteParam    = "query_route_param"
	RejectAuthFailed         = "auth_failed"
	RejectInvalidConnect     = "invalid_connect"
	RejectDaemonOffline      = "daemon_offline"
	RejectPoWFailed          = "pow_failed"
	RejectIPLimit            = "ip_limit"
	RejectGlobalLimit        = "global_limit"
	RejectSessionLimit       = "session_limit"
	RejectFrameTooLarge      = "frame_too_large"
	RejectProtocolViolation  = "protocol_violation"
	RejectQueueOverflow      = "queue_overflow"
	RejectBandwidthExceeded  = "bandwidth_exceeded"
	RejectUnknownHost        = "unknown_host"

	PushEndpointRegister = "register"
	PushEndpointSend     = "send"

	PushResultOK                = "ok"
	PushResultAccepted          = "accepted"
	PushResultInvalidRequest    = "invalid_request"
	PushResultSignatureInvalid  = "signature_invalid"
	PushResultTokenGone         = "token_gone"
	PushResultClock             = "clock"
	PushResultPayloadTooLarge   = "payload_too_large"
	PushResultRateLimited       = "rate_limited"
	PushResultGlobalCapExceeded = "global_cap_exceeded"
	PushResultUpstreamError     = "upstream_error"
	PushResultUpstreamRateLimit = "upstream_rate_limited"
	PushResultMethodNotAllowed  = "method_not_allowed"
	PushResultRequestTimeout    = "request_timeout"
)

type pushMetricKey struct {
	endpoint string
	result   string
}

type Metrics struct {
	daemonsOnline         atomic.Int64
	sessionsActive        atomic.Int64
	bytesForwarded        atomic.Uint64
	powChallenges         atomic.Uint64
	pushGlobalCapExceeded atomic.Uint64

	rejectMu   sync.Mutex
	rejections map[string]*atomic.Uint64

	pushMu       sync.Mutex
	pushRequests map[pushMetricKey]*atomic.Uint64
}

func newMetrics() *Metrics {
	reasons := []string{
		RejectMissingSubprotocol,
		RejectQueryRouteParam,
		RejectAuthFailed,
		RejectInvalidConnect,
		RejectDaemonOffline,
		RejectPoWFailed,
		RejectIPLimit,
		RejectGlobalLimit,
		RejectSessionLimit,
		RejectFrameTooLarge,
		RejectProtocolViolation,
		RejectQueueOverflow,
		RejectBandwidthExceeded,
		RejectUnknownHost,
	}
	m := &Metrics{
		rejections:   make(map[string]*atomic.Uint64, len(reasons)),
		pushRequests: make(map[pushMetricKey]*atomic.Uint64),
	}
	for _, r := range reasons {
		m.rejections[r] = &atomic.Uint64{}
	}
	for _, ep := range []string{PushEndpointRegister, PushEndpointSend} {
		for _, res := range []string{
			PushResultOK,
			PushResultAccepted,
			PushResultInvalidRequest,
			PushResultSignatureInvalid,
			PushResultTokenGone,
			PushResultClock,
			PushResultPayloadTooLarge,
			PushResultRateLimited,
			PushResultGlobalCapExceeded,
			PushResultUpstreamError,
			PushResultUpstreamRateLimit,
		} {
			m.pushRequests[pushMetricKey{endpoint: ep, result: res}] = &atomic.Uint64{}
		}
	}
	return m
}

func (m *Metrics) IncPushRequest(endpoint, result string) {
	k := pushMetricKey{endpoint: endpoint, result: result}
	m.pushMu.Lock()
	c, ok := m.pushRequests[k]
	if !ok {
		c = &atomic.Uint64{}
		m.pushRequests[k] = c
	}
	m.pushMu.Unlock()
	c.Add(1)
}

func (m *Metrics) PushRequestCount(endpoint, result string) uint64 {
	k := pushMetricKey{endpoint: endpoint, result: result}
	m.pushMu.Lock()
	c, ok := m.pushRequests[k]
	m.pushMu.Unlock()
	if !ok {
		return 0
	}
	return c.Load()
}

func (m *Metrics) IncPushGlobalCapExceeded() {
	m.pushGlobalCapExceeded.Add(1)
}

func (m *Metrics) PushGlobalCapExceeded() uint64 {
	return m.pushGlobalCapExceeded.Load()
}

func (m *Metrics) IncRejection(reason string) {
	m.rejectMu.Lock()
	c, ok := m.rejections[reason]
	if !ok {
		c = &atomic.Uint64{}
		m.rejections[reason] = c
	}
	m.rejectMu.Unlock()
	c.Add(1)
}

func (m *Metrics) RejectionCount(reason string) uint64 {
	m.rejectMu.Lock()
	c, ok := m.rejections[reason]
	m.rejectMu.Unlock()
	if !ok {
		return 0
	}
	return c.Load()
}

func (m *Metrics) DaemonsOnline() int64 {
	return m.daemonsOnline.Load()
}

func (m *Metrics) SessionsActive() int64 {
	return m.sessionsActive.Load()
}

func (m *Metrics) BytesForwarded() uint64 {
	return m.bytesForwarded.Load()
}

func (m *Metrics) PoWChallenges() uint64 {
	return m.powChallenges.Load()
}

func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var b strings.Builder
	b.WriteString("# TYPE aura_relay_daemons_online gauge\n")
	fmt.Fprintf(&b, "aura_relay_daemons_online %d\n", m.daemonsOnline.Load())
	b.WriteString("# TYPE aura_relay_sessions_active gauge\n")
	fmt.Fprintf(&b, "aura_relay_sessions_active %d\n", m.sessionsActive.Load())
	b.WriteString("# TYPE aura_relay_bytes_forwarded_total counter\n")
	fmt.Fprintf(&b, "aura_relay_bytes_forwarded_total %d\n", m.bytesForwarded.Load())
	b.WriteString("# TYPE aura_relay_pow_challenges_total counter\n")
	fmt.Fprintf(&b, "aura_relay_pow_challenges_total %d\n", m.powChallenges.Load())
	b.WriteString("# TYPE aura_relay_rejections_total counter\n")

	m.rejectMu.Lock()
	reasons := make([]string, 0, len(m.rejections))
	for reason := range m.rejections {
		reasons = append(reasons, reason)
	}
	slices.Sort(reasons)
	vals := make([]uint64, len(reasons))
	for i, reason := range reasons {
		vals[i] = m.rejections[reason].Load()
	}
	m.rejectMu.Unlock()

	for i, reason := range reasons {
		fmt.Fprintf(&b, "aura_relay_rejections_total{reason=%q} %d\n", reason, vals[i])
	}

	b.WriteString("# TYPE aura_relay_push_global_cap_exceeded_total counter\n")
	fmt.Fprintf(&b, "aura_relay_push_global_cap_exceeded_total %d\n", m.pushGlobalCapExceeded.Load())
	b.WriteString("# TYPE aura_relay_push_requests_total counter\n")

	m.pushMu.Lock()
	pushKeys := make([]pushMetricKey, 0, len(m.pushRequests))
	for k := range m.pushRequests {
		pushKeys = append(pushKeys, k)
	}
	slices.SortFunc(pushKeys, func(a, b pushMetricKey) int {
		if a.endpoint != b.endpoint {
			return strings.Compare(a.endpoint, b.endpoint)
		}
		return strings.Compare(a.result, b.result)
	})
	pushVals := make([]uint64, len(pushKeys))
	for i, k := range pushKeys {
		pushVals[i] = m.pushRequests[k].Load()
	}
	m.pushMu.Unlock()

	for i, k := range pushKeys {
		fmt.Fprintf(&b, "aura_relay_push_requests_total{endpoint=%q,result=%q} %d\n", k.endpoint, k.result, pushVals[i])
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(b.String()))
	}
}
