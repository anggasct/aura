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
)

type Metrics struct {
	daemonsOnline  atomic.Int64
	sessionsActive atomic.Int64
	bytesForwarded atomic.Uint64
	powChallenges  atomic.Uint64

	rejectMu   sync.Mutex
	rejections map[string]*atomic.Uint64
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
		rejections: make(map[string]*atomic.Uint64, len(reasons)),
	}
	for _, r := range reasons {
		m.rejections[r] = &atomic.Uint64{}
	}
	return m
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
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(b.String()))
	}
}
