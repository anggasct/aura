package toolbroker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/vision"
)

type ToolRequest struct {
	RequestID         string
	TurnID            string
	SessionID         string
	PrincipalID       string
	PrincipalClass    principal.Class
	AgentID           string
	BotVersionID      string
	ToolName          string
	ToolVersion       string
	Arguments         json.RawMessage
	RequestDigest     string
	Capabilities      []string
	Trust             approval.TrustLabel
	Deadline          time.Time
	IdempotencyKey    string
	EffectIntentID    string
	Approval          *approval.ApprovalGrant
	EventSequence     uint64
	EventInvocation   string
	EventBranch       string
	EventAuthor       string
	Knowledge         []string
	Tainted           bool
	TaintSource       string
	TaintMark         turn.TaintMark
	LinkProvenance    tools.LinkProvenance
	ResultBatch       *tools.ResultBatch
	FetchCount        int
	QueryCount        int
	TrustGrantOrdinal int
	SessionRecord     json.RawMessage
	Unattended        bool
	WebOnlyRelief     bool

	Origin              turn.Origin
	ReplyContext        json.RawMessage
	WakeupDepth         int
	TurnBudget          turn.Budget
	Delegation          *turn.DelegationContext
	ExecutionTarget     *turn.ExecutionTarget
	TargetBindingDigest string
	RemoteTargetDigest  string
	ContentTaintTracked bool
	PreviewDigest       string
	VisionSupported     bool

	AllocateEventSequence bool
	ForceApprovalReason   string
	PreCallText           string
	ReadModeExfilGuard    bool
}

type ToolResult struct {
	ToolName         string            `json:"tool_name"`
	ToolVersion      string            `json:"tool_version"`
	Class            ResultClass       `json:"class"`
	Untrusted        bool              `json:"untrusted"`
	WorkspaceTainted bool              `json:"workspace_tainted,omitempty"`
	Output           json.RawMessage   `json:"output"`
	ImageRefs        []json.RawMessage `json:"image_refs,omitempty"`
	Truncated        bool              `json:"truncated"`
	ErrorCode        string            `json:"error_code,omitempty"`
	Diagnostic       string            `json:"diagnostic,omitempty"`
	Audit            json.RawMessage   `json:"-"`
	SourceURL        string            `json:"-"`
	TransientStatus  int               `json:"-"`
	TransientReason  string            `json:"-"`
}

type Adapter func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error)

const (
	PolicyOutcomeAllow           = "allow"
	PolicyOutcomeRequireApproval = "require_approval"
	PolicyOutcomeDeny            = "deny"
	PolicyOutcomeNotEvaluated    = "not_evaluated"

	ApprovalMissing  = "missing"
	ApprovalAttached = "attached"
	ApprovalAuto     = "auto"
	ApprovalApproved = "approved"
	ApprovalRejected = "rejected"
	ApprovalStanding = "standing"
	ApprovalReplayed = "replayed"
	ApprovalBypass   = "bypass"
	ApprovalReviewer = "reviewer_approved"

	ExecutorDirect = "direct"
	ExecutorEffect = "effect"
	ExecutorCache  = "cache"
)

type Observation struct {
	ToolName       string
	ToolVersion    string
	Class          ResultClass
	PolicyOutcome  string
	Approval       string
	Executor       string
	Duration       time.Duration
	OutputBytes    int64
	OperationID    string
	SessionID      string
	TurnID         string
	AgentID        string
	PrincipalClass principal.Class
	Origin         turn.Origin
	Tainted        bool
	TaintSource    string
	IdempotencyKey string
	ErrorCode      string
	Diagnostic     string
	RetryAttempts  int
	RetryExhausted bool
	CircuitState   string
	DependencyID   string
}

type Observer func(context.Context, Observation)

type ToolObserver interface {
	ObserveTool(ctx context.Context, obs *Observation)
}

type ApprovalPrompt struct {
	ToolName            string
	ToolVersion         string
	SessionID           string
	TurnID              string
	PrincipalID         string
	ReplyContext        json.RawMessage
	Arguments           string
	ArgumentsDigest     string
	PreviewDigest       string
	FullArguments       string
	FullViewRequired    bool
	Network             bool
	Timeout             time.Duration
	MaxOutputBytes      int64
	PolicyVersion       string
	ReasonCode          string
	RiskClass           string
	ActionCategory      string
	FreshApproval       bool
	TaintSource         string
	ExpiresAt           time.Time
	PurchasePayloadJSON string

	StandingGrantAllowed bool
	ScopedGrantKey       string
	ScopedGrantLabel     string
	Delegation           *turn.DelegationContext
	ReviewerAssessment   *ReviewerAssessment
	Ask                  *ask.Card
}

type ApprovalDecider func(ctx context.Context, prompt *ApprovalPrompt) (bool, error)

type AccessPolicy interface {
	ToolCeiling(agentID string, class principal.Class) (tools []string, known bool)
	StandingGrant(ctx context.Context, principalID, agentID, toolName, server string) (bool, error)
}

type VersionedAccessPolicy interface {
	ToolCeilingForVersion(ctx context.Context, agentID, botVersionID string, class principal.Class) (tools []string, known bool)
	StandingGrantForVersion(ctx context.Context, principalID, agentID, botVersionID, toolName, server string) (bool, error)
}

type OwnerToolAccessPolicy interface {
	AllowsOwnerTool(agentID string, definition *tools.Definition) (allowed, known bool)
}

// WorkerToolAccessPolicy says whether a persona can take a tool that only the
// grants of its task name.
type WorkerToolAccessPolicy interface {
	AcceptsGrantedTool(agentID string, definition *tools.Definition) bool
}

type ApprovalGuard func(ctx context.Context, request *ToolRequest) (required bool, err error)

type ApprovalScope struct {
	AutoOnTainted     bool   `json:"auto_on_tainted,omitempty"`
	AutoOnClean       bool   `json:"auto_on_clean,omitempty"`
	ExplicitOwnerRule bool   `json:"explicit_owner_rule,omitempty"`
	GrantKey          string `json:"grant_key,omitempty"`
	GrantLabel        string `json:"grant_label,omitempty"`
}

type ApprovalScoper func(ctx context.Context, request *ToolRequest) (ApprovalScope, error)

type Options struct {
	Policy                       approval.Policy
	Adapters                     map[string]Adapter
	Secrets                      []string
	MaxInlineResultBytes         int64
	Artifacts                    storage.ArtifactStore
	Effects                      *effect.Executor
	Observer                     Observer
	ApprovalDecider              ApprovalDecider
	DurableApprovals             DurableApprovalBridge
	Access                       AccessPolicy
	ApprovalGuards               map[string]ApprovalGuard
	ApprovalScopers              map[string]ApprovalScoper
	ApprovalReachable            func(sessionID string) bool
	ApprovalFullViewLimit        func(sessionID string) int
	ApprovalMode                 func(ctx context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode
	StandingGrantTTL             time.Duration
	PlanningReadOnly             func(ctx context.Context, sessionID string) bool
	HostCapabilities             []string
	ArgumentChecks               map[string]ArgumentCheck
	Clock                        durable.Clock
	FinalizationTimeout          time.Duration
	WebOnly                      WebOnlyLimits
	Tainted                      TaintedLimits
	ObserveTaintRelief           func(ctx context.Context, toolName, relief, outcome string)
	ObserveTaintedTrustGrant     func(ctx context.Context, outcome string)
	Retry                        RetryConfig
	Resilience                   RetryRecorder
	RandFloat64                  func() float64
	Sleep                        func(context.Context, time.Duration) error
	ReadCache                    *ReadCacheConfig
	ObserveReadCache             func(ctx context.Context, outcome, domain string)
	PolicyPreGate                PolicyPreGate
	ActionReviewer               ActionReviewer
	Exceptions                   ExceptionEvaluator
	SpillPreview                 *SpillPreviewConfig
	ObserveOutputOffloaded       func(ctx context.Context, toolName string, stored bool)
	BeforeFirstWorkspaceMutation PreMutationCheckpoint
	RemoteExecutor               RemoteExecutor
	ProjectResolver              ProjectResolver
	Unconfined                   func(ctx context.Context, class principal.Class, origin turn.Origin) bool
}

type PreMutationCheckpoint func(ctx context.Context, request *ToolRequest) error

type ArgumentCheck func(arguments json.RawMessage) error

type Broker struct {
	mu                           sync.RWMutex
	definitions                  map[string]*tools.Definition
	engine                       *approval.Engine
	adapters                     map[string]Adapter
	secretMu                     sync.RWMutex
	secrets                      []string
	maxInlineResultBytes         int64
	artifacts                    storage.ArtifactStore
	effects                      *effect.Executor
	observer                     Observer
	decider                      ApprovalDecider
	durableApprovals             DurableApprovalBridge
	access                       AccessPolicy
	guards                       map[string]ApprovalGuard
	scopers                      map[string]ApprovalScoper
	approvalReachable            func(sessionID string) bool
	approvalFullViewLimit        func(sessionID string) int
	approvalMode                 func(ctx context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode
	standingGrantTTL             time.Duration
	planningReadOnly             func(ctx context.Context, sessionID string) bool
	argumentChecks               map[string]ArgumentCheck
	previewers                   map[string]Previewer
	recoveries                   map[string]Recovery
	durableWaits                 map[string]DurableWaitHandler
	dynamicPolicies              map[string]DynamicPolicy
	clock                        durable.Clock
	finalizationTimeout          time.Duration
	webOnly                      WebOnlyLimits
	tainted                      TaintedLimits
	observeTaintRelief           func(ctx context.Context, toolName, relief, outcome string)
	observeTaintedTrustGrant     func(ctx context.Context, outcome string)
	readCache                    *ReadCache
	spillPreview                 *SpillPreviewConfig
	observeOutputOffloaded       func(ctx context.Context, toolName string, stored bool)
	batchGrants                  batchGrantStore
	retry                        atomic.Pointer[RetryConfig]
	resilience                   RetryRecorder
	randFloat64                  func() float64
	sleep                        func(context.Context, time.Duration) error
	beforeFirstWorkspaceMutation PreMutationCheckpoint
	checkpointMu                 sync.Mutex
	checkpointedTurns            map[string]struct{}
	catalogVersion               atomic.Uint64
	preGate                      PolicyPreGate
	exceptions                   ExceptionEvaluator
	reviewerMu                   sync.RWMutex
	reviewer                     ActionReviewer
	remoteExecutor               RemoteExecutor
	projectResolver              ProjectResolver
	unconfined                   func(ctx context.Context, class principal.Class, origin turn.Origin) bool
	syncParkedMu                 sync.Mutex
	syncParkedByOwner            map[string]int
}

func New(options *Options) (*Broker, error) {
	if options == nil {
		options = &Options{}
	}
	definitions := map[string]*tools.Definition{}
	policy := options.Policy
	if policy.Version == "" {
		policy = approval.Policy{Version: "builtin-tools-v1", Rules: map[string]approval.Rule{}}
	}
	if err := policy.Validate(); err != nil {
		return nil, fmt.Errorf("toolbroker: invalid policy: %w", err)
	}
	if options.MaxInlineResultBytes <= 0 {
		options.MaxInlineResultBytes = 64 * 1024
	}
	clock := options.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	finalizationTimeout := options.FinalizationTimeout
	if finalizationTimeout <= 0 {
		finalizationTimeout = defaultFinalizationTimeout
	}
	engine, err := approval.NewEngine(policy, func(context.Context, approval.ToolRequest, approval.Constraints) (approval.ToolResult, error) {
		return approval.ToolResult{}, errors.New("toolbroker: direct approval handler is unavailable")
	}, options.HostCapabilities, approval.WithClock(clock.Now))
	if err != nil {
		return nil, err
	}
	guards := make(map[string]ApprovalGuard, len(options.ApprovalGuards))
	maps.Copy(guards, options.ApprovalGuards)
	scopers := make(map[string]ApprovalScoper, len(options.ApprovalScopers))
	maps.Copy(scopers, options.ApprovalScopers)
	argumentChecks := make(map[string]ArgumentCheck, len(options.ArgumentChecks))
	maps.Copy(argumentChecks, options.ArgumentChecks)
	var readCache *ReadCache
	if options.ReadCache != nil && options.ReadCache.Enabled {
		readCache, err = NewReadCache(options.ReadCache, clock, options.ObserveReadCache)
		if err != nil {
			return nil, fmt.Errorf("toolbroker: invalid read cache config: %w", err)
		}
	}
	var spillPreview *SpillPreviewConfig
	if options.SpillPreview != nil {
		if err := options.SpillPreview.Validate(); err != nil {
			return nil, fmt.Errorf("toolbroker: invalid spill preview config: %w", err)
		}
		copied := *options.SpillPreview
		spillPreview = &copied
	}
	b := &Broker{
		definitions:                  definitions,
		engine:                       engine,
		adapters:                     cloneAdapters(options.Adapters),
		secrets:                      slices.Clone(options.Secrets),
		maxInlineResultBytes:         options.MaxInlineResultBytes,
		artifacts:                    options.Artifacts,
		effects:                      options.Effects,
		observer:                     options.Observer,
		decider:                      options.ApprovalDecider,
		durableApprovals:             options.DurableApprovals,
		access:                       options.Access,
		guards:                       guards,
		scopers:                      scopers,
		approvalReachable:            options.ApprovalReachable,
		approvalFullViewLimit:        options.ApprovalFullViewLimit,
		approvalMode:                 options.ApprovalMode,
		standingGrantTTL:             options.StandingGrantTTL,
		planningReadOnly:             options.PlanningReadOnly,
		argumentChecks:               argumentChecks,
		previewers:                   map[string]Previewer{},
		recoveries:                   map[string]Recovery{},
		durableWaits:                 map[string]DurableWaitHandler{},
		dynamicPolicies:              map[string]DynamicPolicy{},
		clock:                        clock,
		finalizationTimeout:          finalizationTimeout,
		webOnly:                      options.WebOnly,
		tainted:                      options.Tainted,
		observeTaintRelief:           options.ObserveTaintRelief,
		observeTaintedTrustGrant:     options.ObserveTaintedTrustGrant,
		resilience:                   options.Resilience,
		randFloat64:                  options.RandFloat64,
		sleep:                        options.Sleep,
		readCache:                    readCache,
		preGate:                      options.PolicyPreGate,
		exceptions:                   options.Exceptions,
		reviewer:                     options.ActionReviewer,
		spillPreview:                 spillPreview,
		observeOutputOffloaded:       options.ObserveOutputOffloaded,
		beforeFirstWorkspaceMutation: options.BeforeFirstWorkspaceMutation,
		checkpointedTurns:            make(map[string]struct{}),
		remoteExecutor:               options.RemoteExecutor,
		projectResolver:              options.ProjectResolver,
		unconfined:                   options.Unconfined,
		syncParkedByOwner:            make(map[string]int),
	}
	normalizedRetry := options.Retry.normalized()
	b.retry.Store(&normalizedRetry)
	return b, nil
}

func (b *Broker) RetryPolicy() RetryConfig {
	if b == nil {
		return RetryConfig{}.normalized()
	}
	if ptr := b.retry.Load(); ptr != nil {
		return *ptr
	}
	return RetryConfig{}.normalized()
}

func (b *Broker) ApplyRetryConfig(cfg RetryConfig) {
	if b == nil {
		return
	}
	normalized := cfg.normalized()
	b.retry.Store(&normalized)
}

func (b *Broker) activeReviewer() ActionReviewer {
	if b == nil {
		return nil
	}
	b.reviewerMu.RLock()
	r := b.reviewer
	b.reviewerMu.RUnlock()
	return r
}

func (b *Broker) ApplyActionReviewer(r ActionReviewer) {
	if b == nil {
		return
	}
	b.reviewerMu.Lock()
	b.reviewer = r
	b.reviewerMu.Unlock()
}

const maxCheckpointedTurnEntries = 1024

func isWorkspaceMutatingTool(name string) bool {
	switch name {
	case "write_file", "edit_file", "multi_edit", "delete_file", "move_file",
		"exec", "git_branch", "git_commit", "git_push", "code_mode_run", "skill_run_script":
		return true
	default:
		return false
	}
}

func (b *Broker) maybeCapturePreMutationCheckpoint(ctx context.Context, req *ToolRequest, settled bool) error {
	if b == nil {
		return errorf(ResultInvalidArgument, "tool broker must not be nil")
	}
	if b.beforeFirstWorkspaceMutation == nil || req == nil || settled {
		return nil
	}
	if !isWorkspaceMutatingTool(req.ToolName) {
		return nil
	}
	if req.Delegation != nil || req.Unattended || req.PrincipalClass != principal.ClassOwner {
		return nil
	}
	if req.Origin == turn.OriginChild || req.Origin == turn.OriginWorkflow {
		return nil
	}
	if req.SessionID == "" || req.TurnID == "" {
		return nil
	}
	targets := ResolveCheckpointTargets(req)
	keys := make([]string, 0, max(1, len(targets)))
	if len(targets) == 0 {
		keys = append(keys, req.SessionID+"\x00"+req.TurnID+"\x00")
	} else {
		for i := range targets {
			keys = append(keys, req.SessionID+"\x00"+req.TurnID+"\x00"+targets[i].FolderID)
		}
	}
	b.checkpointMu.Lock()
	missing := false
	for _, key := range keys {
		if _, already := b.checkpointedTurns[key]; !already {
			missing = true
			break
		}
	}
	b.checkpointMu.Unlock()
	if !missing {
		return nil
	}
	if err := b.beforeFirstWorkspaceMutation(ctx, req); err != nil {
		return err
	}
	b.checkpointMu.Lock()
	if len(b.checkpointedTurns)+len(keys) >= maxCheckpointedTurnEntries {
		clear(b.checkpointedTurns)
	}
	for _, key := range keys {
		b.checkpointedTurns[key] = struct{}{}
	}
	b.checkpointMu.Unlock()
	return nil
}

func isMutatingTool(def *tools.Definition) bool {
	if def == nil {
		return false
	}
	return def.Effectful || def.StateChanging || def.IsExternalSink() || def.ReachesNetwork || def.RequiresApproval
}

func (b *Broker) effectiveApprovalMode(ctx context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode {
	if b == nil || b.approvalMode == nil {
		return security.ApprovalModeAutoSafe
	}
	mode := b.approvalMode(ctx, class, origin)
	if !mode.Valid() {
		return security.ApprovalModeAutoSafe
	}
	if mode == security.ApprovalModeBypass && !security.OwnerEligible(class, origin) {
		return security.ApprovalModeAutoSafe
	}
	return mode
}

func (b *Broker) ClearReadCache() {
	if b != nil && b.readCache != nil {
		b.readCache.Clear()
	}
}

func (b *Broker) InvalidateReadCacheDomains(ctx context.Context, domains ...string) int {
	if b == nil || b.readCache == nil || len(domains) == 0 {
		return 0
	}
	return b.readCache.InvalidateDomains(ctx, "", "", domains)
}

func (b *Broker) ReliefLimits() (WebOnlyLimits, TaintedLimits) {
	return b.webOnly, b.tainted
}

func DefaultRule(definition *tools.Definition) approval.Rule {
	if definition == nil {
		return approval.Rule{}
	}
	return approval.Rule{
		ToolName:             definition.Name,
		ToolVersion:          definition.Version,
		RequiresApproval:     definition.RequiresApproval,
		RequiredCapabilities: slices.Clone(definition.RequiredCapabilities),
		AllowedTrust: []approval.TrustLabel{
			approval.TrustOwnerInput,
			approval.TrustTrustedConfiguration,
			approval.TrustDerivedUntrusted,
		},
		Constraints: approval.Constraints{
			MaxOutputBytes: 64 * 1024,
			Timeout:        30 * time.Second,
		},
	}
}

func (b *Broker) RegisterSecret(value string) {
	if value == "" {
		return
	}
	b.secretMu.Lock()
	defer b.secretMu.Unlock()
	if !slices.Contains(b.secrets, value) {
		b.secrets = append(b.secrets, value)
	}
}

func (b *Broker) secretValues() []string {
	b.secretMu.RLock()
	defer b.secretMu.RUnlock()
	return slices.Clone(b.secrets)
}

func cloneDefinition(definition *tools.Definition) tools.Definition {
	definitionCopy := *definition
	definitionCopy.Schema = slices.Clone(definition.Schema)
	definitionCopy.RequiredCapabilities = slices.Clone(definition.RequiredCapabilities)
	definitionCopy.Display = slices.Clone(definition.Display)
	if definition.Plugin != nil {
		pluginCopy := *definition.Plugin
		definitionCopy.Plugin = &pluginCopy
	}
	if definition.SinkRelief != nil {
		reliefCopy := *definition.SinkRelief
		definitionCopy.SinkRelief = &reliefCopy
	}
	return definitionCopy
}

func (b *Broker) Definitions() []tools.Definition {
	b.mu.RLock()
	definitions := make([]tools.Definition, 0, len(b.definitions))
	for _, definition := range b.definitions {
		definitions = append(definitions, cloneDefinition(definition))
	}
	b.mu.RUnlock()
	slices.SortFunc(definitions, func(a, c tools.Definition) int {
		return cmp.Compare(a.Key(), c.Key())
	})
	return definitions
}

func (b *Broker) Definition(name, version string) (tools.Definition, bool) {
	b.mu.RLock()
	definition, ok := b.definitions[name+"@"+version]
	b.mu.RUnlock()
	if !ok {
		return tools.Definition{}, false
	}
	return cloneDefinition(definition), true
}

func (b *Broker) RegisterTool(definition *tools.Definition, adapter Adapter, rule *approval.Rule) error {
	if definition == nil {
		return errorf(ResultInvalidArgument, "tool definition must not be nil")
	}
	if adapter == nil {
		return errorf(ResultInvalidArgument, "adapter must not be nil")
	}
	if rule == nil {
		return errorf(ResultInvalidArgument, "rule must not be nil")
	}
	if definition.Name == "" || definition.Version == "" {
		return errorf(ResultInvalidArgument, "tool definition requires name and version")
	}
	if rule.ToolName != definition.Name || rule.ToolVersion != definition.Version {
		return errorf(ResultInvalidArgument, "rule tool %q version %q does not match definition %q version %q", rule.ToolName, rule.ToolVersion, definition.Name, definition.Version)
	}
	if err := checkOperationRegistration(definition, rule, nil); err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	defCopy := cloneDefinition(definition)

	key := defCopy.Key()
	oldDef, hadOldDef := b.definitions[key]
	oldAdapter, hadOldAdapter := b.adapters[key]
	oldPreviewer, hadOldPreviewer := b.previewers[key]
	oldRecovery, hadOldRecovery := b.recoveries[key]
	oldDurableWait, hadOldDurableWait := b.durableWaits[key]
	oldDynamicPolicy, hadOldDynamicPolicy := b.dynamicPolicies[key]
	oldScoper, hadOldScoper := b.scopers[defCopy.Name]

	b.definitions[key] = &defCopy
	b.adapters[key] = adapter
	delete(b.previewers, key)
	delete(b.recoveries, key)
	delete(b.durableWaits, key)
	delete(b.dynamicPolicies, key)
	delete(b.scopers, defCopy.Name)

	if err := b.engine.RegisterRule(rule); err != nil {
		if hadOldDef {
			b.definitions[key] = oldDef
		} else {
			delete(b.definitions, key)
		}
		if hadOldAdapter {
			b.adapters[key] = oldAdapter
		} else {
			delete(b.adapters, key)
		}
		if hadOldPreviewer {
			b.previewers[key] = oldPreviewer
		}
		if hadOldRecovery {
			b.recoveries[key] = oldRecovery
		}
		if hadOldDurableWait {
			b.durableWaits[key] = oldDurableWait
		}
		if hadOldDynamicPolicy {
			b.dynamicPolicies[key] = oldDynamicPolicy
		}
		if hadOldScoper {
			b.scopers[defCopy.Name] = oldScoper
		}
		return err
	}
	b.catalogVersion.Add(1)
	return nil
}

func (b *Broker) UnregisterTool(toolName, toolVersion string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	key := toolName + "@" + toolVersion
	delete(b.definitions, key)
	delete(b.adapters, key)
	delete(b.argumentChecks, key)
	delete(b.previewers, key)
	delete(b.recoveries, key)
	delete(b.durableWaits, key)
	delete(b.dynamicPolicies, key)
	delete(b.guards, toolName)
	delete(b.scopers, toolName)
	b.engine.UnregisterRule(toolName)
	b.catalogVersion.Add(1)
}

func (b *Broker) CatalogVersion() uint64 {
	if b == nil {
		return 0
	}
	return b.catalogVersion.Load()
}

func (b *Broker) ReplacePluginTools(pluginID string, regs []ToolRegistration) error {
	if b == nil {
		return errorf(ResultInvalidArgument, "tool broker must not be nil")
	}
	if strings.TrimSpace(pluginID) == "" {
		return errorf(ResultInvalidArgument, "plugin id must not be empty")
	}
	seenNames := make(map[string]struct{}, len(regs))
	newRules := make([]approval.Rule, len(regs))
	clonedDefs := make([]tools.Definition, len(regs))
	for i := range regs {
		reg := &regs[i]
		if reg.Definition.Name == "" || reg.Definition.Version == "" {
			return errorf(ResultInvalidArgument, "tool definition requires name and version")
		}
		if reg.Adapter == nil {
			return errorf(ResultInvalidArgument, "adapter must not be nil")
		}
		if reg.Definition.Plugin == nil || reg.Definition.Plugin.ID != pluginID {
			return errorf(ResultInvalidArgument, "tool %q does not belong to plugin %q", reg.Definition.Name, pluginID)
		}
		if reg.Rule.ToolName != reg.Definition.Name || reg.Rule.ToolVersion != reg.Definition.Version {
			return errorf(ResultInvalidArgument, "rule tool %q version %q does not match definition %q version %q", reg.Rule.ToolName, reg.Rule.ToolVersion, reg.Definition.Name, reg.Definition.Version)
		}
		if _, dup := seenNames[reg.Definition.Name]; dup {
			return errorf(ResultInvalidArgument, "duplicate tool %q for plugin %q", reg.Definition.Name, pluginID)
		}
		if err := checkOperationRegistration(&reg.Definition, &reg.Rule, reg.Preview); err != nil {
			return err
		}
		seenNames[reg.Definition.Name] = struct{}{}
		newRules[i] = reg.Rule
		clonedDefs[i] = cloneDefinition(&reg.Definition)
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	var oldKeys []string
	var oldNames []string
	for key, def := range b.definitions {
		if def != nil && def.Plugin != nil && def.Plugin.ID == pluginID {
			oldKeys = append(oldKeys, key)
			oldNames = append(oldNames, def.Name)
		}
	}
	for i := range clonedDefs {
		incoming := &clonedDefs[i]
		incomingKey := incoming.Key()
		for key, existing := range b.definitions {
			if existing == nil {
				continue
			}
			if (key == incomingKey || existing.Name == incoming.Name) && (existing.Plugin == nil || existing.Plugin.ID != pluginID) {
				return errorf(ResultInvalidArgument, "tool %q is already owned by another provider", incoming.Name)
			}
		}
	}
	if len(oldKeys) == 0 && len(regs) == 0 {
		return nil
	}
	if err := b.engine.ReplaceRules(oldNames, newRules); err != nil {
		return err
	}
	for i, key := range oldKeys {
		name := oldNames[i]
		delete(b.definitions, key)
		delete(b.adapters, key)
		delete(b.argumentChecks, key)
		delete(b.previewers, key)
		delete(b.recoveries, key)
		delete(b.dynamicPolicies, key)
		delete(b.guards, name)
		delete(b.scopers, name)
	}
	for i := range regs {
		reg := &regs[i]
		defCopy := clonedDefs[i]
		key := defCopy.Key()
		b.definitions[key] = &defCopy
		b.adapters[key] = reg.Adapter
		if reg.ArgumentCheck != nil {
			b.argumentChecks[key] = reg.ArgumentCheck
		}
		if reg.ApprovalGuard != nil {
			b.guards[defCopy.Name] = reg.ApprovalGuard
		}
		if reg.ApprovalScoper != nil {
			b.scopers[defCopy.Name] = reg.ApprovalScoper
		}
		if reg.Preview != nil {
			b.previewers[key] = reg.Preview
		}
		if reg.Recovery != nil {
			b.recoveries[key] = reg.Recovery
		}
		if reg.DynamicPolicy != nil {
			b.dynamicPolicies[key] = reg.DynamicPolicy
		}
	}
	b.catalogVersion.Add(1)
	return nil
}

func (b *Broker) Effects() *effect.Executor {
	return b.effects
}

func (b *Broker) PolicyVersion() string {
	return b.engine.PolicyVersion()
}

func (b *Broker) Policy() approval.Policy {
	return b.engine.Policy()
}

func (b *Broker) Evaluate(ctx context.Context, request *ToolRequest) (approval.PolicyDecision, error) {
	canonical, err := b.canonicalRequest(request)
	if err != nil {
		return approval.PolicyDecision{}, err
	}
	if err := b.bindRemoteTargetForGrant(ctx, &canonical); err != nil {
		return approval.PolicyDecision{}, err
	}
	return b.engine.Evaluate(ctx, toApprovalRequest(&canonical, b.PolicyVersion()))
}

func (b *Broker) getRemoteExecutor() RemoteExecutor {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	exec := b.remoteExecutor
	b.mu.RUnlock()
	return exec
}

func (b *Broker) bindRemoteTargetForGrant(ctx context.Context, canonical *ToolRequest) error {
	if canonical == nil {
		return nil
	}
	b.mu.RLock()
	definition := b.definitions[canonical.ToolName+"@"+canonical.ToolVersion]
	remoteExec := b.remoteExecutor
	b.mu.RUnlock()
	if definition == nil {
		return nil
	}
	projectDecision, pErr := b.resolveAndValidateProjectTarget(ctx, canonical, definition)
	if pErr != nil {
		return pErr
	}
	if projectDecision.targetDigest != "" {
		canonical.TargetBindingDigest = projectDecision.targetDigest
		canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, projectDecision.targetDigest)
		if err := b.digestRequest(canonical); err != nil {
			return err
		}
	}
	if !canonical.ExecutionTarget.IsNode() || !IsRemoteRoutableTool(definition) {
		return nil
	}
	if remoteExec == nil {
		return NotPerformed("remote_node_offline", errorf(ResultCapabilityUnavailable, "remote node executor is unavailable"))
	}
	decision, err := remoteExec.EvaluateTarget(ctx, canonical, definition)
	if err != nil {
		return err
	}
	if decision.Routed {
		digest := remoteTargetBindingDigest(&decision)
		canonical.RemoteTargetDigest = digest
		canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, digest)
		return b.digestRequest(canonical)
	}
	return nil
}

func (b *Broker) Grant(ctx context.Context, request *ToolRequest, ttl time.Duration) (approval.ApprovalGrant, error) {
	canonical, err := b.canonicalRequest(request)
	if err != nil {
		return approval.ApprovalGrant{}, err
	}
	if err := b.bindRemoteTargetForGrant(ctx, &canonical); err != nil {
		return approval.ApprovalGrant{}, err
	}
	grant, err := b.engine.Grant(ctx, toApprovalRequest(&canonical, b.PolicyVersion()), ttl)
	if err != nil {
		return approval.ApprovalGrant{}, mapApprovalError(err)
	}
	return grant, nil
}

func (b *Broker) GrantUntil(ctx context.Context, request *ToolRequest, expiresAt time.Time) (approval.ApprovalGrant, error) {
	canonical, err := b.canonicalRequest(request)
	if err != nil {
		return approval.ApprovalGrant{}, err
	}
	if err := b.bindRemoteTargetForGrant(ctx, &canonical); err != nil {
		return approval.ApprovalGrant{}, err
	}
	grant, err := b.engine.GrantUntil(ctx, toApprovalRequest(&canonical, b.PolicyVersion()), expiresAt)
	if err != nil {
		return approval.ApprovalGrant{}, mapApprovalError(err)
	}
	return grant, nil
}

func standingCovers(class principal.Class, definition *tools.Definition, guarded, tainted bool) bool {
	return class == principal.ClassTrusted && definition.StandingGrantAllowed() && !guarded && !tainted
}

func (b *Broker) StandingApprovalAllowed(ctx context.Context, request *ToolRequest) (bool, error) {
	canonical, err := b.canonicalRequest(request)
	if err != nil {
		return false, err
	}
	b.mu.RLock()
	definition := b.definitions[canonical.ToolName+"@"+canonical.ToolVersion]
	b.mu.RUnlock()
	if definition == nil {
		return false, errorf(ResultPolicyDenied, "unknown tool %q version %q", canonical.ToolName, canonical.ToolVersion)
	}
	guarded, err := b.guardRequires(ctx, &canonical)
	if err != nil {
		return false, err
	}
	return standingCovers(requestClass(&canonical), definition, guarded, canonical.Tainted), nil
}

func (b *Broker) Execute(ctx context.Context, request *ToolRequest) (result ToolResult, err error) {
	started := time.Now()
	var policyOutcome, approvalState, executorClass, observedErrorCode string
	var observedRetryAttempts int
	var observedRetryExhausted bool
	var observedCircuitState, observedDependencyID string
	defer func() {
		class := result.Class
		if class == "" {
			class, _ = fault.CodeOf[ResultClass](err)
		}
		if class == "" {
			class = ResultExecutionFailed
		}
		if tel := turn.RunTelemetryFrom(ctx); tel != nil && class != ResultOK {
			switch class {
			case ResultDeadlineExceeded:
				tel.RecordToolTimeout()
			case ResultPolicyDenied, ResultCapabilityUnavailable, ResultOwnerTurnRequired,
				ResultUntrustedInputNoApprover, ResultUntrustedInputTrustGrant, ResultToolTierDenied,
				ResultApprovalRequired, ResultFreshApprovalRequired, ResultApprovalDisplayTooLarge,
				ResultParkedLimitReached:
				tel.RecordToolRefusal()
			default:
				tel.RecordToolError()
			}
		}
		if b.observer == nil {
			return
		}
		if policyOutcome == "" {
			policyOutcome = PolicyOutcomeNotEvaluated
		}
		errCode := observedErrorCode
		if errCode == "" && err != nil {
			errCode = extractObservedErrorCode(err)
		}
		if errCode == "" {
			errCode = result.ErrorCode
		}
		errCode = sanitizeErrorCode(errCode)
		var diagnostic string
		if err != nil {
			diagnostic = extractObservedDiagnostic(err, b.secretValues())
		} else if result.Class != "" && result.Class != ResultOK {
			diagnostic = sanitizeDiagnostic(result.Diagnostic, b.secretValues())
		}
		observation := Observation{
			Class:          class,
			PolicyOutcome:  policyOutcome,
			Approval:       approvalState,
			Executor:       executorClass,
			Duration:       time.Since(started),
			OutputBytes:    int64(len(result.Output)),
			ErrorCode:      errCode,
			Diagnostic:     diagnostic,
			RetryAttempts:  observedRetryAttempts,
			RetryExhausted: observedRetryExhausted,
			CircuitState:   observedCircuitState,
			DependencyID:   observedDependencyID,
		}
		if request != nil {
			observation.ToolName = request.ToolName
			observation.ToolVersion = request.ToolVersion
			observation.SessionID = request.SessionID
			observation.TurnID = request.TurnID
			observation.AgentID = request.AgentID
			observation.PrincipalClass = requestClass(request)
			observation.Origin = request.Origin
			observation.Tainted = request.Tainted
			observation.TaintSource = boundedTaintSource(request)
			observation.IdempotencyKey = request.IdempotencyKey
			b.mu.RLock()
			if definition := b.definitions[request.ToolName+"@"+request.ToolVersion]; definition != nil {
				observation.OperationID = definition.Operation
			}
			b.mu.RUnlock()
		}
		b.observer(ctx, observation)
	}()
	canonical, err := b.canonicalRequest(request)
	if err != nil {
		return ToolResult{}, err
	}
	scopeProjectID := ""
	if canonical.ExecutionTarget != nil {
		scopeProjectID = strings.TrimSpace(canonical.ExecutionTarget.ProjectID)
	}
	if canonical.SessionID != "" || scopeProjectID != "" {
		ctx = security.WithScope(ctx, security.Scope{
			SessionID: canonical.SessionID,
			OwnerID:   canonical.PrincipalID,
			ProjectID: scopeProjectID,
		})
	}
	slot, _ := toolcall.From(ctx)
	_, scoped := durable.TurnScopeFrom(ctx)
	if scoped && slot == nil {
		return ToolResult{}, errorf(ResultInvalidArgument, "tool %q has no call key on a durable turn", canonical.ToolName)
	}
	entryDeadline := canonical.Deadline
	if scoped {
		entryDeadline = time.Time{}
	}
	if err := b.contextError(ctx, entryDeadline); err != nil {
		return ToolResult{}, err
	}
	if slot != nil {
		defer slot.Authorized(true)
		if err := slot.AwaitAuthorization(ctx); err != nil {
			return ToolResult{}, b.contextError(ctx, entryDeadline)
		}
	}
	decision, err := b.evaluatePolicy(ctx, slot, toApprovalRequest(&canonical, b.PolicyVersion()))
	if err != nil {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, mapApprovalError(err)
	}
	policyOutcome = decision.Outcome
	key := canonical.ToolName + "@" + canonical.ToolVersion
	b.mu.RLock()
	definition := b.definitions[key]
	adapter, ok := b.adapters[key]
	b.mu.RUnlock()
	if !ok || definition == nil {
		return ToolResult{}, errorf(ResultCapabilityUnavailable, "tool %q is not available in this artifact", key)
	}
	restriction := turn.ToolRestrictionFrom(ctx)
	if restriction != nil {
		if restriction.DenyAutomationMutations && tools.IsAutomationMutation(definition) {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, errorf(ResultPolicyDenied, "tool %q cannot modify automations, goals, or routines during an automation run", key)
		}
		if restriction.AccessLook {
			allowExec := restriction.AllowReadOnlyExec && !restriction.DryRunCapture
			if allowed, reason := tools.LookAllowed(definition, allowExec); !allowed {
				if restriction.DryRunCapture {
					if tel := turn.RunTelemetryFrom(ctx); tel != nil {
						tel.RecordWouldAsk(definition.Name)
					}
					return ToolResult{
						Class:  ResultOK,
						Output: json.RawMessage(`{"dry_run":true,"message":"not done in a test"}`),
					}, nil
				}
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, errorf(ResultPolicyDenied, "tool %q is denied: %s", key, reason)
			}
		}
	}
	scheduleAskParked := restriction != nil && restriction.AccessAsk && !restriction.AccessLook && canonical.Origin == turn.OriginSchedule
	if scopes, hasScopes := DelegatedScopesFrom(ctx); hasScopes && len(scopes) > 0 {
		if scopeErr := enforceDelegatedA2AScopes(scopes, definition, canonical.Arguments); scopeErr != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, scopeErr
		}
	}
	class := requestClass(&canonical)
	alwaysAskException := false
	if b.exceptions != nil && class == principal.ClassOwner {
		group := tools.SafetyGroupFor(definition)
		if group.Valid() {
			excDec, excErr := b.exceptions.EvaluateException(ctx, canonical.PrincipalID, group, exceptionAppID(definition))
			if excErr != nil {
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, errorf(ResultPolicyDenied, "tool %q safety exception check failed closed", key)
			}
			switch excDec.Effect {
			case ExceptionEffectNever:
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, errorf(ResultPolicyDenied, "You told Aura never to do this. Change it in Settings, Safety.")
			case ExceptionEffectAlwaysAsk:
				alwaysAskException = true
			case ExceptionEffectNone:
			}
		}
	}
	mode := b.effectiveApprovalMode(ctx, canonical.PrincipalClass, canonical.Origin)
	if canonical.Delegation != nil && canonical.Delegation.ParentOrigin != "" && !security.OwnerEligibleWithParent(canonical.PrincipalClass, canonical.Origin, canonical.Delegation.ParentOrigin) {
		if mode == security.ApprovalModeBypass {
			mode = security.ApprovalModeAutoSafe
		}
	}
	constitutionMutation := strings.HasPrefix(definition.Operation, "constitution.")
	purchaseRequiresOwner := definition.ActionCategory == tools.ActionCategoryPurchase
	personaLifecycleMutation := isPersonaLifecycleMutation(definition.Operation)
	safetySettingsMutation := isSafetySettingsMutation(definition.Operation)
	taintedBypassBlocked := canonical.Tainted && (definition.RequiresTaintedApproval() || definition.RequiresApproval || definition.Effectful || definition.ReachesNetwork)
	readModeExfilApproval := definition.IsExternalSink() && isReadModeExfilGuardActive(&canonical)
	computeBypass := func(m security.ApprovalMode, guardedFlag, preGatePins bool) bool {
		return m == security.ApprovalModeBypass &&
			!scheduleAskParked &&
			!purchaseRequiresOwner &&
			!constitutionMutation &&
			!personaLifecycleMutation &&
			!safetySettingsMutation &&
			!definition.NoStandingGrant &&
			!taintedBypassBlocked &&
			!readModeExfilApproval &&
			!alwaysAskException &&
			!guardedFlag &&
			!preGatePins
	}
	var bypass bool
	strict := mode == security.ApprovalModeStrict || scheduleAskParked
	var previewLines []string
	var dynDecision DynamicPolicyDecision
	if definition.Operation != "" {
		if err := operationPolicyOutcome(&decision, &canonical, definition); err != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
		if err := operationOwnerOnly(&canonical, class, definition); err != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
	}
	if err := b.enforceToolTier(ctx, &canonical, class, definition); err != nil {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, err
	}
	projectDecision, pErr := b.resolveAndValidateProjectTarget(ctx, &canonical, definition)
	if pErr != nil {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, pErr
	}
	if canonical.ExecutionTarget != nil {
		if resolvedProjID := strings.TrimSpace(canonical.ExecutionTarget.ProjectID); resolvedProjID != "" && resolvedProjID != scopeProjectID {
			ctx = security.WithScope(ctx, security.Scope{
				SessionID: canonical.SessionID,
				OwnerID:   canonical.PrincipalID,
				ProjectID: resolvedProjID,
			})
			mode = b.effectiveApprovalMode(ctx, canonical.PrincipalClass, canonical.Origin)
			if canonical.Delegation != nil && canonical.Delegation.ParentOrigin != "" && !security.OwnerEligibleWithParent(canonical.PrincipalClass, canonical.Origin, canonical.Delegation.ParentOrigin) {
				if mode == security.ApprovalModeBypass {
					mode = security.ApprovalModeAutoSafe
				}
			}
			strict = mode == security.ApprovalModeStrict || scheduleAskParked
		}
	}
	if projectDecision.targetDigest != "" {
		canonical.TargetBindingDigest = projectDecision.targetDigest
		canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, projectDecision.targetDigest)
		if dErr := b.digestRequest(&canonical); dErr != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, dErr
		}
	}
	var remoteDecision RemoteTargetDecision
	var remoteExec RemoteExecutor
	if canonical.ExecutionTarget.IsNode() {
		remoteExec = b.getRemoteExecutor()
		if remoteExec == nil {
			if IsRemoteRoutableTool(definition) {
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, NotPerformed("remote_node_offline", errorf(ResultCapabilityUnavailable, "remote node executor is unavailable"))
			}
		} else {
			var rErr error
			remoteDecision, rErr = remoteExec.EvaluateTarget(ctx, &canonical, definition)
			if rErr != nil {
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, rErr
			}
			if remoteDecision.Routed {
				remoteDigest := remoteTargetBindingDigest(&remoteDecision)
				canonical.RemoteTargetDigest = remoteDigest
				canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, remoteDigest)
				if dErr := b.digestRequest(&canonical); dErr != nil {
					policyOutcome = PolicyOutcomeDeny
					return ToolResult{}, dErr
				}
				if projectDecision.selectedFolder != nil && remoteDecision.DeviceName != "" {
					projectDecision.previewLines = ProjectApprovalPreviewLinesWithContainment(canonical.ExecutionTarget, projectDecision.selectedFolder, remoteDecision.DeviceName, remoteDecision.Containment)
				}
			}
		}
	}
	if len(projectDecision.previewLines) > 0 {
		previewLines = append(previewLines, projectDecision.previewLines...)
	}
	if remoteDecision.Routed && len(remoteDecision.PreviewLines) > 0 {
		previewLines = append(previewLines, remoteDecision.PreviewLines...)
	}
	if purchaseRequiresOwner && isPurchaseUnattendedOrigin(&canonical) {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, errorf(ResultOwnerTurnRequired, "purchase tool %q requires an interactive owner turn", key)
	}
	if b.planningReadOnly != nil && canonical.SessionID != "" && isMutatingTool(definition) && b.planningReadOnly(ctx, canonical.SessionID) {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, errorf(ResultPolicyDenied, "session is in plan mode (read-only); submit the plan for owner approval before executing mutating tool %q", canonical.ToolName)
	}
	preGate, preGateErr := b.evaluatePreGate(ctx, &canonical, definition)
	if preGateErr != nil {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, preGateErr
	}
	if readModeExfilApproval {
		preGate.Outcome = PreGateRequireOwner
		preGate.MaxTrustLevel = TrustLevelL0
	}
	constitutionPreGatePins := purchaseRequiresOwner || readModeExfilApproval || preGate.Outcome == PreGateRequireOwner || preGate.MaxTrustLevel == TrustLevelL0
	if remoteDecision.Routed && (remoteDecision.RequireApproval || remoteDecision.NoStandingGrant) {
		preGate.Outcome = PreGateRequireOwner
		preGate.MaxTrustLevel = TrustLevelL0
	}
	preGatePinsOwner := purchaseRequiresOwner || readModeExfilApproval || preGate.Outcome == PreGateRequireOwner || preGate.MaxTrustLevel == TrustLevelL0
	scheduleAskHasApprover := (scoped && b.durableApprovals != nil) || b.decider != nil
	scheduleAskOpAllowed := definition.Operation != "" &&
		definition.Risk != tools.RiskTrustGrant &&
		!tools.IsAutomationMutation(definition) &&
		!constitutionMutation &&
		!personaLifecycleMutation &&
		!safetySettingsMutation &&
		!purchaseRequiresOwner &&
		!readModeExfilApproval
	parkUnattendedAsk := scheduleAskParked && scheduleAskHasApprover && scheduleAskOpAllowed
	bypass = !scheduleAskParked && computeBypass(mode, false, constitutionPreGatePins)
	canScheduleReview := !purchaseRequiresOwner && !readModeExfilApproval && !alwaysAskException && b.activeReviewer() != nil && canReviewerEvaluateUnattended(&canonical, definition, preGate, strict)
	if definition.Operation != "" {
		if bypass {
			if err := operationAttachedApprovalRefusal(&canonical, definition); err != nil {
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, err
			}
		} else {
			if grantOutcome, err := operationRefusalReasonWithReviewer(&canonical, definition, canScheduleReview || reportsOwnRun(ctx, &canonical, definition), parkUnattendedAsk); err != nil {
				if grantOutcome != "" {
					b.recordTaintedTrustGrant(ctx, grantOutcome)
				}
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, err
			}
		}
		if dynPolicy := b.dynamicPolicyFor(definition); dynPolicy != nil {
			var dynErr error
			dynDecision, dynErr = b.evaluateDynamicPolicy(ctx, dynPolicy, &canonical)
			if dynErr != nil {
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, dynErr
			}
		}
		prevPreviewDigest := canonical.PreviewDigest
		admitted, err := b.admitOperation(ctx, slot, &operationCall{canonical: &canonical, definition: definition})
		if err != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
		if admitted.finished {
			return b.finalize(ctx, &canonical, definition, &pendingResult{result: admitted.result, limit: b.outputLimit(decision.Constraints)})
		}
		previewLines = append(previewLines, admitted.lines...)
		if len(dynDecision.PreviewLines) > 0 {
			previewLines = append(previewLines, dynDecision.PreviewLines...)
		}
		if canonical.PreviewDigest != prevPreviewDigest && (canonical.TargetBindingDigest != "" || remoteDecision.Routed) {
			if canonical.TargetBindingDigest != "" {
				canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, canonical.TargetBindingDigest)
			}
			if remoteDecision.Routed {
				canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, canonical.RemoteTargetDigest)
			}
			if dErr := b.digestRequest(&canonical); dErr != nil {
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, dErr
			}
		}
	} else if dynPolicy := b.dynamicPolicyFor(definition); dynPolicy != nil {
		var dynErr error
		dynDecision, dynErr = b.evaluateDynamicPolicy(ctx, dynPolicy, &canonical)
		if dynErr != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, dynErr
		}
		if len(dynDecision.PreviewLines) > 0 {
			previewLines = append(previewLines, dynDecision.PreviewLines...)
		}
	}
	guarded, err := b.guardRequires(ctx, &canonical)
	if err != nil {
		policyOutcome = PolicyOutcomeDeny
		return ToolResult{}, err
	}
	bypass = computeBypass(mode, guarded, constitutionPreGatePins)
	settled := false
	var relief reliefResult
	if !bypass && !strict && !readModeExfilApproval {
		relief, err = b.evaluateRelief(ctx, &canonical, definition, decision)
		if err != nil {
			approvalState = relief.approvalState
			if fault.HasCode(err, ResultUntrustedInputNoApprover) || fault.HasCode(err, ResultPolicyDenied) {
				policyOutcome = PolicyOutcomeDeny
			}
			return ToolResult{}, err
		}
	}
	refreshDeadlines(ctx, &canonical.Deadline, &entryDeadline)
	if relief.fromSessionRecord {
		output, recErr := sessionRecordOutput(canonical.SessionRecord)
		if recErr != nil {
			return ToolResult{}, recErr
		}
		approvalState = ApprovalAuto
		executorClass = ExecutorDirect
		return b.finalize(ctx, &canonical, definition, &pendingResult{
			result: ToolResult{Class: ResultOK, Output: output},
			limit:  b.outputLimit(decision.Constraints),
		})
	}
	tainted := canonical.Tainted && !relief.relieved && (definition.RequiresTaintedApproval() || (mode == security.ApprovalModeBypass && !definition.OwnerNotice && (definition.RequiresApproval || definition.Effectful || definition.ReachesNetwork)))
	interactiveOwnerChild := isInteractiveOwnerChild(&canonical, class)
	nonAttendedStateChange := definition.Effectful && definition.StateChanging && (unattendedRequest(&canonical, definition) || (canonical.Origin == turn.OriginChild && (!interactiveOwnerChild || canonical.Tainted)) || canonical.Origin == turn.OriginWorkflow)
	strictRequiresApproval := strict && (definition.RequiresApproval || definition.Effectful || definition.ExternalSink)
	hookApproval := strings.TrimSpace(canonical.ForceApprovalReason) != ""
	if (purchaseRequiresOwner || readModeExfilApproval || alwaysAskException || guarded || tainted || nonAttendedStateChange || strictRequiresApproval || hookApproval || preGate.Outcome == PreGateRequireOwner || (class != principal.ClassOwner && definition.Effectful)) && decision.Outcome == approval.OutcomeAllow {
		decision.Outcome = approval.OutcomeRequireApproval
		policyOutcome = decision.Outcome
	}
	if definition.Operation != "" {
		if err := operationApproval(&decision, &canonical, definition); err != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
		// A run reports its result through this call, which writes only what the run was started for.
		// Outside text must not turn it into a question that nobody can answer. Anything the owner,
		// a hook or the guard asked for still asks.
		ownerAsks := alwaysAskException || hookApproval || guarded || preGate.Outcome == PreGateRequireOwner
		if decision.Outcome == approval.OutcomeRequireApproval && !ownerAsks && reportsOwnRun(ctx, &canonical, definition) {
			decision.Outcome = approval.OutcomeAllow
			decision.ReasonCode = ""
		}
		policyOutcome = decision.Outcome
	}
	if dynDecision.Outcome == DynamicPolicyRequireApproval {
		if remoteDecision.Routed && remoteDecision.RequireApproval && decision.Outcome == approval.OutcomeAllow {
			decision.Outcome = approval.OutcomeRequireApproval
			policyOutcome = decision.Outcome
		}
		if decision.Outcome == approval.OutcomeAllow {
			decision.Outcome = approval.OutcomeRequireApproval
			if dynDecision.ReasonCode != "" {
				decision.ReasonCode = dynDecision.ReasonCode
			}
		} else if decision.ReasonCode == "" && dynDecision.ReasonCode != "" {
			decision.ReasonCode = dynDecision.ReasonCode
		}
		policyOutcome = decision.Outcome
	}
	if remoteDecision.Routed && remoteDecision.RequireApproval && decision.Outcome == approval.OutcomeAllow {
		decision.Outcome = approval.OutcomeRequireApproval
		policyOutcome = decision.Outcome
	}
	lookReadOnlyExec := restriction != nil &&
		restriction.AccessLook &&
		!restriction.DryRunCapture &&
		restriction.AllowReadOnlyExec &&
		canonical.Origin == turn.OriginSchedule &&
		definition.Name == "exec" &&
		!canonical.Tainted &&
		!alwaysAskException &&
		!preGatePinsOwner &&
		!guarded &&
		!hookApproval &&
		!remoteDecision.Routed &&
		dynDecision.Outcome != DynamicPolicyRequireApproval
	if lookReadOnlyExec && decision.Outcome == approval.OutcomeRequireApproval {
		decision.Outcome = approval.OutcomeAllow
		policyOutcome = decision.Outcome
	}
	if decision.Outcome == approval.OutcomeAllow {
		if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
	}
	if decision.Outcome == approval.OutcomeRequireApproval {
		switch {
		case readModeExfilApproval:
			decision.ReasonCode = approval.ReasonReadModeExfiltration
		case canonical.Tainted:
			if definition.Operation != "" && definition.Risk == tools.RiskTrustGrant {
				decision.ReasonCode = approval.ReasonUntrustedTrustGrant
			} else {
				decision.ReasonCode = approval.ReasonUntrustedInput
			}
		case hookApproval:
			decision.ReasonCode = "hook:" + strings.TrimSpace(canonical.ForceApprovalReason)
		}
	}
	journaledExternal := definition.Effectful || definition.ExternalDispatch || (remoteDecision.Routed && b.effects != nil)
	if journaledExternal {
		if b.effects == nil {
			return ToolResult{}, errorf(ResultCapabilityUnavailable, "effect journal is required for tool %q", key)
		}
		if err := validateEffectRequest(&canonical); err != nil {
			return ToolResult{}, err
		}
		if !scoped {
			settled, err = b.settledReplay(ctx, &canonical, providerFor(definition))
			if err != nil {
				return ToolResult{}, err
			}
		}
	}

	var authOutcome authorizationOutcome
	switch {
	case settled:
		approvalState = ApprovalReplayed
	case canonical.Approval != nil:
		if purchaseRequiresOwner || readModeExfilApproval || dynDecision.FreshApproval {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, errorf(ResultFreshApprovalRequired, "tool %q needs a new answer from the owner for each call", key)
		}
		approvalState = ApprovalAttached
		if err := b.validateDurable(ctx, slot, &canonical); err != nil {
			mapped := mapApprovalError(err)
			if canonical.Approval.RequestDigest != canonical.RequestDigest && (canonical.TargetBindingDigest != "" || canonical.RemoteTargetDigest != "") {
				return ToolResult{}, NotPerformed(ErrorCodeApprovalDigestMismatch, mapped)
			}
			return ToolResult{}, mapped
		}
		if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
	case bypass && decision.Outcome == approval.OutcomeRequireApproval:
		if definition.Operation == "" {
			b.mu.RLock()
			hasPreviewer := b.previewers[definition.Key()] != nil
			b.mu.RUnlock()
			if hasPreviewer {
				prevPreviewDigest := canonical.PreviewDigest
				admitted, err := b.admitOperation(ctx, slot, &operationCall{canonical: &canonical, definition: definition})
				if err != nil {
					policyOutcome = PolicyOutcomeDeny
					return ToolResult{}, err
				}
				if admitted.finished {
					return b.finalize(ctx, &canonical, definition, &pendingResult{result: admitted.result, limit: b.outputLimit(decision.Constraints)})
				}
				previewLines = append(previewLines, admitted.lines...)
				if len(dynDecision.PreviewLines) > 0 {
					previewLines = append(previewLines, dynDecision.PreviewLines...)
				}
				if canonical.PreviewDigest != prevPreviewDigest && (canonical.TargetBindingDigest != "" || remoteDecision.Routed) {
					if canonical.TargetBindingDigest != "" {
						canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, canonical.TargetBindingDigest)
					}
					if remoteDecision.Routed {
						canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, canonical.RemoteTargetDigest)
					}
					if dErr := b.digestRequest(&canonical); dErr != nil {
						policyOutcome = PolicyOutcomeDeny
						return ToolResult{}, dErr
					}
				}
			}
		}
		if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
			approvalState = ApprovalRejected
			policyOutcome = PolicyOutcomeDeny
			return ToolResult{}, err
		}
		call := &authorization{
			canonical:         &canonical,
			definition:        definition,
			decision:          decision,
			previewLines:      previewLines,
			targetDeviceName:  remoteDecision.DeviceName,
			containment:       remoteDecision.Containment,
			containmentReason: remoteDecision.ContainmentReason,
			exactDisplay:      definition.ExactDisplay || dynDecision.Outcome == DynamicPolicyRequireApproval || remoteDecision.ExactDisplay,
			freshApproval:     dynDecision.FreshApproval,
			bypass:            true,
			preGate:           preGate,
			strict:            strict,
			expiry:            b.absoluteApprovalExpiryWithTTL(canonical.Deadline, effectiveApprovalTTL(definition, &dynDecision)),
		}
		authOutcome, err = b.authorize(ctx, slot, call)
		approvalState = authOutcome.State
		if err != nil {
			if fault.HasCode(err, ResultUntrustedInputNoApprover) {
				policyOutcome = PolicyOutcomeDeny
			}
			return ToolResult{}, err
		}
		refreshDeadlines(ctx, &canonical.Deadline, &entryDeadline)
	default:
		unattended := unattendedRequest(&canonical, definition)
		if unattended && scoped && !canonical.Unattended && canonical.Origin == turn.OriginHTTP && b.durableApprovals != nil && b.durableApprovals.Reachable(canonical.SessionID, canonical.Origin, canonical.ReplyContext, canonical.Delegation) {
			unattended = false
		}
		if unattended && scheduleAskParked && scheduleAskHasApprover && (definition.Operation == "" || scheduleAskOpAllowed) {
			unattended = false
		}
		if unattended && decision.Outcome == approval.OutcomeRequireApproval && !canScheduleReview {
			approvalState = ApprovalMissing
			err = unattendedRefusal(&canonical, definition)
			if fault.HasCode(err, ResultUntrustedInputNoApprover) {
				policyOutcome = PolicyOutcomeDeny
			}
			return ToolResult{}, err
		}
		if definition.Operation == "" && decision.Outcome != approval.OutcomeDeny {
			b.mu.RLock()
			hasPreviewer := b.previewers[definition.Key()] != nil
			b.mu.RUnlock()
			if hasPreviewer {
				prevPreviewDigest := canonical.PreviewDigest
				admitted, err := b.admitOperation(ctx, slot, &operationCall{canonical: &canonical, definition: definition})
				if err != nil {
					policyOutcome = PolicyOutcomeDeny
					return ToolResult{}, err
				}
				if admitted.finished {
					return b.finalize(ctx, &canonical, definition, &pendingResult{result: admitted.result, limit: b.outputLimit(decision.Constraints)})
				}
				previewLines = append(previewLines, admitted.lines...)
				if len(dynDecision.PreviewLines) > 0 {
					previewLines = append(previewLines, dynDecision.PreviewLines...)
				}
				if canonical.PreviewDigest != prevPreviewDigest && (canonical.TargetBindingDigest != "" || remoteDecision.Routed) {
					if canonical.TargetBindingDigest != "" {
						canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, canonical.TargetBindingDigest)
					}
					if remoteDecision.Routed {
						canonical.PreviewDigest = combinePreviewDigests(canonical.PreviewDigest, canonical.RemoteTargetDigest)
					}
					if dErr := b.digestRequest(&canonical); dErr != nil {
						policyOutcome = PolicyOutcomeDeny
						return ToolResult{}, dErr
					}
				}
			}
		}
		call := &authorization{
			canonical:           &canonical,
			definition:          definition,
			decision:            decision,
			previewLines:        previewLines,
			targetDeviceName:    remoteDecision.DeviceName,
			containment:         remoteDecision.Containment,
			containmentReason:   remoteDecision.ContainmentReason,
			purchasePayloadJSON: dynDecision.PurchasePayloadJSON,
			exactDisplay:        definition.ExactDisplay || dynDecision.Outcome == DynamicPolicyRequireApproval || purchaseRequiresOwner || readModeExfilApproval || remoteDecision.ExactDisplay,
			freshApproval:       dynDecision.FreshApproval || purchaseRequiresOwner || readModeExfilApproval || alwaysAskException,
			standingAllowed:     !purchaseRequiresOwner && !readModeExfilApproval && !alwaysAskException && !remoteDecision.NoStandingGrant && definition.StandingGrantAllowed() && !dynDecision.NoStandingGrant && !guarded && !hookApproval && !strict && !preGatePinsOwner && canonical.Origin != turn.OriginChild,
			preGate:             preGate,
			strict:              strict,
			alwaysAskException:  alwaysAskException,
			unattended:          unattended,
			scheduleAskParked:   scheduleAskParked,
		}
		if scheduleAskParked && restriction != nil {
			call.parkedWaitUntil = restriction.ParkedWaitUntil
			call.maxParkedRuns = restriction.MaxParkedRunsPerOwner
		}
		if !strict && !alwaysAskException && !hookApproval && !dynDecision.NoStandingGrant && !remoteDecision.NoStandingGrant && !preGatePinsOwner && decision.Outcome == approval.OutcomeRequireApproval && standingCovers(class, definition, guarded, canonical.Tainted) {
			call.standing, err = b.standingGrant(ctx, slot, call)
			if err != nil {
				approvalState = ApprovalRejected
				return ToolResult{}, err
			}
			if call.standing {
				if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
					policyOutcome = PolicyOutcomeDeny
					return ToolResult{}, err
				}
			}
		}
		if scheduleAskParked && !alwaysAskException && !dynDecision.NoStandingGrant && !remoteDecision.NoStandingGrant && !preGatePinsOwner && decision.Outcome == approval.OutcomeRequireApproval &&
			class == principal.ClassOwner && definition.Operation == "" && !guarded && !hookApproval && !canonical.Tainted {
			scope, hasScope, scopeErr := b.evaluateApprovalScope(ctx, slot, &canonical)
			if scopeErr != nil {
				approvalState = ApprovalRejected
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, scopeErr
			}
			if hasScope && scope.ExplicitOwnerRule {
				if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
					approvalState = ApprovalRejected
					policyOutcome = PolicyOutcomeDeny
					return ToolResult{}, err
				}
				call.standing = true
			}
		}
		if !strict && !alwaysAskException && !dynDecision.NoStandingGrant && !remoteDecision.NoStandingGrant && !preGatePinsOwner && decision.Outcome == approval.OutcomeRequireApproval &&
			class == principal.ClassOwner &&
			definition.Operation == "" &&
			!guarded &&
			!hookApproval &&
			canonical.Origin != "" &&
			(canonical.Origin != turn.OriginChild || interactiveOwnerChild) &&
			canonical.Origin != turn.OriginWorkflow &&
			!unattended {
			scope, hasScope, scopeErr := b.evaluateApprovalScope(ctx, slot, &canonical)
			if scopeErr != nil {
				approvalState = ApprovalRejected
				policyOutcome = PolicyOutcomeDeny
				return ToolResult{}, scopeErr
			}
			if hasScope {
				switch {
				case scope.AutoOnTainted:
					if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
						approvalState = ApprovalRejected
						policyOutcome = PolicyOutcomeDeny
						return ToolResult{}, err
					}
					call.scopedAuto = true
				case scope.AutoOnClean && !canonical.Tainted:
					if err := b.rejectConfiguredSecretArguments(definition, canonical.Arguments); err != nil {
						approvalState = ApprovalRejected
						policyOutcome = PolicyOutcomeDeny
						return ToolResult{}, err
					}
					call.standing = true
				case canonical.Origin != turn.OriginChild && !canonical.Tainted && scope.GrantKey != "":
					call.scopedGrantKey = scope.GrantKey
					call.scopedGrantLabel = scope.GrantLabel
				}
			}
		}
		call.expiry = b.absoluteApprovalExpiryWithTTL(canonical.Deadline, effectiveApprovalTTL(definition, &dynDecision))
		authOutcome, err = b.authorize(ctx, slot, call)
		approvalState = authOutcome.State
		if err != nil {
			if fault.HasCode(err, ResultUntrustedInputNoApprover) || fault.HasCode(err, ResultPolicyDenied) {
				policyOutcome = PolicyOutcomeDeny
			}
			return ToolResult{}, err
		}
		refreshDeadlines(ctx, &canonical.Deadline, &entryDeadline)
	}
	if slot != nil {
		slot.Authorized(definition.RunsAlone())
		if err := slot.AwaitExecution(ctx); err != nil {
			return ToolResult{}, b.contextError(ctx, entryDeadline)
		}
	}
	if err := b.maybeCapturePreMutationCheckpoint(ctx, &canonical, settled); err != nil {
		return ToolResult{}, err
	}
	if b.readCache != nil {
		if domains := cacheDomainsToInvalidate(definition); len(domains) > 0 {
			b.readCache.InvalidateDomains(ctx, canonical.PrincipalID, canonical.AgentID, domains)
			defer b.readCache.InvalidateDomains(ctx, canonical.PrincipalID, canonical.AgentID, domains)
		}
	}
	allowReadCache := !remoteDecision.Routed && b.readCache != nil && decision.Outcome == approval.OutcomeAllow && b.readCache.isEligible(definition)
	effectiveAdapter := adapter
	disableRetry := definition.ExternalDispatch || definition.DisableEffectRetry
	if remoteDecision.Routed && remoteExec != nil {
		rd := remoteDecision
		if rd.AccessMode == "whole" ||
			approvalState == ApprovalApproved ||
			approvalState == ApprovalAttached ||
			approvalState == ApprovalReplayed ||
			approvalState == ApprovalBypass {
			rd.OpenContainmentAllowed = true
		}
		effectiveAdapter = func(execCtx context.Context, execReq *ToolRequest, execConstraints approval.Constraints) (ToolResult, error) {
			return remoteExec.ExecuteRemote(execCtx, execReq, &rd, execConstraints)
		}
		disableRetry = true
	}
	execCall := &journaledTool{
		canonical:          &canonical,
		definition:         definition,
		constraints:        decision.Constraints,
		adapter:            effectiveAdapter,
		effectful:          definition.Effectful || (remoteDecision.Routed && b.effects != nil),
		externalDispatch:   definition.ExternalDispatch || (remoteDecision.Routed && b.effects != nil),
		disableEffectRetry: disableRetry,
		stateChanging:      definition.StateChanging,
		idempotentEffect:   definition.IdempotentEffect && !remoteDecision.Routed,
		allowReadCache:     allowReadCache,
		provider:           providerFor(definition),
		recovery:           b.recoveryFor(definition),
		reviewerDecisionID: authOutcome.ReviewerDecisionID,
		reviewerRuleID:     authOutcome.ReviewerRuleID,
	}
	if definition.Server != "" {
		execCall.dependencyID = "mcp:" + definition.Server
	} else if definition.Plugin != nil && definition.Plugin.ID != "" {
		execCall.dependencyID = "plugin:" + definition.Plugin.ID
	}
	cacheHit := false
	if scoped {
		if definition.DurableWait {
			if handler := b.durableWaitFor(definition); handler != nil {
				result, observedErrorCode, err = b.executeDurableWait(ctx, slot, execCall, handler, &entryDeadline)
			} else {
				result, cacheHit, observedErrorCode, err = b.executeDurable(ctx, slot, execCall)
			}
		} else {
			result, cacheHit, observedErrorCode, err = b.executeDurable(ctx, slot, execCall)
		}
	} else {
		execCall.liveExecuted = true
		if journaledExternal {
			result, err = b.executeEffect(ctx, execCall)
		} else {
			result, cacheHit, err = b.executeDirectWithCache(ctx, execCall)
		}
		if err != nil {
			observedErrorCode = extractObservedErrorCode(err)
			err = b.classifyExecutionError(ctx, &canonical, err)
		}
	}
	observedRetryAttempts = execCall.retryAttempts
	observedRetryExhausted = execCall.retryExhausted
	observedCircuitState = execCall.circuitState
	if observedCircuitState == "" {
		switch {
		case observedErrorCode == string(resilience.ErrQuarantined) || fault.HasCode(err, resilience.ErrQuarantined):
			observedCircuitState = "quarantined"
		case observedErrorCode == string(resilience.ErrCircuitOpen) || fault.HasCode(err, resilience.ErrCircuitOpen):
			observedCircuitState = string(resilience.CircuitOpen)
		}
	}
	observedDependencyID = execCall.dependencyID
	b.emitRetryTelemetry(ctx, execCall)
	switch {
	case journaledExternal:
		executorClass = ExecutorEffect
	case cacheHit:
		executorClass = ExecutorCache
	default:
		executorClass = ExecutorDirect
	}
	if err != nil {
		return ToolResult{}, err
	}
	return b.finalize(ctx, &canonical, definition, &pendingResult{result: result, limit: b.outputLimit(decision.Constraints)})
}

func (b *Broker) executeDirectWithCache(ctx context.Context, call *journaledTool) (result ToolResult, cacheHit bool, err error) {
	if !call.allowReadCache || b.readCache == nil {
		res, err := b.executeDirectWithRetry(ctx, call)
		return res, false, err
	}
	canonical := call.canonical
	definition := call.definition
	constraints := call.constraints
	domain := cacheDomainFor(definition)
	ttl := b.readCache.ttlFor(definition)
	key, ok := readCacheKey(canonical, definition)
	if !ok || ttl <= 0 {
		b.readCache.observe(ctx, "bypass", domain)
		res, err := b.executeDirectWithRetry(ctx, call)
		return res, false, err
	}
	if entry, hit := b.readCache.Lookup(ctx, key, domain); hit {
		return ToolResult{
			Class:            ResultOK,
			Untrusted:        entry.untrusted,
			WorkspaceTainted: entry.workspaceTainted,
			Output:           entry.output,
		}, true, nil
	}
	res, err := b.executeDirectWithRetry(ctx, call)
	if err != nil {
		return res, false, err
	}
	if (res.Class == "" || res.Class == ResultOK) && !res.Truncated {
		redacted := redactOutput(res.Output, b.secretValues())
		maxAllowed := min(b.readCache.maxEntryBytes, b.outputLimit(constraints))
		if int64(len(redacted)) <= maxAllowed {
			untrusted := res.Untrusted || res.WorkspaceTainted || definitionResultTaints(definition, res.Output)
			b.readCache.Put(key, &cachedEntry{
				output:           redacted,
				untrusted:        untrusted,
				workspaceTainted: res.WorkspaceTainted,
				expiresAt:        b.clock.Now().Add(ttl),
				domain:           domain,
				sharedDomain:     isSharedCacheDomain(domain),
				principalID:      canonical.PrincipalID,
				agentID:          canonical.AgentID,
			})
		}
	}
	return res, false, nil
}

type pendingResult struct {
	result   ToolResult
	limit    int64
	recorded bool
}

func (b *Broker) outputLimit(constraints approval.Constraints) int64 {
	limit := b.maxInlineResultBytes
	if constraints.MaxOutputBytes > 0 && constraints.MaxOutputBytes < limit {
		limit = constraints.MaxOutputBytes
	}
	return limit
}

func definitionResultTaints(definition *tools.Definition, output json.RawMessage) bool {
	if definition == nil {
		return true
	}
	return definition.Server != "" || definition.Plugin != nil || definition.UntrustedOutput || (definition.OutputTaint != nil && definition.OutputTaint(output))
}

const maxToolImageRefs = 4

func validateResultImageRefs(refs []json.RawMessage) ([]json.RawMessage, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if len(refs) > maxToolImageRefs {
		return nil, errorf(ResultExecutionFailed, "tool result exceeds maximum image references")
	}
	validated := make([]json.RawMessage, 0, len(refs))
	for _, raw := range refs {
		part, err := vision.UnmarshalPart(raw)
		if err != nil {
			return nil, errorf(ResultExecutionFailed, "tool result image reference is invalid")
		}
		canonical, err := vision.MarshalPart(&part)
		if err != nil {
			return nil, errorf(ResultExecutionFailed, "tool result image reference is invalid")
		}
		validated = append(validated, json.RawMessage(canonical))
	}
	return validated, nil
}

func (b *Broker) finalize(ctx context.Context, canonical *ToolRequest, definition *tools.Definition, pending *pendingResult) (ToolResult, error) {
	if canonical == nil {
		return ToolResult{}, errorf(ResultInvalidArgument, "tool request must not be nil")
	}
	if pending == nil {
		return ToolResult{}, errorf(ResultInvalidArgument, "pending result must not be nil")
	}
	result := pending.result
	validatedRefs, err := validateResultImageRefs(result.ImageRefs)
	if err != nil {
		return ToolResult{}, err
	}
	result.ImageRefs = validatedRefs
	result.ToolName = canonical.ToolName
	result.ToolVersion = canonical.ToolVersion
	result.Untrusted = result.Untrusted || result.WorkspaceTainted || definitionResultTaints(definition, result.Output)
	secrets := b.secretValues()
	if canonical.RemoteTargetDigest != "" && len(result.Output) > 0 {
		result.Output = json.RawMessage(secret.RedactSensitive(string(result.Output), nil))
	}
	result.Output = redactOutput(result.Output, secrets)
	result.ErrorCode = sanitizeErrorCode(result.ErrorCode)
	result.Diagnostic = sanitizeDiagnostic(result.Diagnostic, secrets)
	if result.Class == "" {
		result.Class = ResultOK
	}
	maxOutputBytes := pending.limit
	if pending.recorded {
		recordLimit, err := recordOutputLimit(&result)
		if err != nil {
			return ToolResult{}, err
		}
		maxOutputBytes = min(maxOutputBytes, recordLimit)
	}
	if result.SourceURL == "" {
		result.SourceURL = extractOutputURL(result.Output)
	}
	if int64(len(result.Output)) > maxOutputBytes && !isArtifactInspectTool(canonical.ToolName) {
		bounded, err := b.boundOutput(ctx, canonical, &result, maxOutputBytes)
		if err != nil {
			return ToolResult{}, err
		}
		result.Output = bounded
		result.Truncated = true
	}
	return result, nil
}

func extractOutputURL(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var fields struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	return strings.TrimSpace(fields.URL)
}

const defaultFinalizationTimeout = 30 * time.Second

var errFinalizationTimeout = errors.New("toolbroker: result finalization timed out")

func (b *Broker) withFinalizationTimeout(ctx context.Context) (fctx context.Context, stop func()) {
	var cancel context.CancelCauseFunc
	fctx, cancel = context.WithCancelCause(ctx)
	timer := b.clock.Timer(b.finalizationTimeout)
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-timer:
			cancel(errFinalizationTimeout)
		case <-done:
		case <-fctx.Done():
		}
	}()
	return fctx, func() {
		close(done)
		<-exited
		cancel(nil)
	}
}

type effectInvocation struct {
	adapter             Adapter
	request             *ToolRequest
	constraints         approval.Constraints
	limit               int64
	withTimeout         func(context.Context) (context.Context, func())
	finalize            func(context.Context, *pendingResult) (ToolResult, error)
	result              ToolResult
	invoked             bool
	notDone             error
	failure             error
	takeover            bool
	supportsIdempotency bool
	disableRetry        bool
	retry               RetryConfig
	clock               durable.Clock
	randFloat64         func() float64
	sleep               func(context.Context, time.Duration) error
	call                *journaledTool
}

func (i *effectInvocation) SupportsIdempotency() bool { return i.supportsIdempotency }

func (i *effectInvocation) SupportsTakeover() bool { return i.takeover }

func (i *effectInvocation) Invoke(ctx context.Context, inv *effect.Invocation) (effect.Outcome, error) {
	maxAttempts := 1
	if !i.disableRetry && i.retry.Enabled && i.retry.MaxAttempts > 1 {
		maxAttempts = i.retry.MaxAttempts
	}
	req := i.request
	if inv != nil && inv.IntentID != "" && i.request != nil {
		copied := *i.request
		copied.EffectIntentID = inv.IntentID
		req = &copied
	}
	var lastReason string
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		i.notDone = nil
		result, err := i.adapter(ctx, req, i.constraints)
		if err == nil {
			if attempt > 1 && i.call != nil {
				i.call.retryAttempts = attempt - 1
				i.call.retryReason = lastReason
				i.call.retryOutcome = "recovered"
			}
			return i.complete(ctx, &result)
		}
		var notPerformed *NotPerformedError
		if errors.As(err, &notPerformed) {
			lastNotDone := err
			if notPerformed.Code == string(resilience.ErrCircuitOpen) || notPerformed.Code == string(resilience.ErrQuarantined) {
				i.notDone = lastNotDone
				if i.call != nil {
					if notPerformed.Code == string(resilience.ErrQuarantined) {
						i.call.circuitState = "quarantined"
					} else {
						i.call.circuitState = string(resilience.CircuitOpen)
					}
				}
				return effect.Outcome{SafeErrorCode: notPerformed.Code}, nil
			}
			transient, reason := resilience.ClassifyTransient(err)
			if ctx.Err() == nil && transient && attempt < maxAttempts {
				lastReason = reason
				delay := i.retry.Backoff().Delay(attempt, i.randFloat64)
				if !i.hasRetryBudget(delay) {
					i.notDone = lastNotDone
					if i.call != nil {
						i.call.retryAttempts = attempt - 1
						i.call.retryExhausted = true
						i.call.retryReason = lastReason
						i.call.retryOutcome = "exhausted"
					}
					return effect.Outcome{SafeErrorCode: notPerformed.Code}, nil
				}
				if sleepErr := i.sleepWait(ctx, delay); sleepErr != nil {
					i.notDone = lastNotDone
					if i.call != nil {
						i.call.retryAttempts = attempt - 1
						i.call.retryReason = lastReason
						i.call.retryOutcome = "aborted"
					}
					return effect.Outcome{SafeErrorCode: notPerformed.Code}, nil
				}
				continue
			}
			i.notDone = lastNotDone
			if attempt > 1 && i.call != nil {
				i.call.retryAttempts = attempt - 1
				i.call.retryReason = lastReason
				if transient {
					i.call.retryExhausted = true
					i.call.retryOutcome = "exhausted"
				} else {
					i.call.retryOutcome = "aborted"
				}
			}
			return effect.Outcome{SafeErrorCode: notPerformed.Code}, nil
		}

		canRetry := effect.CanAutoRetry(effect.ClassificationEffectful, i.SupportsIdempotency()) &&
			i.request.IdempotencyKey != "" &&
			ctx.Err() == nil &&
			!isAmbiguousError(err)
		transient, reason := resilience.ClassifyTransient(err)
		if canRetry && transient && attempt < maxAttempts {
			lastReason = reason
			delay := i.retry.Backoff().Delay(attempt, i.randFloat64)
			if !i.hasRetryBudget(delay) {
				if i.call != nil {
					i.call.retryAttempts = attempt - 1
					i.call.retryExhausted = true
					i.call.retryReason = lastReason
					i.call.retryOutcome = "exhausted"
				}
				return effect.Outcome{}, err
			}
			if sleepErr := i.sleepWait(ctx, delay); sleepErr != nil {
				if i.call != nil {
					i.call.retryAttempts = attempt - 1
					i.call.retryReason = lastReason
					i.call.retryOutcome = "aborted"
				}
				return effect.Outcome{}, sleepErr
			}
			continue
		}
		if attempt > 1 && i.call != nil {
			i.call.retryAttempts = attempt - 1
			i.call.retryReason = lastReason
			if canRetry && transient {
				i.call.retryExhausted = true
				i.call.retryOutcome = "exhausted"
			} else {
				i.call.retryOutcome = "aborted"
			}
		}
		return effect.Outcome{}, err
	}
	return effect.Outcome{}, errorf(ResultExecutionFailed, "effect retry loop terminated unexpectedly")
}

func (i *effectInvocation) hasRetryBudget(delay time.Duration) bool {
	if i.request == nil || i.request.Deadline.IsZero() {
		return true
	}
	now := time.Now()
	if i.clock != nil {
		now = i.clock.Now()
	}
	return !now.Add(delay).Add(i.retry.MinBudget).After(i.request.Deadline)
}

func (i *effectInvocation) sleepWait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	if i.sleep != nil {
		return i.sleep(ctx, delay)
	}
	if i.clock != nil {
		timer := i.clock.Timer(delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer:
			return nil
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (i *effectInvocation) complete(ctx context.Context, result *ToolResult) (effect.Outcome, error) {
	i.result = *result
	i.invoked = true
	digest := sha256.Sum256(result.Output)
	audit := result.Audit
	if !json.Valid(audit) {
		audit = nil
	}
	receipt, err := json.Marshal(struct {
		ToolName     string          `json:"tool_name"`
		ToolVersion  string          `json:"tool_version"`
		Class        ResultClass     `json:"class"`
		OutputBytes  int64           `json:"output_bytes"`
		OutputDigest string          `json:"output_digest"`
		Truncated    bool            `json:"truncated"`
		Audit        json.RawMessage `json:"audit,omitempty"`
	}{
		ToolName: i.request.ToolName, ToolVersion: i.request.ToolVersion,
		Class: result.Class, OutputBytes: int64(len(result.Output)),
		OutputDigest: hex.EncodeToString(digest[:]), Truncated: result.Truncated, Audit: audit,
	})
	if err != nil {
		return effect.Outcome{}, err
	}
	return i.record(ctx, receipt, result), nil
}

func (i *effectInvocation) record(ctx context.Context, receipt json.RawMessage, result *ToolResult) effect.Outcome {
	unrecorded := effect.Outcome{Succeeded: true, Receipt: receipt, UnrecordedResult: true}
	fctx := ctx
	if i.withTimeout != nil {
		var stop func()
		fctx, stop = i.withTimeout(ctx)
		defer stop()
	}
	finalized, err := i.finalize(fctx, &pendingResult{result: *result, limit: i.limit, recorded: true})
	if err != nil {
		i.failure = err
		return unrecorded
	}
	i.result = finalized
	record, err := encodeRecord(&finalized)
	if err != nil {
		return unrecorded
	}
	decoded, err := decodeRecord(record)
	if err != nil {
		return unrecorded
	}
	i.result = decoded
	return effect.Outcome{Succeeded: true, Receipt: receipt, Result: record}
}

const effectProvider = "builtin-tools"

func effectPayload(request *ToolRequest) (json.RawMessage, error) {
	payload, err := json.Marshal(struct {
		ToolName      string          `json:"tool_name"`
		ToolVersion   string          `json:"tool_version"`
		Arguments     json.RawMessage `json:"arguments"`
		PreviewDigest string          `json:"preview_digest,omitempty"`
	}{request.ToolName, request.ToolVersion, request.Arguments, request.PreviewDigest})
	if err != nil {
		return nil, errorf(ResultInvalidArgument, "encode effect request: %v", err)
	}
	return payload, nil
}

func isReservedEffectMetadataKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "", "tool_name", "tool_version", "preview_digest", "arguments":
		return true
	default:
		return effect.IsSensitiveRequestKey(key)
	}
}

func storedEffectPayload(request *ToolRequest, def *tools.Definition) (json.RawMessage, error) {
	if request == nil {
		return nil, errorf(ResultInvalidArgument, "effect request must not be nil")
	}
	fields := map[string]any{
		"tool_name":    request.ToolName,
		"tool_version": request.ToolVersion,
	}
	if request.PreviewDigest != "" {
		fields["preview_digest"] = request.PreviewDigest
	}
	if def != nil && def.EffectMetadata != nil {
		meta, err := def.EffectMetadata(request.SessionID, request.IdempotencyKey, request.Arguments)
		if err != nil {
			return nil, errorf(ResultInvalidArgument, "extract effect metadata: %v", err)
		}
		for key, value := range meta {
			if isReservedEffectMetadataKey(key) {
				return nil, errorf(ResultInvalidArgument, "effect metadata key %q is not allowed", key)
			}
			fields[key] = value
		}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, errorf(ResultInvalidArgument, "encode stored effect request: %v", err)
	}
	return payload, nil
}

func (b *Broker) settledReplay(ctx context.Context, request *ToolRequest, provider string) (bool, error) {
	payload, err := effectPayload(request)
	if err != nil {
		return false, err
	}
	intent, found, err := b.effects.Journal().Lookup(ctx, provider, request.ToolName, request.IdempotencyKey, payload)
	if err != nil {
		if fault.HasCode(err, effect.ErrorCodeIdempotencyConflict) {
			return false, errorf(ResultInvalidArgument, "tool %q was called again under its idempotency key with a different request", request.ToolName)
		}
		return false, err
	}
	if !found {
		return false, nil
	}
	if intent.SessionID != request.SessionID {
		return false, errorf(ResultInvalidArgument, "tool %q idempotency key belongs to another session", request.ToolName)
	}
	return intent.State != effect.StatePrepared, nil
}

func (b *Broker) executeEffect(ctx context.Context, call *journaledTool) (ToolResult, error) {
	request := call.canonical
	payload, err := effectPayload(request)
	if err != nil {
		return ToolResult{}, err
	}
	storedPayload, err := storedEffectPayload(request, call.definition)
	if err != nil {
		return ToolResult{}, err
	}
	invocation := &effectInvocation{
		adapter: call.adapter, request: request, constraints: call.constraints, limit: b.outputLimit(call.constraints),
		withTimeout:         b.withFinalizationTimeout,
		takeover:            call.recovery != nil,
		supportsIdempotency: call.idempotentEffect,
		disableRetry:        call.disableEffectRetry,
		retry:               b.RetryPolicy(),
		clock:               b.clock,
		randFloat64:         b.randFloat64,
		sleep:               b.sleep,
		call:                call,
		finalize: func(ctx context.Context, pending *pendingResult) (ToolResult, error) {
			var defPtr *tools.Definition
			if def, ok := b.Definition(request.ToolName, request.ToolVersion); ok {
				defPtr = &def
			}
			return b.finalize(ctx, request, defPtr, pending)
		},
	}
	intent, err := b.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID: request.SessionID, TurnID: request.TurnID, ToolCallID: request.RequestID,
		IdempotencyKey: request.IdempotencyKey, Provider: call.provider, Operation: request.ToolName,
		Classification: effect.ClassificationEffectful, Request: payload, StoredRequest: storedPayload,
		EventSequence: request.EventSequence, AllocateSequence: request.AllocateEventSequence, EventInvocation: request.EventInvocation,
		EventBranch: request.EventBranch, EventAuthor: request.EventAuthor,
		ReviewerDecisionID: call.reviewerDecisionID, ReviewerRuleID: call.reviewerRuleID,
	}, invocation)
	if err != nil {
		if fault.HasCode(err, effect.ErrorCodeIdempotencyConflict) {
			return ToolResult{}, errorf(ResultInvalidArgument, "tool %q was called again under its idempotency key with a different request", request.ToolName)
		}
		return ToolResult{}, err
	}
	if rev := b.activeReviewer(); rev != nil && call.reviewerDecisionID != "" && intent != nil && intent.ID != "" {
		_ = rev.LinkEffectIntent(ctx, call.reviewerDecisionID, intent.ID)
	}
	if call.recovery != nil && (intent.State == effect.StateStarted || intent.State == effect.StateUnknown) {
		intent, err = b.recoverIntent(ctx, call, invocation, intent)
		if err != nil {
			return ToolResult{}, err
		}
	}
	if invocation.notDone != nil && intent.State == effect.StateFailed {
		return ToolResult{}, invocation.notDone
	}
	if intent.State == effect.StateFailed && intent.SafeErrorCode != "" {
		return ToolResult{}, NotPerformed(intent.SafeErrorCode, errorf(ResultExecutionFailed, "effectful tool previously failed (%s)", intent.SafeErrorCode))
	}
	if intent.State != effect.StateSucceeded {
		return ToolResult{}, errorf(ResultExecutionFailed, "effectful tool settled as %s", intent.State)
	}
	if !invocation.invoked {
		return b.replayRecorded(ctx, request, intent)
	}
	if invocation.failure != nil {
		return ToolResult{}, invocation.failure
	}
	return invocation.result, nil
}

func validateEffectRequest(request *ToolRequest) error {
	if request.AllocateEventSequence && request.EventSequence != 0 {
		return errorf(ResultInvalidArgument, "effectful tool requests that let the journal allocate the event sequence must carry none")
	}
	sequenced := request.EventSequence != 0 || request.AllocateEventSequence
	if request.SessionID == "" || request.TurnID == "" || request.RequestID == "" || request.IdempotencyKey == "" || !sequenced {
		return errorf(ResultInvalidArgument, "effectful tool requests require session, turn, request, idempotency, and event sequence identifiers")
	}
	return nil
}

func randomArtifactID() (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return "art-" + hex.EncodeToString(data[:]), nil
}

const (
	defaultApprovalTTL = 5 * time.Minute
)

func requestClass(request *ToolRequest) principal.Class {
	if request.PrincipalClass == "" {
		return principal.ClassOwner
	}
	return principal.ParseClass(string(request.PrincipalClass))
}

// grantedToWorker reports whether a worker's task was given this tool. Such tools,
// like the question to the coordinator, are not part of the persona's own list.
func (b *Broker) grantedToWorker(ctx context.Context, request *ToolRequest, definition *tools.Definition) bool {
	if request.Origin != turn.OriginChild {
		return false
	}
	restriction := turn.ToolRestrictionFrom(ctx)
	if restriction == nil || !slices.Contains(restriction.Allowed, definition.Name) {
		return false
	}
	workerAccess, ok := b.access.(WorkerToolAccessPolicy)
	return ok && workerAccess.AcceptsGrantedTool(request.AgentID, definition)
}

func (b *Broker) enforceToolTier(ctx context.Context, request *ToolRequest, class principal.Class, definition *tools.Definition) error {
	if class == principal.ClassOwner {
		if b.access == nil || request.AgentID == "" {
			return nil
		}
		if ownerAccess, ok := b.access.(OwnerToolAccessPolicy); ok {
			allowed, known := ownerAccess.AllowsOwnerTool(request.AgentID, definition)
			if known && !allowed {
				allowed = b.grantedToWorker(ctx, request, definition)
			}
			if !known || !allowed {
				return errorf(ResultToolTierDenied, "tool %q is not available to persona %q", request.ToolName, request.AgentID)
			}
			return nil
		}
		ceiling, known := b.access.ToolCeiling(request.AgentID, class)
		if known && len(ceiling) > 0 && !tools.ListedInCeiling(ceiling, request.ToolName, definition) {
			return errorf(ResultToolTierDenied, "tool %q is not available to persona %q", request.ToolName, request.AgentID)
		}
		return nil
	}
	if class == principal.ClassPublic && (definition.Server != "" || definition.Plugin != nil) {
		return errorf(ResultToolTierDenied, "tool %q is not available to public principals", request.ToolName)
	}
	if class == principal.ClassPublic && definition.Effectful {
		return errorf(ResultToolTierDenied, "tool %q is not available to public principals", request.ToolName)
	}
	if b.access == nil {
		return errorf(ResultToolTierDenied, "tool %q is not available to %s principals", request.ToolName, class)
	}
	var ceiling []string
	var known bool
	if versioned, ok := b.access.(VersionedAccessPolicy); ok {
		ceiling, known = versioned.ToolCeilingForVersion(ctx, request.AgentID, request.BotVersionID, class)
	} else {
		ceiling, known = b.access.ToolCeiling(request.AgentID, class)
	}
	if !known || !tools.ListedInCeiling(ceiling, request.ToolName, definition) {
		return errorf(ResultToolTierDenied, "tool %q is not available to %s principals", request.ToolName, class)
	}
	return nil
}

func refreshDeadlines(ctx context.Context, canonicalDeadline, entryDeadline *time.Time) {
	ctrl := turn.DeadlineControllerFrom(ctx)
	if ctrl == nil {
		return
	}
	refreshed := ctrl.CurrentSoftDeadline()
	if refreshed.IsZero() {
		return
	}
	if canonicalDeadline != nil && (canonicalDeadline.IsZero() || refreshed.After(*canonicalDeadline)) {
		*canonicalDeadline = refreshed
	}
	if entryDeadline != nil && (entryDeadline.IsZero() || refreshed.After(*entryDeadline)) {
		*entryDeadline = refreshed
	}
}

func (b *Broker) sessionReachable(request *ToolRequest) bool {
	if request == nil {
		return false
	}
	if b.durableApprovals != nil && b.durableApprovals.Reachable(request.SessionID, request.Origin, request.ReplyContext, request.Delegation) {
		return true
	}
	return b.approvalReachable != nil && b.approvalReachable(request.SessionID)
}

func (b *Broker) guardRequires(ctx context.Context, request *ToolRequest) (bool, error) {
	b.mu.RLock()
	guard := b.guards[request.ToolName]
	b.mu.RUnlock()
	if guard == nil {
		return false, nil
	}
	required, err := guard(ctx, request)
	if err != nil {
		return false, errorf(ResultPolicyDenied, "tool %q approval guard failed closed", request.ToolName)
	}
	return required, nil
}

type approvalScopeRecord struct {
	Scope         ApprovalScope `json:"scope"`
	RequestDigest string        `json:"request_digest"`
}

func isInteractiveOwnerChild(req *ToolRequest, class principal.Class) bool {
	if req == nil || class != principal.ClassOwner || req.Origin != turn.OriginChild || req.Delegation == nil {
		return false
	}
	parent := req.Delegation.ParentOrigin
	return parent != "" &&
		parent != turn.OriginChild &&
		parent != turn.OriginWorkflow &&
		parent != turn.OriginWebhook &&
		!parent.Unattended()
}

func (b *Broker) evaluateApprovalScope(ctx context.Context, slot *toolcall.Slot, canonical *ToolRequest) (ApprovalScope, bool, error) {
	b.mu.RLock()
	scoper := b.scopers[canonical.ToolName]
	b.mu.RUnlock()
	if scoper == nil {
		return ApprovalScope{}, false, nil
	}
	lookup := func(ctx context.Context) ([]byte, error) {
		if err := b.contextError(ctx, canonical.Deadline); err != nil {
			return nil, err
		}
		callCtx, cancel := b.withCallDeadline(ctx, canonical.Deadline)
		defer cancel()
		reqCopy := *canonical
		reqCopy.Arguments = slices.Clone(canonical.Arguments)
		reqCopy.Capabilities = slices.Clone(canonical.Capabilities)
		scope, err := scoper(callCtx, &reqCopy)
		if err != nil {
			return nil, err
		}
		return json.Marshal(approvalScopeRecord{
			Scope:         scope,
			RequestDigest: canonical.RequestDigest,
		})
	}
	var raw []byte
	var err error
	if turnScope, ok := durable.TurnScopeFrom(ctx); ok && slot != nil {
		raw, err = turnScope.Invocation().RunAction(ctx, slot.Action("approval-scope"), lookup)
	} else {
		raw, err = lookup(ctx)
	}
	if err != nil {
		if fault.HasCode(err, ResultDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return ApprovalScope{}, false, errorf(ResultDeadlineExceeded, "tool request deadline exceeded")
		}
		return ApprovalScope{}, false, errorf(ResultPolicyDenied, "tool %q approval scope failed closed", canonical.ToolName)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record approvalScopeRecord
	if err := decoder.Decode(&record); err != nil {
		return ApprovalScope{}, false, errorf(ResultPolicyDenied, "tool %q approval scope failed closed", canonical.ToolName)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return ApprovalScope{}, false, errorf(ResultPolicyDenied, "tool %q approval scope failed closed", canonical.ToolName)
	}
	if record.RequestDigest != canonical.RequestDigest {
		return ApprovalScope{}, false, errorf(ResultPolicyDenied, "tool %q has a recorded approval scope that does not belong to this request", toolKey(canonical))
	}
	return record.Scope, true, nil
}

func (b *Broker) standingGrant(ctx context.Context, slot *toolcall.Slot, call *authorization) (bool, error) {
	request := call.canonical
	if b.access == nil || request.AgentID == "" {
		return false, nil
	}
	lookup := func(ctx context.Context) ([]byte, error) {
		if err := b.contextError(ctx, request.Deadline); err != nil {
			return nil, err
		}
		callCtx, cancel := b.withCallDeadline(ctx, request.Deadline)
		defer cancel()
		var active bool
		var err error
		if versioned, ok := b.access.(VersionedAccessPolicy); ok {
			active, err = versioned.StandingGrantForVersion(callCtx, request.PrincipalID, request.AgentID, request.BotVersionID, request.ToolName, call.definition.Server)
		} else {
			active, err = b.access.StandingGrant(callCtx, request.PrincipalID, request.AgentID, request.ToolName, call.definition.Server)
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(active)
	}
	var raw []byte
	var err error
	if scope, ok := durable.TurnScopeFrom(ctx); ok {
		raw, err = scope.Invocation().RunAction(ctx, slot.Action("standing-grant"), lookup)
	} else {
		raw, err = lookup(ctx)
	}
	if err != nil {
		if fault.HasCode(err, ResultDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return false, errorf(ResultDeadlineExceeded, "tool request deadline exceeded")
		}
		return false, errorf(ResultPolicyDenied, "tool %q standing grant lookup failed closed", request.ToolName)
	}
	var active bool
	if err := json.Unmarshal(raw, &active); err != nil {
		return false, errorf(ResultPolicyDenied, "tool %q standing grant lookup failed closed", request.ToolName)
	}
	return active, nil
}

func (b *Broker) now() time.Time {
	if b != nil && b.clock != nil {
		return b.clock.Now()
	}
	return time.Now()
}

func effectiveApprovalTTL(definition *tools.Definition, dyn *DynamicPolicyDecision) time.Duration {
	if dyn != nil && dyn.ApprovalTTL > 0 {
		return dyn.ApprovalTTL
	}
	if definition != nil && definition.ApprovalTTL > 0 {
		return definition.ApprovalTTL
	}
	return 0
}

func (b *Broker) absoluteApprovalExpiry(deadline time.Time) time.Time {
	return b.absoluteApprovalExpiryWithTTL(deadline, 0)
}

func (b *Broker) absoluteApprovalExpiryWithTTL(deadline time.Time, ttl time.Duration) time.Time {
	if ttl > 0 {
		ttlExpiry := b.now().Add(ttl)
		if !deadline.IsZero() && deadline.Before(ttlExpiry) {
			return deadline
		}
		return ttlExpiry
	}
	if !deadline.IsZero() {
		return deadline
	}
	return b.now().Add(defaultApprovalTTL)
}

func (b *Broker) approvalText(definition *tools.Definition, arguments json.RawMessage) (string, error) {
	return b.renderedText(arguments, definition.Name, definition.ApprovalText)
}

func (b *Broker) cardText(definition *tools.Definition, arguments json.RawMessage, previewLines []string) (string, error) {
	if len(previewLines) == 0 {
		return b.approvalText(definition, arguments)
	}
	return b.renderedText(arguments, definition.Name, func(arguments json.RawMessage, redact func(string) string) (string, error) {
		return definition.PreviewApprovalText(arguments, previewLines, redact)
	})
}

func (b *Broker) exactCardText(definition *tools.Definition, request *ToolRequest, previewLines []string) (string, error) {
	effectiveLimit := max(tools.ApprovalDisplayLimit, b.fullViewLimit(request))
	return b.renderedText(request.Arguments, definition.Name, func(arguments json.RawMessage, redact func(string) string) (string, error) {
		if len(previewLines) > 0 {
			return definition.PreviewApprovalTextWithLimit(arguments, previewLines, redact, effectiveLimit)
		}
		return definition.ExactApprovalTextWithLimit(arguments, redact, effectiveLimit)
	})
}

func (b *Broker) renderedText(arguments json.RawMessage, toolName string, render func(json.RawMessage, func(string) string) (string, error)) (string, error) {
	secrets := b.secretValues()
	display, err := render(arguments, func(text string) string {
		return string(redact([]byte(text), secrets))
	})
	if err != nil {
		code, _ := fault.CodeOf[tools.ErrorCode](err)
		if code == tools.ErrorCodeDisplayTooLarge {
			return "", errorf(ResultApprovalDisplayTooLarge, "tool %q arguments do not fit the approval display", toolName)
		}
		if code == tools.ErrorCodeDisplayRedacted {
			return "", errorf(ResultPolicyDenied, "tool %q arguments hold a configured secret, so the approval card cannot show them", toolName)
		}
		return "", errorf(ResultPolicyDenied, "tool %q approval display failed closed", toolName)
	}
	return display, nil
}

func (b *Broker) rejectConfiguredSecretArguments(definition *tools.Definition, arguments json.RawMessage) error {
	if !definition.ExactDisplay || !definition.Effectful || len(arguments) == 0 {
		return nil
	}
	secrets := b.secretValues()
	if len(secrets) == 0 {
		return nil
	}
	forms := secretForms(secrets)
	if containsForm(arguments, forms) || !bytes.Equal(redactStrings(arguments, forms), arguments) {
		return errorf(ResultPolicyDenied, "tool %q arguments hold a configured secret", definition.Name)
	}
	return nil
}

func (b *Broker) ExactCallText(toolName string, args json.RawMessage) (string, error) {
	b.mu.RLock()
	definition, ok := b.definitions[toolName+"@"+tools.Version]
	b.mu.RUnlock()
	if !ok {
		return "", errorf(ResultPolicyDenied, "unknown tool %q version %q", toolName, tools.Version)
	}
	arguments, err := b.checkedArguments(definition, args)
	if err != nil {
		return "", err
	}
	return b.renderedText(arguments, definition.Name, definition.ExactApprovalText)
}

func (b *Broker) fullViewLimit(request *ToolRequest) int {
	if request == nil {
		return 0
	}
	var limit int
	if b.durableApprovals != nil {
		limit = b.durableApprovals.FullViewLimit(request.SessionID, request.Origin, request.ReplyContext, request.Delegation)
	}
	if limit <= tools.ApprovalDisplayLimit && b.approvalFullViewLimit != nil {
		limit = b.approvalFullViewLimit(request.SessionID)
	}
	if limit <= tools.ApprovalDisplayLimit {
		return 0
	}
	return min(limit, tools.ApprovalFullViewLimit)
}

func canonicalArgumentsDigest(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return "", errors.New("trailing json data")
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func (b *Broker) buildApprovalPrompt(call *authorization) (*ApprovalPrompt, error) {
	request, decision := call.canonical, call.decision
	argsDigest, err := canonicalArgumentsDigest(request.Arguments)
	if err != nil {
		return nil, errorf(ResultPolicyDenied, "tool %q approval digest failed closed", request.ToolName)
	}
	secrets := b.secretValues()
	pluginID := ""
	if call.definition.Plugin != nil {
		pluginID = call.definition.Plugin.ID
	}
	networkAllowed := decision.Constraints.AllowNetwork || call.definition.ReachesNetwork
	standingTTL := b.standingGrantTTL
	askCard := ask.Format(&ask.Input{
		ToolName:          request.ToolName,
		Server:            call.definition.Server,
		PluginID:          pluginID,
		Operation:         call.definition.Operation,
		Arguments:         request.Arguments,
		PreCallText:       request.PreCallText,
		SessionID:         request.SessionID,
		AgentID:           request.AgentID,
		PrincipalID:       request.PrincipalID,
		PrincipalClass:    requestClass(request),
		Tainted:           request.Tainted,
		Network:           networkAllowed,
		Delegation:        request.Delegation,
		ExecutionTarget:   request.ExecutionTarget,
		TargetDeviceName:  call.targetDeviceName,
		Containment:       call.containment,
		ContainmentReason: call.containmentReason,
		StandingAllowed:   call.standingAllowed && requestClass(request) == principal.ClassTrusted && !request.Tainted && call.scopedGrantKey == "",
		StandingTTL:       standingTTL,
		Secrets:           secrets,
		Redact: func(text string) string {
			return string(redact([]byte(text), secrets))
		},
	})
	var display, fullArgs string
	var fullView bool
	if !call.definition.ExactDisplay && !call.exactDisplay {
		display, err = b.cardText(call.definition, request.Arguments, call.previewLines)
		if err != nil {
			return nil, err
		}
		if askCard.DetailTruncated {
			limit := b.fullViewLimit(request)
			if limit <= 0 {
				limit = tools.ApprovalFullViewLimit
			}
			exactText, exactErr := b.renderedText(request.Arguments, call.definition.Name, func(arguments json.RawMessage, redactFn func(string) string) (string, error) {
				if len(call.previewLines) > 0 {
					return call.definition.PreviewApprovalTextWithLimit(arguments, call.previewLines, redactFn, limit)
				}
				return call.definition.ExactApprovalTextWithLimit(arguments, redactFn, limit)
			})
			if exactErr != nil {
				return nil, exactErr
			}
			fullArgs = exactText
			fullView = true
		}
	} else {
		exactText, err := b.exactCardText(call.definition, request, call.previewLines)
		if err != nil {
			return nil, err
		}
		if len(exactText) <= tools.ApprovalDisplayLimit && !askCard.DetailTruncated {
			display = exactText
		} else {
			if len(exactText) <= tools.ApprovalDisplayLimit {
				display = exactText
			} else {
				summary, err := b.renderedText(request.Arguments, call.definition.Name, func(arguments json.RawMessage, redact func(string) string) (string, error) {
					return call.definition.SummaryApprovalText(arguments, call.previewLines, redact, tools.ApprovalDisplayLimit)
				})
				if err != nil {
					return nil, err
				}
				display = summary
			}
			fullArgs = exactText
			fullView = true
		}
	}
	return &ApprovalPrompt{
		ToolName:            request.ToolName,
		ToolVersion:         request.ToolVersion,
		SessionID:           request.SessionID,
		TurnID:              request.TurnID,
		PrincipalID:         request.PrincipalID,
		ReplyContext:        slices.Clone(request.ReplyContext),
		Arguments:           display,
		ArgumentsDigest:     argsDigest,
		PreviewDigest:       request.PreviewDigest,
		FullArguments:       fullArgs,
		FullViewRequired:    fullView,
		Network:             networkAllowed,
		Timeout:             decision.Constraints.Timeout,
		MaxOutputBytes:      decision.Constraints.MaxOutputBytes,
		PolicyVersion:       decision.PolicyVersion,
		ReasonCode:          decision.ReasonCode,
		RiskClass:           string(call.definition.Risk),
		ActionCategory:      string(call.definition.ActionCategory),
		FreshApproval:       call.definition.FreshApproval || call.freshApproval,
		TaintSource:         taintSourceOf(request),
		ExpiresAt:           call.expiry,
		PurchasePayloadJSON: call.purchasePayloadJSON,

		StandingGrantAllowed: call.standingAllowed,
		ScopedGrantKey:       call.scopedGrantKey,
		ScopedGrantLabel:     call.scopedGrantLabel,
		Delegation:           request.Delegation.Clone(),
		ReviewerAssessment:   call.reviewerAssessment,
		Ask:                  &askCard,
	}, nil
}

func (b *Broker) checkedArguments(definition *tools.Definition, raw json.RawMessage) (json.RawMessage, error) {
	arguments, err := definition.Validate(raw)
	if err != nil {
		return nil, b.argumentError(err)
	}
	b.mu.RLock()
	check := b.argumentChecks[definition.Key()]
	b.mu.RUnlock()
	if check != nil {
		if err := check(arguments); err != nil {
			return nil, b.argumentError(err)
		}
	}
	return arguments, nil
}

func (b *Broker) argumentError(err error) error {
	secrets := b.secretValues()
	var coded *fault.Error[ResultClass]
	if errors.As(err, &coded) && coded != nil && coded.Code.stable() {
		return &fault.Error[ResultClass]{Code: coded.Code, Detail: string(redact([]byte(codedDetail(coded)), secrets))}
	}
	return &fault.Error[ResultClass]{Code: ResultInvalidArgument, Detail: string(redact([]byte(err.Error()), secrets))}
}

func codedDetail(coded *fault.Error[ResultClass]) string {
	detail := coded.Detail
	if cause := coded.Unwrap(); cause != nil {
		if detail != "" {
			detail += ": " + cause.Error()
		} else {
			detail = cause.Error()
		}
	}
	return detail
}

func (b *Broker) canonicalRequest(request *ToolRequest) (ToolRequest, error) {
	canonical, err := b.validatedRequest(request)
	if err != nil {
		return ToolRequest{}, err
	}
	if err := b.digestRequest(&canonical); err != nil {
		return ToolRequest{}, err
	}
	return canonical, nil
}

func (b *Broker) validatedRequest(request *ToolRequest) (ToolRequest, error) {
	if request == nil {
		return ToolRequest{}, errorf(ResultInvalidArgument, "request must not be nil")
	}
	b.mu.RLock()
	definition, ok := b.definitions[request.ToolName+"@"+request.ToolVersion]
	b.mu.RUnlock()
	if !ok {
		return ToolRequest{}, errorf(ResultPolicyDenied, "unknown tool %q version %q", request.ToolName, request.ToolVersion)
	}
	arguments, err := b.checkedArguments(definition, request.Arguments)
	if err != nil {
		return ToolRequest{}, err
	}
	validated := *request
	validated.Arguments = arguments
	validated.Capabilities = slices.Clone(request.Capabilities)
	slices.Sort(validated.Capabilities)
	validated.Approval = request.Approval
	validated.ExecutionTarget = request.ExecutionTarget.Clone()
	validated.TargetBindingDigest = ""
	validated.RemoteTargetDigest = ""
	validated.PreviewDigest = ""
	return validated, nil
}

func (b *Broker) digestRequest(request *ToolRequest) error {
	if request == nil {
		return errorf(ResultInvalidArgument, "request must not be nil")
	}
	digest, err := requestDigest(request, b.PolicyVersion())
	if err != nil {
		return errorf(ResultInvalidArgument, "canonicalize request: %v", err)
	}
	request.RequestDigest = digest
	return nil
}

func toApprovalRequest(request *ToolRequest, policyVersion string) *approval.ToolRequest {
	digest := request.RequestDigest
	if digest == "" {
		digest, _ = requestDigest(request, policyVersion)
	}
	return &approval.ToolRequest{
		RequestID:      request.RequestID,
		TurnID:         request.TurnID,
		SessionID:      request.SessionID,
		PrincipalID:    request.PrincipalID,
		ToolName:       request.ToolName,
		ToolVersion:    request.ToolVersion,
		Arguments:      request.Arguments,
		RequestDigest:  digest,
		Capabilities:   slices.Clone(request.Capabilities),
		Trust:          request.Trust,
		Deadline:       request.Deadline,
		IdempotencyKey: request.IdempotencyKey,
	}
}

func requestDigest(request *ToolRequest, policyVersion string) (string, error) {
	payload := struct {
		RequestID           string          `json:"request_id"`
		TurnID              string          `json:"turn_id"`
		SessionID           string          `json:"session_id"`
		PrincipalID         string          `json:"principal_id"`
		ToolName            string          `json:"tool_name"`
		ToolVersion         string          `json:"tool_version"`
		Arguments           json.RawMessage `json:"arguments"`
		Capabilities        []string        `json:"capabilities"`
		Trust               string          `json:"trust"`
		IdempotencyKey      string          `json:"idempotency_key"`
		PolicyVersion       string          `json:"policy_version"`
		PreviewDigest       string          `json:"preview_digest,omitempty"`
		TargetBindingDigest string          `json:"target_binding_digest,omitempty"`
		RemoteTargetDigest  string          `json:"remote_target_digest,omitempty"`
	}{
		RequestID: request.RequestID, TurnID: request.TurnID, SessionID: request.SessionID,
		PrincipalID: request.PrincipalID, ToolName: request.ToolName, ToolVersion: request.ToolVersion,
		Arguments: request.Arguments, Capabilities: slices.Clone(request.Capabilities), Trust: string(request.Trust),
		IdempotencyKey: request.IdempotencyKey, PolicyVersion: policyVersion, PreviewDigest: request.PreviewDigest,
		TargetBindingDigest: request.TargetBindingDigest, RemoteTargetDigest: request.RemoteTargetDigest,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func toolKey(request *ToolRequest) string {
	return request.ToolName + "@" + request.ToolVersion
}

func (b *Broker) classifyExecutionError(ctx context.Context, canonical *ToolRequest, err error) *fault.Error[ResultClass] {
	secrets := b.secretValues()
	classified := func(class ResultClass, detail string) *fault.Error[ResultClass] {
		return &fault.Error[ResultClass]{Code: class, Detail: string(redact([]byte(detail), secrets))}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return classified(ResultDeadlineExceeded, fmt.Sprintf("tool request ended: %v", err))
	}
	var coded *fault.Error[ResultClass]
	if errors.As(err, &coded) && coded != nil && coded.Code.stable() {
		return classified(coded.Code, codedDetail(coded))
	}
	if code, ok := fault.CodeOf[sandbox.ErrorCode](err); ok {
		switch code {
		case sandbox.ErrorCodeSandboxUnavailable:
			return classified(ResultCapabilityUnavailable, err.Error())
		case sandbox.ErrorCodeSandboxPathDenied, sandbox.ErrorCodeSandboxViolation, sandbox.ErrorCodeSandboxSyscallDenied:
			return classified(ResultPolicyDenied, err.Error())
		default:
			return classified(ResultExecutionFailed, err.Error())
		}
	}
	if fault.HasCode(err, egress.ErrorCodeEgressDenied) {
		return classified(ResultPolicyDenied, err.Error())
	}
	var ended *fault.Error[ResultClass]
	if errors.As(b.contextError(ctx, canonical.Deadline), &ended) {
		return classified(ended.Code, ended.Detail)
	}
	return classified(ResultExecutionFailed, fmt.Sprintf("tool %q failed: %s", toolKey(canonical), err.Error()))
}

func (b *Broker) contextError(ctx context.Context, deadline time.Time) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return errorf(ResultDeadlineExceeded, "tool request ended: %v", err)
		}
	}
	if !deadline.IsZero() && !b.now().Before(deadline) {
		return errorf(ResultDeadlineExceeded, "tool request deadline exceeded")
	}
	return nil
}

func mapApprovalError(err error) error {
	if err == nil {
		return nil
	}
	if code, ok := fault.CodeOf[approval.ErrorCode](err); ok {
		switch code {
		case approval.ErrorCodeInvalidArgument:
			return errorf(ResultInvalidArgument, "%v", err)
		case approval.ErrorCodeCapabilityUnavailable:
			return errorf(ResultCapabilityUnavailable, "%v", err)
		case approval.ErrorCodeApprovalRequired:
			return errorf(ResultApprovalRequired, "%v", err)
		case approval.ErrorCodePolicyDenied, approval.ErrorCodeApprovalInvalid:
			return errorf(ResultPolicyDenied, "%v", err)
		}
	}
	return err
}

func cloneAdapters(adapters map[string]Adapter) map[string]Adapter {
	if len(adapters) == 0 {
		return map[string]Adapter{}
	}
	return mapsClone(adapters)
}

func mapsClone(adapters map[string]Adapter) map[string]Adapter {
	cloned := make(map[string]Adapter, len(adapters))
	for key, adapter := range adapters {
		cloned[key] = adapter
	}
	return cloned
}

func isPurchaseUnattendedOrigin(req *ToolRequest) bool {
	if req == nil {
		return true
	}
	if req.Unattended {
		return true
	}
	switch req.Origin {
	case turn.OriginSchedule, turn.OriginWorkflow, turn.OriginProactive, turn.OriginChild:
		return true
	default:
		return false
	}
}
