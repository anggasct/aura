package browser

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/browser/proxy"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

type LaunchRequest struct {
	Executable           string
	BundleDir            string
	TempDir              string
	AllowedPorts         []int
	AllowedHosts         []string
	AllowedHostPorts     []string
	RequireHostAllowlist bool
	Limits               sandbox.Limits
}

type LaunchedBrowser struct {
	Client *cdp.Client
	Done   <-chan struct{}
	Close  func() error
}

type Launcher interface {
	Launch(ctx context.Context, req *LaunchRequest) (*LaunchedBrowser, error)
}

type IsolatedSessionSpec struct {
	AllowedHosts     []string
	AllowedHostPorts []string
	Cookies          []cdp.Cookie
}

type IsolatedContext struct {
	Client    *cdp.Client
	ContextID string
	TargetID  string
	SessionID string
	TempDir   string
	Close     func() error
}

type StatusSnapshot struct {
	ActiveSession string
	QueueDepth    int
	HasActive     bool
}

type liveLease struct {
	generation     uint64
	ownerSessionID string
	contextID      string
	targetID       string
	cdpSessionID   string
	tempDir        string
	navigated      bool
	currentURL     string
	launched       *LaunchedBrowser
}

type queueWaiter struct {
	ready chan struct{}
}

type sessionManager struct {
	cfg       *Config
	store     *dist.Store
	launcher  Launcher
	telemetry *telemetryRecorder
	now       func() time.Time

	mu         sync.Mutex
	busy       bool
	busyOwner  string
	busyCancel context.CancelFunc
	busyDone   chan struct{}
	waiters    []*queueWaiter
	lease      *liveLease
	generation uint64
	idleTimer  *time.Timer
	closed     bool
	onEnqueued func()
}

func newSessionManager(cfg *Config, store *dist.Store, launcher Launcher, tel *telemetryRecorder, now func() time.Time) *sessionManager {
	if now == nil {
		now = time.Now
	}
	return &sessionManager{
		cfg:       cfg,
		store:     store,
		launcher:  launcher,
		telemetry: tel,
		now:       now,
	}
}

func (m *sessionManager) status(callerSessionID string, allowAny bool) StatusSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := StatusSnapshot{
		QueueDepth: len(m.waiters),
	}
	if m.lease == nil {
		return snap
	}
	if allowAny {
		snap.HasActive = true
		snap.ActiveSession = m.lease.ownerSessionID
		return snap
	}
	if callerSessionID != "" && m.lease.ownerSessionID == callerSessionID {
		snap.HasActive = true
		snap.ActiveSession = "self"
	}
	return snap
}

func (m *sessionManager) acquireSlot(ctx context.Context, ownerSessionID string) (context.Context, func(), error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, nil, Errorf(ErrorCodeProcessFailed, "browser manager is closed")
	}
	if !m.busy {
		callCtx, release := m.claimSlotLocked(ctx, ownerSessionID)
		m.mu.Unlock()
		return callCtx, release, nil
	}
	if len(m.waiters) >= m.cfg.QueueCapacity {
		m.mu.Unlock()
		return nil, nil, Errorf(ErrorCodeResourceExhausted, "browser queue is full")
	}
	waiter := &queueWaiter{ready: make(chan struct{})}
	m.waiters = append(m.waiters, waiter)
	onEnqueued := m.onEnqueued
	m.telemetry.recordQueueDelta(ctx, 1)
	m.mu.Unlock()
	if onEnqueued != nil {
		onEnqueued()
	}

	select {
	case <-waiter.ready:
		m.telemetry.recordQueueDelta(ctx, -1)
		m.mu.Lock()
		if m.closed {
			m.releaseSlotLocked()
			m.mu.Unlock()
			return nil, nil, Errorf(ErrorCodeProcessFailed, "browser manager is closed")
		}
		if err := ctx.Err(); err != nil {
			m.releaseSlotLocked()
			m.mu.Unlock()
			return nil, nil, translateQueueCancel(err)
		}
		callCtx, callCancel := context.WithCancel(ctx)
		m.busyOwner = ownerSessionID
		m.busyCancel = callCancel
		m.busyDone = make(chan struct{})
		m.stopIdleTimerLocked()
		m.mu.Unlock()
		return callCtx, func() {
			callCancel()
			m.mu.Lock()
			m.armIdleTimerLocked()
			m.releaseSlotLocked()
			m.mu.Unlock()
		}, nil
	case <-ctx.Done():
		m.mu.Lock()
		removed := false
		for i, w := range m.waiters {
			if w == waiter {
				m.waiters = slices.Delete(m.waiters, i, i+1)
				removed = true
				break
			}
		}
		if !removed {
			select {
			case <-waiter.ready:
				m.releaseSlotLocked()
			default:
			}
		}
		m.mu.Unlock()
		m.telemetry.recordQueueDelta(ctx, -1)
		return nil, nil, translateQueueCancel(ctx.Err())
	}
}

func (m *sessionManager) claimSlotLocked(ctx context.Context, ownerSessionID string) (callCtx context.Context, release func()) {
	m.busy = true
	m.busyOwner = ownerSessionID
	callCtx, callCancel := context.WithCancel(ctx)
	m.busyCancel = callCancel
	m.busyDone = make(chan struct{})
	m.stopIdleTimerLocked()
	return callCtx, func() {
		callCancel()
		m.mu.Lock()
		m.armIdleTimerLocked()
		m.releaseSlotLocked()
		m.mu.Unlock()
	}
}

func (m *sessionManager) releaseSlotLocked() {
	m.busyOwner = ""
	m.busyCancel = nil
	if m.busyDone != nil {
		close(m.busyDone)
		m.busyDone = nil
	}
	if len(m.waiters) > 0 {
		next := m.waiters[0]
		m.waiters = m.waiters[1:]
		close(next.ready)
		return
	}
	m.busy = false
}

func (m *sessionManager) stopIdleTimerLocked() {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
}

func (m *sessionManager) armIdleTimerLocked() {
	m.stopIdleTimerLocked()
	if m.lease == nil || m.closed {
		return
	}
	gen := m.lease.generation
	idle := time.Duration(m.cfg.SessionIdleTimeout)
	m.idleTimer = time.AfterFunc(idle, func() {
		m.expireIdleLease(gen)
	})
}

func (m *sessionManager) expireIdleLease(gen uint64) {
	m.mu.Lock()
	if m.busy || m.lease == nil || m.lease.generation != gen {
		m.mu.Unlock()
		return
	}
	stale := m.lease
	m.lease = nil
	m.stopIdleTimerLocked()
	m.mu.Unlock()
	teardownLease(context.Background(), stale)
}

func (m *sessionManager) ensureLease(ctx context.Context, ownerSessionID string, freshContext bool, verified *dist.VerificationResult) (*liveLease, error) {
	m.mu.Lock()
	existing := m.lease
	if existing != nil {
		alive := true
		if existing.launched != nil && existing.launched.Done != nil {
			select {
			case <-existing.launched.Done:
				alive = false
			default:
			}
		}
		if alive && !freshContext && existing.ownerSessionID == ownerSessionID {
			m.mu.Unlock()
			return existing, nil
		}
		m.lease = nil
		m.stopIdleTimerLocked()
	}
	m.mu.Unlock()

	if existing != nil {
		teardownLease(ctx, existing)
	}
	return m.startNewLease(ctx, ownerSessionID, verified)
}

func (m *sessionManager) setNavigated(lease *liveLease, currentURL string) {
	m.mu.Lock()
	if m.lease == lease && lease != nil {
		lease.navigated = true
		lease.currentURL = currentURL
	}
	m.mu.Unlock()
}

func (m *sessionManager) setCurrentURL(lease *liveLease, currentURL string) {
	m.mu.Lock()
	if m.lease == lease && lease != nil {
		lease.currentURL = currentURL
	}
	m.mu.Unlock()
}

func (m *sessionManager) currentURL(lease *liveLease) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lease == nil {
		return ""
	}
	return lease.currentURL
}

func (m *sessionManager) activeLeaseForSession(ownerSessionID string) (*liveLease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lease == nil || m.lease.ownerSessionID != ownerSessionID || !m.lease.navigated {
		return nil, Errorf(ErrorCodeNotFound, "no active navigated browser page in this session")
	}
	if m.lease.launched != nil && m.lease.launched.Done != nil {
		select {
		case <-m.lease.launched.Done:
			return nil, Errorf(ErrorCodeNotFound, "browser session has exited")
		default:
		}
	}
	return m.lease, nil
}

func (m *sessionManager) invalidateLease(ctx context.Context, gen uint64) {
	m.mu.Lock()
	if m.lease == nil || m.lease.generation != gen {
		m.mu.Unlock()
		return
	}
	broken := m.lease
	m.lease = nil
	m.stopIdleTimerLocked()
	m.mu.Unlock()
	teardownLease(ctx, broken)
}

func (m *sessionManager) startNewLease(ctx context.Context, ownerSessionID string, verified *dist.VerificationResult) (*liveLease, error) {
	tempDir, err := createPrivateBrowserTempDir()
	if err != nil {
		return nil, err
	}
	launched, err := m.launcher.Launch(ctx, &LaunchRequest{
		Executable:   verified.Executable,
		BundleDir:    verified.BundleDir,
		TempDir:      tempDir,
		AllowedPorts: slices.Clone(m.cfg.AllowedPorts),
		Limits:       m.cfg.SandboxLimits(0),
	})
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, translateError(err)
	}
	contextID, err := launched.Client.CreateBrowserContext(ctx)
	if err != nil {
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		return nil, translateError(err)
	}
	targetID, err := launched.Client.CreateTarget(ctx, contextID, "about:blank")
	if err != nil {
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		return nil, translateError(err)
	}
	cdpSessionID, err := launched.Client.AttachToTarget(ctx, targetID)
	if err != nil {
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		return nil, translateError(err)
	}
	if err := launched.Client.EnablePage(ctx, cdpSessionID); err != nil {
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		return nil, translateError(err)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		return nil, Errorf(ErrorCodeProcessFailed, "browser manager is closed")
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		return nil, translateQueueCancel(err)
	}
	m.generation++
	lease := &liveLease{
		generation:     m.generation,
		ownerSessionID: ownerSessionID,
		contextID:      contextID,
		targetID:       targetID,
		cdpSessionID:   cdpSessionID,
		tempDir:        tempDir,
		launched:       launched,
	}
	m.lease = lease
	m.mu.Unlock()
	return lease, nil
}

func (m *sessionManager) closeSession(ctx context.Context, callerSessionID string, allowAny bool) (closed bool, previous string) {
	m.mu.Lock()
	matchesActive := m.busy && (allowAny || (callerSessionID != "" && m.busyOwner == callerSessionID))
	matchesLease := m.lease != nil && (allowAny || (callerSessionID != "" && m.lease.ownerSessionID == callerSessionID))
	if !matchesActive && !matchesLease {
		m.mu.Unlock()
		return false, ""
	}
	var toTeardown *liveLease
	if matchesLease && m.lease != nil {
		if allowAny {
			previous = m.lease.ownerSessionID
		} else {
			previous = "self"
		}
		toTeardown = m.lease
		m.lease = nil
		m.stopIdleTimerLocked()
	}
	var waitCh chan struct{}
	var canceledOwner string
	if matchesActive {
		canceledOwner = m.busyOwner
		if previous == "" {
			if allowAny {
				previous = m.busyOwner
			} else {
				previous = "self"
			}
		}
		if m.busyCancel != nil {
			m.busyCancel()
		}
		waitCh = m.busyDone
	}
	m.mu.Unlock()

	if toTeardown != nil {
		teardownLease(ctx, toTeardown)
	}
	if waitCh != nil {
		select {
		case <-waitCh:
		case <-ctx.Done():
		}
		m.mu.Lock()
		if m.lease != nil && m.lease.ownerSessionID == canceledOwner {
			late := m.lease
			m.lease = nil
			m.stopIdleTimerLocked()
			m.mu.Unlock()
			teardownLease(ctx, late)
		} else {
			m.mu.Unlock()
		}
	}
	return true, previous
}

func (m *sessionManager) openIsolatedContext(ctx context.Context, spec *IsolatedSessionSpec, verified *dist.VerificationResult) (*IsolatedContext, error) {
	if spec == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "isolated session spec must not be nil")
	}
	if len(spec.AllowedHostPorts) == 0 && len(spec.AllowedHosts) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "isolated session requires at least one allowed host")
	}
	callCtx, release, err := m.acquireSlot(ctx, "__isolated__")
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	existing := m.lease
	m.lease = nil
	m.stopIdleTimerLocked()
	m.mu.Unlock()
	if existing != nil {
		teardownLease(ctx, existing)
	}

	tempDir, err := createPrivateBrowserTempDir()
	if err != nil {
		release()
		return nil, err
	}
	launched, err := m.launcher.Launch(callCtx, &LaunchRequest{
		Executable:           verified.Executable,
		BundleDir:            verified.BundleDir,
		TempDir:              tempDir,
		AllowedPorts:         slices.Clone(m.cfg.AllowedPorts),
		AllowedHosts:         slices.Clone(spec.AllowedHosts),
		AllowedHostPorts:     slices.Clone(spec.AllowedHostPorts),
		RequireHostAllowlist: true,
		Limits:               m.cfg.SandboxLimits(0),
	})
	if err != nil {
		_ = os.RemoveAll(tempDir)
		release()
		return nil, translateError(err)
	}
	cleanupOnErr := func(cause error) (*IsolatedContext, error) {
		_ = launched.Close()
		_ = os.RemoveAll(tempDir)
		release()
		return nil, translateError(cause)
	}
	contextID, err := launched.Client.CreateBrowserContext(callCtx)
	if err != nil {
		return cleanupOnErr(err)
	}
	targetID, err := launched.Client.CreateTarget(callCtx, contextID, "about:blank")
	if err != nil {
		return cleanupOnErr(err)
	}
	cdpSessionID, err := launched.Client.AttachToTarget(callCtx, targetID)
	if err != nil {
		return cleanupOnErr(err)
	}
	if err := launched.Client.EnablePage(callCtx, cdpSessionID); err != nil {
		return cleanupOnErr(err)
	}
	if err := launched.Client.SetDownloadBehavior(callCtx, contextID, "deny", ""); err != nil {
		return cleanupOnErr(err)
	}
	if len(spec.Cookies) > 0 {
		if err := launched.Client.SetCookies(callCtx, cdpSessionID, spec.Cookies); err != nil {
			return cleanupOnErr(err)
		}
	}
	var closeOnce sync.Once
	return &IsolatedContext{
		Client:    launched.Client,
		ContextID: contextID,
		TargetID:  targetID,
		SessionID: cdpSessionID,
		TempDir:   tempDir,
		Close: func() error {
			var closeErr error
			closeOnce.Do(func() {
				closeErr = launched.Close()
				_ = os.RemoveAll(tempDir)
				release()
			})
			return closeErr
		},
	}, nil
}

func (m *sessionManager) closeAll() {
	m.mu.Lock()
	m.closed = true
	m.stopIdleTimerLocked()
	if m.busyCancel != nil {
		m.busyCancel()
	}
	for _, w := range m.waiters {
		close(w.ready)
	}
	m.waiters = nil
	active := m.lease
	m.lease = nil
	m.mu.Unlock()
	if active != nil {
		teardownLease(context.Background(), active)
	}
}

func teardownLease(_ context.Context, lease *liveLease) {
	if lease == nil {
		return
	}
	if lease.launched != nil && lease.launched.Close != nil {
		_ = lease.launched.Close()
	}
	if lease.tempDir != "" {
		_ = os.RemoveAll(lease.tempDir)
	}
}

func createPrivateBrowserTempDir() (string, error) {
	dir, err := os.MkdirTemp("", "aura-browser-*")
	if err != nil {
		return "", Wrapf(ErrorCodeProcessFailed, err, "create private browser temp dir")
	}
	for _, sub := range []string{"home", "tmp", "config", "cache", "profile"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", Wrapf(ErrorCodeProcessFailed, err, "create browser subdir")
		}
	}
	return dir, nil
}

func translateQueueCancel(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return Wrapf(ErrorCodeTimeout, err, "browser queue wait timed out")
	}
	return Wrapf(ErrorCodeProcessFailed, err, "browser queue wait cancelled")
}

type sandboxLauncher struct {
	resolver  egress.Resolver
	telemetry *telemetryRecorder
}

func (l *sandboxLauncher) Launch(ctx context.Context, req *LaunchRequest) (*LaunchedBrowser, error) {
	profileDir := filepath.Join(req.TempDir, "profile")
	args, err := dist.BuildLaunchArgs(profileDir)
	if err != nil {
		return nil, err
	}
	if err := dist.ValidateLaunchArgs(args); err != nil {
		return nil, err
	}
	env, err := dist.CleanEnvironment(req.TempDir)
	if err != nil {
		return nil, err
	}
	proc, err := sandbox.LaunchBrowser(ctx, &sandbox.BrowserSpec{
		WorkingDir:     req.TempDir,
		ReadOnlyPaths:  []string{req.BundleDir},
		ReadWritePaths: []string{req.TempDir},
		AllowEnv:       env,
		Limits:         req.Limits,
		Command:        req.Executable,
		Args:           args,
	})
	if err != nil {
		return nil, translateError(err)
	}

	proxySrv, err := proxy.NewServer(&proxy.Policy{
		AllowedPorts:         req.AllowedPorts,
		AllowedHosts:         req.AllowedHosts,
		AllowedHostPorts:     req.AllowedHostPorts,
		RequireHostAllowlist: req.RequireHostAllowlist,
		Resolver:             l.resolver,
		OnEgress: func(outcome string) {
			l.telemetry.recordEgress(context.WithoutCancel(ctx), outcome)
		},
	})
	if err != nil {
		_ = proc.Close()
		return nil, translateError(err)
	}
	proxyCtx, proxyCancel := context.WithCancel(context.WithoutCancel(ctx))
	proxyDone := make(chan struct{})
	go func(ln net.Listener) {
		defer close(proxyDone)
		_ = proxySrv.Serve(proxyCtx, ln)
	}(proc.Listener())

	client, err := cdp.NewClient(proc.CDPWriter(), proc.CDPReader())
	if err != nil {
		proxyCancel()
		_ = proc.Close()
		<-proxyDone
		return nil, translateError(err)
	}

	var closeOnce sync.Once
	var closeErr error
	return &LaunchedBrowser{
		Client: client,
		Done:   proc.Done(),
		Close: func() error {
			closeOnce.Do(func() {
				proxyCancel()
				cErr := client.Close()
				pErr := proc.Close()
				<-proxyDone
				if cErr != nil && !errors.Is(cErr, io.ErrClosedPipe) {
					closeErr = cErr
				}
				if pErr != nil && closeErr == nil {
					closeErr = pErr
				}
			})
			return closeErr
		},
	}, nil
}
