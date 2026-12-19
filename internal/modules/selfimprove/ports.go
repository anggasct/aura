package selfimprove

import (
	"context"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/usage"
)

type LimitationRecord struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	Status          string    `json:"status"`
	Summary         string    `json:"summary"`
	Detail          string    `json:"detail"`
	OperationID     string    `json:"operation_id"`
	ToolName        string    `json:"tool_name"`
	PersonaID       string    `json:"persona_id"`
	OccurrenceCount int       `json:"occurrence_count"`
	EvalCaseID      string    `json:"eval_case_id"`
	LastSeenAt      time.Time `json:"last_seen_at"`
}

type LimitationPort interface {
	ListOpenRanked(ctx context.Context, limit int) ([]LimitationRecord, error)
	Get(ctx context.Context, id string) (LimitationRecord, bool, error)
	LinkEvalCase(ctx context.Context, limitationID, evalCaseID string) error
}

type CandidateEvalRequest struct {
	ProposalID        string
	Zone              string
	TargetCaseIDs     []string
	TargetFixtureIDs  []string
	CandidateSkill    *SkillArtifact
	CandidateRoutine  *RoutineArtifact
	CandidateOverlay  *InstructionOverlayArtifact
	CandidateRegistry *agent.Registry
}

type CandidateEvalResult struct {
	BaselineRunID      string
	CandidateRunID     string
	CandidateStatus    string
	Compare            EvalCompareSummary
	CostMicros         int64
	HasActiveEvalCases bool
}

type ProposeEvalCaseInput struct {
	LimitationID string `json:"limitation_id,omitempty"`
	Title        string `json:"title"`
	PersonaID    string `json:"persona_id,omitempty"`
	Prompt       string `json:"prompt"`
	Expectation  string `json:"expectation"`
}

type EvalPort interface {
	HasActiveTargetCase(ctx context.Context, limitationID string) (bool, []string, error)
	RunBaselineAndCandidate(ctx context.Context, req *CandidateEvalRequest) (CandidateEvalResult, error)
	ProposeCase(ctx context.Context, in *ProposeEvalCaseInput) (string, error)
}

type BenchmarkGateResult struct {
	BaselineRunID  string
	CandidateRunID string
	Verdict        string
	CostMicros     int64
	Summary        BenchmarkCompareSummary
}

type BenchmarkGatePort interface {
	HasActiveFixtures(ctx context.Context, limitationID string) (bool, []string, error)
	RunABGate(ctx context.Context, req *CandidateEvalRequest) (BenchmarkGateResult, error)
}

type PersonaEvalGateResult struct {
	Evaluated           bool
	Passed              bool
	EvalDigest          string
	PolicyCasesTotal    int
	PolicyCasesFailed   int
	BehaviorEvaluated   bool
	BehaviorPassed      bool
	BehaviorCasesTotal  int
	BehaviorCasesFailed int
	BehaviorScore       *float64
	FailedCases         []string
}

type PersonaEvalPort interface {
	EvaluateCandidate(ctx context.Context, proposalID string, candidateRegistry *agent.Registry, agentID string) (PersonaEvalGateResult, error)
	RecordCandidatePass(ctx context.Context, agentID string, res *PersonaEvalGateResult) error
}

type SkillStats struct {
	ID              string
	Name            string
	Digest          string
	ActivationCount int64
	LastActivatedAt time.Time
	CreatedAt       time.Time
}

type SkillPort interface {
	ListActiveStats(ctx context.Context) ([]SkillStats, error)
	FindActiveByName(ctx context.Context, name string) (SkillStats, bool, error)
	StageRevision(ctx context.Context, art *SkillArtifact) (skillID, digest string, err error)
	AcceptAndSupersede(ctx context.Context, skillID, expectedDigest string, grants []string) (supersededID string, err error)
	RestoreSkill(ctx context.Context, disableID, restoreID, expectedRestoreDigest, reason string) error
	RetireSkill(ctx context.Context, skillID, reason string) error
}

type RoutineStats struct {
	ID         string
	Name       string
	Version    int
	SpecDigest string
	RunCount   int64
	LastRunAt  time.Time
	CreatedAt  time.Time
}

type WorkflowPort interface {
	ListActiveRoutines(ctx context.Context) ([]RoutineStats, error)
	FindActiveRoutine(ctx context.Context, routineID string) (RoutineStats, bool, error)
	ValidateCandidateRoutine(ctx context.Context, name, specJSON string) (routineID string, hasSideEffects bool, err error)
	SaveSelfImprovedRoutine(ctx context.Context, name, specJSON, proposalID string) (routineID string, version int, err error)
	RetireRoutine(ctx context.Context, routineID string, version int, reason string) error
	RestoreRoutine(ctx context.Context, routineID string, version int) error
	HasActiveRunsPinnedToPersona(ctx context.Context, agentID, soulSHA256 string) (bool, error)
}

type SchedulePort interface {
	HasActiveScheduleForWorkflow(ctx context.Context, workflowID string) (bool, error)
}

type PersonaPort interface {
	Lookup(agentID string) (agent.Definition, bool)
	BaseInstructions(agentID string) (string, bool)
	ApplyInstructionOverlay(agentID string, overlay agent.InstructionOverlay) (agent.Definition, error)
	ClearInstructionOverlay(agentID string) (agent.Definition, error)
	CloneWithInstructionOverlay(agentID string, overlay agent.InstructionOverlay) (*agent.Registry, agent.Definition, error)
}

type ConfigValidatorPort interface {
	ValidatePatchedYAML(ctx context.Context, patchYAML []byte) error
}

type ModelCallRequest struct {
	ProposalID string
	Route      string
	System     string
	Prompt     string
	MaxTokens  int32
}

type ModelCallResult struct {
	Text       string
	ModelName  string
	CostMicros int64
}

type ModelPort interface {
	InvokeZeroTool(ctx context.Context, req *ModelCallRequest) (ModelCallResult, error)
}

type ApprovalPort interface {
	OpenCard(ctx context.Context, card *durable.ApprovalCard) error
	CloseCard(ctx context.Context, tokenID, state string, resolvedAt time.Time) error
}

type BudgetPort interface {
	PoolStatus(ctx context.Context, pool string) (*usage.Status, error)
	SetPoolCap(ctx context.Context, pool string, dailyMicros, monthlyMicros int64) error
	SetScopeCap(ctx context.Context, scopeKey string, capMicros int64) error
}

type NotifierPort interface {
	NotifyOwner(ctx context.Context, alias, title, body string) error
}

type SecretPort interface {
	RedactSensitive(text string) string
	MatchSensitive(text string) bool
}

type SessionTaintReader interface {
	SessionTainted(ctx context.Context, sessionID string) (bool, error)
}
