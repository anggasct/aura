package browser

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/storage"
	"go.opentelemetry.io/otel/metric"
)

const defaultVerifyInterval = 6 * time.Hour

type SecretScreener func(raw string) bool

type Deps struct {
	Config           Config
	Store            *dist.Store
	Artifacts        storage.ArtifactStore
	Resolver         egress.Resolver
	Launcher         Launcher
	CapabilityActive bool
	SecretScreen     SecretScreener
	Meter            metric.Meter
	Logger           *slog.Logger
	Now              func() time.Time
}

type Module struct {
	cfg              Config
	store            *dist.Store
	artifacts        storage.ArtifactStore
	sessions         *sessionManager
	ops              *Operations
	telemetry        *telemetryRecorder
	capabilityActive bool
	secretScreen     SecretScreener
	logger           *slog.Logger
	now              func() time.Time

	verifyMu   sync.RWMutex
	hasVerify  bool
	lastVerify dist.VerificationResult
}

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "browser deps must not be nil")
	}
	if err := deps.Config.Validate(); err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid browser config")
	}
	if deps.Store == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "browser store must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tel := newTelemetryRecorder(deps.Meter)
	launcher := deps.Launcher
	if launcher == nil {
		launcher = &sandboxLauncher{
			resolver:  deps.Resolver,
			telemetry: tel,
		}
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	m := &Module{
		cfg:              deps.Config,
		store:            deps.Store,
		artifacts:        deps.Artifacts,
		telemetry:        tel,
		capabilityActive: deps.CapabilityActive,
		secretScreen:     deps.SecretScreen,
		logger:           logger,
		now:              now,
	}
	m.sessions = newSessionManager(&m.cfg, m.store, launcher, tel, now)
	m.ops = NewOperations(m)
	return m, nil
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.ops == nil {
		return UnavailableOperations(nil).Bindings()
	}
	return m.ops.Bindings()
}

func (m *Module) Operations() *Operations {
	if m == nil {
		return UnavailableOperations(nil)
	}
	return m.ops
}

func (m *Module) Config() Config {
	if m == nil {
		return Default()
	}
	return m.cfg
}

func (m *Module) VerifyRun(ctx context.Context) error {
	if m == nil {
		return Errorf(ErrorCodeCapabilityUnavailable, "browser module unavailable")
	}
	if !m.capabilityActive {
		<-ctx.Done()
		return nil
	}
	m.runVerificationPass(ctx)
	ticker := time.NewTicker(defaultVerifyInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.runVerificationPass(ctx)
		}
	}
}

func (m *Module) runVerificationPass(ctx context.Context) {
	res, err := m.store.Verify(ctx, dist.DefaultRuntimeID, m.maxPinAge())
	if err != nil {
		m.logger.WarnContext(ctx, "browser runtime verification failed",
			"component", ComponentBrowser, "error", err.Error())
		return
	}
	m.recordVerification(&res)
	if !res.Verified {
		m.logger.WarnContext(ctx, "browser runtime unverified",
			"component", ComponentBrowser, "runtime_id", res.ID, "version", res.Version, "reason", res.FailureSummary)
	} else if res.PinStale {
		m.logger.WarnContext(ctx, "browser runtime pin stale",
			"component", ComponentBrowser, "runtime_id", res.ID, "version", res.Version, "pin_age_days", res.PinAgeDays)
	}
}

func (m *Module) OpenIsolatedContext(ctx context.Context, spec *IsolatedSessionSpec) (*IsolatedContext, error) {
	if m == nil {
		return nil, Errorf(ErrorCodeCapabilityUnavailable, "browser module unavailable")
	}
	verified, err := m.requireVerifiedRuntime(ctx)
	if err != nil {
		return nil, err
	}
	return m.sessions.openIsolatedContext(ctx, spec, &verified)
}

func (m *Module) Close() error {
	if m == nil || m.sessions == nil {
		return nil
	}
	m.sessions.closeAll()
	return nil
}

func (m *Module) requireVerifiedRuntime(ctx context.Context) (dist.VerificationResult, error) {
	if m == nil || !m.capabilityActive {
		return dist.VerificationResult{}, Errorf(ErrorCodeCapabilityUnavailable, "browser-linux capability is not active")
	}
	checked, err := m.store.Verify(ctx, dist.DefaultRuntimeID, m.maxPinAge())
	if err != nil {
		return dist.VerificationResult{}, Wrapf(ErrorCodeCapabilityUnavailable, err, "verify browser runtime")
	}
	m.recordVerification(&checked)
	if !checked.Verified {
		return dist.VerificationResult{}, Errorf(ErrorCodeCapabilityUnavailable, "browser runtime %s %s is not installed or verified", checked.ID, checked.Version)
	}
	return checked, nil
}

func (m *Module) maxPinAge() time.Duration {
	return time.Duration(m.cfg.MaxPinAge)
}

func (m *Module) recordVerification(res *dist.VerificationResult) {
	if res == nil {
		return
	}
	m.verifyMu.Lock()
	m.lastVerify = *res
	m.hasVerify = true
	m.verifyMu.Unlock()
}
