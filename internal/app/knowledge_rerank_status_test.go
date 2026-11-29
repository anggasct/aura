package app

import (
	"log/slog"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func rerankFindings(t *testing.T, cfg *appconfig.Config) []health.Finding {
	t.Helper()
	extra, err := knowledgeStatusChecks(cfg)
	if err != nil {
		t.Fatalf("knowledgeStatusChecks: %v", err)
	}
	registry, err := buildHealthRegistry(cfg, nil, func() (bool, string) { return true, "ok" }, func() (health.ProcessStatus, bool) { return health.ProcessStatus{}, false }, extra...)
	if err != nil {
		t.Fatalf("buildHealthRegistry: %v", err)
	}
	var found []health.Finding
	all := registry.Evaluate(t.Context())
	for i := range all {
		if all[i].Component == knowledge.ComponentKnowledgeRerank {
			found = append(found, all[i])
		}
	}
	return found
}

func statusRerankConfig() *knowledge.Config {
	return &knowledge.Config{Rerank: &knowledge.RerankConfig{
		BaseURL:       "https://api.cohere.com/v2",
		Model:         "rerank-v3.5",
		APIStyle:      knowledge.RerankAPIStyleCohere,
		MaxCandidates: knowledge.DefaultRerankMaxCandidates,
		Timeout:       knowledge.DefaultRerankTimeout,
	}}
}

func TestRerankHealthCheck(t *testing.T) {
	t.Run("silent when knowledge rerank is nil", func(t *testing.T) {
		cfg := appconfig.Default()
		cfg.Storage.Path = t.TempDir()
		if findings := rerankFindings(t, &cfg); len(findings) != 0 {
			t.Fatalf("findings = %+v, want none", findings)
		}
	})

	t.Run("reports status up when credential resolves", func(t *testing.T) {
		const token = "cohere-status-token-secret"
		t.Setenv("APP_RERANK_STATUS_KEY", token)
		cfg := appconfig.Default()
		cfg.Storage.Path = t.TempDir()
		cfg.Knowledge = statusRerankConfig()
		cfg.Knowledge.Rerank.CredentialRef = secrettest.Ref("env://APP_RERANK_STATUS_KEY")

		findings := rerankFindings(t, &cfg)
		if len(findings) != 1 || findings[0].Code != "ok" || findings[0].Status != health.StatusUp || findings[0].Remediation != health.RemediationNone {
			t.Fatalf("findings = %+v, want ok/up/none", findings)
		}
		if strings.Contains(findings[0].Detail, token) {
			t.Errorf("detail leaked credential: %q", findings[0].Detail)
		}
	})

	t.Run("reports degraded when credential is unresolved", func(t *testing.T) {
		cfg := appconfig.Default()
		cfg.Storage.Path = t.TempDir()
		cfg.Knowledge = statusRerankConfig()
		cfg.Knowledge.Rerank.CredentialRef = secrettest.Ref("env://APP_RERANK_STATUS_UNSET_KEY")

		findings := rerankFindings(t, &cfg)
		if len(findings) != 1 || findings[0].Code != "kb_rerank_unavailable" || findings[0].Status != health.StatusDegraded || findings[0].Remediation != knowledge.RemediationRerank {
			t.Fatalf("findings = %+v, want degraded kb_rerank_unavailable", findings)
		}
	})

	t.Run("registers knowledge_rerank on live server even when persona scopes are empty", func(t *testing.T) {
		dir := t.TempDir()
		db, err := sqlite.Open(t.Context(), dir+"/aura.db", sqlite.Options{})
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })

		cfg := appconfig.Default()
		cfg.Storage.Path = dir
		cfg.Agents = nil
		cfg.Knowledge = statusRerankConfig()
		logger := slog.New(slog.DiscardHandler)
		b := &build{
			opts:   &Options{Surface: SurfaceServer},
			cfg:    &cfg,
			db:     db,
			logger: logger,
			group:  server.NewLifecycleGroup(server.LifecycleOptions{Logger: logger}),
			server: &serverBuild{},
		}
		if err := b.buildKnowledge(t.Context()); err != nil {
			t.Fatalf("buildKnowledge: %v", err)
		}
		found := false
		for i := range b.server.checks {
			if b.server.checks[i].ID == knowledge.ComponentKnowledgeRerank {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("server checks = %+v, want %s registered when persona scopes are empty", b.server.checks, knowledge.ComponentKnowledgeRerank)
		}
	})
}
