package coding

import (
	"log/slog"
	"slices"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type PersonaLookup interface {
	Lookup(id string) (auraagent.Definition, bool)
}

type Deps struct {
	Config         *Config
	Personas       PersonaLookup
	Secrets        secret.Source
	MaxInlineBytes int64
	Logger         *slog.Logger
}

type Module struct {
	cfg            *Config
	personas       PersonaLookup
	secrets        secret.Source
	maxInlineBytes int64
	logger         *slog.Logger
}

var (
	_ toolbroker.ToolProvider = (*Module)(nil)
	_ turn.ContextProvider    = (*Module)(nil)
)

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "coding deps must not be nil")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, errorf(ErrorCodeInvalidArgument, "coding configuration is invalid")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{
		cfg:            cfg,
		personas:       deps.Personas,
		secrets:        deps.Secrets,
		maxInlineBytes: deps.MaxInlineBytes,
		logger:         logger,
	}, nil
}

func (m *Module) effectiveMaxFileBytes() int64 {
	limit := m.cfg.MaxFileBytes
	if m.maxInlineBytes > 0 && m.maxInlineBytes < limit {
		return m.maxInlineBytes
	}
	return limit
}

func (m *Module) resolveRepoForAgent(req *toolbroker.ToolRequest, alias string) (RepoConfig, error) {
	if m == nil || !m.cfg.HasRepos() {
		return RepoConfig{}, errorf(ErrorCodeUnavailable, "no coding repositories are configured")
	}
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return RepoConfig{}, errorf(ErrorCodeAccessDenied, "repository tools are restricted to owner turns")
	}
	if req.AgentID == "" || m.personas == nil {
		return RepoConfig{}, errorf(ErrorCodeAccessDenied, "persona is not authorized for repository tools")
	}
	def, ok := m.personas.Lookup(req.AgentID)
	if !ok || def.Audience != auraagent.AudienceOwner {
		return RepoConfig{}, errorf(ErrorCodeAccessDenied, "persona is not authorized for repository tools")
	}
	if !ValidRepoAlias(alias) {
		return RepoConfig{}, errorf(ErrorCodeInvalidArgument, "invalid repository alias")
	}
	if !slices.Contains(def.Repos, alias) {
		return RepoConfig{}, errorf(ErrorCodeAccessDenied, "repository %q is not allowed for this persona", alias)
	}
	repo, ok := m.cfg.Repo(alias)
	if !ok {
		return RepoConfig{}, errorf(ErrorCodeAccessDenied, "repository %q is not allowed for this persona", alias)
	}
	return repo, nil
}
