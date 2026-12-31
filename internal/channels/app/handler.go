package appchannel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	maxJSONBodyBytes          = 1 << 20
	defaultSessionEventsLimit = 100
	maxSessionEventsLimit     = 500
	publicRatePerMin          = 30
	pairStatusRatePerMin      = 90
	globalPairRatePerMin      = 60
)

type SessionStore interface {
	Create(ctx context.Context, sess *turn.Session) error
	Get(ctx context.Context, sessionID string) (turn.Session, error)
	ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error)
	ListEventsPage(ctx context.Context, filter turnstore.ListEventsFilter) (turnstore.ListEventsPage, error)
	ListOwnerSessions(ctx context.Context, filter *turnstore.ListSessionsFilter) (turnstore.ListSessionsPage, error)
	LatestSessionSequence(ctx context.Context, sessionID string) (uint64, error)
	ForkSession(ctx context.Context, req *turnstore.ForkRequest) (*turnstore.ForkResult, error)
	SetSessionDeliveryMode(ctx context.Context, sessionID string, mode turn.DeliveryMode) error
	SetSessionTitle(ctx context.Context, sessionID, title string, manual bool) (updated bool, saved string, err error)
	SetSessionProject(ctx context.Context, ownerID, sessionID, projectID string) error
	SetSessionSecurityModes(ctx context.Context, req *turnstore.SetSessionSecurityModesRequest) (turnstore.SessionSecurityModes, error)
	SetSessionOptions(ctx context.Context, req *turnstore.SetSessionOptionsRequest) (turn.SessionOptions, error)
	DeleteOwnerSession(ctx context.Context, req *turnstore.DeleteSessionRequest) (turnstore.DeleteSessionResult, error)
}

type SubmitResult struct {
	TurnID  string
	Steered bool
	SteerID string
}

type TurnSubmitter interface {
	Submit(ctx context.Context, req *turn.TurnRequest) (SubmitResult, error)
	Cancel(ctx context.Context, sessionID string) (bool, error)
	HasActiveTurn(ctx context.Context, sessionID string) (bool, error)
	ActiveSessionIDs(ctx context.Context) ([]string, error)
}

type PersonaSummary struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Description    string         `json:"description,omitempty"`
	Instructions   string         `json:"instructions,omitempty"`
	BuiltInRules   string         `json:"built_in_rules,omitempty"`
	UseWhen        string         `json:"use_when,omitempty"`
	LastUsedAt     string         `json:"last_used_at,omitempty"`
	IsDefault      bool           `json:"is_default"`
	IsBuiltin      bool           `json:"is_builtin"`
	IsCustomized   bool           `json:"is_customized"`
	Enabled        bool           `json:"enabled"`
	ShowInChat     bool           `json:"show_in_chat"`
	ToolsInherited bool           `json:"tools_inherited,omitempty"`
	ModelRoute     string         `json:"model_route,omitempty"`
	Audience       string         `json:"audience,omitempty"`
	BudgetTokens   int            `json:"budget_tokens,omitempty"`
	Tools          []string       `json:"tools,omitempty"`
	Plugins        []string       `json:"plugins,omitempty"`
	Knowledge      []string       `json:"knowledge,omitempty"`
	PrincipalTools []string       `json:"principal_tools,omitempty"`
	PublicTools    []string       `json:"public_tools,omitempty"`
	Avatar         *AvatarSummary `json:"avatar,omitempty"`
}

type PersonaLookup interface {
	HasAgent(agentID string) bool
	DefaultAgentID() string
	ListPersonas() []PersonaSummary
}

type OwnerHaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type StreamFrameHandler func(ctx context.Context, dev *appdevice.Device, frame *turn.HubFrame) error

type HandlerOptions struct {
	Config                *Config
	DefaultDeliveryMode   turn.DeliveryMode
	Identity              *appdevice.ServerIdentity
	VAPIDKey              *appdevice.VAPIDKey
	BootID                string
	Store                 *appdevice.Store
	PushDispatcher        *appdevice.PushDispatcher
	LivePushConfig        func() PushConfig
	PushGatewayURL        func() string
	OnPhoneBackgrounded   func(ctx context.Context, ownerID, deviceID string)
	Sessions              SessionStore
	Turns                 TurnSubmitter
	Personas              PersonaLookup
	PersonaCatalog        PersonaCapabilitiesCatalogProvider
	PluginsHub            PluginsHubProvider
	Apps                  AppsProvider
	OwnerHaltGate         OwnerHaltGate
	Hub                   *turn.SessionHub
	ApprovalCards         durable.ApprovalCardStore
	ApprovalResolver      durable.ApprovalResolver
	ClarificationStore    durable.ClarificationStore
	ClarificationResolver durable.ClarificationResolver
	Attachments           *AttachmentDeps
	RealtimeSpeech        speech.RealtimeSpeechPort
	Talk                  TalkService
	Telephony             TelephonyService
	Avatar                AvatarService
	Meetings              MeetingService
	MeetingHandler        StreamFrameHandler
	EgressResolver        egress.Resolver
	CheckAddressClient    *http.Client
	OnPairingOpened       func(ctx context.Context, card *durable.ApprovalCard)
	OnPairingCancelled    func(ctx context.Context, card *durable.ApprovalCard)
	Canvas                CanvasService
	CanvasHandler         StreamFrameHandler
	Views                 ViewsService
	Images                imagegen.Service
	Nodes                 NodeService
	NodeHandler           StreamFrameHandler
	NodeLifecycle         NodeLifecycleHandler
	Desktop               DesktopService
	Reviewer              ReviewerControl
	Commands              *command.Dispatcher
	CommandEffects        chatcommand.Effects
	Skills                command.Skills
	Operations            OperationProjection
	Activity              ActivityService
	Team                  TeamService
	StaffClarifications   StaffClarificationService
	Inbox                 InboxService
	InboxEffects          InboxEffects
	MemoryPage            MemoryPageService
	ActivityEmitter       *ActivityEmitter
	OnInboxChanged        func(ctx context.Context, ownerID string)
	ConfigControl         ConfigControl
	UsageSummary          UsageSummaryService
	APIKeys               APIKeyManager
	Diagnostics           DiagnosticsService
	WebAuthn              WebAuthnService
	SetupControl          SetupControl
	Purchases             PurchasesService
	SmartHome             SmartHomeService
	AmbientHome           AmbientHomeService
	RuntimeMeta           RuntimeMetaProvider
	SystemUpdate          SystemUpdateService
	MinClientVersions     map[string]string
	Projects              *workspace.ProjectStore
	SecurityPolicy        *security.Policy
	HaltGate              halt.Gate
	Safety                SafetyService
	Limits                LimitsService
	Estate                EstateService
	Agents                AgentsService
	ChatOptions           ChatOptionsCatalog
	RemoteWorkspace       RemoteWorkspaceReader
	WorkspaceRoot         string
	WorkspaceCheckpoints  WorkspaceCheckpointReader
	SecretRedactor        SecretRedactor
	DraftKeys             DraftKeyStore
	InboxNotifier         InboxNotifier
	Automations           AutomationsService
	Goals                 GoalsService
	Backups               BackupService
	HomeAdapters          []HomeAdapter
	SessionExporter       SessionExporter
	Clock                 func() time.Time
	OwnerLocation         func() *time.Location
	Logger                *slog.Logger
}

type liveWebPolicy struct {
	stayDays       int
	maxDays        int
	trustedProxies []netip.Prefix
	clientIPHeader string
}

type Handler struct {
	cfg                   *Config
	defaultDeliveryMode   turn.DeliveryMode
	identity              *appdevice.ServerIdentity
	vapidKey              *appdevice.VAPIDKey
	bootID                string
	store                 *appdevice.Store
	pushDispatcher        *appdevice.PushDispatcher
	livePushConfig        func() PushConfig
	pushGatewayURL        func() string
	onPhoneBackgrounded   func(ctx context.Context, ownerID, deviceID string)
	sessions              SessionStore
	turns                 TurnSubmitter
	personas              PersonaLookup
	personaCatalog        PersonaCapabilitiesCatalogProvider
	pluginsHub            PluginsHubProvider
	apps                  AppsProvider
	ownerHaltGate         OwnerHaltGate
	appsIdempotency       *appsIdempotencyCache
	hub                   *turn.SessionHub
	approvalCards         durable.ApprovalCardStore
	approvalResolver      durable.ApprovalResolver
	clarificationStore    durable.ClarificationStore
	clarificationResolver durable.ClarificationResolver
	attachments           *AttachmentDeps
	realtimeSpeech        speech.RealtimeSpeechPort
	talk                  TalkService
	telephony             TelephonyService
	avatar                AvatarService
	meetings              MeetingService
	meetingHandler        StreamFrameHandler
	egressResolver        egress.Resolver
	checkAddressClient    *http.Client
	phoneAddress          atomic.Pointer[string]
	identityProbes        *identityProbeStore
	onPairingOpened       func(ctx context.Context, card *durable.ApprovalCard)
	onPairingCancelled    func(ctx context.Context, card *durable.ApprovalCard)
	canvas                CanvasService
	canvasHandler         StreamFrameHandler
	views                 ViewsService
	images                imagegen.Service
	nodes                 NodeService
	nodeHandler           StreamFrameHandler
	nodeLifecycle         NodeLifecycleHandler
	desktop               DesktopService
	reviewer              ReviewerControl
	configControl         ConfigControl
	usageSummary          UsageSummaryService
	apiKeys               APIKeyManager
	diagnostics           DiagnosticsService
	webauthn              WebAuthnService
	setupControl          SetupControl
	purchases             PurchasesService
	smartHome             SmartHomeService
	ambientHome           AmbientHomeService
	runtimeMeta           RuntimeMetaProvider
	systemUpdate          SystemUpdateService
	minClientVers         map[string]string
	projects              *workspace.ProjectStore
	securityPolicy        *security.Policy
	haltGate              halt.Gate
	safety                SafetyService
	limits                LimitsService
	estate                EstateService
	estateOpenLimiter     *fixedWindowLimiter
	agents                AgentsService
	chatOptions           ChatOptionsCatalog
	remoteWorkspace       RemoteWorkspaceReader
	workspaceRoot         string
	workspaceCheckpoints  WorkspaceCheckpointReader
	secretRedactor        SecretRedactor
	draftKeys             DraftKeyStore
	inboxNotifier         InboxNotifier
	backups               BackupService
	homeAdapters          []HomeAdapter
	sessionExporter       SessionExporter
	webPolicy             atomic.Pointer[liveWebPolicy]
	reviewerResumeNonces  *reviewerResumeNonceStore
	commands              *command.Dispatcher
	commandEffects        chatcommand.Effects
	skills                command.Skills
	operations            OperationProjection
	activity              ActivityService
	team                  TeamService
	staffClarifications   StaffClarificationService
	inbox                 InboxService
	inboxEffects          InboxEffects
	inboxUnsub            func()
	automations           AutomationsService
	goals                 GoalsService
	memoryPage            MemoryPageService
	closeOnce             sync.Once
	activityEmitter       *ActivityEmitter
	onInboxChanged        func(ctx context.Context, ownerID string)
	clock                 func() time.Time
	ownerLoc              func() *time.Location
	logger                *slog.Logger
	async                 *asyncCommands

	publicLimiter            *fixedWindowLimiter
	pairStatusLimiter        *fixedWindowLimiter
	globalPairLimiter        *fixedWindowLimiter
	checkAddressLimiter      *fixedWindowLimiter
	pushTestLimiter          *fixedWindowLimiter
	grounderProbeLimiter     *fixedWindowLimiter
	qrPollLimiter            *fixedWindowLimiter
	deviceLimiter            *fixedWindowLimiter
	systemUpdateCheckLimiter *fixedWindowLimiter
	diagnosticsLimiter       *tokenBucketLimiter
	diagnosticsThrottle      *diagnosticsBroadcastThrottle
	wsMgr                    *wsManager
	uploadLocks              *uploadKeyLocker
	relay                    *RelayManager
}

func NewHandler(opts *HandlerOptions) (*Handler, error) {
	if opts == nil || opts.Config == nil {
		return nil, invalidArg("app channel handler requires config")
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	rpm := opts.Config.RequestsPerMinute
	if rpm <= 0 {
		rpm = DefaultRequestsPerMinute
	}
	maxWS := opts.Config.MaxWSPerDevice
	if maxWS <= 0 {
		maxWS = DefaultMaxWSPerDevice
	}
	checkAddressClient := opts.CheckAddressClient
	if checkAddressClient == nil {
		checkAddressClient = egress.NewAPIClient(opts.EgressResolver)
	}
	checkAddressClient = hardenCheckAddressClient(checkAddressClient)
	bootID := strings.TrimSpace(opts.BootID)
	if bootID == "" {
		bootID = rand.Text()
	}
	h := &Handler{
		cfg:                      opts.Config,
		defaultDeliveryMode:      turn.ResolveDeliveryMode(turn.DeliveryModeDefault, opts.DefaultDeliveryMode),
		identity:                 opts.Identity,
		vapidKey:                 opts.VAPIDKey,
		bootID:                   bootID,
		store:                    opts.Store,
		pushDispatcher:           opts.PushDispatcher,
		livePushConfig:           opts.LivePushConfig,
		pushGatewayURL:           opts.PushGatewayURL,
		onPhoneBackgrounded:      opts.OnPhoneBackgrounded,
		sessions:                 opts.Sessions,
		turns:                    opts.Turns,
		personas:                 opts.Personas,
		personaCatalog:           opts.PersonaCatalog,
		pluginsHub:               opts.PluginsHub,
		apps:                     opts.Apps,
		ownerHaltGate:            opts.OwnerHaltGate,
		appsIdempotency:          newAppsIdempotencyCache(),
		hub:                      opts.Hub,
		approvalCards:            opts.ApprovalCards,
		approvalResolver:         opts.ApprovalResolver,
		clarificationStore:       opts.ClarificationStore,
		clarificationResolver:    opts.ClarificationResolver,
		attachments:              opts.Attachments,
		realtimeSpeech:           opts.RealtimeSpeech,
		talk:                     opts.Talk,
		telephony:                opts.Telephony,
		avatar:                   opts.Avatar,
		meetings:                 opts.Meetings,
		meetingHandler:           opts.MeetingHandler,
		egressResolver:           opts.EgressResolver,
		checkAddressClient:       checkAddressClient,
		identityProbes:           newIdentityProbeStore(clock),
		onPairingOpened:          opts.OnPairingOpened,
		onPairingCancelled:       opts.OnPairingCancelled,
		canvas:                   opts.Canvas,
		canvasHandler:            opts.CanvasHandler,
		views:                    opts.Views,
		images:                   opts.Images,
		nodes:                    opts.Nodes,
		nodeHandler:              opts.NodeHandler,
		nodeLifecycle:            opts.NodeLifecycle,
		desktop:                  opts.Desktop,
		reviewer:                 opts.Reviewer,
		configControl:            opts.ConfigControl,
		usageSummary:             opts.UsageSummary,
		apiKeys:                  opts.APIKeys,
		diagnostics:              opts.Diagnostics,
		webauthn:                 opts.WebAuthn,
		setupControl:             opts.SetupControl,
		purchases:                opts.Purchases,
		smartHome:                opts.SmartHome,
		ambientHome:              opts.AmbientHome,
		runtimeMeta:              opts.RuntimeMeta,
		systemUpdate:             opts.SystemUpdate,
		minClientVers:            maps.Clone(opts.MinClientVersions),
		projects:                 opts.Projects,
		securityPolicy:           opts.SecurityPolicy,
		haltGate:                 opts.HaltGate,
		safety:                   opts.Safety,
		limits:                   opts.Limits,
		estate:                   opts.Estate,
		estateOpenLimiter:        newEstateOpenLimiter(clock),
		agents:                   opts.Agents,
		chatOptions:              opts.ChatOptions,
		remoteWorkspace:          opts.RemoteWorkspace,
		workspaceRoot:            opts.WorkspaceRoot,
		workspaceCheckpoints:     opts.WorkspaceCheckpoints,
		secretRedactor:           opts.SecretRedactor,
		draftKeys:                opts.DraftKeys,
		inboxNotifier:            opts.InboxNotifier,
		backups:                  opts.Backups,
		homeAdapters:             slices.Clone(opts.HomeAdapters),
		sessionExporter:          opts.SessionExporter,
		reviewerResumeNonces:     newReviewerResumeNonceStore(clock),
		commands:                 opts.Commands,
		commandEffects:           opts.CommandEffects,
		skills:                   opts.Skills,
		operations:               opts.Operations,
		async:                    newAsyncCommands(),
		activity:                 opts.Activity,
		team:                     opts.Team,
		staffClarifications:      opts.StaffClarifications,
		inbox:                    opts.Inbox,
		inboxEffects:             opts.InboxEffects,
		automations:              opts.Automations,
		goals:                    opts.Goals,
		memoryPage:               opts.MemoryPage,
		activityEmitter:          opts.ActivityEmitter,
		onInboxChanged:           opts.OnInboxChanged,
		clock:                    clock,
		ownerLoc:                 opts.OwnerLocation,
		logger:                   logger,
		publicLimiter:            newFixedWindowLimiter(publicRatePerMin, clock),
		pairStatusLimiter:        newFixedWindowLimiter(pairStatusRatePerMin, clock),
		globalPairLimiter:        newFixedWindowLimiter(globalPairRatePerMin, clock),
		checkAddressLimiter:      newFixedWindowLimiter(checkAddressRatePerMin, clock),
		pushTestLimiter:          newFixedWindowLimiter(pushTestRateLimitPerMin, clock),
		grounderProbeLimiter:     newFixedWindowLimiter(grounderProbeMaxPerMinute, clock),
		qrPollLimiter:            newFixedWindowLimiter(qrPollRatePerMin, clock),
		deviceLimiter:            newFixedWindowLimiter(rpm, clock),
		systemUpdateCheckLimiter: newFixedWindowLimiter(systemUpdateCheckRatePerMin, clock),
		diagnosticsLimiter:       newTokenBucketLimiter(diagnosticsRatePerMin, diagnosticsBurst, clock),
		diagnosticsThrottle:      newDiagnosticsBroadcastThrottle(diagnosticsBroadcastWindow, clock),
		wsMgr:                    newWSManager(maxWS),
		uploadLocks:              newUploadKeyLocker(),
	}
	if h.inboxNotifier == nil {
		h.inboxNotifier = auditInboxNotifier{logger: logger}
	}
	_ = h.ApplyWebConfig(opts.Config)
	_ = h.ApplyPhoneAddress(opts.Config.PhoneAddress)
	h.relay = newRelayManager(h, opts.Identity, opts.Config.Relay, clock, logger)
	if h.inbox != nil {
		h.inboxUnsub = h.inbox.Subscribe(func(ownerID string) {
			h.broadcastInboxChanged(context.Background(), ownerID)
		})
	}
	return h, nil
}

func (h *Handler) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		if h.inboxUnsub != nil {
			h.inboxUnsub()
			h.inboxUnsub = nil
		}
	})
}

func (h *Handler) ApplyPhoneAddress(raw string) error {
	if h == nil {
		return fault.New(ErrorCodeUnavailable, "app handler is unavailable")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		empty := ""
		h.phoneAddress.Store(&empty)
		return nil
	}
	canonical, err := appdevice.CanonicalPublicBaseURL(trimmed)
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "invalid phone_address", err)
	}
	parsed, err := url.Parse(canonical)
	if err != nil || parsed.Scheme != "https" {
		return fault.New(ErrorCodeInvalidArgument, "phone_address must use https scheme")
	}
	h.phoneAddress.Store(&canonical)
	return nil
}

func (h *Handler) CurrentPhoneAddress() string {
	if h == nil {
		return ""
	}
	if p := h.phoneAddress.Load(); p != nil {
		return *p
	}
	return ""
}

func (h *Handler) RelayManager() *RelayManager {
	if h == nil {
		return nil
	}
	return h.relay
}

func (h *Handler) nowUTC() time.Time {
	if h != nil && h.clock != nil {
		return h.clock().UTC()
	}
	return time.Now().UTC()
}

func (h *Handler) ApplyWebConfig(cfg *Config) error {
	if h == nil || cfg == nil {
		return fault.New(ErrorCodeUnavailable, "app handler is unavailable")
	}
	stayDays := cfg.Web.StayDays
	if stayDays <= 0 {
		stayDays = DefaultWebStayDays
	}
	maxDays := cfg.Web.MaxDays
	if maxDays <= 0 {
		maxDays = DefaultWebMaxDays
	}
	if maxDays < stayDays {
		maxDays = stayDays
	}
	prefixes, err := ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "invalid trusted_proxies", err)
	}
	canonicalHeader, err := ValidateClientIPHeader(cfg.ClientIPHeader)
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "invalid client_ip_header", err)
	}
	h.webPolicy.Store(&liveWebPolicy{
		stayDays:       stayDays,
		maxDays:        maxDays,
		trustedProxies: prefixes,
		clientIPHeader: canonicalHeader,
	})
	return nil
}

func (h *Handler) webSessionPolicy() (stayDays, maxDays int) {
	if h != nil {
		if p := h.webPolicy.Load(); p != nil {
			return p.stayDays, p.maxDays
		}
	}
	return DefaultWebStayDays, DefaultWebMaxDays
}

func (h *Handler) trustedProxyPrefixes() []netip.Prefix {
	if h != nil {
		if p := h.webPolicy.Load(); p != nil {
			return p.trustedProxies
		}
	}
	return nil
}

func (h *Handler) resolveClientNetwork(r *http.Request) ResolvedClientNetwork {
	if h != nil {
		if p := h.webPolicy.Load(); p != nil {
			return ResolveClientNetwork(r, p.trustedProxies, p.clientIPHeader)
		}
	}
	return ResolveClientNetwork(r, nil, "")
}

func (h *Handler) actorDeviceLabel(dev *appdevice.Device, authCtx requestAuthContext) string {
	if label := strings.TrimSpace(authCtx.webBrowserLabel()); label != "" {
		return label
	}
	if dev != nil {
		if name := strings.TrimSpace(dev.Name); name != "" {
			return name
		}
	}
	return "Device"
}

func (h *Handler) notifySecurityAlert(ctx context.Context, alert *SecurityAlert) {
	if h == nil || h.inboxNotifier == nil || alert == nil {
		return
	}
	_ = h.inboxNotifier.NotifySecurityAlert(ctx, alert)
}

func (h *Handler) ApplyRelayConfig(cfg RelayConfig) error {
	if h == nil || h.relay == nil {
		return fault.New(ErrorCodeUnavailable, "relay manager is unavailable")
	}
	return h.relay.ApplyConfig(cfg)
}

func (h *Handler) CloseDeviceConnections(deviceID string) {
	h.CloseDeviceConnectionsWithNotice(context.Background(), deviceID, "", time.Time{})
}

func (h *Handler) CloseDeviceConnectionsWithNotice(ctx context.Context, deviceID, byDeviceLabel string, revokedAt time.Time) {
	if h == nil {
		return
	}
	if h.wsMgr != nil {
		h.wsMgr.closeDeviceWithNotice(ctx, deviceID, byDeviceLabel, revokedAt)
	}
	if h.relay != nil {
		h.relay.CloseDeviceSessions(deviceID)
	}
}

func (h *Handler) SendToDevice(ctx context.Context, deviceID string, frame *turn.HubFrame) error {
	if h == nil || h.wsMgr == nil {
		return fault.New(ErrorCodeUnavailable, "websocket manager is unavailable")
	}
	return h.wsMgr.sendToDevice(ctx, deviceID, frame)
}

func (h *Handler) IsDeviceOnline(deviceID string) bool {
	if h == nil || h.wsMgr == nil {
		return false
	}
	return h.wsMgr.isOnline(deviceID)
}

func (h *Handler) ActiveWSCount() int {
	if h == nil || h.wsMgr == nil {
		return 0
	}
	return h.wsMgr.count()
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if shouldAttemptGzip(r) {
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.close()
		w = gw
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := r.URL.Path
	if strings.HasPrefix(path, "/v1/app/") {
		h.setServerCompatHeaders(r.Context(), w)
	}
	isSetupPage := path == "/setup" && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	if r.URL.Query().Has("access_token") || (r.URL.Query().Has("token") && !isSetupPage) {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "query parameter token authentication is forbidden")
		return
	}

	if !isReservedAPIRoute(path) && h.serveWebWorkspaceSPA(w, r) {
		return
	}
	if !h.enforceClientCompat(w, r) {
		return
	}

	switch {
	case path == "/v1/app/identity" && r.Method == http.MethodGet:
		h.handleIdentity(w, r)
		return
	case path == "/v1/app/pair/redeem" && r.Method == http.MethodPost:
		h.handlePairRedeem(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/pair/status/") && r.Method == http.MethodGet:
		requestID := strings.TrimPrefix(path, "/v1/app/pair/status/")
		h.handlePairStatus(w, r, requestID)
		return
	case strings.HasPrefix(path, "/v1/app/pair/") && strings.HasSuffix(path, "/cancel") && r.Method == http.MethodPost:
		requestID := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/app/pair/"), "/cancel")
		if requestID != "" && !strings.Contains(requestID, "/") {
			h.handlePairCancel(w, r, requestID)
			return
		}
	case path == "/v1/app/setup/status" && r.Method == http.MethodGet:
		h.handleSetupStatus(w, r)
		return
	case path == "/v1/app/setup/claim" && r.Method == http.MethodPost:
		h.handleSetupClaim(w, r)
		return
	case path == "/v1/app/web/login-options" && r.Method == http.MethodGet:
		h.handleWebLoginOptions(w, r)
		return
	case path == "/v1/app/web/auth/login/begin" && r.Method == http.MethodPost:
		h.handleWebAuthLoginBegin(w, r)
		return
	case path == "/v1/app/web/auth/login/finish" && r.Method == http.MethodPost:
		h.handleWebAuthLoginFinish(w, r)
		return
	case path == "/v1/app/web/qr-login/start" && r.Method == http.MethodPost:
		h.handleWebQRLoginStart(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/web/qr-login/") && isPublicWebQRLoginPath(path, r.Method):
		h.handlePublicWebQRLogin(w, r, strings.TrimPrefix(path, "/v1/app/web/qr-login/"))
		return
	case path == "/v1/app/web/cli-login/redeem" && r.Method == http.MethodPost:
		h.handleWebCLILoginRedeem(w, r)
		return
	case path == "/v1/app/oauth/client-metadata.json" && r.Method == http.MethodGet:
		h.handleOAuthClientMetadata(w, r)
		return
	case path == "/v1/app/apps/oauth/callback" && r.Method == http.MethodGet:
		h.handleAppOAuthCallbackUnified(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/apps/"):
		if appID, ok := isPublicAppOAuthCallbackPath(path, r.Method); ok {
			h.handleAppOAuthCallback(w, r, appID)
			return
		}
	case strings.HasPrefix(path, "/v1/app/plugins/"):
		if pluginID, ok := isPublicPluginOAuthCallbackPath(path, r.Method); ok {
			h.handlePluginOAuthCallback(w, r, pluginID)
			return
		}
	case path == estateOpenPath && r.Method == http.MethodPost:
		h.handleEstateOpen(w, r)
		return
	case path == "/v1/telephony/webhook" && r.Method == http.MethodPost:
		h.handleTelephonyWebhook(w, r)
		return
	case path == "/v1/telephony/media" && r.Method == http.MethodGet:
		h.handleTelephonyMediaStream(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	dev, authCtx, ok := h.authenticateDevice(w, r)
	if !ok {
		return
	}
	if path == "/v1/app/diagnostics/client-errors" && r.Method == http.MethodPost {
		h.handleDiagnosticsIngest(w, r, dev)
		return
	}
	h.recordOwnerActivity(r, dev)
	if !h.deviceLimiter.Allow(dev.ID) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "device rate limit exceeded")
		return
	}
	if h.checkHaltedMutation(w, r, dev, path) {
		return
	}
	if h.backups != nil && h.backups.IsGoingBack() &&
		r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeGoingBack, "Aura is going back to a backup")
		return
	}

	switch {
	case path == "/v1/app/safety":
		h.routeSafety(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/safety/"):
		h.routeSafety(w, r, dev, strings.TrimPrefix(path, "/v1/app/safety/"))
		return
	case path == "/v1/app/backups":
		h.routeBackups(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/backups/"):
		h.routeBackups(w, r, dev, strings.TrimPrefix(path, "/v1/app/backups/"))
		return
	case path == "/v1/app/realtime" && r.Method == http.MethodGet:
		h.handleRealtimeWS(w, r, dev, authCtx)
		return
	case path == "/v1/app/pair/code" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handlePairCodeCreate(w, r, dev)
		return
	case path == "/v1/app/web/session" && r.Method == http.MethodPost:
		h.handleWebSessionExchange(w, r, dev, authCtx)
		return
	case path == "/v1/app/web/me" && r.Method == http.MethodGet:
		h.handleWebMe(w, r, dev, authCtx)
		return
	case path == "/v1/app/web/logout" && r.Method == http.MethodPost:
		h.handleWebLogout(w, r, dev, authCtx)
		return
	case path == "/v1/app/web/draft-key" && r.Method == http.MethodGet:
		h.handleWebDraftKey(w, r, dev, authCtx)
		return
	case path == "/v1/app/web/browser-login/challenge" && r.Method == http.MethodPost:
		h.handleWebBrowserLoginChallenge(w, r, dev, authCtx)
		return
	case path == "/v1/app/web/browser-login/start" && r.Method == http.MethodPost:
		h.handleWebBrowserLoginStart(w, r, dev, authCtx)
		return
	case strings.HasPrefix(path, "/v1/app/web/browser-login/"):
		h.handleWebBrowserLoginAction(w, r, dev, authCtx, strings.TrimPrefix(path, "/v1/app/web/browser-login/"))
		return
	case path == "/v1/app/system/capabilities" && r.Method == http.MethodGet:
		h.handleSystemCapabilities(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/web/qr-login/"):
		h.handleAuthWebQRLogin(w, r, dev, strings.TrimPrefix(path, "/v1/app/web/qr-login/"))
		return
	case path == "/v1/app/web/sessions":
		h.handleWebSessionsRoot(w, r, dev, authCtx)
		return
	case strings.HasPrefix(path, "/v1/app/web/sessions/"):
		h.handleWebSessionsByID(w, r, dev, authCtx, strings.TrimPrefix(path, "/v1/app/web/sessions/"))
		return
	case strings.HasPrefix(path, "/v1/app/workspace/"):
		h.routeWorkspace(w, r, dev, strings.TrimPrefix(path, "/v1/app/workspace/"))
		return
	case path == "/v1/app/auth/rotate" && r.Method == http.MethodPost:
		h.handleRotate(w, r, dev, authCtx)
		return
	case path == "/v1/app/device/push/options" && r.Method == http.MethodGet:
		h.handleGetPushOptions(w, r)
		return
	case path == "/v1/app/device/push" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) {
			return
		}
		h.handleGetPush(w, r, dev)
		return
	case path == "/v1/app/device/push" && r.Method == http.MethodPut:
		if !requireOwnerDevice(w, dev) {
			return
		}
		if !requireCap(w, dev, appdevice.CapabilityNotifications) {
			return
		}
		h.handleSetPush(w, r, dev)
		return
	case path == "/v1/app/device/push" && r.Method == http.MethodDelete:
		if !requireCap(w, dev, appdevice.CapabilityNotifications) {
			return
		}
		h.handleDeletePush(w, r, dev)
		return
	case path == "/v1/app/device/push/ack" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityNotifications) {
			return
		}
		h.handlePushAck(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/devices/") && strings.HasSuffix(path, "/push/test") && r.Method == http.MethodPost:
		targetID := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/app/devices/"), "/push/test")
		if targetID != "" && !strings.Contains(targetID, "/") {
			h.handlePushTest(w, r, dev, targetID)
			return
		}
	case strings.HasPrefix(path, "/v1/app/devices/") && strings.HasSuffix(path, "/push") && r.Method == http.MethodDelete:
		targetID := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/app/devices/"), "/push")
		if targetID != "" && !strings.Contains(targetID, "/") {
			h.handleDeleteDevicePush(w, r, dev, targetID)
			return
		}
	case path == "/v1/app/personas" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListPersonas(w, r, dev)
		return
	case path == "/v1/app/personas/capabilities-catalog" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handlePersonaCapabilitiesCatalog(w, r)
		return
	case path == "/v1/app/apps":
		h.routeApps(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/apps/"):
		h.routeApps(w, r, dev, strings.TrimPrefix(path, "/v1/app/apps/"))
		return
	case strings.HasPrefix(path, "/v1/app/plugins/"):
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routePluginsHub(w, r, strings.TrimPrefix(path, "/v1/app/plugins/"))
		return
	case strings.HasPrefix(path, "/v1/app/avatars/"):
		h.routeAvatars(w, r, dev, strings.TrimPrefix(path, "/v1/app/avatars/"))
		return
	case path == "/v1/app/commands" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleCommandCatalog(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/operations/") && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeOperations(w, r, dev, strings.TrimPrefix(path, "/v1/app/operations/"))
		return
	case path == "/v1/app/projects":
		h.routeProjects(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/projects/"):
		h.routeProjects(w, r, dev, strings.TrimPrefix(path, "/v1/app/projects/"))
		return
	case path == "/v1/app/sessions" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListSessions(w, r, dev)
		return
	case path == "/v1/app/sessions" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleCreateSession(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/sessions/"):
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeSessions(w, r, dev, strings.TrimPrefix(path, "/v1/app/sessions/"))
		return
	case path == "/v1/app/attachments" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleAttachmentUpload(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/attachments/") && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		artID := strings.TrimPrefix(path, "/v1/app/attachments/")
		if artID == "" || strings.Contains(artID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "attachment not found")
			return
		}
		h.handleAttachmentDownload(w, r, dev, artID)
		return
	case path == "/v1/app/approvals" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleListApprovals(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/approvals/"):
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.routeApprovals(w, r, dev, strings.TrimPrefix(path, "/v1/app/approvals/"))
		return
	case path == "/v1/app/home" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleGetHome(w, r, dev)
		return
	case path == "/v1/app/home/dismiss" && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleDismissHomeSuggestion(w, r, dev)
		return
	case path == "/v1/app/inbox" && r.Method == http.MethodGet:
		h.handleGetInbox(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/inbox/"):
		h.routeInbox(w, r, dev, strings.TrimPrefix(path, "/v1/app/inbox/"))
		return
	case path == "/v1/app/automations" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListAutomations(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/automations/"):
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeAutomations(w, r, dev, strings.TrimPrefix(path, "/v1/app/automations/"))
		return
	case path == "/v1/app/goals" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListGoals(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/goals/"):
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeGoals(w, r, dev, strings.TrimPrefix(path, "/v1/app/goals/"))
		return
	case path == "/v1/app/memory" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleGetMemoryPage(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/memory/"):
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeMemory(w, r, dev, strings.TrimPrefix(path, "/v1/app/memory/"))
		return
	case path == "/v1/app/search" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleSearch(w, r, dev)
		return
	case path == "/v1/app/clarifications" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleListClarifications(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/clarifications/"):
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.routeClarifications(w, r, dev, strings.TrimPrefix(path, "/v1/app/clarifications/"))
		return
	case strings.HasPrefix(path, "/v1/app/activity/"):
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeActivity(w, r, dev, strings.TrimPrefix(path, "/v1/app/activity/"))
		return
	case path == "/v1/app/team/groups" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListTeamGroups(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/team/"):
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeTeam(w, r, dev, strings.TrimPrefix(path, "/v1/app/team/"))
		return
	case path == "/v1/app/canvas/panels" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityCanvas) {
			return
		}
		h.handleListCanvasPanels(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/canvas/panels/"):
		if !requireCap(w, dev, appdevice.CapabilityCanvas) {
			return
		}
		h.routeCanvasPanels(w, r, dev, strings.TrimPrefix(path, "/v1/app/canvas/panels/"))
		return
	case path == "/v1/app/views" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityCanvas) {
			return
		}
		h.handleListViews(w, r, dev.OwnerID)
		return
	case path == "/v1/app/views" && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityCanvas) {
			return
		}
		h.handleCreateView(w, r, dev.OwnerID)
		return
	case strings.HasPrefix(path, "/v1/app/views/"):
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityCanvas) {
			return
		}
		h.routeViews(w, r, dev, strings.TrimPrefix(path, "/v1/app/views/"))
		return
	case path == "/v1/app/images" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListImages(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/images/"):
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeImages(w, r, dev, strings.TrimPrefix(path, "/v1/app/images/"))
		return
	case path == "/v1/app/purchases" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleListPurchases(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/purchases/"):
		h.routePurchases(w, r, dev, strings.TrimPrefix(path, "/v1/app/purchases/"))
		return
	case path == "/v1/app/reviewer":
		h.routeReviewer(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/reviewer/"):
		h.routeReviewer(w, r, dev, strings.TrimPrefix(path, "/v1/app/reviewer/"))
		return
	case path == "/v1/app/estate":
		h.routeEstate(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/estate/"):
		h.routeEstate(w, r, dev, strings.TrimPrefix(path, "/v1/app/estate/"))
		return
	case path == "/v1/app/limits":
		h.routeLimits(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/limits/"):
		h.routeLimits(w, r, dev, strings.TrimPrefix(path, "/v1/app/limits/"))
		return
	case path == "/v1/app/agents":
		h.routeAgents(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/agents/"):
		h.routeAgents(w, r, dev, strings.TrimPrefix(path, "/v1/app/agents/"))
		return
	case path == "/v1/app/receipts":
		h.routeReceipts(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/receipts/"):
		h.routeReceipts(w, r, dev, strings.TrimPrefix(path, "/v1/app/receipts/"))
		return
	case strings.HasPrefix(path, "/v1/app/node/"):
		h.routeNodes(w, r, dev, strings.TrimPrefix(path, "/v1/app/node/"))
		return
	case path == "/v1/app/home-state" && r.Method == http.MethodGet:
		h.handleHomeState(w, r, dev)
		return
	case path == "/v1/app/home-things" && r.Method == http.MethodGet:
		h.handleHomeThingsList(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/home-things/"):
		h.routeHomeThings(w, r, dev, strings.TrimPrefix(path, "/v1/app/home-things/"))
		return
	case strings.HasPrefix(path, "/v1/app/home-rooms/"):
		h.routeHomeRooms(w, r, dev, strings.TrimPrefix(path, "/v1/app/home-rooms/"))
		return
	case path == "/v1/app/home-connection":
		h.routeHomeConnection(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/home-connection/"):
		h.routeHomeConnection(w, r, dev, strings.TrimPrefix(path, "/v1/app/home-connection"))
		return
	case path == "/v1/app/home-rules":
		h.routeHomeRules(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/home-rules/"):
		h.routeHomeRules(w, r, dev, strings.TrimPrefix(path, "/v1/app/home-rules"))
		return
	case strings.HasPrefix(path, "/v1/app/home-alerts/"):
		h.routeHomeAlerts(w, r, dev, strings.TrimPrefix(path, "/v1/app/home-alerts/"))
		return
	case path == "/v1/app/meetings":
		h.handleMeetingsRoot(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/meetings/"):
		h.routeMeetings(w, r, dev, strings.TrimPrefix(path, "/v1/app/meetings/"))
		return
	case strings.HasPrefix(path, "/v1/app/desktop/"):
		h.routeDesktop(w, r, dev, strings.TrimPrefix(path, "/v1/app/desktop/"))
		return
	case path == "/v1/app/setup/progress" && r.Method == http.MethodGet:
		h.handleSetupProgress(w, r, dev)
		return
	case path == "/v1/app/setup/finish" && r.Method == http.MethodPost:
		h.handleSetupFinish(w, r, dev)
		return
	case path == "/v1/app/ai/local" && r.Method == http.MethodGet:
		h.handleAILocal(w, r, dev)
		return
	case path == "/v1/app/ai/check" && r.Method == http.MethodPost:
		h.handleAICheck(w, r, dev)
		return
	case path == "/v1/app/settings" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleGetSettings(w, r, dev)
		return
	case path == "/v1/app/surface-ia" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleGetSurfaceIA(w, r)
		return
	case strings.HasPrefix(path, "/v1/app/usage/"):
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeUsage(w, r, strings.TrimPrefix(path, "/v1/app/usage/"))
		return
	case path == "/v1/app/api-keys":
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeAPIKeys(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/api-keys/"):
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeAPIKeys(w, r, dev, strings.TrimPrefix(path, "/v1/app/api-keys/"))
		return
	case strings.HasPrefix(path, "/v1/app/web/webauthn/"):
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeWebWebAuthn(w, r, dev, strings.TrimPrefix(path, "/v1/app/web/webauthn/"))
		return
	case path == "/v1/app/config":
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeConfig(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/config/"):
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeConfig(w, r, dev, strings.TrimPrefix(path, "/v1/app/config/"))
		return
	case path == "/v1/app/secrets":
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeSecrets(w, r, dev, "")
		return
	case strings.HasPrefix(path, "/v1/app/secrets/"):
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeSecrets(w, r, dev, strings.TrimPrefix(path, "/v1/app/secrets/"))
		return
	case strings.HasPrefix(path, "/v1/app/diagnostics/"):
		h.routeDiagnostics(w, r, dev, strings.TrimPrefix(path, "/v1/app/diagnostics/"))
		return
	case path == "/v1/app/system/restart" && r.Method == http.MethodPost:
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.handleSystemRestart(w, r, dev)
		return
	case path == "/v1/app/relay/status" && r.Method == http.MethodGet:
		h.handleRelayStatus(w, r, dev)
		return
	case path == "/v1/app/relay/check-address" && r.Method == http.MethodPost:
		h.handleRelayCheckAddress(w, r, dev)
		return
	case path == "/v1/app/relay/enable" && r.Method == http.MethodPost:
		h.handleRelayEnable(w, r, dev)
		return
	case path == "/v1/app/relay/disconnect" && r.Method == http.MethodPost:
		h.handleRelayDisconnect(w, r, dev)
		return
	case path == "/v1/app/relay/reconnect" && r.Method == http.MethodPost:
		h.handleRelayReconnect(w, r, dev)
		return
	case strings.HasPrefix(path, "/v1/app/system/update/"):
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeSystemUpdate(w, r, dev, strings.TrimPrefix(path, "/v1/app/system/update/"))
		return
	case strings.HasPrefix(path, "/v1/app/webauthn/"):
		if !requireWebOwnerConfigAdmin(w, dev) {
			return
		}
		h.routeWebAuthn(w, r, dev, strings.TrimPrefix(path, "/v1/app/webauthn/"))
		return
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "endpoint not found")
	}
}

func requireCap(w http.ResponseWriter, dev *appdevice.Device, capName string) bool {
	if dev.HasCapability(capName) {
		return true
	}
	writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "device lacks required capability: "+capName)
	return false
}

func extractBearer(r *http.Request) (string, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return "", false
	}
	token := strings.TrimSpace(auth[7:])
	return token, token != ""
}

func (h *Handler) authenticateDevice(w http.ResponseWriter, r *http.Request) (*appdevice.Device, requestAuthContext, bool) {
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return nil, requestAuthContext{}, false
	}
	if token, ok := extractBearer(r); ok {
		dev, err := h.store.AuthenticateDevice(r.Context(), token)
		if err != nil {
			writeFaultError(w, err)
			return nil, requestAuthContext{}, false
		}
		if meta, viaRelay := relayRequestFromContext(r.Context()); viaRelay && meta.bindDev != nil {
			if bindErr := meta.bindDev(dev.ID); bindErr != nil {
				writeFaultError(w, bindErr)
				return nil, requestAuthContext{}, false
			}
		}
		if via := h.derivePairingVia(r); dev.Via != via {
			_ = h.store.UpdateDeviceVia(r.Context(), dev.ID, via)
			dev.Via = via
		}
		return dev, requestAuthContext{}, true
	}
	if sessionToken, ok := h.readWebSessionCookie(r); ok {
		authSess, err := h.store.AuthenticateWebSession(r.Context(), sessionToken)
		if err != nil {
			writeFaultError(w, err)
			return nil, requestAuthContext{}, false
		}
		if isMutatingMethod(r.Method) {
			if !isAllowedSecFetchSite(r) || !h.isAllowedOrigin(r.Header.Get("Origin")) || !appdevice.VerifyWebSessionCSRF(&authSess.Session, r.Header.Get(webCSRFHeader)) {
				writeAppError(w, http.StatusForbidden, ErrorCodeCSRFOrOriginRejected, "csrf or origin validation failed")
				return nil, requestAuthContext{}, false
			}
		}
		if meta, viaRelay := relayRequestFromContext(r.Context()); viaRelay && meta.bindDev != nil {
			if bindErr := meta.bindDev(authSess.Device.ID); bindErr != nil {
				writeFaultError(w, bindErr)
				return nil, requestAuthContext{}, false
			}
		}
		if via := h.derivePairingVia(r); authSess.Device.Via != via {
			_ = h.store.UpdateDeviceVia(r.Context(), authSess.Device.ID, via)
			authSess.Device.Via = via
		}
		return authSess.Device, requestAuthContext{
			viaCookie:    true,
			sessionToken: sessionToken,
			session:      &authSess.Session,
		}, true
	}
	writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "bearer authorization or session cookie is required")
	return nil, requestAuthContext{}, false
}

func (h *Handler) effectiveIdentityBaseURL() string {
	if baseURL := strings.TrimSpace(h.cfg.PublicBaseURL); baseURL != "" {
		return baseURL
	}
	listen := strings.TrimSpace(h.cfg.ListenAddress)
	if listen == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return ""
	}
	if strings.TrimSpace(h.cfg.TLSCertFile) != "" && strings.TrimSpace(h.cfg.TLSKeyFile) != "" {
		return "https://" + listen
	}
	if isLoopbackHost(host) {
		return "http://" + listen
	}
	return ""
}

func (h *Handler) handleIdentity(w http.ResponseWriter, r *http.Request) {
	if !h.publicLimiter.Allow("id:" + remoteAddrIP(r.RemoteAddr)) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if h.identity == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "server identity is unavailable")
		return
	}
	nonce := r.URL.Query().Get("nonce")
	rawOrigin := strings.TrimSpace(r.URL.Query().Get("origin"))
	var baseURL string
	if rawOrigin != "" {
		canonicalOrigin, err := appdevice.CanonicalPublicBaseURL(rawOrigin)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeOriginUnknown, "requested identity origin is not allowed")
			return
		}
		allowed := false
		if pub := strings.TrimSpace(h.cfg.PublicBaseURL); pub != "" {
			if c, cErr := appdevice.CanonicalPublicBaseURL(pub); cErr == nil && c == canonicalOrigin {
				allowed = true
			}
		}
		if !allowed {
			if eff := h.effectiveIdentityBaseURL(); eff != "" {
				if c, cErr := appdevice.CanonicalPublicBaseURL(eff); cErr == nil && c == canonicalOrigin {
					allowed = true
				}
			}
		}
		if !allowed {
			if phoneAddr := h.CurrentPhoneAddress(); phoneAddr != "" && phoneAddr == canonicalOrigin {
				allowed = true
			}
		}
		if !allowed && isRelayRequest(r.Context()) {
			if routeID, routeErr := h.identity.RelayRouteID(); routeErr == nil && relaySyntheticOrigin(routeID) == canonicalOrigin {
				allowed = true
			}
		}
		if !allowed && h.identityProbes != nil && h.identityProbes.Consume(nonce, canonicalOrigin) {
			allowed = true
		}
		if !allowed {
			writeAppError(w, http.StatusBadRequest, ErrorCodeOriginUnknown, "requested identity origin is not allowed")
			return
		}
		baseURL = canonicalOrigin
	} else {
		baseURL = h.effectiveIdentityBaseURL()
		if isRelayRequest(r.Context()) && (strings.TrimSpace(h.cfg.PublicBaseURL) == "" || isLoopbackURL(h.cfg.PublicBaseURL)) {
			routeID, routeErr := h.identity.RelayRouteID()
			if routeErr != nil {
				writeFaultError(w, routeErr)
				return
			}
			baseURL = relaySyntheticOrigin(routeID)
		}
	}
	proof, err := h.identity.SignIdentityChallenge(nonce, baseURL)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	ver, _, _, _ := h.serverBuildMeta(r.Context())
	proof.ServerVersion = ver
	proof.APILevel = CurrentAPILevel
	proof.MinClientVersion = h.minClientVersions()
	proof.BootID = h.bootID
	proof.DataEpoch = h.currentDataEpoch(r.Context())
	writeJSON(w, http.StatusOK, proof)
}

func (h *Handler) handleRelayStatus(w http.ResponseWriter, _ *http.Request, dev *appdevice.Device) {
	if dev == nil || (!dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityConfigAdmin)) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "device lacks chat or config_admin capability")
		return
	}
	writeJSON(w, http.StatusOK, h.relayStatus())
}

func (h *Handler) handleRelayDisconnect(w http.ResponseWriter, _ *http.Request, dev *appdevice.Device) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "relay disconnect is owner-only")
		return
	}
	closed := h.relay.DisconnectAndPause()
	st := h.relay.Status()
	writeJSON(w, http.StatusOK, RelayDisconnectResponse{
		Disconnected:   true,
		State:          st.State,
		ClosedSessions: closed,
	})
}

func (h *Handler) handleRelayReconnect(w http.ResponseWriter, _ *http.Request, dev *appdevice.Device) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "relay reconnect is owner-only")
		return
	}
	if err := h.relay.Reconnect(); err != nil {
		writeFaultError(w, err)
		return
	}
	st := h.relay.Status()
	writeJSON(w, http.StatusOK, RelayReconnectResponse{
		Reconnecting: true,
		State:        st.State,
	})
}

type pairCodeRequest struct {
	For           string `json:"for,omitempty"`
	RequestedRole string `json:"requested_role"`
	IncludeMesh   bool   `json:"include_mesh"`
	SuggestedName string `json:"suggested_name"`
}

type pairCodeResponse struct {
	CodeID        string    `json:"code_id"`
	Code          string    `json:"code"`
	Link          string    `json:"link"`
	URI           string    `json:"uri"`
	PhoneReady    bool      `json:"phone_ready"`
	CLICommand    string    `json:"cli_command"`
	RequestedRole string    `json:"requested_role"`
	IncludeMesh   bool      `json:"include_mesh"`
	Fingerprint   string    `json:"fingerprint"`
	ExpiresAt     time.Time `json:"expires_at"`
	RelayURL      string    `json:"relay_url,omitempty"`
	RelayRouteID  string    `json:"relay_route_id,omitempty"`
	TransportMode string    `json:"transport_mode"`
}

type pairRedeemRequest struct {
	SetupCode             string                       `json:"setup_code"`
	DeviceName            string                       `json:"device_name"`
	Platform              string                       `json:"platform"`
	PublicKeyAlg          string                       `json:"public_key_alg"`
	PublicKeyB64          string                       `json:"public_key_b64"`
	RequestedCapabilities []string                     `json:"requested_capabilities"`
	RequestedRole         string                       `json:"requested_role"`
	MeshEnroll            *appdevice.MeshEnrollRequest `json:"mesh_enroll,omitempty"`
	Match                 int                          `json:"match,omitempty"`
}

type pairRedeemResponse struct {
	RequestID string    `json:"request_id"`
	PollToken string    `json:"poll_token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func hostMatchesURLHost(reqHost, targetURL string) bool {
	trimmedTarget := strings.TrimSpace(targetURL)
	if trimmedTarget == "" {
		return false
	}
	parsed, err := url.Parse(trimmedTarget)
	if err != nil {
		return false
	}
	pubHost := strings.ToLower(strings.TrimSpace(parsed.Host))
	if pubHost == "" {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(reqHost))
	return h == pubHost || strings.TrimSuffix(h, ":443") == strings.TrimSuffix(pubHost, ":443")
}

func (h *Handler) derivePairingVia(r *http.Request) string {
	if isRelayRequest(r.Context()) {
		return appdevice.PairingViaRelay
	}
	reqHost := strings.TrimSpace(r.Host)
	fwdHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	fwdProto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))

	if phoneAddr := h.CurrentPhoneAddress(); phoneAddr != "" {
		if hostMatchesURLHost(reqHost, phoneAddr) || hostMatchesURLHost(fwdHost, phoneAddr) || fwdProto == "https" {
			return appdevice.PairingViaAddress
		}
	}
	pubBase := strings.TrimSpace(h.cfg.PublicBaseURL)
	if pubBase != "" && strings.HasPrefix(strings.ToLower(pubBase), "https://") && !isLoopbackURL(pubBase) {
		if reqHost == "" || hostMatchesURLHost(reqHost, pubBase) || hostMatchesURLHost(fwdHost, pubBase) {
			return appdevice.PairingViaAddress
		}
	}
	return appdevice.PairingViaLocal
}

func (h *Handler) handlePairCodeCreate(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "pairing code creation is owner-only")
		return
	}
	if !h.globalPairLimiter.Allow("paircode:" + dev.ID) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "pairing code rate limit exceeded")
		return
	}
	if h.store == nil || h.identity == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "pairing service is unavailable")
		return
	}
	var body pairCodeRequest
	if r.ContentLength != 0 && !decodeJSONBody(w, r, &body) {
		return
	}
	forTarget := strings.ToLower(strings.TrimSpace(body.For))
	if forTarget != "" && forTarget != "phone" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "unsupported pair code target")
		return
	}

	relayCfg := h.cfg.Relay
	if h.relay != nil {
		relayCfg = h.relay.CurrentConfig()
	}
	relayEnabled := relayCfg.Enabled && strings.TrimSpace(relayCfg.URL) != ""
	var relayURL, relayRouteID, relayRPKRawURL string
	if relayEnabled {
		relayURL = strings.TrimSpace(relayCfg.URL)
		routeID, routeErr := h.identity.RelayRouteID()
		if routeErr != nil {
			writeFaultError(w, routeErr)
			return
		}
		xPriv, xErr := h.identity.DeriveRelayStaticX25519()
		if xErr != nil {
			writeFaultError(w, xErr)
			return
		}
		relayRouteID = routeID
		relayRPKRawURL = base64.RawURLEncoding.EncodeToString(xPriv.PublicKey().Bytes())
	}

	phoneAddr := h.CurrentPhoneAddress()
	directFallback := h.effectiveIdentityBaseURL()
	if directFallback == "" && r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		directFallback = scheme + "://" + r.Host
	}

	previewLinks := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		PublicBaseURL:        h.cfg.PublicBaseURL,
		PhoneAddress:         phoneAddr,
		DirectFallbackURL:    directFallback,
		RelayEnabled:         relayEnabled,
		RelayURL:             relayURL,
		RelayRouteID:         relayRouteID,
		RelayStaticX25519B64: relayRPKRawURL,
		OfficialServicesHost: EffectiveOfficialServicesHost(),
	})
	if forTarget == "phone" && !previewLinks.PhoneReady {
		writeAppError(w, http.StatusConflict, ErrorCodePhoneUnreachable, "enable the connection service or set an https phone address before pairing a phone")
		return
	}

	setupCode, rec, err := h.store.CreatePairingCodeWithOptions(r.Context(), dev.OwnerID, dev.ID, body.RequestedRole, body.IncludeMesh)
	if err != nil {
		writeFaultError(w, err)
		return
	}

	fp := h.identity.Fingerprint()
	links := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		Code:                 setupCode,
		Fingerprint:          fp,
		Role:                 rec.RequestedRole,
		IncludeMesh:          rec.IncludeMesh,
		PublicBaseURL:        h.cfg.PublicBaseURL,
		PhoneAddress:         phoneAddr,
		DirectFallbackURL:    directFallback,
		RelayEnabled:         relayEnabled,
		RelayURL:             relayURL,
		RelayRouteID:         relayRouteID,
		RelayStaticX25519B64: relayRPKRawURL,
		OfficialServicesHost: EffectiveOfficialServicesHost(),
	})

	cliCmd := fmt.Sprintf("aura node pair --role %s --uri '%s'", rec.RequestedRole, links.URI)
	if rec.IncludeMesh {
		cliCmd = fmt.Sprintf("aura node pair --role %s --mesh --uri '%s'", rec.RequestedRole, links.URI)
	}
	writeJSON(w, http.StatusCreated, pairCodeResponse{
		CodeID:        rec.ID,
		Code:          setupCode,
		Link:          links.Link,
		URI:           links.URI,
		PhoneReady:    links.PhoneReady,
		CLICommand:    cliCmd,
		RequestedRole: rec.RequestedRole,
		IncludeMesh:   rec.IncludeMesh,
		Fingerprint:   fp,
		ExpiresAt:     rec.ExpiresAt,
		RelayURL:      relayURL,
		RelayRouteID:  relayRouteID,
		TransportMode: links.TransportMode,
	})
}

func (h *Handler) handlePairRedeem(w http.ResponseWriter, r *http.Request) {
	ip := remoteAddrIP(r.RemoteAddr)
	if !h.publicLimiter.Allow("pair:"+ip) || !h.globalPairLimiter.Allow("global") {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "pairing rate limit exceeded")
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	var body pairRedeemRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if body.Match == 0 {
		platform := strings.ToLower(strings.TrimSpace(body.Platform))
		if platform == "" {
			platform = strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderClientPlatform)))
		}
		minVers := h.minClientVersions()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusUpgradeRequired, clientUpgradeRequiredEnvelope{
			Error: clientUpgradeRequiredError{
				Code:    string(ErrorCodeClientUpgradeRequired),
				Message: "Please update Aura before pairing this device.",
			},
			MinVersion:     minVers[platform],
			CurrentVersion: strings.TrimSpace(r.Header.Get(HeaderClientVersion)),
			Platform:       platform,
			DownloadURL:    ClientDownloadURL(platform),
		})
		return
	}
	if body.Match != 1 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "unsupported match version")
		return
	}
	res, err := h.store.RedeemPairingCode(r.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             body.SetupCode,
		DeviceName:            body.DeviceName,
		Platform:              body.Platform,
		PublicKeyAlg:          body.PublicKeyAlg,
		PublicKeyB64:          body.PublicKeyB64,
		RequestedCapabilities: body.RequestedCapabilities,
		RequestedRole:         body.RequestedRole,
		MeshEnroll:            body.MeshEnroll,
		Via:                   h.derivePairingVia(r),
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if h.onPairingOpened != nil && res.ApprovalCard != nil {
		h.onPairingOpened(r.Context(), res.ApprovalCard)
	}
	writeJSON(w, http.StatusAccepted, pairRedeemResponse{
		RequestID: res.Request.ID,
		PollToken: res.PollToken,
		ExpiresAt: res.Request.ExpiresAt,
	})
}

func (h *Handler) handlePairStatus(w http.ResponseWriter, r *http.Request, requestID string) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.pairStatusLimiter.Allow("pairstatus:" + remoteAddrIP(r.RemoteAddr)) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	pollToken, ok := extractBearer(r)
	if !ok {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "poll token bearer authorization is required")
		return
	}
	status, err := h.store.ClaimPairingStatus(r.Context(), requestID, pollToken)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) handlePairCancel(w http.ResponseWriter, r *http.Request, requestID string) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.publicLimiter.Allow("paircancel:" + remoteAddrIP(r.RemoteAddr)) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	pollToken, ok := extractBearer(r)
	if !ok {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "poll token bearer authorization is required")
		return
	}
	status, closedCard, err := h.store.CancelPairingRequest(r.Context(), requestID, pollToken)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if closedCard != nil {
		if h.onPairingCancelled != nil {
			h.onPairingCancelled(r.Context(), closedCard)
		} else if h.hub != nil {
			raw, mErr := json.Marshal(struct {
				TokenID    string `json:"token_id"`
				State      string `json:"state"`
				ResolvedAt string `json:"resolved_at,omitempty"`
			}{
				TokenID:    closedCard.TokenID,
				State:      closedCard.State,
				ResolvedAt: closedCard.ResolvedAt.UTC().Format(time.RFC3339Nano),
			})
			if mErr == nil {
				h.hub.Publish(principal.OwnerID, &turn.HubFrame{
					Stream:    turn.HubStreamApproval,
					Type:      "approval.settled",
					SessionID: closedCard.SessionID,
					TurnID:    closedCard.TurnID,
					Payload:   raw,
				})
			}
		}
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) handleRotate(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	if authCtx.viaCookie {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "credential rotation requires bearer device authentication")
		return
	}
	res, err := h.store.RotateDeviceCredential(r.Context(), dev.ID, r.Header.Get("Idempotency-Key"))
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) IsDeviceForeground(deviceID string) bool {
	if h == nil || h.wsMgr == nil {
		return false
	}
	return h.wsMgr.isDeviceForeground(strings.ToLower(strings.TrimSpace(deviceID)))
}

func (h *Handler) handleListPersonas(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	defaultAgentID := "main"
	var personas []PersonaSummary
	if h.personas == nil {
		personas = []PersonaSummary{{
			ID:         defaultAgentID,
			Name:       "Aura",
			IsDefault:  true,
			IsBuiltin:  true,
			Enabled:    true,
			ShowInChat: true,
			Audience:   "owner",
		}}
	} else {
		if id := strings.TrimSpace(h.personas.DefaultAgentID()); id != "" {
			defaultAgentID = id
		}
		listed := h.personas.ListPersonas()
		if len(listed) == 0 {
			personas = []PersonaSummary{}
		} else {
			personas = slices.Clone(listed)
			slices.SortFunc(personas, func(a, b PersonaSummary) int {
				if a.IsDefault != b.IsDefault {
					if a.IsDefault {
						return -1
					}
					return 1
				}
				return cmp.Or(
					strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
					strings.Compare(a.ID, b.ID),
				)
			})
		}
	}
	canReadAdmin := dev != nil && dev.HasCapability(appdevice.CapabilityConfigAdmin)
	if !canReadAdmin {
		for i := range personas {
			personas[i].Instructions = ""
			personas[i].Tools = nil
			personas[i].Plugins = nil
			personas[i].Knowledge = nil
			personas[i].PrincipalTools = nil
			personas[i].PublicTools = nil
			personas[i].ToolsInherited = false
			personas[i].Audience = ""
			personas[i].BudgetTokens = 0
			personas[i].IsCustomized = false
		}
	}
	if h.avatar != nil && dev != nil {
		if summaries, err := h.avatar.SummariesByAgent(r.Context(), dev.OwnerID); err == nil {
			for i := range personas {
				if sum, ok := summaries[personas[i].ID]; ok {
					s := sum
					personas[i].Avatar = &s
				} else {
					personas[i].Avatar = &AvatarSummary{
						PresetID:     "obsidian_orb",
						DisplayScope: "talk_and_home",
						AccentToken:  "electric_cyan",
						Version:      1,
					}
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		DefaultAgentID string           `json:"default_agent_id"`
		Personas       []PersonaSummary `json:"personas"`
	}{
		DefaultAgentID: defaultAgentID,
		Personas:       personas,
	})
}

type sessionListItem struct {
	turnstore.SessionSummary
	DeliveryMode         turn.DeliveryMode `json:"delivery_mode"`
	DeliveryModeOverride turn.DeliveryMode `json:"delivery_mode_override,omitempty"`
	ProjectSlug          string            `json:"project_slug,omitempty"`
	ProjectName          string            `json:"project_name,omitempty"`
	ProjectHostKind      string            `json:"project_host_kind,omitempty"`
	ProjectFolderCount   int               `json:"project_folder_count,omitempty"`
	ApprovalMode         string            `json:"approval_mode,omitempty"`
	ApprovalSource       string            `json:"approval_source,omitempty"`
	ApprovalModeOverride string            `json:"approval_mode_override,omitempty"`
	ApprovalExpiresAt    string            `json:"approval_expires_at,omitempty"`
	SandboxMode          string            `json:"sandbox_mode,omitempty"`
	SandboxSource        string            `json:"sandbox_source,omitempty"`
	SandboxModeOverride  string            `json:"sandbox_mode_override,omitempty"`
	SandboxExpiresAt     string            `json:"sandbox_expires_at,omitempty"`
	Pace                 string            `json:"pace,omitempty"`
	Model                string            `json:"model,omitempty"`
	Skill                string            `json:"skill,omitempty"`
	Learn                *bool             `json:"learn,omitempty"`
	PacesAvailable       []string          `json:"paces_available,omitempty"`
	ModelsAvailable      []ChatModelOption `json:"models_available,omitempty"`
	Team                 SessionTeamCounts `json:"team"`
	NeedsYou             int               `json:"needs_you"`
}

type patchString struct {
	Present bool
	Value   string
}

func (p *patchString) UnmarshalJSON(data []byte) error {
	p.Present = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "null" {
		p.Value = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	p.Value = strings.TrimSpace(s)
	return nil
}

func (h *Handler) populateSessionSecurityFromSnapshot(item *sessionListItem, overrideApproval string, overrideApprovalExpires *time.Time, overrideSandbox string, overrideExpires *time.Time, proj *workspace.Project, snap *security.BaseSnapshot) {
	if item == nil {
		return
	}
	item.ApprovalModeOverride = overrideApproval
	item.SandboxModeOverride = overrideSandbox
	if h.securityPolicy != nil {
		origin := turn.Origin(cmp.Or(strings.TrimSpace(item.Origin), string(turn.OriginApp)))
		var scoped security.ScopedOverrides
		if proj != nil {
			scoped.ProjectApprovalMode = security.ApprovalMode(strings.TrimSpace(proj.DefaultApprovalMode))
			scoped.ProjectApprovalExpiresAt = proj.ApprovalExpiresAt
			scoped.ProjectSandboxMode = security.SandboxMode(strings.TrimSpace(proj.DefaultSandboxMode))
		}
		scoped.SessionApprovalMode = security.ApprovalMode(strings.TrimSpace(overrideApproval))
		scoped.SessionApprovalExpiresAt = overrideApprovalExpires
		scoped.SessionSandboxMode = security.SandboxMode(strings.TrimSpace(overrideSandbox))
		scoped.SessionSandboxExpiresAt = overrideExpires
		eff := h.securityPolicy.ResolveEffective(snap, principal.ClassOwner, origin, &scoped)
		item.ApprovalMode = string(eff.ApprovalMode)
		item.ApprovalSource = eff.ApprovalSource
		if eff.ApprovalExpiresAt != nil && !eff.ApprovalExpiresAt.IsZero() {
			item.ApprovalExpiresAt = eff.ApprovalExpiresAt.UTC().Format(time.RFC3339Nano)
		}
		item.SandboxMode = string(eff.SandboxMode)
		item.SandboxSource = eff.SandboxSource
		if eff.SandboxExpiresAt != nil && !eff.SandboxExpiresAt.IsZero() {
			item.SandboxExpiresAt = eff.SandboxExpiresAt.UTC().Format(time.RFC3339Nano)
		}
		return
	}
	item.ApprovalMode = cmp.Or(overrideApproval, string(security.ApprovalModeAutoSafe))
	if overrideApproval != "" {
		item.ApprovalSource = security.SourceSession
		if overrideApproval == string(security.ApprovalModeBypass) && overrideApprovalExpires != nil && !overrideApprovalExpires.IsZero() {
			if !h.clock().UTC().Before(overrideApprovalExpires.UTC()) {
				item.ApprovalMode = string(security.ApprovalModeAutoSafe)
				item.ApprovalSource = security.SourceConfig
			} else {
				item.ApprovalExpiresAt = overrideApprovalExpires.UTC().Format(time.RFC3339Nano)
			}
		}
	} else {
		item.ApprovalSource = security.SourceConfig
	}
	item.SandboxMode = string(security.SandboxModeEnforce)
	item.SandboxSource = security.SourceConfig
	if overrideSandbox != "" {
		if overrideSandbox != string(security.SandboxModeNone) || overrideExpires == nil || h.clock().UTC().Before(overrideExpires.UTC()) {
			item.SandboxMode = overrideSandbox
			item.SandboxSource = security.SourceSession
			if overrideSandbox == string(security.SandboxModeNone) && overrideExpires != nil && !overrideExpires.IsZero() {
				item.SandboxExpiresAt = overrideExpires.UTC().Format(time.RFC3339Nano)
			}
		}
	}
}

func (h *Handler) populateSessionSecurity(ctx context.Context, ownerID string, item *sessionListItem, overrideApproval string, overrideApprovalExpires *time.Time, overrideSandbox string, overrideExpires *time.Time) {
	if item == nil {
		return
	}
	item.ApprovalModeOverride = overrideApproval
	item.SandboxModeOverride = overrideSandbox
	if h.securityPolicy != nil {
		origin := turn.Origin(cmp.Or(strings.TrimSpace(item.Origin), string(turn.OriginApp)))
		eff := h.securityPolicy.EffectiveForScope(ctx, principal.ClassOwner, origin, security.Scope{
			SessionID: item.ID,
			OwnerID:   ownerID,
			ProjectID: item.ProjectID,
		})
		item.ApprovalMode = string(eff.ApprovalMode)
		item.ApprovalSource = eff.ApprovalSource
		if eff.ApprovalExpiresAt != nil && !eff.ApprovalExpiresAt.IsZero() {
			item.ApprovalExpiresAt = eff.ApprovalExpiresAt.UTC().Format(time.RFC3339Nano)
		}
		item.SandboxMode = string(eff.SandboxMode)
		item.SandboxSource = eff.SandboxSource
		if eff.SandboxExpiresAt != nil && !eff.SandboxExpiresAt.IsZero() {
			item.SandboxExpiresAt = eff.SandboxExpiresAt.UTC().Format(time.RFC3339Nano)
		}
		return
	}
	item.ApprovalMode = cmp.Or(overrideApproval, string(security.ApprovalModeAutoSafe))
	if overrideApproval != "" {
		item.ApprovalSource = security.SourceSession
		if overrideApproval == string(security.ApprovalModeBypass) && overrideApprovalExpires != nil && !overrideApprovalExpires.IsZero() {
			if !h.clock().UTC().Before(overrideApprovalExpires.UTC()) {
				item.ApprovalMode = string(security.ApprovalModeAutoSafe)
				item.ApprovalSource = security.SourceConfig
			} else {
				item.ApprovalExpiresAt = overrideApprovalExpires.UTC().Format(time.RFC3339Nano)
			}
		}
	} else {
		item.ApprovalSource = security.SourceConfig
	}
	item.SandboxMode = string(security.SandboxModeEnforce)
	item.SandboxSource = security.SourceConfig
	if overrideSandbox != "" {
		if overrideSandbox != string(security.SandboxModeNone) || overrideExpires == nil || h.clock().UTC().Before(overrideExpires.UTC()) {
			item.SandboxMode = overrideSandbox
			item.SandboxSource = security.SourceSession
			if overrideSandbox == string(security.SandboxModeNone) && overrideExpires != nil && !overrideExpires.IsZero() {
				item.SandboxExpiresAt = overrideExpires.UTC().Format(time.RFC3339Nano)
			}
		}
	}
}

func (h *Handler) handleCreateSession(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required to create sessions")
		return
	}
	var body struct {
		ProjectID string `json:"project_id,omitempty"`
		AgentID   string `json:"agent_id,omitempty"`
		Title     string `json:"title,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	projectID := strings.TrimSpace(body.ProjectID)
	var projMeta *workspace.Project
	if projectID != "" {
		if h.projects == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "projects store is unavailable")
			return
		}
		p, err := h.projects.GetProject(r.Context(), dev.OwnerID, projectID)
		if err != nil {
			writeProjectStoreError(w, err)
			return
		}
		if p.Archived {
			writeAppError(w, http.StatusConflict, ErrorCode(workspace.ErrorCodeProjectArchived), "archived project cannot create new sessions")
			return
		}
		projMeta = &p
	}

	agentID := strings.TrimSpace(body.AgentID)
	// A project whose default persona is gone or off starts with Aura.
	if agentID == "" && projMeta != nil && strings.TrimSpace(projMeta.DefaultPersonaID) != "" &&
		(h.personas == nil || h.personas.HasAgent(strings.TrimSpace(projMeta.DefaultPersonaID))) {
		agentID = strings.TrimSpace(projMeta.DefaultPersonaID)
	}
	if agentID == "" {
		if h.personas != nil && strings.TrimSpace(h.personas.DefaultAgentID()) != "" {
			agentID = strings.TrimSpace(h.personas.DefaultAgentID())
		} else {
			agentID = "main"
		}
	}
	if h.personas != nil && !h.personas.HasAgent(agentID) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "unknown persona agent_id")
		return
	}

	var randBuf [12]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to allocate session id")
		return
	}
	sessionID := "appsess_" + strings.ToLower(idBase32.EncodeToString(randBuf[:]))
	now := h.clock().UTC()
	title := turnstore.SanitizeSessionTitle(body.Title)
	sess := &turn.Session{
		ID:          sessionID,
		OwnerID:     dev.OwnerID,
		AgentID:     agentID,
		Origin:      string(turn.OriginApp),
		Title:       title,
		TitleLocked: title != "",
		ProjectID:   projectID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := h.sessions.Create(r.Context(), sess); err != nil {
		writeFaultError(w, err)
		return
	}
	item := sessionListItem{
		SessionSummary: turnstore.SessionSummary{
			ID:          sess.ID,
			OwnerID:     sess.OwnerID,
			AgentID:     sess.AgentID,
			Origin:      sess.Origin,
			Title:       sess.Title,
			TitleLocked: sess.TitleLocked,
			ProjectID:   sess.ProjectID,
			CreatedAt:   sess.CreatedAt,
			UpdatedAt:   sess.UpdatedAt,
		},
		DeliveryMode: turn.ResolveDeliveryMode(turn.DeliveryModeDefault, h.defaultDeliveryMode),
	}
	if projMeta != nil {
		item.ProjectSlug = projMeta.Slug
		item.ProjectName = projMeta.Name
		item.ProjectHostKind = projMeta.HostKind()
		item.ProjectFolderCount = len(projMeta.Folders)
	}
	h.populateSessionSecurity(r.Context(), dev.OwnerID, &item, "", nil, "", nil)
	h.populateSessionChatOptions(r.Context(), &item, sess.AgentID, sess.Options)
	writeJSON(w, http.StatusCreated, struct {
		Session sessionListItem `json:"session"`
	}{Session: item})
}

func (h *Handler) handleListSessions(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	q := r.URL.Query()
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	var onlyIDs []string
	if raw := strings.TrimSpace(q.Get("running")); raw != "" {
		running, err := strconv.ParseBool(raw)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "running must be a boolean")
			return
		}
		if running {
			ids, idsErr := h.runningSessionIDs(r.Context(), dev.OwnerID)
			if idsErr != nil {
				writeFaultError(w, idsErr)
				return
			}
			onlyIDs = ids
		}
	}
	page, err := h.sessions.ListOwnerSessions(r.Context(), &turnstore.ListSessionsFilter{
		OwnerID:   dev.OwnerID,
		AgentID:   q.Get("agent_id"),
		Origin:    q.Get("origin"),
		ProjectID: q.Get("project_id"),
		View:      q.Get("origins"),
		Query:     q.Get("q"),
		Sort:      q.Get("sort"),
		OnlyIDs:   onlyIDs,
		Cursor:    q.Get("cursor"),
		Limit:     limit,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	projByID, projErr := h.projectMetadataByID(r.Context(), dev.OwnerID)
	var sessionNeeds map[string]int
	if h.inbox != nil && dev.HasCapability(appdevice.CapabilityApprovals) {
		if counts, countErr := h.inbox.SessionNeedsCounts(r.Context(), dev.OwnerID); countErr == nil {
			sessionNeeds = counts
		}
	}
	var baseSecSnap *security.BaseSnapshot
	if h.securityPolicy != nil {
		snap := h.securityPolicy.LoadBaseSnapshot(r.Context())
		baseSecSnap = &snap
	}
	var teamBySession map[string]SessionTeamCounts
	if h.team != nil && len(page.Sessions) > 0 {
		sessionIDs := make([]string, len(page.Sessions))
		for i := range page.Sessions {
			sessionIDs[i] = page.Sessions[i].ID
		}
		if counts, tErr := h.team.SessionCounts(r.Context(), dev.OwnerID, sessionIDs); tErr == nil {
			teamBySession = counts
		}
	}
	items := make([]sessionListItem, len(page.Sessions))
	for i := range page.Sessions {
		override := page.Sessions[i].DeliveryMode
		item := sessionListItem{
			SessionSummary:       page.Sessions[i],
			DeliveryMode:         turn.ResolveDeliveryMode(override, h.defaultDeliveryMode),
			DeliveryModeOverride: override,
			Team:                 teamBySession[page.Sessions[i].ID],
			NeedsYou:             sessionNeeds[page.Sessions[i].ID],
		}
		var projPtr *workspace.Project
		effectiveSnap := baseSecSnap
		if pid := strings.TrimSpace(page.Sessions[i].ProjectID); pid != "" {
			if projErr != nil {
				effectiveSnap = nil
			} else if proj, ok := projByID[pid]; ok {
				p := proj
				projPtr = &p
				item.ProjectSlug = proj.Slug
				item.ProjectName = proj.Name
				item.ProjectHostKind = proj.HostKind()
				item.ProjectFolderCount = len(proj.Folders)
			}
		}
		h.populateSessionSecurityFromSnapshot(&item, page.Sessions[i].ApprovalMode, page.Sessions[i].ApprovalExpiresAt, page.Sessions[i].SandboxMode, page.Sessions[i].SandboxExpiresAt, projPtr, effectiveSnap)
		h.populateSessionChatOptions(r.Context(), &item, page.Sessions[i].AgentID, page.Sessions[i].Options)
		items[i] = item
	}
	writeJSON(w, http.StatusOK, struct {
		Sessions   []sessionListItem `json:"sessions"`
		NextCursor string            `json:"next_cursor,omitempty"`
		HasMore    bool              `json:"has_more"`
	}{
		Sessions:   items,
		NextCursor: page.NextCursor,
		HasMore:    page.HasMore,
	})
}

// runningSessionIDs names the chats where Aura or a worker is at work. The
// result is never nil, so that nothing running matches no chat.
func (h *Handler) runningSessionIDs(ctx context.Context, ownerID string) ([]string, error) {
	ids := []string{}
	if h.turns != nil {
		active, err := h.turns.ActiveSessionIDs(ctx)
		if err != nil {
			return nil, err
		}
		ids = append(ids, active...)
	}
	if h.team != nil {
		groups, err := h.team.ListGroups(ctx, &TeamGroupFilter{OwnerID: ownerID, View: "active", Limit: 100})
		if err != nil {
			return nil, err
		}
		for i := range groups {
			if teamGroupWorking(&groups[i]) {
				ids = append(ids, groups[i].SessionID)
			}
		}
	}
	return ids, nil
}

func (h *Handler) routeSessions(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case strings.HasSuffix(tail, "/transcript") && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) {
			return
		}
		h.handleSessionTranscript(w, r, dev, strings.TrimSuffix(tail, "/transcript"))
	case strings.HasSuffix(tail, "/events") && r.Method == http.MethodGet:
		sessionID := strings.TrimSuffix(tail, "/events")
		h.handleListSessionEvents(w, r, dev, sessionID)
	case strings.HasSuffix(tail, "/continue") && r.Method == http.MethodPost:
		sessionID := strings.TrimSuffix(tail, "/continue")
		h.handleContinueSession(w, r, dev, sessionID)
	case strings.HasSuffix(tail, "/messages") && r.Method == http.MethodPost:
		sessionID := strings.TrimSuffix(tail, "/messages")
		h.handleSendMessage(w, r, dev, sessionID)
	case strings.HasSuffix(tail, "/mode") && r.Method == http.MethodPatch:
		sessionID := strings.TrimSuffix(tail, "/mode")
		h.handleSetSessionMode(w, r, dev, sessionID)
	case strings.HasSuffix(tail, "/title") && r.Method == http.MethodPatch:
		sessionID := strings.TrimSuffix(tail, "/title")
		h.handleSetSessionTitle(w, r, dev, sessionID)
	case strings.HasSuffix(tail, "/cancel") && r.Method == http.MethodPost:
		sessionID := strings.TrimSuffix(tail, "/cancel")
		h.handleCancelSession(w, r, dev, sessionID)
	case strings.Contains(tail, "/turns/") && strings.HasSuffix(tail, "/used") && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) {
			return
		}
		idx := strings.LastIndex(tail, "/turns/")
		sessionID := tail[:idx]
		turnID := strings.TrimSuffix(tail[idx+len("/turns/"):], "/used")
		if sessionID == "" || turnID == "" || strings.Contains(turnID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session endpoint not found")
			return
		}
		h.handleGetTurnContextUsed(w, r, dev, sessionID, turnID)
	case strings.HasSuffix(tail, "/events") || strings.HasSuffix(tail, "/continue") || strings.HasSuffix(tail, "/messages") || strings.HasSuffix(tail, "/mode") || strings.HasSuffix(tail, "/title") || strings.HasSuffix(tail, "/cancel"):
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session endpoint not found")
	case r.Method == http.MethodPatch && tail != "":
		h.handlePatchSession(w, r, dev, tail)
	case r.Method == http.MethodDelete && tail != "":
		h.handleDeleteSession(w, r, dev, tail)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session endpoint not found")
	}
}

func (h *Handler) handleDeleteSession(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	cascadeForks := false
	if raw := strings.TrimSpace(r.URL.Query().Get("cascade_forks")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "cascade_forks must be a boolean")
			return
		}
		cascadeForks = parsed
	}
	var activeCheck func(ctx context.Context, sid string) (bool, error)
	if h.turns != nil {
		activeCheck = h.turns.HasActiveTurn
	}
	res, err := h.sessions.DeleteOwnerSession(r.Context(), &turnstore.DeleteSessionRequest{
		OwnerID:       dev.OwnerID,
		SessionID:     sessionID,
		CascadeForks:  cascadeForks,
		HasActiveTurn: activeCheck,
	})
	if err != nil {
		switch {
		case fault.HasCode(err, turnstore.ErrorCodePolicyDenied):
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
		case fault.HasCode(err, turnstore.ErrorCodeSessionNotFound):
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session not found")
		default:
			writeFaultError(w, err)
		}
		return
	}
	if h.hub != nil {
		if raw, mErr := json.Marshal(struct {
			SessionID         string   `json:"session_id"`
			DeletedSessionIDs []string `json:"deleted_session_ids"`
		}{
			SessionID:         sessionID,
			DeletedSessionIDs: res.DeletedSessionIDs,
		}); mErr == nil {
			h.hub.Publish(dev.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      "session.deleted",
				SessionID: sessionID,
				Payload:   raw,
			})
		}
	}
	h.logger.InfoContext(r.Context(), "app session deleted",
		"session_id", sessionID,
		"deleted_count", len(res.DeletedSessionIDs),
		"cascade_forks", cascadeForks,
		"device_id", dev.ID,
	)
	writeJSON(w, http.StatusOK, struct {
		Deleted           bool     `json:"deleted"`
		SessionID         string   `json:"session_id"`
		DeletedSessionIDs []string `json:"deleted_session_ids"`
	}{
		Deleted:           true,
		SessionID:         sessionID,
		DeletedSessionIDs: res.DeletedSessionIDs,
	})
}

func (h *Handler) handleSetSessionMode(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	if turn.IsReservedSessionID(sessionID) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "internal run sessions do not support delivery mode overrides")
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	rawMode := strings.TrimSpace(body.Mode)
	if rawMode == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "mode must be one of queue, steer, interrupt, or default")
		return
	}
	parsed, ok := turn.ParseSessionDeliveryMode(rawMode)
	if !ok {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "mode must be one of queue, steer, interrupt, or default")
		return
	}
	sess, err := h.ensureOwnerAppSession(r.Context(), sessionID, dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if err := h.sessions.SetSessionDeliveryMode(r.Context(), sess.ID, parsed); err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID       string            `json:"session_id"`
		EffectiveMode   turn.DeliveryMode `json:"effective_mode"`
		SessionOverride turn.DeliveryMode `json:"session_override"`
		DefaultMode     turn.DeliveryMode `json:"default_mode"`
		Updated         bool              `json:"updated"`
	}{
		SessionID:       sess.ID,
		EffectiveMode:   turn.ResolveDeliveryMode(parsed, h.defaultDeliveryMode),
		SessionOverride: parsed,
		DefaultMode:     h.defaultDeliveryMode,
		Updated:         true,
	})
}

func (h *Handler) handleSetSessionTitle(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	if turn.IsReservedSessionID(sessionID) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "internal run sessions do not support title updates")
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if turnstore.SanitizeSessionTitle(body.Title) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "title must not be empty")
		return
	}
	sess, err := h.sessions.Get(r.Context(), sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if sess.OwnerID != dev.OwnerID {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
		return
	}
	_, saved, err := h.sessions.SetSessionTitle(r.Context(), sess.ID, body.Title, true)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if h.hub != nil {
		if raw, mErr := json.Marshal(struct {
			SessionID   string `json:"session_id"`
			Title       string `json:"title"`
			TitleLocked bool   `json:"title_locked"`
		}{
			SessionID:   sess.ID,
			Title:       saved,
			TitleLocked: true,
		}); mErr == nil {
			h.hub.Publish(dev.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      "session.updated",
				SessionID: sess.ID,
				Payload:   raw,
			})
		}
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID   string `json:"session_id"`
		Title       string `json:"title"`
		TitleLocked bool   `json:"title_locked"`
		Updated     bool   `json:"updated"`
	}{
		SessionID:   sess.ID,
		Title:       saved,
		TitleLocked: true,
		Updated:     true,
	})
}

func (h *Handler) handleListSessionEvents(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if turn.IsReservedSessionID(sessionID) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "internal session events cannot be accessed directly")
		return
	}
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	sess, err := h.sessions.Get(r.Context(), sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if sess.OwnerID != dev.OwnerID {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
		return
	}
	q := r.URL.Query()
	var afterSeq uint64
	hasAfter := false
	if raw := strings.TrimSpace(q.Get("after_seq")); raw != "" {
		parsed, pErr := strconv.ParseUint(raw, 10, 64)
		if pErr != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "after_seq must be an unsigned integer")
			return
		}
		afterSeq = parsed
		hasAfter = true
	}
	var beforeSeq uint64
	hasBefore := false
	if raw := strings.TrimSpace(q.Get("before_seq")); raw != "" {
		parsed, pErr := strconv.ParseUint(raw, 10, 64)
		if pErr != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "before_seq must be an unsigned integer")
			return
		}
		beforeSeq = parsed
		hasBefore = true
	}
	tail := false
	if raw := strings.TrimSpace(q.Get("tail")); raw != "" {
		parsed, pErr := strconv.ParseBool(raw)
		if pErr != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "tail must be a boolean")
			return
		}
		tail = parsed
	}
	if (hasAfter && hasBefore) || (hasAfter && tail) || (hasBefore && tail) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "after_seq, before_seq, and tail are mutually exclusive")
		return
	}
	limit := defaultSessionEventsLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, pErr := strconv.Atoi(raw)
		if pErr != nil || parsed < 1 || parsed > maxSessionEventsLimit {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	page, err := h.sessions.ListEventsPage(r.Context(), turnstore.ListEventsFilter{
		SessionID: sessionID,
		AfterSeq:  afterSeq,
		HasAfter:  hasAfter,
		BeforeSeq: beforeSeq,
		HasBefore: hasBefore,
		Tail:      tail,
		Limit:     limit,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	events := page.Events
	if events == nil {
		events = []turn.Event{}
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID     string       `json:"session_id"`
		Events        []turn.Event `json:"events"`
		HasMoreBefore bool         `json:"has_more_before"`
		OldestSeq     uint64       `json:"oldest_seq"`
		LatestSeq     uint64       `json:"latest_seq"`
	}{
		SessionID:     sessionID,
		Events:        events,
		HasMoreBefore: page.HasMoreBefore,
		OldestSeq:     page.OldestSeq,
		LatestSeq:     page.LatestSeq,
	})
}

func (h *Handler) handleContinueSession(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	sess, err := h.sessions.Get(r.Context(), sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if sess.OwnerID != dev.OwnerID {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
		return
	}
	latestSeq, err := h.sessions.LatestSessionSequence(r.Context(), sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if latestSeq == 0 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "cannot continue an empty session")
		return
	}
	res, err := h.sessions.ForkSession(r.Context(), &turnstore.ForkRequest{
		SourceSessionID: sessionID,
		SourceSequence:  latestSeq,
		CallerOwnerID:   dev.OwnerID,
		IdempotencyKey:  strings.TrimSpace(r.Header.Get("Idempotency-Key")),
		ChildOrigin:     string(turn.OriginApp),
		Now:             h.clock().UTC(),
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		SessionID       string    `json:"session_id"`
		ForkID          string    `json:"fork_id"`
		SourceSessionID string    `json:"source_session_id"`
		SourceSequence  uint64    `json:"source_sequence"`
		Tainted         bool      `json:"tainted"`
		CreatedAt       time.Time `json:"created_at"`
	}{
		SessionID:       res.ChildSessionID,
		ForkID:          res.ForkID,
		SourceSessionID: res.SourceSessionID,
		SourceSequence:  res.SourceSequence,
		Tainted:         res.Tainted,
		CreatedAt:       res.CreatedAt,
	})
}

func (h *Handler) resolveSessionEffectivePosture(
	ctx context.Context,
	originStr string,
	proj *workspace.Project,
	overrideApproval string,
	overrideApprovalExpires *time.Time,
	overrideSandbox string,
	overrideSandboxExpires *time.Time,
) security.EffectiveModes {
	origin := turn.Origin(cmp.Or(strings.TrimSpace(originStr), string(turn.OriginApp)))
	if h != nil && h.securityPolicy != nil {
		snap := h.securityPolicy.LoadBaseSnapshot(ctx)
		var scoped security.ScopedOverrides
		if proj != nil {
			scoped.ProjectApprovalMode = security.ApprovalMode(strings.TrimSpace(proj.DefaultApprovalMode))
			scoped.ProjectApprovalExpiresAt = proj.ApprovalExpiresAt
			scoped.ProjectSandboxMode = security.SandboxMode(strings.TrimSpace(proj.DefaultSandboxMode))
		}
		scoped.SessionApprovalMode = security.ApprovalMode(strings.TrimSpace(overrideApproval))
		scoped.SessionApprovalExpiresAt = overrideApprovalExpires
		scoped.SessionSandboxMode = security.SandboxMode(strings.TrimSpace(overrideSandbox))
		scoped.SessionSandboxExpiresAt = overrideSandboxExpires
		return h.securityPolicy.ResolveEffective(&snap, principal.ClassOwner, origin, &scoped)
	}
	now := h.clock().UTC()
	appMode := security.ApprovalModeAutoSafe
	var appExp *time.Time
	if proj != nil {
		if pm := security.ApprovalMode(strings.TrimSpace(proj.DefaultApprovalMode)); pm.Valid() {
			if pm != security.ApprovalModeBypass || proj.ApprovalExpiresAt == nil || now.Before(proj.ApprovalExpiresAt.UTC()) {
				appMode = pm
				if pm == security.ApprovalModeBypass {
					appExp = proj.ApprovalExpiresAt
				}
			}
		}
	}
	if sm := security.ApprovalMode(strings.TrimSpace(overrideApproval)); sm.Valid() {
		if sm != security.ApprovalModeBypass || overrideApprovalExpires == nil || now.Before(overrideApprovalExpires.UTC()) {
			appMode = sm
			if sm == security.ApprovalModeBypass {
				appExp = overrideApprovalExpires
			} else {
				appExp = nil
			}
		}
	}
	sbMode := security.SandboxModeEnforce
	var sbExp *time.Time
	if proj != nil {
		if ps := security.SandboxMode(strings.TrimSpace(proj.DefaultSandboxMode)); ps.Valid() {
			sbMode = ps
		}
	}
	if ss := security.SandboxMode(strings.TrimSpace(overrideSandbox)); ss.Valid() {
		if ss != security.SandboxModeNone || overrideSandboxExpires == nil || now.Before(overrideSandboxExpires.UTC()) {
			sbMode = ss
			if ss == security.SandboxModeNone {
				sbExp = overrideSandboxExpires
			} else {
				sbExp = nil
			}
		}
	}
	return security.EffectiveModes{
		ApprovalMode:      appMode,
		ApprovalExpiresAt: appExp,
		SandboxMode:       sbMode,
		SandboxExpiresAt:  sbExp,
	}
}

func (h *Handler) handlePatchSession(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "session store is unavailable")
		return
	}
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required to update sessions")
		return
	}
	var body struct {
		ProjectID             patchString                  `json:"project_id"`
		ApprovalMode          patchString                  `json:"approval_mode"`
		ApprovalTTL           string                       `json:"approval_ttl,omitempty"`
		SandboxMode           patchString                  `json:"sandbox_mode"`
		SandboxTTL            string                       `json:"sandbox_ttl,omitempty"`
		Pace                  patchString                  `json:"pace"`
		Model                 patchString                  `json:"model"`
		Skill                 patchString                  `json:"skill"`
		Learn                 *bool                        `json:"learn,omitempty"`
		CleanupLearned        bool                         `json:"cleanup_learned,omitempty"`
		RemoveLearnedFromChat bool                         `json:"remove_learned_from_chat,omitempty"`
		RequestDigest         string                       `json:"request_digest,omitempty"`
		PreviewDigest         string                       `json:"preview_digest,omitempty"`
		UnlockProof           *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	var validatedProj *workspace.Project
	projectID := ""
	if body.ProjectID.Present {
		projectID = body.ProjectID.Value
		if len(projectID) > workspace.MaxProjectIDLen {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "project_id exceeds 64 characters")
			return
		}
		if projectID != "" && h.projects != nil {
			proj, pErr := h.projects.GetProject(r.Context(), dev.OwnerID, projectID)
			if pErr != nil {
				writeProjectStoreError(w, pErr)
				return
			}
			if proj.Archived {
				writeAppError(w, http.StatusConflict, ErrorCode(workspace.ErrorCodeProjectArchived), "project is archived")
				return
			}
			projCopy := proj
			validatedProj = &projCopy
		}
	}

	var parsedTTL time.Duration
	hasSandboxTTL := strings.TrimSpace(body.SandboxTTL) != ""
	hasApprovalTTL := strings.TrimSpace(body.ApprovalTTL) != ""
	modifiesSecurity := body.ApprovalMode.Present || hasApprovalTTL || body.SandboxMode.Present || hasSandboxTTL
	modifiesChatOptions := body.Pace.Present || body.Model.Present || body.Skill.Present || body.Learn != nil
	if modifiesSecurity {
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
	}
	if body.Pace.Present {
		p := turn.SessionPace(strings.ToLower(strings.TrimSpace(body.Pace.Value)))
		if !p.Valid() {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "pace must be fast, balanced, thorough, or empty")
			return
		}
	}
	if hasSandboxTTL {
		d, err := time.ParseDuration(strings.TrimSpace(body.SandboxTTL))
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "sandbox_ttl must be a valid duration such as 15m, 30m, or 1h")
			return
		}
		if err := security.ValidateSandboxTTL(d); err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
			return
		}
		if !dev.HasCapability(appdevice.CapabilityConfigAdmin) && d > security.MaxNonAdminTTL {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "devices without settings permission can set full access for at most 1 hour")
			return
		}
		parsedTTL = d
	}
	if body.ApprovalMode.Present {
		v := strings.ToLower(strings.TrimSpace(body.ApprovalMode.Value))
		if v != "" && !security.ApprovalMode(v).Valid() {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "approval_mode must be strict, auto_safe, bypass, or empty")
			return
		}
	}
	if body.SandboxMode.Present {
		v := strings.ToLower(strings.TrimSpace(body.SandboxMode.Value))
		if v != "" && !security.SandboxMode(v).Valid() {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "sandbox_mode must be enforce, none, or empty")
			return
		}
		if v == string(security.SandboxModeNone) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			if err := security.ValidateBoundedSandboxTTL(parsedTTL); err != nil {
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "permanent sandbox_mode=none requires config_admin capability or a bounded sandbox_ttl")
				return
			}
		}
	}

	sess, err := h.ensureOwnerAppSession(r.Context(), sessionID, dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !body.SandboxMode.Present && hasSandboxTTL && parsedTTL == 0 &&
		strings.EqualFold(strings.TrimSpace(sess.SandboxMode), string(security.SandboxModeNone)) &&
		!dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "permanent sandbox_mode=none requires config_admin capability or a bounded sandbox_ttl")
		return
	}

	var beforeProj *workspace.Project
	if strings.TrimSpace(sess.ProjectID) != "" && h.projects != nil {
		if loaded, pErr := h.projects.GetProject(r.Context(), dev.OwnerID, sess.ProjectID); pErr == nil {
			p := loaded
			beforeProj = &p
		}
	}
	afterProj := beforeProj
	effectiveProjectID := sess.ProjectID
	if body.ProjectID.Present {
		effectiveProjectID = projectID
		afterProj = validatedProj
	}

	nextApproval := sess.ApprovalMode
	if body.ApprovalMode.Present {
		nextApproval = strings.ToLower(strings.TrimSpace(body.ApprovalMode.Value))
	}
	nextApprovalExpires := sess.ApprovalExpiresAt
	updateApprovalExpiry := false
	if body.ApprovalMode.Present || hasApprovalTTL {
		if nextApproval != string(security.ApprovalModeBypass) {
			nextApprovalExpires = nil
			updateApprovalExpiry = true
		} else {
			parsedExp, expStatus, expCode, expMsg := resolveApprovalExpiryInput(
				body.ApprovalTTL,
				nextApproval,
				dev,
				h.clock().UTC(),
				h.ownerLocation(),
			)
			if expStatus != 0 {
				writeAppError(w, expStatus, expCode, expMsg)
				return
			}
			nextApprovalExpires = parsedExp
			updateApprovalExpiry = true
		}
	}

	nextSandbox := sess.SandboxMode
	nextSandboxExpires := sess.SandboxExpiresAt
	if body.SandboxMode.Present {
		nextSandbox = strings.ToLower(strings.TrimSpace(body.SandboxMode.Value))
		if nextSandbox == string(security.SandboxModeNone) && parsedTTL > 0 {
			exp := h.clock().UTC().Add(parsedTTL)
			nextSandboxExpires = &exp
		} else {
			nextSandboxExpires = nil
		}
	} else if hasSandboxTTL {
		if strings.EqualFold(nextSandbox, string(security.SandboxModeNone)) && parsedTTL > 0 {
			exp := h.clock().UTC().Add(parsedTTL)
			nextSandboxExpires = &exp
		} else {
			nextSandboxExpires = nil
		}
	}

	beforeEff := h.resolveSessionEffectivePosture(
		r.Context(),
		sess.Origin,
		beforeProj,
		sess.ApprovalMode,
		sess.ApprovalExpiresAt,
		sess.SandboxMode,
		sess.SandboxExpiresAt,
	)
	afterEff := h.resolveSessionEffectivePosture(
		r.Context(),
		sess.Origin,
		afterProj,
		nextApproval,
		nextApprovalExpires,
		nextSandbox,
		nextSandboxExpires,
	)
	loosens := security.IsApprovalLoosening(beforeEff.ApprovalMode, afterEff.ApprovalMode) ||
		security.IsSandboxLoosening(beforeEff.SandboxMode, afterEff.SandboxMode) ||
		(beforeEff.ApprovalMode == security.ApprovalModeBypass && afterEff.ApprovalMode == security.ApprovalModeBypass && isExpiryLoosening(beforeEff.ApprovalExpiresAt, afterEff.ApprovalExpiresAt)) ||
		(beforeEff.SandboxMode == security.SandboxModeNone && afterEff.SandboxMode == security.SandboxModeNone && isExpiryLoosening(beforeEff.SandboxExpiresAt, afterEff.SandboxExpiresAt))
	if loosens {
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		payloadSHA, shaErr := ComputeSessionSecurityPayloadSHA256(
			sess.ID,
			effectiveProjectID,
			nextApproval,
			body.ApprovalTTL,
			nextSandbox,
			body.SandboxTTL,
		)
		if shaErr != nil {
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash session security payload")
			return
		}
		if status, code, msg := h.verifySafetyUnlockProof(
			r.Context(),
			dev,
			SafetySessionSecurityOp,
			payloadSHA,
			body.RequestDigest,
			body.PreviewDigest,
			body.UnlockProof,
		); status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
	}

	if body.ProjectID.Present {
		if err := h.sessions.SetSessionProject(r.Context(), dev.OwnerID, sess.ID, projectID); err != nil {
			switch {
			case fault.HasCode(err, turnstore.ErrorCodeProjectNotFound):
				writeAppError(w, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectNotFound), "project not found")
			case fault.HasCode(err, turnstore.ErrorCodeProjectArchived):
				writeAppError(w, http.StatusConflict, ErrorCode(workspace.ErrorCodeProjectArchived), "project is archived")
			case fault.HasCode(err, turnstore.ErrorCodePolicyDenied):
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
			case fault.HasCode(err, turnstore.ErrorCodeSessionNotFound):
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session not found")
			default:
				writeFaultError(w, err)
			}
			return
		}
	}

	overrideApproval := sess.ApprovalMode
	overrideApprovalExpires := sess.ApprovalExpiresAt
	overrideSandbox := sess.SandboxMode
	overrideExpires := sess.SandboxExpiresAt
	if modifiesSecurity {
		req := &turnstore.SetSessionSecurityModesRequest{
			OwnerID:              dev.OwnerID,
			SessionID:            sess.ID,
			ApprovalExpiresAt:    nextApprovalExpires,
			UpdateApprovalExpiry: updateApprovalExpiry,
		}
		if body.ApprovalMode.Present {
			v := nextApproval
			req.ApprovalMode = &v
		}
		if body.SandboxMode.Present {
			v := nextSandbox
			req.SandboxMode = &v
			if strings.EqualFold(v, string(security.SandboxModeNone)) && parsedTTL > 0 {
				exp := h.clock().UTC().Add(parsedTTL)
				req.SandboxExpiresAt = &exp
				req.UpdateSandboxExpiry = true
			} else {
				req.UpdateSandboxExpiry = true
			}
		} else if hasSandboxTTL {
			if parsedTTL > 0 {
				exp := h.clock().UTC().Add(parsedTTL)
				req.SandboxExpiresAt = &exp
			}
			req.UpdateSandboxExpiry = true
		}
		savedModes, mErr := h.sessions.SetSessionSecurityModes(r.Context(), req)
		if mErr != nil {
			switch {
			case fault.HasCode(mErr, turnstore.ErrorCodeInvalidArgument):
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, mErr.Error())
			case fault.HasCode(mErr, turnstore.ErrorCodePolicyDenied):
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
			case fault.HasCode(mErr, turnstore.ErrorCodeSessionNotFound):
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session not found")
			default:
				writeFaultError(w, mErr)
			}
			return
		}
		overrideApproval = savedModes.ApprovalMode
		overrideApprovalExpires = savedModes.ApprovalExpiresAt
		overrideSandbox = savedModes.SandboxMode
		overrideExpires = savedModes.SandboxExpiresAt
	}

	effectiveOptions := sess.Options
	learnEnabled := sess.LearnEnabled()
	if body.Learn != nil && h.memoryPage != nil {
		learnRes, lErr := h.memoryPage.SetSessionLearn(r.Context(), dev.OwnerID, sess.ID, *body.Learn, body.CleanupLearned || body.RemoveLearnedFromChat)
		if lErr != nil {
			writeMemoryServiceError(w, lErr)
			return
		}
		learnEnabled = learnRes.Learn
		effectiveOptions.Learn = &learnEnabled
		h.broadcastMemoryChanged(dev.OwnerID, "session_learn")
	}
	if modifiesChatOptions {
		if body.Model.Present {
			modelID := strings.TrimSpace(body.Model.Value)
			if modelID != "" && h.chatOptions != nil {
				localOnly := h.chatOptions.IsLocalOnly(r.Context(), sess.AgentID)
				if _, vErr := h.chatOptions.ValidateModel(r.Context(), sess.AgentID, modelID, localOnly); vErr != nil {
					if fault.HasCode(vErr, ErrorCodeForbidden) {
						writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, vErr.Error())
						return
					}
					writeAppError(w, http.StatusConflict, ErrorCodeModelUnavailable, vErr.Error())
					return
				}
			}
		}
		optReq := &turnstore.SetSessionOptionsRequest{
			OwnerID:   dev.OwnerID,
			SessionID: sess.ID,
			Learn:     body.Learn,
		}
		if body.Pace.Present {
			p := turn.SessionPace(strings.ToLower(strings.TrimSpace(body.Pace.Value)))
			optReq.Pace = &p
		}
		if body.Model.Present {
			m := strings.TrimSpace(body.Model.Value)
			optReq.Model = &m
		}
		if body.Skill.Present {
			sk := strings.TrimSpace(body.Skill.Value)
			optReq.Skill = &sk
		}
		savedOpts, oErr := h.sessions.SetSessionOptions(r.Context(), optReq)
		if oErr != nil {
			writeFaultError(w, oErr)
			return
		}
		effectiveOptions = savedOpts
		if savedOpts.Learn != nil {
			learnEnabled = *savedOpts.Learn
		}
	}

	resp := h.buildSessionUpdatedPayload(r.Context(), dev.OwnerID, &turn.Session{
		ID:                sess.ID,
		AgentID:           sess.AgentID,
		Origin:            sess.Origin,
		ProjectID:         effectiveProjectID,
		ApprovalMode:      overrideApproval,
		ApprovalExpiresAt: overrideApprovalExpires,
		SandboxMode:       overrideSandbox,
		SandboxExpiresAt:  overrideExpires,
		Options:           effectiveOptions,
		Learn:             &learnEnabled,
	}, afterProj)
	if h.hub != nil {
		if raw, mErr := json.Marshal(resp); mErr == nil {
			h.hub.Publish(dev.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      "session.updated",
				SessionID: sess.ID,
				Payload:   raw,
			})
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type sessionUpdatedPayload struct {
	SessionID            string            `json:"session_id"`
	ProjectID            *string           `json:"project_id"`
	ProjectSlug          string            `json:"project_slug,omitempty"`
	ProjectName          string            `json:"project_name,omitempty"`
	ProjectHostKind      string            `json:"project_host_kind,omitempty"`
	ProjectFolderCount   int               `json:"project_folder_count,omitempty"`
	ApprovalMode         string            `json:"approval_mode,omitempty"`
	ApprovalSource       string            `json:"approval_source,omitempty"`
	ApprovalModeOverride string            `json:"approval_mode_override,omitempty"`
	ApprovalExpiresAt    string            `json:"approval_expires_at,omitempty"`
	SandboxMode          string            `json:"sandbox_mode,omitempty"`
	SandboxSource        string            `json:"sandbox_source,omitempty"`
	SandboxModeOverride  string            `json:"sandbox_mode_override,omitempty"`
	SandboxExpiresAt     string            `json:"sandbox_expires_at,omitempty"`
	Pace                 string            `json:"pace,omitempty"`
	Model                string            `json:"model,omitempty"`
	Skill                string            `json:"skill,omitempty"`
	Learn                *bool             `json:"learn,omitempty"`
	PacesAvailable       []string          `json:"paces_available,omitempty"`
	ModelsAvailable      []ChatModelOption `json:"models_available,omitempty"`
}

func (h *Handler) buildSessionUpdatedPayload(ctx context.Context, ownerID string, sess *turn.Session, knownProject *workspace.Project) sessionUpdatedPayload {
	effectiveProjectID := strings.TrimSpace(sess.ProjectID)
	secView := sessionListItem{
		SessionSummary: turnstore.SessionSummary{
			ID:        sess.ID,
			Origin:    sess.Origin,
			ProjectID: effectiveProjectID,
		},
	}
	h.populateSessionSecurity(ctx, ownerID, &secView, sess.ApprovalMode, sess.ApprovalExpiresAt, sess.SandboxMode, sess.SandboxExpiresAt)

	var respProjID *string
	var projSlug, projName, projHostKind string
	var projFolderCount int
	if effectiveProjectID != "" {
		respProjID = &effectiveProjectID
		proj := knownProject
		if proj == nil && h.projects != nil {
			if loaded, err := h.projects.GetProject(ctx, ownerID, effectiveProjectID); err == nil {
				proj = &loaded
			}
		}
		if proj != nil {
			projSlug = proj.Slug
			projName = proj.Name
			projHostKind = proj.HostKind()
			projFolderCount = len(proj.Folders)
		}
	}
	out := sessionUpdatedPayload{
		SessionID:            sess.ID,
		ProjectID:            respProjID,
		ProjectSlug:          projSlug,
		ProjectName:          projName,
		ProjectHostKind:      projHostKind,
		ProjectFolderCount:   projFolderCount,
		ApprovalMode:         secView.ApprovalMode,
		ApprovalSource:       secView.ApprovalSource,
		ApprovalModeOverride: secView.ApprovalModeOverride,
		ApprovalExpiresAt:    secView.ApprovalExpiresAt,
		SandboxMode:          secView.SandboxMode,
		SandboxSource:        secView.SandboxSource,
		SandboxModeOverride:  secView.SandboxModeOverride,
		SandboxExpiresAt:     secView.SandboxExpiresAt,
		Pace:                 string(sess.Options.Pace),
		Model:                sess.Options.Model,
		Skill:                sess.Options.Skill,
		Learn:                sess.Options.Learn,
	}
	if out.Learn == nil && sess.Learn != nil {
		out.Learn = sess.Learn
	}
	if h.chatOptions != nil {
		localOnly := h.chatOptions.IsLocalOnly(ctx, sess.AgentID)
		out.PacesAvailable = h.chatOptions.PacesAvailable(ctx, sess.AgentID, sess.Options.Model)
		out.ModelsAvailable = h.chatOptions.ModelsAvailable(ctx, sess.AgentID, localOnly)
	}
	return out
}

func (h *Handler) populateSessionChatOptions(ctx context.Context, item *sessionListItem, agentID string, opts turn.SessionOptions) {
	if item == nil {
		return
	}
	item.Pace = string(opts.Pace)
	item.Model = opts.Model
	item.Skill = opts.Skill
	item.Learn = opts.Learn
	if h.chatOptions != nil {
		localOnly := h.chatOptions.IsLocalOnly(ctx, agentID)
		item.PacesAvailable = h.chatOptions.PacesAvailable(ctx, agentID, opts.Model)
		item.ModelsAvailable = h.chatOptions.ModelsAvailable(ctx, agentID, localOnly)
	}
}

func (h *Handler) publishSessionProjectUpdate(ctx context.Context, ownerID string, sess *turn.Session) {
	if h == nil || h.hub == nil || sess == nil {
		return
	}
	payload := h.buildSessionUpdatedPayload(ctx, ownerID, sess, nil)
	if raw, mErr := json.Marshal(payload); mErr == nil {
		h.hub.Publish(ownerID, &turn.HubFrame{
			Stream:    turn.HubStreamChat,
			Type:      "session.updated",
			SessionID: sess.ID,
			Payload:   raw,
		})
	}
}

type sendMessageAboutPayload struct {
	InboxUpdate string `json:"inbox_update,omitempty"`
	Automation  string `json:"automation,omitempty"`
}

type sendMessagePayload struct {
	Text          string                   `json:"text"`
	AttachmentIDs []string                 `json:"attachment_ids,omitempty"`
	TierHint      string                   `json:"tier_hint,omitempty"`
	EffortHint    string                   `json:"effort_hint,omitempty"`
	Skill         string                   `json:"skill,omitempty"`
	ProjectID     string                   `json:"project_id,omitempty"`
	About         *sendMessageAboutPayload `json:"about,omitempty"`
}

type remoteTargetPreflightError struct {
	status     int
	code       string
	message    string
	deviceID   string
	deviceName string
	reason     string
}

func (e *remoteTargetPreflightError) Error() string {
	return e.message
}

type turnOverrides struct {
	skill      *runtimeingress.SkillPin
	tierHint   runtimeingress.TierHint
	effortHint runtimeingress.EffortLevel
	text       string
}

func (h *Handler) resolveTurnOverrides(ctx context.Context, body *sendMessagePayload, overrides *turnOverrides) (*turnOverrides, error) {
	if overrides != nil {
		return overrides, nil
	}
	tierHint, validTier := runtimeingress.ParseTierHint(body.TierHint)
	if !validTier {
		return nil, invalidArg("invalid tier_hint")
	}
	effortHint, validEffort := runtimeingress.ParseEffortLevel(body.EffortHint)
	if !validEffort {
		return nil, invalidArg("invalid effort_hint")
	}
	resolved := &turnOverrides{tierHint: tierHint, effortHint: effortHint}
	name := strings.TrimSpace(body.Skill)
	if name == "" {
		return resolved, nil
	}
	if h.skills == nil {
		return nil, fault.New(ErrorCodeSkillUnavailable, "skills are unavailable")
	}
	pin, err := h.skills.Activate(ctx, name)
	if err != nil {
		return nil, fault.New(ErrorCodeSkillUnavailable, "skill is not available: "+name)
	}
	resolved.skill = &pin
	return resolved, nil
}

func (h *Handler) submitAppMessage(ctx context.Context, dev *appdevice.Device, sessionID, idempotencyKey string, body *sendMessagePayload, overrides *turnOverrides) (res SubmitResult, resolvedSessionID string, err error) {
	if h.turns == nil {
		return SubmitResult{}, "", fault.New(ErrorCodeUnavailable, "turn runtime is unavailable")
	}
	if body == nil {
		return SubmitResult{}, "", invalidArg("message body is required")
	}
	var (
		aboutPart        *runtimeingress.InputPart
		inputTainted     bool
		inputTaintSource turn.TaintSource
	)
	if body.About != nil {
		updateID := strings.TrimSpace(body.About.InboxUpdate)
		automationID := strings.TrimSpace(body.About.Automation)
		if (updateID == "" && automationID == "") || (updateID != "" && automationID != "") {
			return SubmitResult{}, "", invalidArg("about must specify exactly one of inbox_update or automation")
		}
		if strings.TrimSpace(body.Text) == "" {
			return SubmitResult{}, "", invalidArg("text is required when asking about an item")
		}
		if h.inbox == nil {
			return SubmitResult{}, "", fault.New(ErrorCodeUnavailable, "inbox is unavailable")
		}
		aboutCtx, aboutErr := h.inbox.ResolveAbout(ctx, dev.OwnerID, updateID, automationID)
		if aboutErr != nil {
			return SubmitResult{}, "", aboutErr
		}
		aboutPart = &runtimeingress.InputPart{
			Text:   aboutCtx.Text,
			Source: runtimeingress.PartSourceInboxContext,
			Detail: aboutCtx.Detail,
		}
		if aboutCtx.Tainted {
			inputTainted = true
			inputTaintSource = turn.TaintSource(aboutCtx.TaintSource)
			if !turn.IsValidTaintSource(inputTaintSource) {
				inputTaintSource = turn.TaintSourceInboxUpdate
			}
		}
	}

	resolved, err := h.resolveTurnOverrides(ctx, body, overrides)
	if err != nil {
		return SubmitResult{}, "", err
	}
	requestedProjectID := strings.TrimSpace(body.ProjectID)
	if requestedProjectID != "" {
		if len(requestedProjectID) > workspace.MaxProjectIDLen {
			return SubmitResult{}, "", invalidArg("project_id exceeds 64 characters")
		}
		if preErr := h.preflightProjectForTurn(ctx, dev, requestedProjectID); preErr != nil {
			return SubmitResult{}, "", preErr
		}
	}
	sess, boundProject, err := h.ensureOwnerAppSessionWithProject(ctx, sessionID, dev.OwnerID, requestedProjectID)
	if err != nil {
		return SubmitResult{}, "", err
	}
	effectiveProjectID := cmp.Or(requestedProjectID, strings.TrimSpace(sess.ProjectID))
	var effectiveTarget *turn.ExecutionTarget
	if effectiveProjectID != "" {
		if requestedProjectID == "" {
			if len(effectiveProjectID) > workspace.MaxProjectIDLen {
				return SubmitResult{}, "", invalidArg("project_id exceeds 64 characters")
			}
			if preErr := h.preflightProjectForTurn(ctx, dev, effectiveProjectID); preErr != nil {
				return SubmitResult{}, "", preErr
			}
		}
		effectiveTarget = &turn.ExecutionTarget{ProjectID: effectiveProjectID}
	}
	if boundProject && h.hub != nil {
		h.publishSessionProjectUpdate(ctx, dev.OwnerID, &sess)
	}

	parts := make([]runtimeingress.InputPart, 0, 2+len(body.AttachmentIDs))
	if trimmed := strings.TrimSpace(body.Text); trimmed != "" {
		parts = append(parts, runtimeingress.InputPart{Text: trimmed})
	}
	if aboutPart != nil {
		parts = append(parts, *aboutPart)
	}
	for _, attID := range body.AttachmentIDs {
		attID = strings.TrimSpace(attID)
		if attID == "" {
			continue
		}
		if h.attachments == nil || h.attachments.Store == nil {
			return SubmitResult{}, "", fault.New(ErrorCodeUnavailable, "attachment store is unavailable")
		}
		rec, found, getErr := h.attachments.Store.GetAttachmentUploadByArtifactID(ctx, sess.ID, attID)
		if getErr != nil {
			return SubmitResult{}, "", getErr
		}
		if !found {
			return SubmitResult{}, "", fault.New(ErrorCodeNotFound, "attachment not found in session: "+attID)
		}
		part, unmarshalErr := decodeInputPart(rec.PartJSON)
		if unmarshalErr != nil {
			return SubmitResult{}, "", fmt.Errorf("decode attachment part: %w", unmarshalErr)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return SubmitResult{}, "", invalidArg("text or attachment_ids is required")
	}

	var randBuf [12]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		return SubmitResult{}, "", err
	}
	reqTurnID := "appturn_" + strings.ToLower(idBase32.EncodeToString(randBuf[:]))
	replyCtx, err := json.Marshal(struct {
		DeviceID string `json:"device_id"`
	}{DeviceID: dev.ID})
	if err != nil {
		return SubmitResult{}, "", err
	}
	effectiveTier := resolved.tierHint
	effectiveEffort := resolved.effortHint
	if effectiveTier == "" && effectiveEffort == "" {
		switch sess.Options.Pace {
		case turn.SessionPaceFast:
			effectiveTier = runtimeingress.TierHintFast
			effectiveEffort = runtimeingress.EffortLow
		case turn.SessionPaceThorough:
			effectiveTier = runtimeingress.TierHintDeep
			effectiveEffort = runtimeingress.EffortHigh
		case turn.SessionPaceBalanced:
		}
	}
	effectiveSkill := resolved.skill
	if effectiveSkill == nil && strings.TrimSpace(sess.Options.Skill) != "" && h.skills != nil {
		if pin, sErr := h.skills.Activate(ctx, strings.TrimSpace(sess.Options.Skill)); sErr == nil {
			effectiveSkill = &pin
		}
	}
	pinnedModel := strings.TrimSpace(sess.Options.Model)
	if pinnedModel != "" && h.chatOptions != nil {
		localOnly := h.chatOptions.IsLocalOnly(ctx, sess.AgentID)
		if _, vErr := h.chatOptions.ValidateModel(ctx, sess.AgentID, pinnedModel, localOnly); vErr != nil {
			return SubmitResult{}, "", fault.Wrap(ErrorCodeModelUnavailable, vErr.Error(), vErr)
		}
	}
	// Chat sent over the socket passes no request the activity check sees.
	h.ownerActed(ctx, dev)
	submitted, err := h.turns.Submit(ctx, &turn.TurnRequest{
		TurnID:           reqTurnID,
		SessionID:        sess.ID,
		PrincipalID:      dev.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginApp,
		ReplyContext:     replyCtx,
		Parts:            parts,
		InputTainted:     inputTainted,
		InputTaintSource: inputTaintSource,
		IdempotencyKey:   strings.TrimSpace(idempotencyKey),
		AgentID:          sess.AgentID,
		TierHint:         effectiveTier,
		EffortHint:       effectiveEffort,
		ModelOverride:    pinnedModel,
		Skill:            effectiveSkill,
		ExecutionTarget:  effectiveTarget,
		StreamPartial:    true,
	})
	if err != nil {
		return SubmitResult{}, "", err
	}
	return submitted, sess.ID, nil
}

func (h *Handler) handleSendMessage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	var body sendMessagePayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if inv, isCommand := h.slashInvocation(&body); isCommand {
		if h.haltGate != nil && !strings.EqualFold(inv.Name, "stop") {
			if halted, hErr := h.haltGate.IsHalted(r.Context(), dev.OwnerID); hErr != nil || halted {
				writeAppError(w, http.StatusLocked, ErrorCodeAuraStopped, halt.OwnerStoppedReply)
				return
			}
		}
		h.handleSlashCommand(w, r, dev, sessionID, &inv, &body)
		return
	}
	if h.haltGate != nil {
		if halted, hErr := h.haltGate.IsHalted(r.Context(), dev.OwnerID); hErr != nil || halted {
			h.recordHaltedOwnerMessage(r.Context(), dev, sessionID, body.Text)
			writeAppError(w, http.StatusLocked, ErrorCodeAuraStopped, halt.OwnerStoppedReply)
			return
		}
	}
	resolved, err := h.resolveTurnOverrides(r.Context(), &body, nil)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	submitted, resolvedSess, err := h.submitAppMessage(r.Context(), dev, sessionID, r.Header.Get("Idempotency-Key"), &body, resolved)
	if err != nil {
		var projPreErr *projectPreflightError
		if errors.As(err, &projPreErr) {
			writeJSON(w, projPreErr.status, struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				ProjectID        string `json:"project_id,omitempty"`
				ProjectName      string `json:"project_name,omitempty"`
				HostKind         string `json:"host_kind,omitempty"`
				DeviceID         string `json:"device_id,omitempty"`
				DeviceName       string `json:"device_name,omitempty"`
				Reason           string `json:"reason"`
				CanSwitchProject bool   `json:"can_switch_project"`
			}{
				Error: struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				}{
					Code:    projPreErr.code,
					Message: projPreErr.message,
				},
				ProjectID:        projPreErr.projectID,
				ProjectName:      projPreErr.projectName,
				HostKind:         projPreErr.hostKind,
				DeviceID:         projPreErr.deviceID,
				DeviceName:       projPreErr.deviceName,
				Reason:           projPreErr.reason,
				CanSwitchProject: projPreErr.canSwitchProject,
			})
			return
		}
		var preErr *remoteTargetPreflightError
		if errors.As(err, &preErr) {
			writeJSON(w, preErr.status, struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				DeviceID           string `json:"device_id"`
				DeviceName         string `json:"device_name"`
				Reason             string `json:"reason"`
				CanSwitchToStation bool   `json:"can_switch_to_station"`
			}{
				Error: struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				}{
					Code:    preErr.code,
					Message: preErr.message,
				},
				DeviceID:           preErr.deviceID,
				DeviceName:         preErr.deviceName,
				Reason:             preErr.reason,
				CanSwitchToStation: true,
			})
			return
		}
		writeFaultError(w, err)
		return
	}
	writeTurnAccepted(w, &submitted, resolvedSess, resolved)
}

func writeTurnAccepted(w http.ResponseWriter, submitted *SubmitResult, sessionID string, overrides *turnOverrides) {
	var skillName string
	var tierHint runtimeingress.TierHint
	var effortHint runtimeingress.EffortLevel
	if overrides != nil {
		tierHint = overrides.tierHint
		effortHint = overrides.effortHint
		if overrides.skill != nil {
			skillName = overrides.skill.SkillID
		}
	}
	writeJSON(w, http.StatusAccepted, struct {
		Kind       string                     `json:"kind"`
		TurnID     string                     `json:"turn_id"`
		SessionID  string                     `json:"session_id"`
		State      string                     `json:"state"`
		Steered    bool                       `json:"steered,omitempty"`
		SteerID    string                     `json:"steer_id,omitempty"`
		SkillName  string                     `json:"skill_name,omitempty"`
		TierHint   runtimeingress.TierHint    `json:"tier_hint,omitempty"`
		EffortHint runtimeingress.EffortLevel `json:"effort_hint,omitempty"`
	}{
		Kind:       responseKindTurn,
		TurnID:     submitted.TurnID,
		SessionID:  sessionID,
		State:      "accepted",
		Steered:    submitted.Steered,
		SteerID:    submitted.SteerID,
		SkillName:  skillName,
		TierHint:   tierHint,
		EffortHint: effortHint,
	})
}

func (h *Handler) handleCancelSession(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if turn.IsReservedSessionID(sessionID) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "internal session cannot be cancelled directly")
		return
	}
	if h.sessions == nil || h.turns == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "turn runtime is unavailable")
		return
	}
	sess, err := h.sessions.Get(r.Context(), sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if sess.OwnerID != dev.OwnerID {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
		return
	}
	cancelled, err := h.turns.Cancel(r.Context(), sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID string `json:"session_id"`
		Cancelled bool   `json:"cancelled"`
	}{
		SessionID: sessionID,
		Cancelled: cancelled,
	})
}

type approvalCardView struct {
	TokenID             string          `json:"token_id"`
	ApprovalID          string          `json:"approval_id"`
	Kind                string          `json:"kind"`
	RiskClass           string          `json:"risk_class"`
	FreshApproval       bool            `json:"fresh_approval"`
	UnlockRequired      bool            `json:"unlock_required"`
	SessionID           string          `json:"session_id"`
	TurnID              string          `json:"turn_id"`
	ToolName            string          `json:"tool_name"`
	ToolVersion         string          `json:"tool_version"`
	ArgumentsDigest     string          `json:"arguments_digest"`
	PreviewDigest       string          `json:"preview_digest,omitempty"`
	CardText            string          `json:"card_text"`
	FullArguments       string          `json:"full_arguments,omitempty"`
	FullViewRequired    bool            `json:"full_view_required,omitempty"`
	Ask                 json.RawMessage `json:"ask,omitempty"`
	ReasonCode          string          `json:"reason_code,omitempty"`
	TaintSource         string          `json:"taint_source,omitempty"`
	StandingAllowed     bool            `json:"standing_allowed"`
	ScopedGrantLabel    string          `json:"scoped_grant_label,omitempty"`
	State               string          `json:"state"`
	Decision            string          `json:"decision,omitempty"`
	ResolvedSurface     string          `json:"resolved_surface,omitempty"`
	ResolvedDeviceLabel string          `json:"resolved_device_label,omitempty"`
	ReviewerAssessment  json.RawMessage `json:"reviewer_assessment,omitempty"`
	PurchaseCard        json.RawMessage `json:"purchase_card,omitempty"`
	Pairing             json.RawMessage `json:"pairing,omitempty"`
	TargetRect          json.RawMessage `json:"target_rect,omitempty"`
	PreviewArtifactID   string          `json:"preview_artifact_id,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	ExpiresAt           time.Time       `json:"expires_at"`
}

func toApprovalView(c *durable.ApprovalCard, includeFullArgs bool) approvalCardView {
	v := approvalCardView{
		TokenID:             c.TokenID,
		ApprovalID:          c.ApprovalID,
		Kind:                c.EffectiveKind(),
		RiskClass:           c.RiskClass,
		FreshApproval:       c.FreshApproval,
		UnlockRequired:      c.RequiresAppUnlock(),
		SessionID:           c.SessionID,
		TurnID:              c.TurnID,
		ToolName:            c.ToolName,
		ToolVersion:         c.ToolVersion,
		ArgumentsDigest:     c.ArgumentsDigest,
		PreviewDigest:       c.PreviewDigest,
		CardText:            c.CardText,
		FullViewRequired:    c.FullArgumentsText != nil,
		ReasonCode:          c.ReasonCode,
		TaintSource:         c.TaintSource,
		StandingAllowed:     c.StandingAllowed,
		ScopedGrantLabel:    c.ScopedGrantLabel,
		State:               c.State,
		Decision:            c.Decision,
		ResolvedSurface:     c.ResolvedSurface,
		ResolvedDeviceLabel: c.ResolvedDeviceLabel,
		CreatedAt:           c.CreatedAt,
		ExpiresAt:           c.ExpiresAt,
	}
	if includeFullArgs && c.FullArgumentsText != nil && (c.State == durable.ApprovalCardStateOpening || c.State == durable.ApprovalCardStatePending) {
		v.FullArguments = *c.FullArgumentsText
	}
	if c.ReviewerAssessmentJSON != "" {
		v.ReviewerAssessment = json.RawMessage(c.ReviewerAssessmentJSON)
	}
	if c.PurchasePayloadJSON != "" {
		v.PurchaseCard = json.RawMessage(c.PurchasePayloadJSON)
	}
	if c.PairingPayloadJSON != "" {
		v.Pairing = json.RawMessage(c.PairingPayloadJSON)
	}
	switch c.ToolName {
	case "aura_desktop_commit", "aura_desktop_type_secret", "desktop.commit", "desktop.type-secret":
		if cleanedText, metaRect, metaArt := extractApprovalTargetMetadata(c.CardText); len(metaRect) > 0 || metaArt != "" {
			v.CardText = cleanedText
			v.TargetRect = metaRect
			v.PreviewArtifactID = metaArt
		}
	}
	if c.AskJSON != "" && json.Valid([]byte(c.AskJSON)) {
		v.Ask = json.RawMessage(c.AskJSON)
	} else if c.PairingPayloadJSON == "" {
		fallback := ask.Fallback(c.ToolName, v.CardText, c.TaintSource != "")
		if fallback.DetailTruncated && c.FullArgumentsText == nil {
			v.FullViewRequired = true
			if includeFullArgs && (c.State == durable.ApprovalCardStateOpening || c.State == durable.ApprovalCardStatePending) {
				v.FullArguments = v.CardText
			}
		}
		if encoded, err := json.Marshal(fallback); err == nil {
			v.Ask = encoded
		}
	}
	return v
}

func extractApprovalTargetMetadata(cardText string) (cleanedText string, targetRect json.RawMessage, previewArtifactID string) {
	const prefix = "target_metadata:"
	lines := strings.Split(cardText, "\n")
	metaIdx := -1
	var parsedRect struct {
		X      int `json:"x"`
		Y      int `json:"y"`
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	var parsedArtifact string
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		var meta struct {
			PreviewArtifactID string `json:"preview_artifact_id"`
			TargetRect        struct {
				X      int `json:"x"`
				Y      int `json:"y"`
				Width  int `json:"width"`
				Height int `json:"height"`
			} `json:"target_rect"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(trimmed, prefix)), &meta); err == nil {
			metaIdx = i
			parsedRect = meta.TargetRect
			parsedArtifact = strings.TrimSpace(meta.PreviewArtifactID)
			break
		}
	}
	if metaIdx < 0 {
		return cardText, nil, ""
	}
	kept := make([]string, 0, len(lines)-1)
	for i, line := range lines {
		if i == metaIdx {
			continue
		}
		kept = append(kept, line)
	}
	var rectRaw json.RawMessage
	if parsedRect.Width > 0 && parsedRect.Height > 0 {
		if encoded, err := json.Marshal(parsedRect); err == nil {
			rectRaw = encoded
		}
	}
	return strings.Join(kept, "\n"), rectRaw, parsedArtifact
}

func (h *Handler) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	if h.approvalCards == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "approvals are unavailable")
		return
	}
	cards, err := h.approvalCards.ListOpenCards(r.Context(), "", 100)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	out := make([]approvalCardView, 0, len(cards))
	for i := range cards {
		out = append(out, toApprovalView(&cards[i], false))
	}
	writeJSON(w, http.StatusOK, struct {
		Approvals []approvalCardView `json:"approvals"`
	}{Approvals: out})
}

func (h *Handler) routeApprovals(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case strings.HasSuffix(tail, "/challenge") && r.Method == http.MethodPost:
		tokenID := strings.TrimSuffix(tail, "/challenge")
		h.handleApprovalChallenge(w, r, dev, tokenID)
	case strings.HasSuffix(tail, "/resolve") && r.Method == http.MethodPost:
		tokenID := strings.TrimSuffix(tail, "/resolve")
		h.handleApprovalResolve(w, r, dev, tokenID)
	case !strings.Contains(tail, "/") && r.Method == http.MethodGet:
		h.handleGetApproval(w, r, tail)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "approval endpoint not found")
	}
}

func (h *Handler) handleGetApproval(w http.ResponseWriter, r *http.Request, tokenID string) {
	if h.approvalCards == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "approvals are unavailable")
		return
	}
	card, found, err := h.approvalCards.GetCardByToken(r.Context(), tokenID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "approval card not found")
		return
	}
	writeJSON(w, http.StatusOK, toApprovalView(card, true))
}

type approvalChallengeResponse struct {
	*appdevice.ApprovalChallenge
	WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

func (h *Handler) handleApprovalChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tokenID string) {
	if h.approvalCards == nil || h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "approvals are unavailable")
		return
	}
	action := durable.ApprovalActionApprove
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
		if readErr != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read request body")
			return
		}
		if len(raw) > maxJSONBodyBytes {
			writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "request body exceeds maximum size")
			return
		}
		if strings.TrimSpace(string(raw)) != "" {
			var body struct {
				Action string `json:"action"`
			}
			if unmarshalErr := json.Unmarshal(raw, &body); unmarshalErr != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json payload")
				return
			}
			if trimmed := strings.TrimSpace(body.Action); trimmed != "" {
				switch trimmed {
				case durable.ApprovalActionApprove, durable.ApprovalActionAllowStanding, durable.ApprovalActionAllowScoped:
					action = trimmed
				default:
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "unsupported approval challenge action")
					return
				}
			}
		}
	}
	card, found, err := h.approvalCards.GetCardByToken(r.Context(), tokenID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "approval card not found")
		return
	}
	if card.State != durable.ApprovalCardStateOpening && card.State != durable.ApprovalCardStatePending {
		writeAppError(w, http.StatusConflict, ErrorCode(durablesqlite.ErrorCodeApprovalConsumed), "approval card is no longer open")
		return
	}
	chal, err := h.store.IssueApprovalChallenge(r.Context(), card.TokenID, dev.ID, card.ArgumentsDigest, card.PreviewDigest)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	resp := approvalChallengeResponse{ApprovalChallenge: chal}
	if msg, msgErr := appdevice.BuildUnlockMessage(card.TokenID, dev.ID, card.ArgumentsDigest, card.PreviewDigest, chal.Nonce, action); msgErr == nil {
		resp.WebAuthnOptions = h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
	}
	writeJSON(w, http.StatusOK, resp)
}

type resolveApprovalPayload struct {
	Action          string                       `json:"action"`
	ArgumentsDigest string                       `json:"arguments_digest"`
	PreviewDigest   string                       `json:"preview_digest,omitempty"`
	UnlockProof     *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	Note            string                       `json:"note,omitempty"`
}

func (h *Handler) resolveApprovalAction(ctx context.Context, dev *appdevice.Device, tokenID string, body *resolveApprovalPayload) (durable.ResolveApprovalCardResult, error) {
	if h.approvalResolver == nil {
		return durable.ResolveApprovalCardResult{}, fault.New(ErrorCodeUnavailable, "approval resolver is unavailable")
	}
	if body == nil {
		return durable.ResolveApprovalCardResult{}, invalidArg("resolve payload is required")
	}
	res, err := h.approvalResolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         tokenID,
		Action:          strings.TrimSpace(body.Action),
		Channel:         durable.ApprovalChannelApp,
		Actor:           dev.OwnerID,
		ResolvedBy:      dev.OwnerID,
		DeviceID:        dev.ID,
		DeviceLabel:     dev.Name,
		ArgumentsDigest: strings.TrimSpace(body.ArgumentsDigest),
		PreviewDigest:   strings.TrimSpace(body.PreviewDigest),
		UnlockProof:     body.UnlockProof,
		Note:            strings.TrimSpace(body.Note),
		CheckDigest:     true,
	})
	if err == nil {
		h.broadcastInboxChanged(ctx, dev.OwnerID)
	}
	return res, err
}

func (h *Handler) handleApprovalResolve(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tokenID string) {
	var body resolveApprovalPayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	res, err := h.resolveApprovalAction(r.Context(), dev, tokenID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		TokenID    string    `json:"token_id"`
		Decision   string    `json:"decision"`
		ResolvedAt time.Time `json:"resolved_at"`
		Degraded   bool      `json:"degraded,omitempty"`
	}{
		TokenID:    tokenID,
		Decision:   res.Decision,
		ResolvedAt: res.ResolvedAt,
		Degraded:   res.Degraded,
	})
}

type clarificationView struct {
	Kind                string          `json:"kind,omitempty"`
	TokenID             string          `json:"token_id"`
	ClarificationID     string          `json:"clarification_id"`
	SessionID           string          `json:"session_id"`
	ParentSessionID     string          `json:"parent_session_id,omitempty"`
	TurnID              string          `json:"turn_id"`
	ChildID             string          `json:"child_id,omitempty"`
	SpecialistID        string          `json:"specialist_id,omitempty"`
	SpecialistName      string          `json:"specialist_name,omitempty"`
	Questions           json.RawMessage `json:"questions"`
	DraftAnswers        json.RawMessage `json:"draft_answers"`
	CurrentIndex        int             `json:"current_index"`
	AwaitingFreeText    bool            `json:"awaiting_free_text"`
	State               string          `json:"state"`
	ResolvedSurface     string          `json:"resolved_surface,omitempty"`
	ResolvedDeviceLabel string          `json:"resolved_device_label,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	ExpiresAt           time.Time       `json:"expires_at"`
}

func toClarificationView(rec *durable.PendingClarification) clarificationView {
	q := json.RawMessage(rec.QuestionsJSON)
	if len(q) == 0 {
		q = json.RawMessage(`[]`)
	}
	d := json.RawMessage(rec.DraftAnswersJSON)
	if len(d) == 0 {
		d = json.RawMessage(`{}`)
	}
	return clarificationView{
		Kind:                "durable",
		TokenID:             rec.TokenID,
		ClarificationID:     rec.ClarificationID,
		SessionID:           rec.SessionID,
		TurnID:              rec.TurnID,
		Questions:           q,
		DraftAnswers:        d,
		CurrentIndex:        rec.CurrentIndex,
		AwaitingFreeText:    rec.AwaitingFreeText,
		State:               rec.State,
		ResolvedSurface:     rec.ResolvedSurface,
		ResolvedDeviceLabel: rec.ResolvedDeviceLabel,
		CreatedAt:           rec.CreatedAt,
		ExpiresAt:           rec.ExpiresAt,
	}
}

func staffClarificationToView(item *StaffClarificationItem) clarificationView {
	qPayload := []struct {
		Question string `json:"question"`
		Context  string `json:"context,omitempty"`
	}{{Question: item.Question, Context: item.ContextSummary}}
	qRaw, err := json.Marshal(qPayload)
	if err != nil {
		qRaw = json.RawMessage(`[]`)
	}
	return clarificationView{
		Kind:             "staff",
		TokenID:          item.TokenID,
		ClarificationID:  item.TokenID,
		SessionID:        item.ParentSessionID,
		ParentSessionID:  item.ParentSessionID,
		ChildID:          item.ChildID,
		SpecialistID:     item.SpecialistID,
		SpecialistName:   item.SpecialistName,
		Questions:        qRaw,
		DraftAnswers:     json.RawMessage(`{}`),
		AwaitingFreeText: item.State == "pending",
		State:            item.State,
		CreatedAt:        item.CreatedAt,
		ExpiresAt:        item.ExpiresAt,
	}
}

func (h *Handler) handleListClarifications(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.clarificationStore == nil && h.staffClarifications == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "clarifications are unavailable")
		return
	}
	out := make([]clarificationView, 0)
	if h.clarificationStore != nil {
		recs, err := h.clarificationStore.ListOpen(r.Context(), "", 100)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		for i := range recs {
			out = append(out, toClarificationView(&recs[i]))
		}
	}
	if h.staffClarifications != nil && dev != nil {
		items, err := h.staffClarifications.ListPendingForOwner(r.Context(), dev.OwnerID, 100)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		for i := range items {
			out = append(out, staffClarificationToView(&items[i]))
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Clarifications []clarificationView `json:"clarifications"`
	}{Clarifications: out})
}

func (h *Handler) routeClarifications(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case strings.HasSuffix(tail, "/answer") && r.Method == http.MethodPost:
		tokenID := strings.TrimSuffix(tail, "/answer")
		h.handleAnswerClarification(w, r, dev, tokenID)
	case !strings.Contains(tail, "/") && r.Method == http.MethodGet:
		h.handleGetClarification(w, r, dev, tail)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "clarification endpoint not found")
	}
}

func (h *Handler) handleGetClarification(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tokenID string) {
	if h.clarificationStore == nil && h.staffClarifications == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "clarifications are unavailable")
		return
	}
	if h.clarificationStore != nil {
		rec, found, err := h.clarificationStore.GetByToken(r.Context(), tokenID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if found {
			writeJSON(w, http.StatusOK, toClarificationView(rec))
			return
		}
	}
	if h.staffClarifications != nil && dev != nil {
		item, found, err := h.staffClarifications.GetByTokenForOwner(r.Context(), dev.OwnerID, tokenID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if found {
			writeJSON(w, http.StatusOK, staffClarificationToView(&item))
			return
		}
	}
	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "clarification not found")
}

type answerClarificationPayload struct {
	Op            string                        `json:"op,omitempty"`
	QuestionIndex int                           `json:"question_index,omitempty"`
	OptionIndex   int                           `json:"option_index,omitempty"`
	Status        string                        `json:"status,omitempty"`
	Answers       []durable.ClarificationAnswer `json:"answers,omitempty"`
	FreeText      string                        `json:"free_text,omitempty"`
}

func (h *Handler) answerClarificationAction(ctx context.Context, dev *appdevice.Device, tokenID string, body *answerClarificationPayload) (durable.ClarificationActionResult, error) {
	if h.clarificationResolver == nil {
		return durable.ClarificationActionResult{}, fault.New(ErrorCodeUnavailable, "clarification resolver is unavailable")
	}
	if body == nil {
		return durable.ClarificationActionResult{}, invalidArg("clarification answer payload is required")
	}
	if body.Op != "" {
		res, err := h.clarificationResolver.HandleCallback(ctx, &durable.HandleClarificationCallbackRequest{
			TokenID:       tokenID,
			Op:            body.Op,
			QuestionIndex: body.QuestionIndex,
			OptionIndex:   body.OptionIndex,
			Channel:       durable.ClarificationChannelApp,
			Actor:         dev.OwnerID,
			ResolvedBy:    dev.OwnerID,
			DeviceLabel:   dev.Name,
		})
		if err == nil && res.Terminal {
			h.broadcastInboxChanged(ctx, dev.OwnerID)
		}
		return res, err
	}
	res, err := h.clarificationResolver.ResolveComplete(ctx, &durable.ResolveClarificationRequest{
		TokenID:     tokenID,
		Status:      body.Status,
		Answers:     body.Answers,
		FreeText:    body.FreeText,
		ResolvedBy:  dev.OwnerID,
		Surface:     durable.ClarificationChannelApp,
		DeviceLabel: dev.Name,
	})
	if err == nil && res.Terminal {
		h.broadcastInboxChanged(ctx, dev.OwnerID)
	}
	return res, err
}

func (h *Handler) handleAnswerClarification(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tokenID string) {
	var body answerClarificationPayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if view, handled, err := h.tryAnswerStaffClarification(r.Context(), dev, tokenID, &body); handled {
		if err != nil {
			writeFaultError(w, err)
			return
		}
		h.broadcastInboxChanged(r.Context(), dev.OwnerID)
		writeJSON(w, http.StatusOK, struct {
			Clarification clarificationView `json:"clarification"`
			Terminal      bool              `json:"terminal"`
		}{
			Clarification: view,
			Terminal:      true,
		})
		return
	}
	res, err := h.answerClarificationAction(r.Context(), dev, tokenID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Clarification clarificationView `json:"clarification"`
		Terminal      bool              `json:"terminal"`
	}{
		Clarification: toClarificationView(res.Record),
		Terminal:      res.Terminal,
	})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json request body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "unexpected trailing data in json body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeAppError(w http.ResponseWriter, status int, code ErrorCode, msg string) {
	writeJSON(w, status, struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{
		Error: struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{
			Code:    string(code),
			Message: msg,
		},
	})
}

func writeFaultError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := ErrorCodeUnavailable
	msg := "internal error"

	if rawCode, ok := fault.CodeString(err); ok {
		code = ErrorCode(rawCode)
		msg = err.Error()
		switch rawCode {
		case string(ErrorCodeInvalidArgument), string(ErrorCodeInvalidCursor), string(ErrorCodeSkillUnavailable), string(ErrorCodeOriginUnknown), string(appdevice.ErrorCodePushInvalid), canvasErrInvalidSpec:
			status = http.StatusBadRequest
		case string(ErrorCodeUnauthorized), string(appdevice.ErrorCodeDeviceUnauthorized), string(appdevice.ErrorCodeDeviceRevoked), string(appdevice.ErrorCodeDeviceIdleExpired), string(appdevice.ErrorCodeCLILoginInvalid), string(appdevice.ErrorCodeCLILoginExpired):
			status = http.StatusUnauthorized
		case string(ErrorCodeForbidden), codeEstateNotOpenable, codeEstateQuorum, string(ErrorCodeCapabilityDenied), string(ErrorCodeUnlockProofRequired), string(appdevice.ErrorCodeUnlockProofInvalid), string(appdevice.ErrorCodeRoleEscalationDenied), string(appdevice.ErrorCodeMeshDisabled), string(appdevice.ErrorCodeQRLoginCodeMismatch), string(appdevice.ErrorCodeBrowserLoginForbidden), string(durablesqlite.ErrorCodeApprovalDenied), string(durablesqlite.ErrorCodePurchaseBiometricRequired), canvasErrForbidden, canvasErrTaintedOpDenied, "staff_permission_denied", string(ErrorCodeReviewerRuleIneligible), string(ErrorCodeScopeDenied), string(ErrorCodePeerNotApproved), string(ErrorCodeViewScheduleAccessLocked):
			status = http.StatusForbidden
		case string(ErrorCodeNotFound), string(appdevice.ErrorCodeNotFound), string(appdevice.ErrorCodeDeliveryNotFound), string(appdevice.ErrorCodeWebSessionNotFound), string(durablesqlite.ErrorCodeApprovalNotFound), string(durablesqlite.ErrorCodeClarificationNotFound), string(turnstore.ErrorCodeSessionNotFound), canvasErrNotFound, string(ErrorCodeViewNotFound), "staff_not_found", "purchase_order_not_found", "reviewer_not_found":
			status = http.StatusNotFound
		case string(ErrorCodeUnavailable), canvasErrUnavailable, "staff_unavailable":
			status = http.StatusServiceUnavailable
		case string(ErrorCodeRelayUnreachable):
			status = http.StatusBadGateway
		case string(appdevice.ErrorCodePairingClaimed), string(appdevice.ErrorCodePairingExpired), string(durablesqlite.ErrorCodeApprovalExpired), string(durablesqlite.ErrorCodeClarificationExpired):
			status = http.StatusGone
		case string(appdevice.ErrorCodePairingInvalid), string(ErrorCodeReviewerRuleTooBroad):
			status = http.StatusBadRequest
		case string(ErrorCodeViewInvalidSpec), string(ErrorCodeAppReadOnlyUnverified), string(ErrorCodeExportUnsupported):
			status = http.StatusUnprocessableEntity
		case string(appdevice.ErrorCodePairingLocked), string(appdevice.ErrorCodeCLILoginLocked), string(appdevice.ErrorCodeQRLoginLocked), string(ErrorCodeRateLimited), string(ErrorCodeMCPBridgeRateLimited):
			status = http.StatusTooManyRequests
		case string(ErrorCodeConflict), string(ErrorCodeConfigLocked), string(ErrorCodeFieldChanged), string(ErrorCodeLastSignInMethod), string(ErrorCodeUndoConflict), string(ErrorCodeUndoNotAllowed), string(ErrorCodeModelUnavailable), string(ErrorCodeSettingLocked), string(ErrorCodePhoneUnreachable), string(ErrorCodePushNotAvailable), string(ErrorCodeScheduleChanged), string(ErrorCodeAutomationNeedsCheck), string(ErrorCodeAutomationTestRunning), string(ErrorCodeReminderAnswered), string(ErrorCodeSnoozeLimitReached), string(ErrorCodeReminderExpired), string(ErrorCodeReminderAlreadyFired), string(ErrorCodeParkedLimitReached), string(ErrorCodeCostLimitReached), string(ErrorCodeLimitReached), string(appdevice.ErrorCodePushNotConfigured), string(appdevice.ErrorCodePairingUsed), string(appdevice.ErrorCodeDeviceLimit), string(appdevice.ErrorCodeUploadKeyConflict), string(appdevice.ErrorCodeDeviceLimitReached), string(appdevice.ErrorCodeQRLoginNotPending), string(appdevice.ErrorCodeQRLoginAlreadyClaimed), string(appdevice.ErrorCodeWrongChoice), string(durablesqlite.ErrorCodeApprovalConsumed), string(durablesqlite.ErrorCodeClarificationConsumed), string(durablesqlite.ErrorCodeApprovalDigestMismatch), string(durablesqlite.ErrorCodeRunTerminal), string(turnstore.ErrorCodeSessionBusy), string(turnstore.ErrorCodeSessionHasForks), string(effect.ErrorCodeTransitionInvalid), canvasErrVersionConflict, canvasErrIdempotencyConflict, string(ErrorCodeViewLimitReached), string(ErrorCodeViewUpdating), string(ErrorCodeViewNeedsCheck), string(ErrorCodeViewPausedBudget), string(ErrorCodeNewerVersion), string(ErrorCodeSubdailyLimitReached), string(ErrorCodeHighCostConfirmReq), "staff_conflict", string(ErrorCodeMixedChangeSplitRequired), string(ErrorCodeLocalOnlyNoModel), string(ErrorCodeConstitutionCeilingExceeded), string(ErrorCodeConstitutionRollback):
			status = http.StatusConflict
		case string(ErrorCodeAuraStopped):
			status = http.StatusLocked
		case string(ErrorCodePayloadTooLarge):
			status = http.StatusRequestEntityTooLarge
		default:
			status = http.StatusBadRequest
		}
	}
	writeAppError(w, status, code, msg)
}
