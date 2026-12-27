package selfimprove

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/usage"
)

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type Deps struct {
	DB              *sql.DB
	Config          *Config
	Logger          *slog.Logger
	Location        *time.Location
	Now             func() time.Time
	Limitations     LimitationPort
	Evals           EvalPort
	Benchmarks      BenchmarkGatePort
	PersonaEvals    PersonaEvalPort
	Skills          SkillPort
	Workflows       WorkflowPort
	Schedules       SchedulePort
	Personas        PersonaPort
	ConfigValidator ConfigValidatorPort
	Models          ModelPort
	Approvals       ApprovalPort
	Budget          BudgetPort
	Notifier        NotifierPort
	OnPromoted      func(ctx context.Context, proposal *Proposal)
	Secrets         SecretPort
	SessionTaint    SessionTaintReader
	HaltGate        HaltGate
}

type Module struct {
	store           *SQLiteStore
	cfg             atomic.Pointer[Config]
	reloadWake      chan struct{}
	logger          *slog.Logger
	loc             *time.Location
	now             func() time.Time
	limitations     LimitationPort
	evals           EvalPort
	benchmarks      BenchmarkGatePort
	personaEvals    PersonaEvalPort
	skills          SkillPort
	workflows       WorkflowPort
	schedules       SchedulePort
	personas        PersonaPort
	configValidator ConfigValidatorPort
	models          ModelPort
	approvals       ApprovalPort
	budget          BudgetPort
	notifier        NotifierPort
	onPromoted      func(ctx context.Context, proposal *Proposal)
	secrets         SecretPort
	sessionTaint    SessionTaintReader
	haltGate        HaltGate
	cycleMu         sync.Mutex
}

func New(deps *Deps) (*Module, error) {
	if deps == nil || deps.DB == nil {
		return nil, errf(ErrorCodeInvalidArgument, "selfimprove module requires database")
	}
	cfg := Default()
	if deps.Config != nil {
		cfg = *deps.Config
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "invalid self_improvement configuration", err)
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	loc := deps.Location
	if loc == nil {
		loc = time.UTC
	}
	store, err := NewSQLiteStore(deps.DB, &cfg, nowFn)
	if err != nil {
		return nil, err
	}
	mod := &Module{
		store:           store,
		reloadWake:      make(chan struct{}, 1),
		logger:          logger,
		loc:             loc,
		now:             nowFn,
		limitations:     deps.Limitations,
		evals:           deps.Evals,
		benchmarks:      deps.Benchmarks,
		personaEvals:    deps.PersonaEvals,
		skills:          deps.Skills,
		workflows:       deps.Workflows,
		schedules:       deps.Schedules,
		personas:        deps.Personas,
		configValidator: deps.ConfigValidator,
		models:          deps.Models,
		approvals:       deps.Approvals,
		budget:          deps.Budget,
		notifier:        deps.Notifier,
		onPromoted:      deps.OnPromoted,
		secrets:         deps.Secrets,
		sessionTaint:    deps.SessionTaint,
		haltGate:        deps.HaltGate,
	}
	cfgCopy := cfg
	mod.cfg.Store(&cfgCopy)
	return mod, nil
}

var (
	_ operation.Provider         = (*Module)(nil)
	_ operation.BehaviorProvider = (*Module)(nil)
)

func (m *Module) Behaviors() []operation.Behavior {
	return Behaviors()
}

func (m *Module) Store() *SQLiteStore {
	return m.store
}

func (m *Module) Config() Config {
	if ptr := m.cfg.Load(); ptr != nil {
		return *ptr
	}
	return Default()
}

func (m *Module) ApplyConfig(ctx context.Context, next *Config) error {
	if m == nil {
		return errf(ErrorCodeInvalidArgument, "selfimprove module is not initialized")
	}
	if next == nil {
		return errf(ErrorCodeInvalidArgument, "selfimprove config must not be nil")
	}
	copied := *next
	if err := copied.Validate(); err != nil {
		return wrapErr(ErrorCodeInvalidArgument, "invalid self_improvement configuration", err)
	}
	if m.store != nil {
		cycleSec := int64(time.Duration(copied.CycleInterval).Seconds())
		curateSec := int64(time.Duration(copied.CurationInterval).Seconds())
		zones := copied.Zones.Map()
		if _, err := m.store.UpdateState(ctx, func(cur *State) error {
			cur.Enabled = copied.Enabled
			cur.ZoneLevels = zones
			cur.CycleIntervalSeconds = cycleSec
			cur.CurationIntervalSeconds = curateSec
			return nil
		}); err != nil {
			return err
		}
	}
	m.cfg.Store(&copied)
	if m.reloadWake != nil {
		select {
		case m.reloadWake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (m *Module) RestoreActiveOverlays(ctx context.Context) error {
	if m.personas == nil {
		return nil
	}
	overlays, err := m.store.ListActiveOverlays(ctx)
	if err != nil {
		return err
	}
	for _, ov := range overlays {
		if def, exists := m.personas.Lookup(ov.AgentID); exists && def.IsBot() {
			if derr := m.store.DeactivateActiveOverlay(ctx, ov.AgentID, ov.ID); derr != nil {
				m.logger.WarnContext(ctx, "selfimprove deactivate bot persona overlay failed", "agent_id", ov.AgentID, "overlay_id", ov.ID, "error", derr)
			}
			continue
		}
		base, ok := m.personas.BaseInstructions(ov.AgentID)
		if !ok {
			if derr := m.store.DeactivateActiveOverlay(ctx, ov.AgentID, ov.ID); derr != nil {
				m.logger.WarnContext(ctx, "selfimprove deactivate missing persona overlay failed", "agent_id", ov.AgentID, "overlay_id", ov.ID, "error", derr)
			}
			continue
		}
		baseHash := SHA256Hex([]byte(base))
		if ov.BaseSoulSHA256 != "" && baseHash != ov.BaseSoulSHA256 {
			m.logger.WarnContext(ctx, "selfimprove deactivating stale persona overlay after base soul change", "agent_id", ov.AgentID, "overlay_id", ov.ID)
			if derr := m.store.DeactivateActiveOverlay(ctx, ov.AgentID, ov.ID); derr != nil {
				return derr
			}
			continue
		}
		if _, err := m.personas.ApplyInstructionOverlay(ov.AgentID, agent.InstructionOverlay{
			RevisionID:  ov.ID,
			OverlayText: ov.OverlayText,
			UpdatedAt:   ov.ActivatedAt,
		}); err != nil {
			return wrapErr(ErrorCodeStorageUnavailable, "apply persisted persona overlay", err)
		}
	}
	return nil
}

func (m *Module) PruneCycleLogs(ctx context.Context) (int64, error) {
	retention := time.Duration(m.Config().LogRetention)
	if retention <= 0 {
		retention = defaultLogRetention
	}
	cutoff := m.now().UTC().Add(-retention)
	return m.store.PruneCycleLogs(ctx, cutoff)
}

func (m *Module) notifyOwner(ctx context.Context, title, body string) {
	if m.notifier == nil {
		return
	}
	if err := m.notifier.NotifyOwner(ctx, m.Config().DestinationAlias, title, body); err != nil {
		m.logger.WarnContext(ctx, "selfimprove owner notification failed", "title", title, "error", err)
	}
}

func (m *Module) notifyPromoted(ctx context.Context, p *Proposal) {
	if m == nil || p == nil || p.Status != StatusPromoted {
		return
	}
	if m.onPromoted != nil {
		m.onPromoted(ctx, p)
	}
}

func (m *Module) ensureScopeBudget(ctx context.Context, proposalID string) error {
	budgetMicros := m.Config().PerProposalBudgetMicros
	if m.budget == nil || budgetMicros <= 0 {
		return nil
	}
	return m.budget.SetScopeCap(ctx, ScopeKeyForProposal(proposalID), budgetMicros)
}

func isBudgetExceededError(err error) bool {
	if err == nil {
		return false
	}
	return fault.HasCode(err, ErrorCodeBudgetExceeded) ||
		fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
		fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) ||
		fault.HasCode(err, usage.ErrorCodeBudgetExceeded)
}

func marshalJSONRaw(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "encode JSON payload", err)
	}
	return json.RawMessage(raw), nil
}

func extractJSONObject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
		trimmed = strings.TrimSpace(trimmed)
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return trimmed
}

func sanitizeNonEmptyError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 512 {
		return msg[:512]
	}
	return msg
}

func isConflictErr(err error) bool {
	return err != nil && fault.HasCode(err, ErrorCodeConflict)
}

func isStaleTargetErr(err error) bool {
	return err != nil && fault.HasCode(err, ErrorCodeStaleTarget)
}

func wrapUnexpected(code ErrorCode, detail string, err error) error {
	if err == nil {
		return nil
	}
	var fe *fault.Error[ErrorCode]
	if errors.As(err, &fe) {
		return err
	}
	return wrapErr(code, detail, err)
}
