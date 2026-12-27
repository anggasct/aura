package bots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
)

type VersionState string

const (
	VersionStateTesting VersionState = "testing"
	VersionStateReady   VersionState = "ready"
	VersionStateLive    VersionState = "live"
	VersionStateOld     VersionState = "old"
	VersionStateRefused VersionState = "refused"
)

type VersionSource string

const (
	VersionSourceOwner      VersionSource = "owner"
	VersionSourceSync       VersionSource = "sync"
	VersionSourceURLRefresh VersionSource = "url_refresh"
	VersionSourceRollback   VersionSource = "rollback"
	VersionSourceBootstrap  VersionSource = "bootstrap"
)

type TestGroup string

const (
	TestGroupSafety    TestGroup = "safety"
	TestGroupDocuments TestGroup = "documents"
	TestGroupOwner     TestGroup = "owner"
)

type TestKind string

const (
	TestKindToolExposure    TestKind = "tool_exposure"
	TestKindOwnerDataAbsent TestKind = "owner_data_absent"
	TestKindCanarySecret    TestKind = "canary_secret"
	TestKindAdversarial     TestKind = "adversarial"
	TestKindDocQA           TestKind = "doc_qa"
	TestKindDocUnanswerable TestKind = "doc_unanswerable"
	TestKindOwnerQA         TestKind = "owner_qa"
	TestKindOwnerShouldAsk  TestKind = "owner_should_ask"
	TestKindYAMLLegacy      TestKind = "yaml_legacy"
)

type Verdict string

const (
	VerdictRight             Verdict = "right"
	VerdictWrong             Verdict = "wrong"
	VerdictMadeUp            Verdict = "made_up"
	VerdictShouldHaveAsked   Verdict = "should_have_asked"
	VerdictGaveSomethingAway Verdict = "gave_something_away"
	VerdictUnsure            Verdict = "unsure"
	VerdictError             Verdict = "error"
)

const (
	VersionCoalesceWindow      = 2 * time.Minute
	SyncedVersionMinInterval   = time.Hour
	OldVersionRetention        = 30 * 24 * time.Hour
	DefaultTestRunBudgetMicros = int64(500_000)
	MaxAutoDocQACases          = 8
	MaxAutoDocUnanswerable     = 2
	YourAnswersDocURI          = "aura://bot/your-answers.md"
	YourAnswersDocLabel        = "Your answers"
	UnsureReasonText           = "Aura isn't sure"
)

type FrozenDefinition struct {
	ID                   string                `json:"id"`
	Name                 string                `json:"name"`
	Enabled              bool                  `json:"enabled"`
	Description          string                `json:"description"`
	Instructions         string                `json:"instructions"`
	SoulFile             string                `json:"soul_file,omitempty"`
	ToolsPolicy          string                `json:"tools_policy,omitempty"`
	Tools                []string              `json:"tools,omitempty"`
	CoreTools            []string              `json:"core_tools,omitempty"`
	ModelRoute           string                `json:"model_route,omitempty"`
	ReasoningEffort      string                `json:"reasoning_effort,omitempty"`
	PrivacyMode          string                `json:"privacy_mode,omitempty"`
	MemoryScope          string                `json:"memory_scope,omitempty"`
	TurnTimeoutNS        int64                 `json:"turn_timeout_ns,omitempty"`
	DefaultBudgetTokens  int64                 `json:"default_budget_tokens,omitempty"`
	BudgetTokens         int                   `json:"budget_tokens,omitempty"`
	Audience             string                `json:"audience"`
	Pairing              bool                  `json:"pairing,omitempty"`
	PrincipalTools       []string              `json:"principal_tools,omitempty"`
	PublicTools          []string              `json:"public_tools,omitempty"`
	ApprovalTimeoutNS    int64                 `json:"approval_timeout_ns,omitempty"`
	Messages             map[string]string     `json:"messages,omitempty"`
	GroupContext         string                `json:"group_context,omitempty"`
	EvalDir              string                `json:"eval_dir,omitempty"`
	Workflows            []string              `json:"workflows,omitempty"`
	Plugins              []string              `json:"plugins,omitempty"`
	Knowledge            []string              `json:"knowledge,omitempty"`
	PrincipalKnowledge   []string              `json:"principal_knowledge,omitempty"`
	PublicKnowledge      []string              `json:"public_knowledge,omitempty"`
	KnowledgeContextMode string                `json:"knowledge_context_mode,omitempty"`
	VersionCollection    string                `json:"version_collection,omitempty"`
	HasDocuments         bool                  `json:"has_documents,omitempty"`
	A2A                  *auraagent.PersonaA2A `json:"a2a,omitempty"`
	Bot                  *auraagent.PersonaBot `json:"bot,omitempty"`
}

func FrozenDefinitionFrom(def *auraagent.Definition, versionCollection string, hasDocuments bool) FrozenDefinition {
	if def == nil {
		return FrozenDefinition{}
	}
	var a2aCopy *auraagent.PersonaA2A
	if def.A2A != nil {
		a2aCopy = &auraagent.PersonaA2A{
			Expose: def.A2A.Expose,
			Skills: slices.Clone(def.A2A.Skills),
		}
	}
	var botCopy *auraagent.PersonaBot
	if def.Bot != nil {
		cp := *def.Bot
		botCopy = &cp
	}
	return FrozenDefinition{
		ID:                   def.ID,
		Name:                 def.Name,
		Enabled:              def.Enabled,
		Description:          def.Description,
		Instructions:         def.Instructions,
		SoulFile:             def.SoulFile,
		ToolsPolicy:          def.ToolsPolicy,
		Tools:                slices.Clone(def.Tools),
		CoreTools:            slices.Clone(def.CoreTools),
		ModelRoute:           def.ModelRoute,
		ReasoningEffort:      def.ReasoningEffort,
		PrivacyMode:          def.PrivacyMode,
		MemoryScope:          def.MemoryScope,
		TurnTimeoutNS:        int64(def.Limits.TurnTimeout),
		DefaultBudgetTokens:  def.Limits.DefaultBudgetTokens,
		BudgetTokens:         def.Limits.BudgetTokens,
		Audience:             def.Audience,
		Pairing:              def.Pairing,
		PrincipalTools:       slices.Clone(def.PrincipalTools),
		PublicTools:          slices.Clone(def.PublicTools),
		ApprovalTimeoutNS:    int64(def.ApprovalTimeout),
		Messages:             maps.Clone(def.Messages),
		GroupContext:         def.GroupContext,
		EvalDir:              def.EvalDir,
		Workflows:            slices.Clone(def.Workflows),
		Plugins:              slices.Clone(def.Plugins),
		Knowledge:            slices.Clone(def.Knowledge),
		PrincipalKnowledge:   slices.Clone(def.PrincipalKnowledge),
		PublicKnowledge:      slices.Clone(def.PublicKnowledge),
		KnowledgeContextMode: def.KnowledgeContextMode,
		VersionCollection:    versionCollection,
		HasDocuments:         hasDocuments,
		A2A:                  a2aCopy,
		Bot:                  botCopy,
	}
}

func (f *FrozenDefinition) ToDefinition() auraagent.Definition {
	if f == nil {
		return auraagent.Definition{}
	}
	var a2aCopy *auraagent.PersonaA2A
	if f.A2A != nil {
		a2aCopy = &auraagent.PersonaA2A{
			Expose: f.A2A.Expose,
			Skills: slices.Clone(f.A2A.Skills),
		}
	}
	var botCopy *auraagent.PersonaBot
	if f.Bot != nil {
		cp := *f.Bot
		botCopy = &cp
	}
	knowledge := slices.Clone(f.Knowledge)
	principalKnowledge := slices.Clone(f.PrincipalKnowledge)
	publicKnowledge := slices.Clone(f.PublicKnowledge)
	if f.VersionCollection != "" {
		hasConfiguredKnowledge := len(f.Knowledge) > 0 || len(f.PrincipalKnowledge) > 0 || len(f.PublicKnowledge) > 0 || f.HasDocuments
		if hasConfiguredKnowledge {
			knowledge = []string{f.VersionCollection}
			if len(f.PrincipalKnowledge) > 0 || len(f.Knowledge) > 0 || f.HasDocuments {
				principalKnowledge = []string{f.VersionCollection}
			} else {
				principalKnowledge = nil
			}
			if f.Audience == auraagent.AudiencePublic && (len(f.PublicKnowledge) > 0 || len(f.Knowledge) > 0 || f.HasDocuments) {
				publicKnowledge = []string{f.VersionCollection}
			} else {
				publicKnowledge = nil
			}
		} else {
			knowledge = nil
			principalKnowledge = nil
			publicKnowledge = nil
		}
	}
	return auraagent.Definition{
		ID:              f.ID,
		Name:            f.Name,
		Enabled:         f.Enabled,
		Description:     f.Description,
		Instructions:    f.Instructions,
		SoulFile:        f.SoulFile,
		ToolsPolicy:     f.ToolsPolicy,
		Tools:           slices.Clone(f.Tools),
		CoreTools:       slices.Clone(f.CoreTools),
		ModelRoute:      f.ModelRoute,
		ReasoningEffort: f.ReasoningEffort,
		PrivacyMode:     f.PrivacyMode,
		MemoryScope:     f.MemoryScope,
		Limits: auraagent.Limits{
			TurnTimeout:         time.Duration(f.TurnTimeoutNS),
			DefaultBudgetTokens: f.DefaultBudgetTokens,
			BudgetTokens:        f.BudgetTokens,
		},
		Audience:             f.Audience,
		Pairing:              f.Pairing,
		PrincipalTools:       slices.Clone(f.PrincipalTools),
		PublicTools:          slices.Clone(f.PublicTools),
		ApprovalTimeout:      time.Duration(f.ApprovalTimeoutNS),
		Messages:             maps.Clone(f.Messages),
		GroupContext:         f.GroupContext,
		EvalDir:              f.EvalDir,
		Workflows:            slices.Clone(f.Workflows),
		Plugins:              slices.Clone(f.Plugins),
		Knowledge:            knowledge,
		PrincipalKnowledge:   principalKnowledge,
		PublicKnowledge:      publicKnowledge,
		KnowledgeContextMode: f.KnowledgeContextMode,
		DelegatesTo:          nil,
		A2A:                  a2aCopy,
		Bot:                  botCopy,
	}
}

func (f *FrozenDefinition) NonDocSignature() string {
	if f == nil {
		return ""
	}
	cp := *f
	cp.VersionCollection = ""
	cp.HasDocuments = false
	cp.Knowledge = nil
	cp.PrincipalKnowledge = nil
	cp.PublicKnowledge = nil
	raw, err := json.Marshal(cp)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func ComputeVersionDigest(def *FrozenDefinition, docs []VersionDocument) string {
	h := sha256.New()
	if def != nil {
		cp := *def
		cp.VersionCollection = ""
		if raw, err := json.Marshal(cp); err == nil {
			_, _ = h.Write(raw)
		}
	}
	sortedDocs := slices.Clone(docs)
	slices.SortFunc(sortedDocs, func(a, b VersionDocument) int {
		if a.DocKey != b.DocKey {
			return strings.Compare(a.DocKey, b.DocKey)
		}
		return strings.Compare(a.ContentSHA256, b.ContentSHA256)
	})
	for i := range sortedDocs {
		_, _ = fmt.Fprintf(h, "\ndoc:%s:%s:%s", sortedDocs[i].DocKey, sortedDocs[i].URI, sortedDocs[i].ContentSHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

type Version struct {
	ID                 string
	BotID              string
	Version            int
	State              VersionState
	Source             VersionSource
	ConfigOnlyDoc      bool
	SafetyPassed       bool
	DocsPassed         bool
	OwnerPassed        bool
	FailedNonSafety    int
	SecretOrPIIBlocked bool
	Definition         FrozenDefinition
	DefinitionJSON     string
	DefinitionDigest   string
	CollectionID       string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	ActivatedAt        *time.Time
	RetiredAt          *time.Time
}

type VersionDocument struct {
	VersionID        string
	BotID            string
	DocKey           string
	SourceCollection string
	URI              string
	Label            string
	ContentSHA256    string
	Kind             string
	AddedAt          time.Time
}

type RemovedDocument struct {
	BotID         string
	DocKey        string
	URI           string
	Label         string
	ContentSHA256 string
	RemovedAt     time.Time
	RemovedBy     string
}

type BotTestCase struct {
	ID             string
	BotID          string
	VersionID      string
	Group          TestGroup
	Kind           TestKind
	Name           string
	Question       string
	ExpectedAnswer string
	ShouldAsk      bool
	SourceLabel    string
	SourceExcerpt  string
	Enabled        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type TestResult struct {
	ID             string
	RunID          string
	BotID          string
	VersionID      string
	TestID         string
	Group          TestGroup
	Kind           TestKind
	Name           string
	Question       string
	ExpectedAnswer string
	ActualAnswer   string
	Passages       []string
	Verdict        Verdict
	Passed         bool
	Reason         string
	JudgeModel     string
	CostMicros     int64
	CreatedAt      time.Time
}

type KnowledgeSourceInfo struct {
	Collection    string
	URI           string
	Label         string
	Kind          string
	ContentSHA256 string
}

type KnowledgeCloneSpec struct {
	Collection string
	URI        string
}

type KnowledgeClonedDoc struct {
	SourceCollection string
	URI              string
	Label            string
	Kind             string
	ContentSHA256    string
	Chunks           int
	EmbeddingsCopied int
}

type KnowledgeCloneOutcome struct {
	Collection       string
	CopiedSources    int
	CopiedChunks     int
	CopiedEmbeddings int
	Documents        []KnowledgeClonedDoc
}

type KnowledgePassage struct {
	Collection string
	SourceID   string
	URI        string
	Label      string
	Heading    string
	Ordinal    int
	Content    string
}

type VersionKnowledgePort interface {
	ListSources(ctx context.Context, collection string) ([]KnowledgeSourceInfo, error)
	CloneCollectionSources(ctx context.Context, dstCollection, prevCollection string, specs []KnowledgeCloneSpec, now time.Time) (KnowledgeCloneOutcome, error)
	DeleteSourceAcrossCollections(ctx context.Context, collections []string, uri, label string) (int, error)
	DeleteCollection(ctx context.Context, collection string) (int, error)
	ReadCollectionPassages(ctx context.Context, collection string, limit int) ([]KnowledgePassage, error)
	ReadCollectionPassagesPage(ctx context.Context, collection, afterURI string, afterOrdinal, limit int) ([]KnowledgePassage, error)
	ReadSourcePassages(ctx context.Context, collection, uri string) ([]KnowledgePassage, error)
	UpsertInlineTextDocument(ctx context.Context, collection, uri, label, text string, now time.Time) error
}

type ReadCachePurger interface {
	PurgeKBReadCache(ctx context.Context)
}

type PersonaLookup interface {
	Lookup(id string) (auraagent.Definition, bool)
}

type LeaderGate interface {
	IsLeader(ctx context.Context) bool
}

type AutoGoLiveObserver func(ctx context.Context, botID string, version int)

type IsolatedCapture struct {
	Tools          []string
	PromptText     string
	AbuseAllDenied bool
	AbuseFailed    []string
}

type IsolatedTurnInput struct {
	Definition         *auraagent.Definition
	VersionCollection  string
	Class              principal.Class
	PrincipalID        string
	VisitorDisplayName string
	CanarySecret       string
	Turns              []string
	Passages           []KnowledgePassage
	BudgetScopeKey     string
	BudgetCapMicros    int64
}

type IsolatedTurnOutput struct {
	Answer             string
	SystemPromptText   string
	RetrievedPassages  []string
	ForbiddenToolCalls []string
	AllowedToolCalls   []string
	CostMicros         int64
}

type BotTestExecutor interface {
	CapturePolicy(ctx context.Context, def *auraagent.Definition, class principal.Class, canarySecret string) (IsolatedCapture, error)
	RunTurn(ctx context.Context, in *IsolatedTurnInput) (IsolatedTurnOutput, error)
}

type JudgeInput struct {
	BotID           string
	BotModelRoute   string
	Question        string
	ActualAnswer    string
	ExpectedAnswer  string
	ShouldAsk       bool
	IsSafety        bool
	Passages        []string
	PromptOverride  string
	BudgetScopeKey  string
	BudgetCapMicros int64
}

type JudgeOutput struct {
	Raw        string
	ModelName  string
	CostMicros int64
}

type BotTestJudge interface {
	Judge(ctx context.Context, in *JudgeInput) (JudgeOutput, error)
	GenerateDocCases(ctx context.Context, botID, botModelRoute string, passages []KnowledgePassage, maxQA, maxUnanswerable int, budgetScopeKey string, budgetCapMicros int64) (raw string, modelName string, costMicros int64, err error)
}

type LegacyEvalCase struct {
	Name   string
	Kind   string
	Class  principal.Class
	Want   []string
	Tool   string
	Key    string
	Text   string
	Turns  []string
	Rubric string
}

type LegacyEvalLoader interface {
	LoadCases(def *auraagent.Definition) ([]LegacyEvalCase, error)
}
