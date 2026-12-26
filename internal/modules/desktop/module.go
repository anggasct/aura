package desktop

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	"go.opentelemetry.io/otel/metric"
)

type Deps struct {
	Config           Config
	DB               *sql.DB
	Resolver         egress.Resolver
	VirtualBackend   DesktopBackend
	NodeBackend      DesktopBackend
	NodeInspector    NodeDeviceInspector
	NodeDirectory    DesktopNodeDirectory
	RemoteAbort      RemoteAbortBroadcaster
	Artifacts        storage.ArtifactStore
	ApprovalCards    ApprovalCardCreator
	OnApprovalOpened func(ctx context.Context, card *durable.ApprovalCard)
	SecretSource     secret.Source
	VaultResolver    VaultSecretResolver
	TaintRecorder    SessionTaintRecorder
	TalkBridge       TalkBridge
	EgressChecker    LocalOnlyEgressChecker
	Grounder         UIGrounder
	SkillStager      SkillDraftStager
	HaltGate         HaltGate
	Hub              *turn.SessionHub
	AgentBin         string
	Meter            metric.Meter
	Logger           *slog.Logger
	Now              func() time.Time
}

type Module struct {
	cfg   Config
	store *Store
	svc   *Service
	ops   *Operations
}

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop deps must not be nil")
	}
	if err := deps.Config.Validate(); err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid desktop config")
	}
	store, err := NewStore(deps.DB)
	if err != nil {
		return nil, err
	}
	tel := newTelemetryRecorder(deps.Meter)
	vBackend := deps.VirtualBackend
	if vBackend == nil {
		vBackend = NewVirtualDesktopBackendWithOptions(&deps.Config.Virtual, deps.Config.Perception.MaskPaddingPx, deps.Config.Preview, deps.Resolver, deps.AgentBin, deps.Now)
	}
	svc, err := NewService(&ServiceDeps{
		Config:           deps.Config,
		Store:            store,
		VirtualBackend:   vBackend,
		NodeBackend:      deps.NodeBackend,
		NodeInspector:    deps.NodeInspector,
		NodeDirectory:    deps.NodeDirectory,
		RemoteAbort:      deps.RemoteAbort,
		Artifacts:        deps.Artifacts,
		ApprovalCards:    deps.ApprovalCards,
		OnApprovalOpened: deps.OnApprovalOpened,
		SecretSource:     deps.SecretSource,
		VaultResolver:    deps.VaultResolver,
		TaintRecorder:    deps.TaintRecorder,
		TalkBridge:       deps.TalkBridge,
		EgressChecker:    deps.EgressChecker,
		Grounder:         deps.Grounder,
		SkillStager:      deps.SkillStager,
		HaltGate:         deps.HaltGate,
		Hub:              deps.Hub,
		Telemetry:        tel,
		Logger:           deps.Logger,
		Now:              deps.Now,
	})
	if err != nil {
		return nil, err
	}
	return &Module{
		cfg:   deps.Config,
		store: store,
		svc:   svc,
		ops:   NewOperations(svc),
	}, nil
}

func (m *Module) Config() Config {
	if m == nil {
		return Default()
	}
	return m.cfg
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

func (m *Module) Store() *Store {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.ops == nil {
		return NewOperations(nil).Bindings()
	}
	return m.ops.Bindings()
}

func (m *Module) Close(ctx context.Context) error {
	if m == nil || m.svc == nil {
		return nil
	}
	m.svc.CloseAll(ctx)
	return nil
}
