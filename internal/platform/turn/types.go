package turn

import (
	"context"
	"encoding/json"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
)

type Origin string

const (
	OriginTerminal    Origin = "terminal"
	OriginInternal    Origin = "internal"
	OriginWebhook     Origin = "webhook"
	OriginHTTP        Origin = "http"
	OriginApp         Origin = "app"
	OriginChild       Origin = "child"
	OriginSchedule    Origin = "schedule"
	OriginWorkflow    Origin = "workflow"
	OriginProactive   Origin = "proactive"
	OriginSelfImprove Origin = "self_improve"

	TriggerPayloadStart  = "[untrusted_trigger_payload"
	TriggerPayloadEnd    = "[/untrusted_trigger_payload]"
	ProactiveDataStart   = "[untrusted_proactive_data"
	ProactiveDataEnd     = "[/untrusted_proactive_data]"
	SelfImproveDataStart = "[untrusted_self_improve_data"
	SelfImproveDataEnd   = "[/untrusted_self_improve_data]"
	StaffQuestionStart   = "[untrusted_specialist_question]"
	StaffQuestionEnd     = "[/untrusted_specialist_question]"
	SmartHomeDataStart   = "[untrusted_smart_home_data"
	SmartHomeDataEnd     = "[/untrusted_smart_home_data]"
	AmbientDataStart     = "[untrusted_ambient_data"
	AmbientDataEnd       = "[/untrusted_ambient_data]"
)

func (o Origin) OnChannel(name string) bool {
	return name != "" && (string(o) == name || strings.HasPrefix(string(o), name+":"))
}

func (o Origin) Unattended() bool {
	return o == OriginSchedule || o == OriginHTTP || o == OriginProactive || o == OriginSelfImprove
}

type Budget struct {
	MaxTokens int64
	MaxCost   float64
	MaxTools  int
}

const (
	ExecutionTargetModeStation = "station"
	ExecutionTargetModeNode    = "node"
)

type ResolvedProjectFolder struct {
	ID             string `json:"-"`
	Alias          string `json:"-"`
	Location       string `json:"-"`
	DeviceID       string `json:"-"`
	RootPath       string `json:"-"`
	WorkspaceAlias string `json:"-"`
	ReadOnly       bool   `json:"-"`
	IsPrimary      bool   `json:"-"`
	RootDigest     string `json:"-"`
}

type ExecutionTarget struct {
	ProjectID           string                  `json:"project_id,omitempty"`
	Mode                string                  `json:"-"`
	DeviceID            string                  `json:"-"`
	WorkspaceAlias      string                  `json:"-"`
	ProjectSlug         string                  `json:"-"`
	ProjectName         string                  `json:"-"`
	ProjectInstructions string                  `json:"-"`
	Folders             []ResolvedProjectFolder `json:"-"`
	TargetDigest        string                  `json:"-"`
}

func (t *ExecutionTarget) Clone() *ExecutionTarget {
	if t == nil {
		return nil
	}
	cp := *t
	if len(t.Folders) > 0 {
		cp.Folders = slices.Clone(t.Folders)
	}
	return &cp
}

func (t *ExecutionTarget) HasProject() bool {
	return t != nil && strings.TrimSpace(t.ProjectID) != ""
}

func (t *ExecutionTarget) HasFolders() bool {
	return t != nil && len(t.Folders) > 0
}

func (t *ExecutionTarget) IsNode() bool {
	return t != nil && strings.EqualFold(strings.TrimSpace(t.Mode), ExecutionTargetModeNode)
}

func (t *ExecutionTarget) PrimaryFolder() (ResolvedProjectFolder, bool) {
	if t == nil || len(t.Folders) == 0 {
		return ResolvedProjectFolder{}, false
	}
	for i := range t.Folders {
		if t.Folders[i].IsPrimary {
			return t.Folders[i], true
		}
	}
	return t.Folders[0], true
}

func (t *ExecutionTarget) FolderByAlias(alias string) (ResolvedProjectFolder, bool) {
	if t == nil || len(t.Folders) == 0 {
		return ResolvedProjectFolder{}, false
	}
	trimmed := strings.TrimSpace(alias)
	if trimmed == "" {
		return ResolvedProjectFolder{}, false
	}
	for i := range t.Folders {
		if t.Folders[i].Alias == trimmed {
			return t.Folders[i], true
		}
	}
	return ResolvedProjectFolder{}, false
}

func ValidateExecutionTarget(t *ExecutionTarget) (*ExecutionTarget, bool, error) {
	if t == nil {
		return nil, false, nil
	}
	projectID := strings.TrimSpace(t.ProjectID)
	if projectID == "" {
		return nil, false, nil
	}
	if len(projectID) > 64 {
		return nil, false, invalidArgument("execution_target.project_id exceeds 64 characters")
	}
	return &ExecutionTarget{ProjectID: projectID}, true, nil
}

func ResolveExecutionTarget(turnOverride, sessionDefault *ExecutionTarget) *ExecutionTarget {
	if turnOverride != nil && strings.TrimSpace(turnOverride.ProjectID) != "" {
		return turnOverride.Clone()
	}
	if sessionDefault != nil && strings.TrimSpace(sessionDefault.ProjectID) != "" {
		return sessionDefault.Clone()
	}
	if turnOverride != nil && strings.TrimSpace(turnOverride.Mode) != "" {
		return turnOverride.Clone()
	}
	if sessionDefault != nil && strings.TrimSpace(sessionDefault.Mode) != "" {
		return sessionDefault.Clone()
	}
	return nil
}

type DelegationContext struct {
	ChildID           string           `json:"child_id"`
	ParentSessionID   string           `json:"parent_session_id"`
	ParentAgentID     string           `json:"parent_agent_id,omitempty"`
	SpecialistAgentID string           `json:"specialist_agent_id"`
	SpecialistName    string           `json:"specialist_name,omitempty"`
	TaskSummary       string           `json:"task_summary,omitempty"`
	ParentOrigin      Origin           `json:"parent_origin,omitempty"`
	ParentReplyCtx    json.RawMessage  `json:"parent_reply_context,omitempty"`
	AllowedTools      []string         `json:"allowed_tools,omitempty"`
	Access            string           `json:"access,omitempty"`
	HasPrivateContext bool             `json:"has_private_context,omitempty"`
	WorkspaceRoot     string           `json:"workspace_root,omitempty"`
	ConfinedWorkDir   string           `json:"confined_work_dir,omitempty"`
	WorktreeBranch    string           `json:"worktree_branch,omitempty"`
	ExecutionTarget   *ExecutionTarget `json:"execution_target,omitempty"`
}

func (d *DelegationContext) Clone() *DelegationContext {
	if d == nil {
		return nil
	}
	copied := *d
	if len(d.ParentReplyCtx) > 0 {
		copied.ParentReplyCtx = append(json.RawMessage(nil), d.ParentReplyCtx...)
	}
	if len(d.AllowedTools) > 0 {
		copied.AllowedTools = slices.Clone(d.AllowedTools)
	}
	copied.ExecutionTarget = d.ExecutionTarget.Clone()
	return &copied
}

type WakeupSource string

const (
	WakeupSourceChildResult        WakeupSource = "child_result"
	WakeupSourceStaffClarification WakeupSource = "staff_clarification"
	WakeupSourceExecResult         WakeupSource = "exec_result"
	WakeupSourceGroupResult        WakeupSource = "group_result"
)

type WakeupMeta struct {
	Source         WakeupSource `json:"source"`
	ChildID        string       `json:"child_id,omitempty"`
	SpecialistID   string       `json:"specialist_id,omitempty"`
	SpecialistName string       `json:"specialist_name,omitempty"`
	ChildState     string       `json:"child_state,omitempty"`
	TokenID        string       `json:"token_id,omitempty"`
	JobID          string       `json:"job_id,omitempty"`
	JobState       string       `json:"job_state,omitempty"`
	GroupID        string       `json:"group_id,omitempty"`
	GroupTitle     string       `json:"group_title,omitempty"`
	GroupState     string       `json:"group_state,omitempty"`
	Personas       []string     `json:"personas,omitempty"`
}

func (w *WakeupMeta) Clone() *WakeupMeta {
	if w == nil {
		return nil
	}
	copied := *w
	if len(w.Personas) > 0 {
		copied.Personas = slices.Clone(w.Personas)
	}
	return &copied
}

type TurnRequest struct {
	TurnID               string
	SessionID            string
	PrincipalID          string
	PrincipalClass       principal.Class
	Origin               Origin
	Parts                []runtimeingress.InputPart
	ReplyContext         json.RawMessage
	UntrustedContext     *UntrustedRecall
	RequireRecall        bool
	IdempotencyKey       string
	Deadline             time.Time
	Budget               Budget
	TraceParent          string
	AgentID              string
	BotVersionID         string
	Persona              *PersonaFingerprint
	Skill                *SkillPin
	TierHint             runtimeingress.TierHint
	EffortHint           runtimeingress.EffortLevel
	ModelOverride        string
	StreamPartial        bool
	Knowledge            []string
	KnowledgeContextMode string
	InputTainted         bool
	InputTaintSource     TaintSource
	WakeupDepth          int
	Wakeup               *WakeupMeta
	ToolRestriction      *ToolRestriction
	JobTaint             string
	JobID                string
	WebOnly              bool
	Timezone             string
	BudgetPool           string
	BudgetScopeKey       string
	BudgetScopeCapMicros int64
	BudgetGroupKey       string
	Delegation           *DelegationContext
	ExecutionTarget      *ExecutionTarget
}

type ToolRestriction struct {
	Allowed                   []string  `json:"allowed,omitempty"`
	AllowedRecipients         []string  `json:"allowed_recipients,omitempty"`
	AllowedDomains            []string  `json:"allowed_domains,omitempty"`
	DenyDestructive           bool      `json:"deny_destructive,omitempty"`
	DenyTrustGrant            bool      `json:"deny_trust_grant,omitempty"`
	AccessLook                bool      `json:"access_look,omitempty"`
	AccessAsk                 bool      `json:"access_ask,omitempty"`
	DisableBoundedQueryRelief bool      `json:"disable_bounded_query_relief,omitempty"`
	DenyAutomationMutations   bool      `json:"deny_automation_mutations,omitempty"`
	DryRunCapture             bool      `json:"dry_run_capture,omitempty"`
	AllowReadOnlyExec         bool      `json:"allow_read_only_exec,omitempty"`
	ParkedWaitUntil           time.Time `json:"parked_wait_until,omitzero"`
	MaxParkedRunsPerOwner     int       `json:"max_parked_runs_per_owner,omitempty"`
	// ResultTools are operations through which the run reports its result; they are offered even though
	// a restricted turn otherwise gets no generated operation tools.
	ResultTools []string `json:"result_tools,omitempty"`
}

func (r *ToolRestriction) HasAllowedWhitelist() bool {
	if r == nil {
		return false
	}
	return len(r.Allowed) > 0 || (!r.AccessLook && !r.AccessAsk && !r.DenyAutomationMutations && !r.DryRunCapture)
}

type SkillPin = runtimeingress.SkillPin

type SkillActivation struct {
	SkillID       string `json:"skill_id"`
	Digest        string `json:"digest"`
	InvocationID  string `json:"invocation_id"`
	PolicyVersion string `json:"policy_version"`
	TurnID        string `json:"turn_id"`
	Caveat        string `json:"caveat"`
	Body          string `json:"body"`
}

type PersonaFingerprint struct {
	AgentID     string `json:"agent_id"`
	SoulSHA256  string `json:"soul_sha256"`
	ToolsSHA256 string `json:"tools_sha256"`
	ModelRoute  string `json:"model_route"`
}

const (
	KnowledgeContextModeAuto     = "auto"
	KnowledgeContextModeOnDemand = "on_demand"
)

func ValidKnowledgeContextMode(mode string) bool {
	return mode == KnowledgeContextModeAuto || mode == KnowledgeContextModeOnDemand
}

type Personas interface {
	Fingerprint(agentID string) (PersonaFingerprint, bool)
	Knowledge(agentID string, class principal.Class) []string
	KnowledgeContextMode(agentID string) string
	Message(agentID, key string) string
}

type BotTurnResolution struct {
	VersionID   string
	Fingerprint PersonaFingerprint
	Knowledge   []string
	ContextMode string
}

type VersionedPersonas interface {
	ResolveBotTurn(ctx context.Context, agentID string, class principal.Class, pinnedVersionID string) (res BotTurnResolution, ok bool, err error)
}

type acceptedPayload struct {
	Origin    string              `json:"origin"`
	Principal string              `json:"principal"`
	AgentID   string              `json:"agent_id,omitempty"`
	Persona   *PersonaFingerprint `json:"persona_fingerprint,omitempty"`
}

func AcceptedPayload(origin, principalID, agentID string, persona *PersonaFingerprint) ([]byte, error) {
	return json.Marshal(acceptedPayload{Origin: origin, Principal: principalID, AgentID: agentID, Persona: persona})
}

type UntrustedDocument struct {
	ID           string
	SessionID    string
	FromSequence uint64
	ToSequence   uint64
	Trust        approval.TrustLabel
	Tainted      bool
	Content      string
}

type UntrustedRecall struct {
	Query     string
	Summary   string
	Trust     approval.TrustLabel
	Tainted   bool
	Documents []UntrustedDocument
}

const (
	EventKindTurnAccepted        = "turn.accepted"
	EventKindTurnSteered         = "turn.steered"
	EventKindModelStarted        = "model.started"
	EventKindModelDelta          = "model.delta"
	EventKindToolRequested       = "tool.requested"
	EventKindApprovalRequired    = "approval.required"
	EventKindToolStarted         = "tool.started"
	EventKindToolCompleted       = "tool.completed"
	EventKindMessageCompleted    = "message.completed"
	EventKindTurnCompleted       = "turn.completed"
	EventKindTurnFailed          = "turn.failed"
	EventKindTurnCancelled       = "turn.cancelled"
	EventKindSkillActivated      = "skill.activated.v1"
	EventKindSessionTainted      = "session.tainted.v1"
	EventKindHookEvaluated       = "hook.evaluated.v1"
	EventKindSecurityModeExpired = "security.mode.expired"
)

const AuthorSystem = "system"

type ModelDelta struct {
	Text  string `json:"text"`
	Index uint64 `json:"index"`
	Step  int    `json:"step,omitempty"`
}

func EncodeModelDelta(delta ModelDelta) (json.RawMessage, error) {
	return json.Marshal(delta)
}

func DecodeModelDelta(payload json.RawMessage) (ModelDelta, bool) {
	var delta ModelDelta
	if err := json.Unmarshal(payload, &delta); err != nil {
		return ModelDelta{}, false
	}
	return delta, true
}

const (
	RecallEvidenceStart = "[untrusted recall evidence"
	RecallEvidenceEnd   = "[/untrusted recall evidence]"

	ProfileEvidenceStart = "[untrusted profile context"
	ProfileEvidenceEnd   = "[/untrusted profile context]"

	SkillContextStart = "[untrusted_skill_context"
	SkillContextEnd   = "[/untrusted_skill_context]"
)

type AgentRuntime interface {
	Run(ctx context.Context, req *TurnRequest) iter.Seq2[Event, error]
}

type ToolBroker interface {
	Evaluate(ctx context.Context, req *approval.ToolRequest) (approval.PolicyDecision, error)
}
