package slack

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const RemediationReviewBot = "review-slack-bot"

const (
	faultNone          = ""
	faultRefUnresolved = "slack_ref_unresolved"
	faultUnauthorized  = "slack_unauthorized"
	faultUnreachable   = "slack_unreachable"

	maxRememberedTargets = 1024
	maxDeliverConcurrent = 8
)

var faultDetails = map[string]string{
	faultRefUnresolved: "slack reference does not resolve",
	faultUnauthorized:  "slack authentication was rejected",
	faultUnreachable:   "slack api or socket endpoint is unreachable",
}

type adapterState int32

const (
	stateDown adapterState = iota
	stateDegraded
	stateLive
)

var (
	_ runtimechannelhost.ChannelPort     = (*Adapter)(nil)
	_ runtimechannelhost.ChannelIdentity = (*Adapter)(nil)
	_ health.HealthProvider              = (*Adapter)(nil)
)

type EffectRunner interface {
	Execute(ctx context.Context, req *effect.PrepareRequest, provider effect.Provider) (*effect.Intent, error)
}

type SessionEnsurer interface {
	EnsureSession(ctx context.Context, sessionID, ownerID, agentID string) error
}

type MediaStore interface {
	Put(ctx context.Context, content io.Reader, meta *media.Meta) (media.Receipt, error)
}

type ArtifactOpener interface {
	Open(ctx context.Context, id string) (io.ReadCloser, storage.ArtifactMetadata, error)
}

type PersonaRouter interface {
	Resolve(scope *auraagent.RouteScope) (auraagent.RouteMatch, bool)
}

type Deps struct {
	Config        *Config
	Effects       EffectRunner
	Sessions      SessionEnsurer
	Dedupe        turnstore.DedupeStore
	Media         MediaStore
	Artifacts     ArtifactOpener
	PersonaRouter PersonaRouter
	SecretVault   *secret.Vault
	Logger        *slog.Logger
	APIBaseURL    string
	HTTPClient    *http.Client
	OnAdmitted    func(ctx context.Context, class principal.Class)
	OnDropped     func(ctx context.Context, reason string)
}

type Adapter struct {
	cfg           Config
	botTokenRef   secret.Reference
	appTokenRef   secret.Reference
	signingRef    secret.Reference
	vault         *secret.Vault
	effects       EffectRunner
	sessions      SessionEnsurer
	dedupe        turnstore.DedupeStore
	media         MediaStore
	artifacts     ArtifactOpener
	personaRouter PersonaRouter
	logger        *slog.Logger
	client        slackClient
	approvals     *approvalManager
	onAdmitted    func(ctx context.Context, class principal.Class)
	onDropped     func(ctx context.Context, reason string)

	dialSocket func(ctx context.Context, rawURL string) (socketConn, error)
	clock      func() time.Time
	sleepFn    func(ctx context.Context, d time.Duration) bool

	sinkMu sync.RWMutex
	sink   runtimeingress.IngressSink

	identityMu sync.RWMutex
	teamID     string
	selfUserID string

	targetsMu sync.RWMutex
	targets   map[string]replyReference

	deliverSem   chan struct{}
	webhookSlots chan struct{}

	state atomic.Int32
	fault atomic.Value
}

func New(deps *Deps) (*Adapter, error) {
	if deps == nil || deps.Config == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "slack config must not be nil")
	}
	if deps.Effects == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "slack effect runner must not be nil")
	}
	cfg := *deps.Config
	if err := cfg.Validate(); err != nil {
		return nil, fault.Wrap(ErrorCodeInvalidArgument, "slack config is invalid", err)
	}
	client, err := newAPIClient(deps.APIBaseURL, deps.HTTPClient)
	if err != nil {
		return nil, err
	}
	approvals, err := newApprovalManager()
	if err != nil {
		return nil, err
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	adapter := &Adapter{
		cfg:           cfg,
		botTokenRef:   cfg.BotTokenRef.Reference(),
		appTokenRef:   cfg.AppTokenRef.Reference(),
		signingRef:    cfg.SigningSecretRef.Reference(),
		vault:         deps.SecretVault,
		effects:       deps.Effects,
		sessions:      deps.Sessions,
		dedupe:        deps.Dedupe,
		media:         deps.Media,
		artifacts:     deps.Artifacts,
		personaRouter: deps.PersonaRouter,
		logger:        logger,
		client:        client,
		approvals:     approvals,
		onAdmitted:    deps.OnAdmitted,
		onDropped:     deps.OnDropped,
		teamID:        cfg.TeamID,
		targets:       make(map[string]replyReference),
		deliverSem:    make(chan struct{}, maxDeliverConcurrent),
		webhookSlots:  make(chan struct{}, webhookMaxInflight),
	}
	adapter.fault.Store(faultNone)
	return adapter, nil
}

func (a *Adapter) source() string {
	return ChannelNamePrefix + ":" + a.cfg.Instance
}

func (a *Adapter) ChannelName() string {
	return a.source()
}

func (a *Adapter) currentSink() runtimeingress.IngressSink {
	a.sinkMu.RLock()
	defer a.sinkMu.RUnlock()
	return a.sink
}

func (a *Adapter) setSink(sink runtimeingress.IngressSink) {
	a.sinkMu.Lock()
	defer a.sinkMu.Unlock()
	a.sink = sink
}

func (a *Adapter) Start(ctx context.Context, sink runtimeingress.IngressSink) error {
	if sink == nil {
		return fault.New(ErrorCodeInvalidArgument, "ingress sink must not be nil")
	}
	a.setSink(sink)
	defer func() {
		a.state.Store(int32(stateDown))
	}()
	if a.cfg.HTTPMode() {
		a.httpLoop(ctx)
		return nil
	}
	a.socketLoop(ctx)
	return nil
}

func (a *Adapter) Health(_ context.Context) runtimechannelhost.ChannelHealth {
	switch adapterState(a.state.Load()) {
	case stateLive:
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelHealthy,
			Detail: "slack " + a.cfg.Mode + " connected",
		}
	case stateDegraded:
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelDegraded,
			Detail: faultDetails[a.currentFault()],
		}
	default:
		detail := faultDetails[a.currentFault()]
		if detail == "" {
			detail = "slack " + a.cfg.Mode + " not connected"
		}
		return runtimechannelhost.ChannelHealth{
			Status: runtimechannelhost.ChannelDown,
			Detail: detail,
		}
	}
}

func (a *Adapter) Check(_ context.Context) []health.Finding {
	code := a.currentFault()
	if detail, ok := faultDetails[code]; ok {
		return []health.Finding{{
			Component:   ChannelNamePrefix,
			Code:        code,
			Status:      health.StatusDegraded,
			Severity:    health.SeverityWarning,
			Detail:      "slack instance " + a.cfg.Instance + ": " + detail,
			Remediation: RemediationReviewBot,
		}}
	}
	return nil
}

func (a *Adapter) HealthChecks() []health.RegisteredCheck {
	return []health.RegisteredCheck{{
		ID:          ChannelNamePrefix,
		Checker:     a,
		Remediation: RemediationReviewBot,
	}}
}

func (a *Adapter) markLive() {
	a.fault.Store(faultNone)
	a.state.Store(int32(stateLive))
}

func (a *Adapter) markDegraded(code string) {
	a.fault.Store(code)
	a.state.Store(int32(stateDegraded))
}

func (a *Adapter) currentFault() string {
	if v, ok := a.fault.Load().(string); ok {
		return v
	}
	return faultNone
}

func (a *Adapter) refreshIdentity(ctx context.Context) error {
	token, ok := a.botToken()
	if !ok {
		return fault.New(ErrorCodeUnauthorized, "slack bot token is unavailable")
	}
	callCtx, cancel := context.WithTimeout(ctx, apiCallTimeout)
	defer cancel()
	info, err := a.client.authTest(callCtx, token)
	if err != nil {
		return err
	}
	if a.cfg.TeamID != "" && info.TeamID != "" && info.TeamID != a.cfg.TeamID {
		return fault.New(ErrorCodeUnauthorized, "slack bot token workspace does not match configured team_id")
	}
	a.setIdentity(info.TeamID, info.UserID)
	return nil
}

func (a *Adapter) resolveSecret(ref secret.Reference) (string, bool) {
	if !ref.IsSet() {
		return "", false
	}
	var value string
	var err error
	if a.vault != nil {
		value, err = ref.ResolveWith(func(name string) (string, error) {
			raw := a.vault.Raw(name)
			if raw == "" {
				return "", fault.New(ErrorCodeUnauthorized, "vault secret is unavailable")
			}
			return raw, nil
		})
	} else {
		value, err = ref.Resolve()
	}
	if err != nil {
		return "", false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	return value, true
}

func (a *Adapter) botToken() (string, bool) {
	return a.resolveSecret(a.botTokenRef)
}

func (a *Adapter) appToken() (string, bool) {
	return a.resolveSecret(a.appTokenRef)
}

func (a *Adapter) signingSecret() (string, bool) {
	return a.resolveSecret(a.signingRef)
}
