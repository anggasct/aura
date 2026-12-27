package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/tools"
)

const RestartInterval = 5 * time.Second

type Session interface {
	Request(ctx context.Context, payload []byte) ([]byte, error)
	Close(ctx context.Context) error
}

type SessionRequest struct {
	RequestID      string
	Name           string
	Executable     string
	Arguments      []string
	WorkingDir     string
	ReadOnlyPaths  []string
	Timeout        time.Duration
	SetupTimeout   time.Duration
	MaxOutputBytes int64
}

type Starter interface {
	StartSession(ctx context.Context, req *SessionRequest) (Session, error)
}

type Tool struct {
	Name            string
	Description     string
	Effect          bool
	ActionCategory  tools.ActionCategory
	Display         []string
	ExactDisplay    bool
	NoStandingGrant bool
}

type Config struct {
	ID              string
	Kind            string
	Executable      string
	Arguments       []string
	WorkingDir      string
	ReadOnlyPaths   []string
	StartupTimeout  time.Duration
	RequestTimeout  time.Duration
	MaxMessageBytes int64
	Capabilities    []string
	Egress          []string
	Tools           []Tool
	Auth            auth.Strategy
	AuthHosts       []string
}

type call struct {
	tool           *Tool
	arguments      json.RawMessage
	idempotencyKey string
}

type mutation int

const (
	mutationNone mutation = iota
	mutationRefused
	mutationAccepted
)

type callState struct {
	id           string
	steps        int
	sent         bool
	lastMutation mutation
}

type host struct {
	cfg           Config
	starter       Starter
	client        *http.Client
	browserOpener BrowserOpener
	logger        *slog.Logger
	allowed       map[string]bool
	credited      map[string]bool
	gate          chan struct{}
	sessionMu     sync.Mutex
	session       Session
	described     []describedTool
	agreed        []string
	supervisor    *resilience.Supervisor
	closed        bool
	draining      atomic.Bool
	drainCh       chan struct{}
	activeMu      sync.Mutex
	activeCancel  context.CancelFunc
	inFlight      sync.WaitGroup
	alive         atomic.Bool
	calls         atomic.Uint64
	starts        atomic.Uint64
}

func defaultConnectorCircuitConfig() resilience.CircuitConfig {
	cfg := resilience.DefaultCircuitConfig()
	cfg.RestartInitial = configkit.Duration(RestartInterval)
	return cfg
}

func newHost(cfg *Config, starter Starter, client *http.Client, logger *slog.Logger) *host {
	return newHostWithOptions(cfg, starter, client, nil, logger, nil, nil, nil)
}

func newHostWithResilience(cfg *Config, starter Starter, client *http.Client, logger *slog.Logger, circuit *resilience.CircuitConfig, now func() time.Time) *host {
	return newHostWithOptions(cfg, starter, client, nil, logger, circuit, now, nil)
}

func newHostWithOptions(cfg *Config, starter Starter, client *http.Client, browserOpener BrowserOpener, logger *slog.Logger, circuit *resilience.CircuitConfig, now func() time.Time, onTransition func(resilience.TransitionEvent)) *host {
	clone := *client
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	circuitCfg := defaultConnectorCircuitConfig()
	if circuit != nil && circuit.Validate() == nil {
		circuitCfg = *circuit
	}
	return &host{
		cfg:           *cfg,
		starter:       starter,
		client:        &clone,
		browserOpener: browserOpener,
		logger:        logger,
		allowed:       egressSet(cfg.Egress),
		credited:      egressSet(cfg.AuthHosts),
		gate:          make(chan struct{}, 1),
		drainCh:       make(chan struct{}),
		supervisor:    resilience.NewSupervisor(resilience.DependencyPlugin, cfg.ID, circuitCfg, now, onTransition),
	}
}

func formatConnectorCircuitDiagnostic(snap *resilience.Snapshot) string {
	if snap == nil {
		return "plugin circuit is open"
	}
	retryAfter := snap.OpenUntil.UTC().Format(time.RFC3339)
	if snap.Quarantined {
		return fmt.Sprintf("plugin %q is quarantined after crash loop (retry_after=%s)", snap.ID, retryAfter)
	}
	return fmt.Sprintf("plugin %q is temporarily isolated (circuit=%s, retry_after=%s)", snap.ID, snap.State, retryAfter)
}

func egressSet(entries []string) map[string]bool {
	allowed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		entry = strings.ToLower(entry)
		if !strings.Contains(entry, ":") {
			entry += ":443"
		}
		allowed[entry] = true
	}
	return allowed
}

func (h *host) acquire(ctx context.Context) error {
	select {
	case h.gate <- struct{}{}:
		return nil
	case <-h.drainCh:
		return errors.New("connector draining")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *host) release() {
	<-h.gate
}

func (h *host) acquireFailure(ctx, callCtx context.Context, err error) *callFailure {
	if h.draining.Load() {
		return failf(ErrBackendUnavailable, "the connector is reloading or shutting down")
	}
	if ctx.Err() != nil {
		return wrapFailure(ErrBackendUnavailable, ctx.Err(), "the call was cancelled")
	}
	if callCtx.Err() != nil {
		fail := failf(ErrRPCLimit, "the call exceeded its time limit")
		fail.timeout = true
		return fail
	}
	return wrapFailure(ErrBackendUnavailable, err, "the connector is busy")
}

func (h *host) waitRestartBackoff(ctx, callCtx context.Context, wait time.Duration) *callFailure {
	if deadline, ok := callCtx.Deadline(); ok && time.Until(deadline) <= wait {
		fail := failf(ErrBackendUnavailable, "the connector restart backoff exceeds call deadline")
		fail.backoffWait = true
		return fail
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return wrapFailure(ErrBackendUnavailable, ctx.Err(), "the call was cancelled")
	case <-callCtx.Done():
		fail := failf(ErrBackendUnavailable, "the connector restart backoff timed out")
		fail.backoffWait = true
		return fail
	case <-h.drainCh:
		return failf(ErrBackendUnavailable, "the connector is shut down")
	case <-timer.C:
		return nil
	}
}

func (h *host) acquireSession(ctx, callCtx context.Context) (Session, *callFailure) {
	for {
		if err := h.acquire(callCtx); err != nil {
			return nil, h.acquireFailure(ctx, callCtx, err)
		}
		h.sessionMu.Lock()
		if h.closed || h.draining.Load() {
			h.sessionMu.Unlock()
			h.release()
			return nil, failf(ErrBackendUnavailable, "the connector is shut down")
		}
		if h.session != nil {
			session := h.session
			h.sessionMu.Unlock()
			return session, nil
		}
		h.sessionMu.Unlock()
		wait, err := h.supervisor.AllowRestart()
		if err != nil {
			h.release()
			snap := h.supervisor.Snapshot()
			return nil, wrapFailure(ErrCircuitOpen, err, formatConnectorCircuitDiagnostic(&snap))
		}
		if wait > 0 {
			h.release()
			if fail := h.waitRestartBackoff(ctx, callCtx, wait); fail != nil {
				return nil, fail
			}
			continue
		}
		session, fail := h.startSessionLocked(ctx, callCtx)
		if fail != nil {
			h.release()
			return nil, fail
		}
		return session, nil
	}
}

func (h *host) startSessionLocked(ctx, callCtx context.Context) (Session, *callFailure) {
	h.supervisor.RecordRestartAttempt("start")
	session, err := h.starter.StartSession(context.WithoutCancel(callCtx), &SessionRequest{
		RequestID:      fmt.Sprintf("connector-%s-%d", h.cfg.ID, h.starts.Add(1)),
		Name:           h.cfg.ID,
		Executable:     h.cfg.Executable,
		Arguments:      append([]string(nil), h.cfg.Arguments...),
		WorkingDir:     h.cfg.WorkingDir,
		ReadOnlyPaths:  slices.Clone(h.cfg.ReadOnlyPaths),
		Timeout:        h.cfg.RequestTimeout,
		SetupTimeout:   h.cfg.StartupTimeout,
		MaxOutputBytes: h.cfg.MaxMessageBytes,
	})
	if err != nil || session == nil {
		return nil, wrapFailure(ErrBackendUnavailable, err, "the connector session could not start")
	}
	h.sessionMu.Lock()
	if h.closed || h.draining.Load() {
		h.sessionMu.Unlock()
		_ = session.Close(context.WithoutCancel(ctx))
		return nil, failf(ErrBackendUnavailable, "the connector is shut down")
	}
	h.session = session
	h.alive.Store(true)
	h.sessionMu.Unlock()
	raw, fail := h.exchange(ctx, callCtx, session, &describeMessage{V: Version, Type: typeDescribe, HostCapabilities: hostCapabilitiesFor(h.cfg.Kind)})
	var described *description
	if fail == nil {
		described, fail = decodeTools(raw)
	}
	if fail == nil {
		agreed := agreedCapabilitiesFor(h.cfg.Kind, described.capabilities)
		if h.cfg.Kind == BackendKindBrowser && !slices.Contains(agreed, CapabilityBrowserV1) {
			fail = failf(ErrRPCInvalid, "browser plugin must declare "+CapabilityBrowserV1+" capability")
		} else {
			h.agreed = agreed
		}
	}
	if fail != nil {
		h.drop(ctx)
		return nil, fail
	}
	h.described = described.tools
	return session, nil
}

func (h *host) drop(ctx context.Context) {
	h.sessionMu.Lock()
	session := h.session
	h.session = nil
	h.alive.Store(false)
	h.sessionMu.Unlock()
	if session == nil {
		return
	}
	if err := session.Close(context.WithoutCancel(ctx)); err != nil {
		h.logger.WarnContext(ctx, "connector session close failed", "component", "plugin_connector", "plugin", h.cfg.ID)
	}
}

func (h *host) close(ctx context.Context) error {
	return h.drainAndClose(ctx, 0)
}

const defaultDrainGrace = 15 * time.Second

func (h *host) drainAndClose(ctx context.Context, grace time.Duration) error {
	h.activeMu.Lock()
	if !h.draining.Swap(true) {
		close(h.drainCh)
	}
	h.activeMu.Unlock()

	done := make(chan struct{})
	go func() {
		h.inFlight.Wait()
		close(done)
	}()

	var waitCh <-chan time.Time
	var timer *time.Timer
	if grace > 0 {
		timer = time.NewTimer(grace)
		defer timer.Stop()
		waitCh = timer.C
	}

	var drainErr error
	if grace <= 0 {
		select {
		case <-done:
		default:
			h.cancelActiveCall()
		}
	} else {
		select {
		case <-done:
		case <-waitCh:
			h.cancelActiveCall()
		case <-ctx.Done():
			drainErr = ctx.Err()
			h.cancelActiveCall()
		}
	}

	h.sessionMu.Lock()
	h.closed = true
	h.sessionMu.Unlock()
	h.drop(context.WithoutCancel(ctx))
	return drainErr
}

func (h *host) cancelActiveCall() {
	h.activeMu.Lock()
	cancel := h.activeCancel
	h.activeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (h *host) exchange(ctx, callCtx context.Context, session Session, message any) ([]byte, *callFailure) {
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, wrapFailure(ErrRPCInvalid, err, "the host message cannot be encoded")
	}
	raw, err := session.Request(callCtx, payload)
	if err != nil {
		return nil, h.requestFailure(ctx, callCtx, err)
	}
	return raw, nil
}

func (h *host) requestFailure(ctx, callCtx context.Context, err error) *callFailure {
	var coded *fault.Error[ErrorCode]
	switch {
	case ctx.Err() != nil:
		return wrapFailure(ErrBackendUnavailable, ctx.Err(), "the call was cancelled")
	case callCtx.Err() != nil:
		fail := failf(ErrRPCLimit, "the call exceeded its time limit")
		fail.timeout = true
		return fail
	case errors.As(err, &coded):
		return &callFailure{code: coded.Code, detail: coded.Detail}
	default:
		return failf(ErrBackendUnavailable, "the connector session ended")
	}
}

func (h *host) describe(ctx context.Context) ([]describedTool, *callFailure) {
	callCtx, cancel := context.WithTimeout(ctx, h.cfg.RequestTimeout)
	defer cancel()
	if _, fail := h.acquireSession(ctx, callCtx); fail != nil {
		return nil, fail
	}
	defer h.release()
	return slices.Clone(h.described), nil
}

func (h *host) describes(tool *Tool) bool {
	index := slices.IndexFunc(h.described, func(described describedTool) bool { return described.Name == tool.Name })
	return index >= 0 && tools.CheckExactDisplaySchema(tool.Display, tool.ExactDisplay, h.described[index].InputSchema) == nil
}

func isConnectorHealthFailure(ctx context.Context, fail *callFailure) bool {
	if fail == nil || fail.backoffWait || ctx.Err() != nil {
		return false
	}
	return fail.code == ErrBackendUnavailable || (fail.code == ErrRPCLimit && fail.timeout)
}

func (h *host) invoke(ctx context.Context, request *call) (json.RawMessage, *callFailure) {
	h.activeMu.Lock()
	if h.draining.Load() {
		h.activeMu.Unlock()
		return nil, failf(ErrBackendUnavailable, "the connector is reloading or shutting down")
	}
	h.inFlight.Add(1)
	h.activeMu.Unlock()
	defer h.inFlight.Done()

	permit, err := h.supervisor.AllowCall()
	if err != nil {
		snap := h.supervisor.Snapshot()
		return nil, wrapFailure(ErrCircuitOpen, err, formatConnectorCircuitDiagnostic(&snap))
	}
	defer permit.ReleaseNeutral()

	callCtx, cancel := context.WithTimeout(ctx, h.cfg.RequestTimeout)
	defer cancel()
	session, fail := h.acquireSession(ctx, callCtx)
	if fail != nil {
		if !h.draining.Load() && isConnectorHealthFailure(ctx, fail) {
			permit.Complete(resilience.ProbeFailure, string(fail.code))
		}
		return nil, fail
	}
	defer h.release()

	h.activeMu.Lock()
	if h.draining.Load() {
		h.activeMu.Unlock()
		return nil, failf(ErrBackendUnavailable, "the connector is reloading or shutting down")
	}
	h.activeCancel = cancel
	h.activeMu.Unlock()
	defer func() {
		h.activeMu.Lock()
		h.activeCancel = nil
		h.activeMu.Unlock()
	}()
	if !h.describes(request.tool) {
		h.drop(ctx)
		return nil, failf(ErrToolDrift, "the connector no longer describes this tool as approved")
	}
	state := &callState{id: fmt.Sprintf("%s-%d", h.cfg.ID, h.calls.Add(1))}
	var browserRT browserCallRuntime
	defer browserRT.close(ctx)
	arguments := request.arguments
	if len(arguments) == 0 {
		arguments = json.RawMessage(`{}`)
	}
	var message any = &invokeMessage{
		V: Version, Type: typeInvoke, Call: state.id, Tool: request.tool.Name, Arguments: arguments, IdempotencyKey: request.idempotencyKey,
	}
	for {
		raw, fail := h.exchange(ctx, callCtx, session, message)
		var parsed *reply
		if fail == nil {
			parsed, fail = decodeReply(raw, state.id, h.cfg.MaxMessageBytes)
		}
		if fail != nil {
			if isConnectorHealthFailure(ctx, fail) {
				permit.Complete(resilience.ProbeFailure, string(fail.code))
			}
			return nil, h.abort(ctx, state, fail)
		}
		switch {
		case parsed.result != nil:
			if request.tool.Effect && state.lastMutation != mutationAccepted {
				return nil, h.finish(state, failf(ErrEffectNotPerformed, "the connector ended an effect without a confirmed state-changing request"))
			}
			permit.Complete(resilience.ProbeSuccess, "")
			return parsed.result, nil
		case parsed.http != nil:
			if h.cfg.Kind == BackendKindBrowser {
				return nil, h.abort(ctx, state, failf(ErrRPCInvalid, "browser plugin cannot send http requests"))
			}
			state.steps++
			if state.steps > maxHTTPSteps {
				return nil, h.abort(ctx, state, failf(ErrRPCLimit, "the connector exceeded the request step bound"))
			}
			result, fail := h.perform(callCtx, ctx, request.tool, state, parsed.http)
			if fail != nil {
				if isConnectorHealthFailure(ctx, fail) {
					permit.Complete(resilience.ProbeFailure, string(fail.code))
				}
				return nil, h.abort(ctx, state, fail)
			}
			message = result
		case parsed.browser != nil:
			if h.cfg.Kind != BackendKindBrowser {
				return nil, h.abort(ctx, state, failf(ErrRPCInvalid, "connector plugin cannot send browser requests"))
			}
			state.steps++
			if state.steps > maxHTTPSteps {
				return nil, h.abort(ctx, state, failf(ErrRPCLimit, "the browser plugin exceeded the request step bound"))
			}
			result, fail := h.performBrowser(callCtx, ctx, request.tool, state, &browserRT, parsed.browser)
			if fail != nil {
				if isConnectorHealthFailure(ctx, fail) {
					permit.Complete(resilience.ProbeFailure, string(fail.code))
				}
				return nil, h.abort(ctx, state, fail)
			}
			message = result
		default:
			return nil, h.finish(state, &callFailure{code: ErrConnector, reported: parsed.code})
		}
	}
}

func (h *host) finish(state *callState, fail *callFailure) *callFailure {
	fail.requestSent = state.sent
	return fail
}

func (h *host) abort(ctx context.Context, state *callState, fail *callFailure) *callFailure {
	h.drop(ctx)
	h.logger.WarnContext(ctx, "connector call ended", "component", "plugin_connector", "plugin", h.cfg.ID, "code", string(fail.code))
	return h.finish(state, fail)
}
