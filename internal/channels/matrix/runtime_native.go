package matrix

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	maxDeliverInflight      = 8
	maxUndecryptablePending = 128
	maxHealthFindings       = 32
	syncBackoffBase         = time.Second
)

type adapterState int32

const (
	stateDown adapterState = iota
	stateLive
	stateDegraded
)

var (
	_ runtimechannelhost.ChannelPort = (*Adapter)(nil)
	_ effect.Reconciler              = (*Adapter)(nil)
)

type undecryptableEntry struct {
	roomID string
	event  RoomEvent
}

type Adapter struct {
	cfg          *Config
	tokenRef     secret.Reference
	refreshRef   secret.Reference
	recoveryRef  secret.Reference
	vault        *secret.Vault
	store        *Store
	crypto       *CryptoMachine
	client       *client
	effects      EffectRunner
	sessions     SessionEnsurer
	resolver     SessionResolver
	owners       *principal.Resolver
	media        MediaStore
	mediaTempDir string
	logger       *slog.Logger
	now          func() time.Time
	onAdmitted   func(ctx context.Context, class principal.Class)
	onDropped    func(ctx context.Context, reason string)
	allowedUsers map[string]bool
	allowedRooms map[string]bool

	state      atomic.Int32
	deliverSem chan struct{}
	deliverWG  sync.WaitGroup
	retryBase  time.Duration

	mu             sync.Mutex
	refreshedToken string
	findings       []health.Finding
	undecryptable  map[string][]undecryptableEntry
	undecryptCount int
	stopping       bool
	closed         bool
}

func ProbeNative() NativeProbeResult {
	return NativeProbeResult{
		Compiled:        true,
		Available:       true,
		ProtocolVersion: SupportedProtocolVersion,
		CryptoVersion:   SupportedCryptoVersion,
		Provenance:      NativeImplementationOrigin,
	}
}

func New(ctx context.Context, deps *Deps) (*Adapter, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "matrix context must not be nil")
	}
	if deps == nil || deps.Config == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "matrix dependencies and config must not be nil")
	}
	if err := deps.Config.Validate(); err != nil {
		return nil, fault.Wrap(ErrorCodeConfigInvalid, "matrix configuration is invalid", err)
	}
	if !deps.Config.RequireVerifiedDevices {
		return nil, fault.New(ErrorCodeConfigInvalid, "verified devices are mandatory for matrix gateway")
	}
	dbPath := deps.StoreDBPath
	if dbPath == "" {
		if deps.DataDir == "" {
			return nil, fault.New(ErrorCodeInvalidArgument, "matrix data directory or store path is required")
		}
		dbPath = filepath.Join(deps.DataDir, "matrix_e2ee.db")
	}
	mediaTempDir := filepath.Join(filepath.Dir(dbPath), "matrix_media_tmp")
	if err := os.MkdirAll(mediaTempDir, 0o700); err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "create matrix media temp directory", err)
	}
	sweepMediaTempDir(mediaTempDir)

	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	tokenRef := deps.Config.AccessTokenRef.Reference()
	refreshRef := deps.Config.RefreshTokenRef.Reference()
	recoveryRef := deps.Config.RecoveryKeyRef.Reference()

	masterKey, err := resolveStoreKey(tokenRef, recoveryRef, deps.SecretVault, deps.Config.Instance)
	if err != nil {
		return nil, err
	}
	defer clear(masterKey)

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	store, err := OpenStore(initCtx, dbPath, deps.Config.Instance, masterKey)
	if err != nil {
		return nil, err
	}
	cryptoMachine, err := NewCryptoMachine(initCtx, store, deps.Config.UserID, deps.Config.DeviceID, nowFn())
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	httpClient, err := newClient(deps.Config.Homeserver, deps.Config.AllowedMediaOrigins, deps.Transport, time.Duration(deps.Config.SyncMaxBackoff))
	if err != nil {
		_ = store.Close()
		return nil, err
	}

	allowedUsers := make(map[string]bool, len(deps.Config.AllowedUserIDs))
	for _, uid := range deps.Config.AllowedUserIDs {
		allowedUsers[uid] = true
	}
	allowedRooms := make(map[string]bool, len(deps.Config.AllowedRoomIDs))
	for _, rid := range deps.Config.AllowedRoomIDs {
		allowedRooms[rid] = true
	}

	cfgCopy := *deps.Config
	return &Adapter{
		cfg:           &cfgCopy,
		tokenRef:      tokenRef,
		refreshRef:    refreshRef,
		recoveryRef:   recoveryRef,
		vault:         deps.SecretVault,
		store:         store,
		crypto:        cryptoMachine,
		client:        httpClient,
		effects:       deps.Effects,
		sessions:      deps.Sessions,
		resolver:      deps.SessionResolver,
		owners:        deps.PrincipalResolver,
		media:         deps.Media,
		mediaTempDir:  mediaTempDir,
		logger:        logger,
		now:           nowFn,
		onAdmitted:    deps.OnAdmitted,
		onDropped:     deps.OnDropped,
		allowedUsers:  allowedUsers,
		allowedRooms:  allowedRooms,
		deliverSem:    make(chan struct{}, maxDeliverInflight),
		retryBase:     syncBackoffBase,
		undecryptable: make(map[string][]undecryptableEntry),
	}, nil
}

func resolveStoreKey(tokenRef, recoveryRef secret.Reference, vault *secret.Vault, instance string) ([]byte, error) {
	if recoveryRef.IsSet() {
		raw, err := resolveSecret(recoveryRef, vault)
		if err != nil {
			return nil, fault.Wrap(ErrorCodeAuthFailed, "matrix recovery key reference could not be resolved", err)
		}
		sum := sha256.Sum256([]byte("recovery|" + instance + "|" + raw))
		return sum[:], nil
	}
	if tokenRef.IsSet() {
		raw, err := resolveSecret(tokenRef, vault)
		if err != nil {
			return nil, fault.Wrap(ErrorCodeAuthFailed, "matrix access token reference could not be resolved", err)
		}
		sum := sha256.Sum256([]byte("token|" + instance + "|" + raw))
		return sum[:], nil
	}
	return nil, fault.New(ErrorCodeAuthFailed, "matrix secret reference is required")
}

func resolveSecret(ref secret.Reference, vault *secret.Vault) (string, error) {
	if !ref.IsSet() {
		return "", fault.New(ErrorCodeAuthFailed, "secret reference is empty")
	}
	if vault != nil {
		return ref.ResolveWith(func(name string) (string, error) {
			if raw := vault.Raw(name); raw != "" {
				return raw, nil
			}
			return "", fault.New(ErrorCodeAuthFailed, "secret reference not found in vault")
		})
	}
	return ref.Resolve()
}

func (a *Adapter) accessToken() (string, error) {
	a.mu.Lock()
	cached := a.refreshedToken
	a.mu.Unlock()
	if cached != "" {
		return cached, nil
	}
	tok, err := resolveSecret(a.tokenRef, a.vault)
	if err != nil || tok == "" {
		return "", fault.Wrap(ErrorCodeAuthFailed, "matrix access token is unavailable", err)
	}
	return tok, nil
}

func (a *Adapter) tryRefreshAccessToken(ctx context.Context) (string, bool) {
	if !a.refreshRef.IsSet() {
		return "", false
	}
	refreshTok, err := resolveSecret(a.refreshRef, a.vault)
	if err != nil || refreshTok == "" {
		return "", false
	}
	resp, err := a.client.RefreshAccessToken(ctx, refreshTok)
	if err != nil || resp.AccessToken == "" {
		return "", false
	}
	a.mu.Lock()
	a.refreshedToken = resp.AccessToken
	a.mu.Unlock()
	return resp.AccessToken, true
}

func sweepMediaTempDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "matrix-enc-") || strings.HasPrefix(name, "matrix-dec-") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func (a *Adapter) Crypto() *CryptoMachine {
	return a.crypto
}

func (a *Adapter) Store() *Store {
	return a.store
}

func (a *Adapter) Start(ctx context.Context, sink runtimeingress.IngressSink) error {
	if sink == nil {
		return fault.New(ErrorCodeInvalidArgument, "ingress sink must not be nil")
	}
	if a.store.IsLocked() {
		return fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	token, err := a.accessToken()
	if err != nil {
		a.recordFinding(health.SeverityCritical, "matrix_auth_unavailable", "matrix access token reference could not be resolved")
		a.state.Store(int32(stateDown))
		return err
	}
	if err := a.client.CheckVersions(ctx); err != nil {
		a.recordFinding(health.SeverityCritical, "matrix_protocol_unsupported", "homeserver protocol version check failed")
		a.state.Store(int32(stateDown))
		return err
	}
	who, err := a.client.WhoAmI(ctx, token)
	if err != nil && fault.HasCode(err, ErrorCodeAuthFailed) {
		if refreshed, ok := a.tryRefreshAccessToken(ctx); ok {
			who, err = a.client.WhoAmI(ctx, refreshed)
		}
	}
	if err != nil {
		a.recordFinding(health.SeverityCritical, "matrix_auth_failed", "homeserver rejected configured access token")
		a.state.Store(int32(stateDown))
		return err
	}
	if who.UserID != a.cfg.UserID || who.DeviceID != a.cfg.DeviceID {
		a.recordFinding(health.SeverityCritical, "matrix_identity_mismatch", "homeserver identity does not match configured user or device")
		a.state.Store(int32(stateDown))
		return fault.New(ErrorCodeAuthFailed, "homeserver identity does not match configured user or device")
	}

	a.state.Store(int32(stateLive))
	a.logger.InfoContext(ctx, "matrix gateway started", "component", ProviderName, "status", "live")
	defer func() {
		a.state.Store(int32(stateDown))
		a.mu.Lock()
		a.stopping = true
		a.mu.Unlock()
		a.deliverWG.Wait()
		sweepMediaTempDir(a.mediaTempDir)
		a.store.Lock()
		a.logger.InfoContext(ctx, "matrix gateway stopped", "component", ProviderName, "status", "stopped")
	}()

	return a.runSyncLoop(ctx, sink)
}

func (a *Adapter) Health(ctx context.Context) runtimechannelhost.ChannelHealth {
	_ = ctx
	if a == nil || a.store == nil || a.store.IsLocked() {
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelDown,
			Detail: "matrix crypto store is locked or closed",
		}
	}
	switch adapterState(a.state.Load()) {
	case stateLive:
		a.mu.Lock()
		hasFindings := len(a.findings) > 0
		a.mu.Unlock()
		if hasFindings {
			return runtimechannelhost.ChannelHealth{
				Status: runtimechannelhost.ChannelDegraded,
				Detail: "matrix gateway is running with security or sync findings",
			}
		}
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelHealthy,
			Detail: "matrix encrypted sync is active",
		}
	case stateDegraded:
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelDegraded,
			Detail: "matrix gateway is retrying after transient error",
		}
	default:
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelDown,
			Detail: "matrix gateway is not running",
		}
	}
}

func (a *Adapter) Check(ctx context.Context) []health.Finding {
	_ = ctx
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]health.Finding, len(a.findings))
	copy(out, a.findings)
	return out
}

func (a *Adapter) recordFinding(severity health.Severity, code, detail string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.findings {
		if a.findings[i].Code == code {
			a.findings[i].Severity = severity
			a.findings[i].Detail = detail
			return
		}
	}
	if len(a.findings) >= maxHealthFindings {
		a.findings = a.findings[1:]
	}
	status := health.StatusDegraded
	if severity == health.SeverityCritical {
		status = health.StatusDown
	}
	a.findings = append(a.findings, health.Finding{
		Component:   ProviderName,
		Status:      status,
		Severity:    severity,
		Code:        code,
		Detail:      detail,
		Remediation: RemediationReviewE2EE,
	})
}

func (a *Adapter) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.stopping = true
	a.closed = true
	a.mu.Unlock()
	a.deliverWG.Wait()
	sweepMediaTempDir(a.mediaTempDir)
	if a.store != nil {
		return a.store.Close()
	}
	return nil
}
