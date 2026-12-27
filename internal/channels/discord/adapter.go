package discord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	coderws "github.com/coder/websocket"
	"golang.org/x/net/websocket"

	discordvoice "github.com/anggasct/aura/internal/channels/discord/voice"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	maxFrameBytes  = 1 << 20
	maxRestBytes   = 1 << 16
	writeTimeout   = 10 * time.Second
	restTimeout    = 10 * time.Second
	mediaTimeout   = 60 * time.Second
	helloTimeout   = 15 * time.Second
	backoffBase    = time.Second
	backoffMax     = time.Minute
	invalidWait    = 2 * time.Second
	readMultiplier = 2
	stableSession  = time.Minute
)

const (
	intakeQueueCap     = 128
	maxDeliverInflight = 8
	maxCommandInflight = 8
)

const discordRestBase = "https://discord.com/api/v10"

const RemediationReviewGateway = "review-gateway-resume"

type adapterState int32

const (
	stateDown adapterState = iota
	stateLive
	stateDegraded
)

var _ runtimechannelhost.ChannelPort = (*Adapter)(nil)

var _ runtimechannelhost.PresencePort = (*Adapter)(nil)

type PersonaRouter interface {
	Resolve(scope *auraagent.RouteScope) (auraagent.RouteMatch, bool)
	Personas() []string
	Persona(id string) (auraagent.Definition, bool)
	ServesPublic(channel, account string) bool
	ServesPersona(channel, account, persona string) bool
}

type threadRoute struct {
	parent  string
	persona string
}

type SpeechDeps struct {
	Intake          *speech.Intake
	STT             speech.SpeechToTextPort
	Artifacts       storage.ArtifactStore
	VoiceNotes      bool
	DefaultLanguage string
	FallbackToText  bool
}

type LiveVoiceDeps struct {
	Config       speech.DiscordLiveConfig
	VoiceNotes   speech.VoiceNotesConfig
	TTS          speech.TTSConfig
	STT          speech.SpeechToTextPort
	TTSPort      speech.TextToSpeechPort
	CodecFactory speech.OpusCodecFactory
	DialWS       func(ctx context.Context, rawURL string) (*coderws.Conn, error)
	DialUDP      func(ctx context.Context, addr string) (net.Conn, error)
}

type HaltedMessageRecorder interface {
	AppendSequenced(ctx context.Context, sessionID string, e *turn.Event) (uint64, error)
}

type Deps struct {
	Config                *Config
	Account               *Account
	Resumes               ResumeStore
	Effects               EffectRunner
	Media                 MediaStore
	Sessions              SessionEnsurer
	Logger                *slog.Logger
	SessionResolver       SessionResolver
	PersonaRouter         PersonaRouter
	PrincipalResolver     *principal.Resolver
	Commands              *command.Dispatcher
	SecretVault           *secret.Vault
	Vision                *vision.Service
	Speech                *SpeechDeps
	LiveVoice             *LiveVoiceDeps
	MediaClient           *http.Client
	Access                *access.Settings
	OwnerLocation         *time.Location
	Transport             http.RoundTripper
	OnAdmitted            func(context.Context, principal.Class)
	OnDropped             func(context.Context, string)
	ClarificationStore    durable.ClarificationStore
	ClarificationResolver durable.ClarificationResolver
	ReviewerUndo          approval.ReviewerUndoHandler
	ReminderAnswerer      ReminderAnswerer
	HaltGate              halt.Gate
	HaltedRecorder        HaltedMessageRecorder
}

type Adapters []*Adapter

var _ health.HealthProvider = Adapters(nil)

func (adapters Adapters) Check(ctx context.Context) []health.Finding {
	findings := make([]health.Finding, 0, len(adapters))
	for _, adapter := range adapters {
		findings = append(findings, adapter.Check(ctx)...)
	}
	return findings
}

func (adapters Adapters) HealthChecks() []health.RegisteredCheck {
	if len(adapters) == 0 {
		return nil
	}
	return []health.RegisteredCheck{{
		ID:          "discord",
		Checker:     adapters,
		Remediation: RemediationReviewGateway,
	}}
}

type Adapter struct {
	cfg                   *Config
	account               *Account
	tokenRef              secret.Reference
	digest                string
	resumes               ResumeStore
	logger                *slog.Logger
	sinkMu                sync.RWMutex
	sink                  runtimeingress.IngressSink
	dial                  func(ctx context.Context, url string) (*websocket.Conn, error)
	dialConn              func(ctx context.Context, url string) (*gatewayConn, error)
	gatewayURL            string
	restBase              string
	httpClient            *http.Client
	resumeURL             atomic.Value
	retryBase             time.Duration
	retryCap              time.Duration
	invalidDelay          time.Duration
	rateCap               time.Duration
	effects               EffectRunner
	media                 MediaStore
	sessions              SessionEnsurer
	resolver              SessionResolver
	router                PersonaRouter
	commands              *command.Dispatcher
	owners                *principal.Resolver
	reviewerUndo          approval.ReviewerUndoHandler
	reminderAnswer        ReminderAnswerer
	haltGate              halt.Gate
	haltedRecorder        HaltedMessageRecorder
	admitted              func(ctx context.Context, class principal.Class)
	dropped               func(ctx context.Context, reason string)
	images                atomic.Pointer[vision.Service]
	speech                *SpeechDeps
	liveVoice             *discordvoice.Manager
	liveVoiceDeps         *LiveVoiceDeps
	wsWriteMu             sync.Mutex
	activeWS              *websocket.Conn
	voiceWaitersMu        sync.Mutex
	voiceWaiters          map[string]*voiceHandshakeWaiter
	voiceIndMu            sync.Mutex
	voiceIndicators       map[string]voiceIndicatorRef
	mediaHTTP             *http.Client
	defaultMediaHTTP      *http.Client
	gate                  *editGate
	postedMu              sync.Mutex
	posted                map[string][]string
	threadsMu             sync.Mutex
	triggerThreads        map[string]string
	threadParents         map[string]threadRoute
	presenceMu            sync.Mutex
	presence              map[string]*presenceSession
	secretVault           *secret.Vault
	typingRefresh         time.Duration
	statusAfter           time.Duration
	elapsedTick           time.Duration
	deleteTimeout         time.Duration
	holdMu                sync.Mutex
	holds                 map[string]time.Time
	latestDM              latestInbound
	durableStore          durable.ApprovalCardStore
	durableResolver       durable.ApprovalResolver
	approvals             *approval.Registry
	stops                 *approval.Registry
	clarificationStore    durable.ClarificationStore
	clarificationResolver durable.ClarificationResolver
	ownerQuestionResolver kitclarify.OwnerQuestionResolver
	ownerQuestionsMu      sync.Mutex
	ownerQuestions        map[string]*discordOwnerQuestion
	ownerQuestionByMsg    map[string]string
	ownerQuestionAwait    map[string]string
	ownerLoc              *time.Location
	proposalTTL           time.Duration
	proposalSettled       func()
	now                   func() time.Time
	targetsMu             sync.Mutex
	targets               map[string]approvalBinding
	access                AccessSettings
	ownerDMsMu            sync.Mutex
	ownerDMs              map[string]string
	deliverSem            chan struct{}
	cmdSem                chan struct{}
	cmdWG                 sync.WaitGroup
	cmdStopMu             sync.RWMutex
	cmdStop               chan struct{}
	cmdStopping           bool
	cmdKeysMu             sync.Mutex
	cmdKeys               map[string]chan struct{}
	selfID                string
	selfIDAtom            atomic.Value
	selfName              string
	sessionID             string
	sequence              atomic.Int64
	hasSeq                atomic.Bool
	state                 atomic.Int32
	gapMu                 sync.Mutex
	gapActive             bool
	sessionHealthy        bool
	healthySince          time.Time
	botCoalescer          *access.Coalescer[*runtimeingress.IngressEnvelope]
}

func (a *Adapter) activeSession(ctx context.Context, conversationKey string) (string, error) {
	if a.resolver == nil {
		return conversationKey, nil
	}
	active, err := a.resolver.ActiveSession(ctx, conversationKey)
	if err != nil {
		return "", fmt.Errorf("resolve conversation session: %w", err)
	}
	if active == "" {
		return conversationKey, nil
	}
	return active, nil
}

func (a *Adapter) Account() string {
	if a == nil || a.account == nil {
		return ""
	}
	return a.account.Name
}

func (a *Adapter) source() string {
	return "discord:" + a.account.Name
}

func (a *Adapter) visionService() *vision.Service {
	if a == nil {
		return nil
	}
	return a.images.Load()
}

func New(deps *Deps) (*Adapter, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "discord deps must not be nil")
	}
	if deps.Config == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "discord config must not be nil")
	}
	if deps.Account == nil || deps.Account.Name == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "discord account must not be nil or unnamed")
	}
	if deps.Resumes == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "resume store must not be nil")
	}
	if deps.Effects == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "effect runner must not be nil")
	}
	if deps.Media == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "media store must not be nil")
	}
	if deps.Sessions == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "session ensurer must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	tokenRef, err := parseTokenRef(deps.Account.BotTokenRef)
	if err != nil {
		return nil, err
	}
	approvals, err := approval.NewRegistry()
	if err != nil {
		return nil, fault.Wrap(ErrorCodeConnectionFailed, "approval token key is unavailable", err)
	}
	stops, err := approval.NewRegistry()
	if err != nil {
		return nil, fault.Wrap(ErrorCodeConnectionFailed, "stop token key is unavailable", err)
	}
	adapter := &Adapter{
		cfg:                   deps.Config,
		account:               deps.Account,
		tokenRef:              tokenRef,
		digest:                digestDiscordConfig(deps.Config, deps.Account, requiredIntents),
		resumes:               deps.Resumes,
		effects:               deps.Effects,
		media:                 deps.Media,
		sessions:              deps.Sessions,
		logger:                logger,
		resolver:              deps.SessionResolver,
		haltGate:              deps.HaltGate,
		haltedRecorder:        deps.HaltedRecorder,
		router:                deps.PersonaRouter,
		owners:                deps.PrincipalResolver,
		commands:              deps.Commands,
		secretVault:           deps.SecretVault,
		admitted:              deps.OnAdmitted,
		dropped:               deps.OnDropped,
		clarificationStore:    deps.ClarificationStore,
		clarificationResolver: deps.ClarificationResolver,
		gatewayURL:            gatewayURL,
		restBase:              discordRestBase,
		httpClient:            &http.Client{Timeout: mediaTimeout, Transport: deps.Transport},
		speech:                deps.Speech,
		liveVoiceDeps:         deps.LiveVoice,
		voiceWaiters:          map[string]*voiceHandshakeWaiter{},
		voiceIndicators:       map[string]voiceIndicatorRef{},
		mediaHTTP:             deps.MediaClient,
		defaultMediaHTTP:      egress.NewAPIClient(nil),
		gate:                  newEditGate(time.Duration(deps.Config.MinEditInterval)),
		posted:                map[string][]string{},
		holds:                 map[string]time.Time{},
		approvals:             approvals,
		stops:                 stops,
		ownerLoc:              deps.OwnerLocation,
		proposalTTL:           approval.ProposalCardTTL,
		targets:               map[string]approvalBinding{},
		ownerDMs:              map[string]string{},
		triggerThreads:        map[string]string{},
		threadParents:         map[string]threadRoute{},
		deliverSem:            make(chan struct{}, maxDeliverInflight),
		cmdSem:                make(chan struct{}, maxCommandInflight),
		cmdKeys:               map[string]chan struct{}{},
		retryBase:             backoffBase,
		retryCap:              backoffMax,
		invalidDelay:          invalidWait,
		rateCap:               rateLimitCap,
	}
	if deps.LiveVoice != nil && deps.LiveVoice.Config.Enabled {
		adapter.liveVoice = discordvoice.NewManager(&deps.LiveVoice.Config, logger)
	}
	adapter.digest = digestDiscordConfig(deps.Config, deps.Account, adapter.gatewayIntents())
	if deps.Vision != nil {
		adapter.images.Store(deps.Vision)
	}
	if deps.Access != nil {
		adapter.access = *deps.Access
	}
	adapter.reviewerUndo = deps.ReviewerUndo
	adapter.reminderAnswer = deps.ReminderAnswerer
	adapter.state.Store(int32(stateDown))
	adapter.botCoalescer = access.NewCoalescer(adapter.flushCoalescedBotMessage)
	return adapter, nil
}

func parseTokenRef(ref secret.Ref) (secret.Reference, error) {
	if ref.IsZero() {
		return secret.Reference{}, fault.New(ErrorCodeInvalidArgument, "bot token reference must use env:// or file://")
	}
	return ref.Reference(), nil
}

func digestDiscordConfig(cfg *Config, account *Account, intents int) string {
	ids := make([]string, 0, len(account.AllowedUserIDs)+len(account.AllowedGuildIDs)+len(account.AllowedChannelIDs))
	ids = append(ids, account.AllowedUserIDs...)
	ids = append(ids, account.AllowedGuildIDs...)
	ids = append(ids, account.AllowedChannelIDs...)
	slices.Sort(ids)
	digest := sha256.New()
	_, _ = fmt.Fprintf(digest, "%s|%d|%t|%d|%d|", account.Name, intents, account.AcceptDMs, int64(cfg.MinEditInterval), cfg.MaxAttachmentBytes)
	for _, id := range ids {
		_, _ = fmt.Fprintf(digest, "%s|", id)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func (a *Adapter) setSink(sink runtimeingress.IngressSink) {
	a.sinkMu.Lock()
	a.sink = sink
	a.sinkMu.Unlock()
}

func (a *Adapter) ingressSink() runtimeingress.IngressSink {
	if a == nil {
		return nil
	}
	a.sinkMu.RLock()
	sink := a.sink
	a.sinkMu.RUnlock()
	return sink
}

func (a *Adapter) Start(ctx context.Context, sink runtimeingress.IngressSink) error {
	if sink == nil {
		return fault.New(ErrorCodeInvalidArgument, "ingress sink must not be nil")
	}
	a.setSink(sink)
	stop := make(chan struct{})
	var stopOnce sync.Once
	closeStop := func() { stopOnce.Do(func() { close(stop) }) }
	a.setCommandStop(stop)
	watchDone := make(chan struct{})
	var watchWG sync.WaitGroup
	watchWG.Go(func() {
		select {
		case <-ctx.Done():
			closeStop()
		case <-watchDone:
		}
	})
	defer func() {
		if a.botCoalescer != nil {
			a.botCoalescer.Stop()
		}
		a.closeLiveVoice("shutdown")
		close(watchDone)
		watchWG.Wait()
		closeStop()
		a.beginCommandDrain()
		a.cmdWG.Wait()
		a.clearCommandStop()
	}()
	a.connectLoop(ctx)
	return nil
}

func (a *Adapter) WaitCommands() {
	if a == nil {
		return
	}
	a.cmdWG.Wait()
}

func (a *Adapter) setCommandStop(stop chan struct{}) {
	a.cmdStopMu.Lock()
	a.cmdStop = stop
	a.cmdStopping = false
	a.cmdStopMu.Unlock()
}

func (a *Adapter) beginCommandDrain() {
	a.cmdStopMu.Lock()
	a.cmdStopping = true
	a.cmdStopMu.Unlock()
}

func (a *Adapter) clearCommandStop() {
	a.cmdStopMu.Lock()
	a.cmdStop = nil
	a.cmdStopping = false
	a.cmdStopMu.Unlock()
}

func (a *Adapter) spawnLongRunningCommand(callCtx context.Context, fn func(context.Context)) bool {
	a.cmdStopMu.RLock()
	if a.cmdStopping {
		a.cmdStopMu.RUnlock()
		return false
	}
	stop := a.cmdStop
	runCtx, cancel := context.WithCancel(context.WithoutCancel(callCtx))
	if stop != nil {
		go func() {
			select {
			case <-stop:
				cancel()
			case <-runCtx.Done():
			}
		}()
	}
	a.cmdWG.Add(1)
	a.cmdStopMu.RUnlock()
	go func() {
		defer a.cmdWG.Done()
		defer cancel()
		fn(runCtx)
	}()
	return true
}

func (a *Adapter) acquireCommandKey(ctx context.Context, key string) (func(), error) {
	for {
		a.cmdKeysMu.Lock()
		if a.cmdKeys == nil {
			a.cmdKeys = map[string]chan struct{}{}
		}
		wait, busy := a.cmdKeys[key]
		if !busy {
			done := make(chan struct{})
			a.cmdKeys[key] = done
			a.cmdKeysMu.Unlock()
			return func() {
				a.cmdKeysMu.Lock()
				delete(a.cmdKeys, key)
				close(done)
				a.cmdKeysMu.Unlock()
			}, nil
		}
		a.cmdKeysMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (a *Adapter) ChannelName() string {
	return a.source()
}

func (a *Adapter) postedMessages(key string) ([]string, bool) {
	a.postedMu.Lock()
	defer a.postedMu.Unlock()
	ids, ok := a.posted[key]
	if !ok {
		return nil, false
	}
	kept := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" {
			kept = append(kept, id)
		}
	}
	return kept, len(kept) > 0
}

func (a *Adapter) rememberPosted(key string, ids []string) {
	a.postedMu.Lock()
	defer a.postedMu.Unlock()
	if len(a.posted) >= maxTrackedDeliveries {
		for drop := range a.posted {
			delete(a.posted, drop)
			break
		}
	}
	a.posted[key] = ids
}

func (a *Adapter) gapClearWindow() time.Duration {
	if a.cfg != nil && a.cfg.GapClearWindow > 0 {
		return time.Duration(a.cfg.GapClearWindow)
	}
	return defaultGapClearWindow
}

func (a *Adapter) Health(ctx context.Context) runtimechannelhost.ChannelHealth {
	a.maybeClearGap(ctx)
	switch adapterState(a.state.Load()) {
	case stateLive:
		return runtimechannelhost.ChannelHealth{Status: runtimechannelhost.ChannelHealthy, Detail: "streaming"}
	case stateDegraded:
		return runtimechannelhost.ChannelHealth{Status: runtimechannelhost.ChannelDegraded, Detail: "resume gap observed"}
	default:
		return runtimechannelhost.ChannelHealth{Status: runtimechannelhost.ChannelDown, Detail: "not connected"}
	}
}

func (a *Adapter) Check(ctx context.Context) []health.Finding {
	a.maybeClearGap(ctx)
	a.gapMu.Lock()
	degraded := a.gapActive
	a.gapMu.Unlock()
	if degraded {
		return []health.Finding{{
			ID:          "discord/" + a.account.Name,
			Component:   "discord",
			Code:        "possible_ingress_gap",
			Status:      health.StatusDegraded,
			Severity:    health.SeverityWarning,
			Detail:      "discord gateway for account " + a.account.Name + " resumed without continuity; some events may be missing",
			Remediation: RemediationReviewGateway,
		}}
	}
	return []health.Finding{{
		ID:        "discord/" + a.account.Name,
		Component: "discord",
		Code:      "ok",
		Status:    health.StatusUp,
		Severity:  health.SeverityInfo,
		Detail:    "discord gateway continuity healthy for account " + a.account.Name,
	}}
}

func (a *Adapter) markGap(ctx context.Context) {
	a.gapMu.Lock()
	a.gapActive = true
	a.sessionHealthy = false
	a.healthySince = time.Time{}
	a.state.Store(int32(stateDegraded))
	a.gapMu.Unlock()
	a.logger.WarnContext(ctx, "gateway continuity gap", "component", "discord", "account", a.account.Name)
}

func (a *Adapter) markSessionHealthy() {
	a.gapMu.Lock()
	a.sessionHealthy = true
	if a.gapActive {
		if a.healthySince.IsZero() {
			a.healthySince = a.clockNow()
		}
	} else {
		a.state.Store(int32(stateLive))
	}
	a.gapMu.Unlock()
}

func (a *Adapter) markSessionDisconnected() {
	a.gapMu.Lock()
	a.sessionHealthy = false
	a.healthySince = time.Time{}
	a.gapMu.Unlock()
}

func (a *Adapter) maybeClearGap(ctx context.Context) {
	window := a.gapClearWindow()
	a.gapMu.Lock()
	if !a.gapActive || !a.sessionHealthy || a.healthySince.IsZero() {
		a.gapMu.Unlock()
		return
	}
	if a.clockNow().Sub(a.healthySince) < window {
		a.gapMu.Unlock()
		return
	}
	a.gapActive = false
	a.healthySince = time.Time{}
	a.state.Store(int32(stateLive))
	a.gapMu.Unlock()
	a.logger.InfoContext(ctx, "gateway continuity gap cleared", "component", "discord", "account", a.account.Name, "clear_window", window.String())
}
