package operation

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type Exposure string

const (
	ExposureAgent Exposure = "agent"
	ExposureOwner Exposure = "owner"
	ExposureHost  Exposure = "host"
)

type Risk string

const (
	RiskRead        Risk = "read"
	RiskChange      Risk = "change"
	RiskTrustGrant  Risk = "trust_grant"
	RiskDestructive Risk = "destructive"
)

type Surface string

const (
	SurfaceCLI   Surface = "cli"
	SurfaceChat  Surface = "chat"
	SurfaceAgent Surface = "agent"
)

type CommitClass string

const (
	CommitTransactional      CommitClass = "transactional"
	CommitExternalIdempotent CommitClass = "external_idempotent"
	CommitExternal           CommitClass = "external"
	CommitNone               CommitClass = "none"
)

type Group struct {
	Name    string
	Summary string
}

type Catalog struct {
	Group       Group
	Descriptors []Descriptor
}

type Descriptor struct {
	ID                   string
	Summary              string
	Description          string
	Exposure             Exposure
	Risk                 Risk
	ActionCategory       tools.ActionCategory
	Commit               CommitClass
	ExternalDispatch     bool
	FreshApproval        bool
	ApprovalTTL          time.Duration
	Sink                 bool
	UntrustedOutput      bool
	ResultTaint          func(json.RawMessage) bool
	OwnerNotice          bool
	ModuleTool           string
	Surfaces             []Surface
	SurfaceReason        string
	Params               []Param
	Output               Output
	Display              []string
	RequiredCapabilities []string
	Needs                []string
	Interactive          bool
	Preview              bool
	LongRunning          bool
	Confirmation         OwnerConfirmation
	ReachesNetwork       bool
	TaintedGrant         TaintedGrant
	Texts                []SurfaceText
}

type TaintedGrant string

const (
	TaintedGrantLabels TaintedGrant = "labels"
	TaintedGrantInert  TaintedGrant = "inert"
)

type OwnerConfirmation string

const (
	ConfirmPreviewUntilApply OwnerConfirmation = "preview_until_apply"
	ConfirmRunDirectly       OwnerConfirmation = "run_directly"
	ConfirmPreviewWithCode   OwnerConfirmation = "preview_with_code"
)

type ParamKind string

const (
	KindString   ParamKind = "string"
	KindInteger  ParamKind = "integer"
	KindBoolean  ParamKind = "boolean"
	KindDuration ParamKind = "duration"
	KindEnum     ParamKind = "enum"
	KindStrings  ParamKind = "strings"
	KindJSON     ParamKind = "json"
	KindPath     ParamKind = "path"
)

type Param struct {
	Name      string
	Kind      ParamKind
	Summary   string
	Required  bool
	Position  int
	Rest      bool
	Enum      []EnumValue
	MinLength int
	MaxLength int
	Bounds    []SurfaceLength
	Minimum   *int64
	Maximum   *int64
	Default   json.RawMessage
	Secret    bool
	Surfaces  []Surface
	Schema    json.RawMessage
	Prompt    string
	URLParam  string
	RefParam  string
	Texts     []SurfaceText
}

type SurfaceLength struct {
	Surface   Surface
	MaxLength int
}

type SurfaceText struct {
	Surface Surface
	Text    string
}

type EnumValue struct {
	Value    string
	Surfaces []Surface
}

type OutputKind string

const (
	OutputRecord OutputKind = "record"
	OutputTable  OutputKind = "table"
	OutputText   OutputKind = "text"
)

type Output struct {
	Kind   OutputKind
	Fields []OutputField
	Header []OutputField
}

type OutputField struct {
	Name     string
	Secret   bool
	Surfaces []Surface
	Format   func(json.RawMessage) string `json:"-"`
}

type Caller struct {
	Surface             Surface
	PrincipalID         string
	Class               principal.Class
	SessionID           string
	TurnID              string
	AgentID             string
	Channel             string
	Origin              string
	Direct              bool
	Tainted             bool
	TaintSource         string
	ContentTaintTracked bool
	ActorChain          []string
	TaskID              string
	GrantID             string
	DeviceName          string
	ReplyContext        json.RawMessage
	WakeupDepth         int
	Deadline            time.Time
	BudgetMaxTokens     int64
	BudgetMaxCost       float64
	BudgetMaxTools      int
	ExecutionTarget     *turn.ExecutionTarget
}

type Call struct {
	Caller         Caller
	Input          json.RawMessage
	IdempotencyKey string
	EffectIntentID string
	RequestDigest  string
	PreviewDigest  string
	Confirmation   string
	Files          FileAuthority
	Terminal       *Terminal

	run *invocation
}

type Result struct {
	Data json.RawMessage
}

type Preview struct {
	Lines  []string
	Digest string
	Empty  bool
	Direct bool
	Code   string
}

type Handler func(ctx context.Context, call *Call) (Result, error)

type Previewer func(ctx context.Context, call *Call) (Preview, error)

type RateLimit func(ctx context.Context, call *Call) error

type PolicyOutcome string

const (
	PolicyAllow           PolicyOutcome = "allow"
	PolicyRequireApproval PolicyOutcome = "require_approval"
	PolicyDeny            PolicyOutcome = "deny"
)

type PolicyDecision struct {
	Outcome             PolicyOutcome
	ReasonCode          string
	NoStandingGrant     bool
	FreshApproval       bool
	ApprovalTTL         time.Duration
	PreviewLines        []string
	PurchasePayloadJSON string
	DenyErr             error
}

type DynamicPolicy func(ctx context.Context, call *Call) (PolicyDecision, error)

type Binding struct {
	ID            string
	Handle        Handler
	Preview       Previewer
	LivePreview   Previewer
	RateLimit     RateLimit
	DynamicPolicy DynamicPolicy
}

type Provider interface {
	Bindings() []Binding
}

type File interface {
	io.ReadCloser
	Name() string
	MediaType() string
	Size() int64
	Reference() string
}

type Dir interface {
	io.Closer
	Root() *os.Root
	Name() string
	Reference() string
}

type FileAuthority interface {
	Open(ctx context.Context, source string) (File, error)
	OpenDir(ctx context.Context, source string) (Dir, error)
}

type Terminal struct {
	In  io.Reader
	Out io.Writer
}
