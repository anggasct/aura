package knowledge

import (
	"database/sql"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestModuleNewValidatesDependencies(t *testing.T) {
	if _, err := New(t.Context(), nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil deps err = %v, want %q", err, ErrorCodeInvalidArgument)
	}
	if _, err := New(t.Context(), &ModuleDeps{}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("empty db path err = %v, want %q", err, ErrorCodeInvalidArgument)
	}
	if _, err := New(t.Context(), &ModuleDeps{
		DBPath: filepath.Join(t.TempDir(), "aura.db"),
		Scopes: []PersonaScope{{Persona: "lobby", Class: "owner", Collections: []string{"faq"}}},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil secrets with scopes err = %v, want %q", err, ErrorCodeInvalidArgument)
	}
}

func TestModuleNewAndCloseAreIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	mod, err := New(t.Context(), &ModuleDeps{
		DBPath:  dbPath,
		Scopes:  []PersonaScope{{Persona: "lobby", Class: "owner", Collections: []string{"faq"}}},
		Secrets: &fakeSecrets{},
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	registered := mod.Tools()
	if len(registered) != 2 || mod.Retriever() == nil || mod.VectorLoader() != nil {
		t.Fatalf("tools=%d retriever=%v loader=%v", len(registered), mod.Retriever(), mod.VectorLoader() != nil)
	}
	if registered[0].Definition.Name != "kb_search" || registered[1].Definition.Name != "kb_read" {
		t.Fatalf("registered tools = [%s, %s], want [kb_search, kb_read]", registered[0].Definition.Name, registered[1].Definition.Name)
	}
	if len(mod.HealthChecks()) != 2 {
		t.Fatalf("health checks = %d, want 2", len(mod.HealthChecks()))
	}
	for range 2 {
		if err := mod.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
}

func TestModuleExposesVectorLoaderWithoutSpawningGoroutine(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	mod, err := New(t.Context(), &ModuleDeps{
		Config: &Config{Embedding: &EmbeddingConfig{
			BaseURL:         "https://api.example.com/v1",
			Model:           "embed-v1",
			Dimensions:      4,
			DimensionsField: DefaultEmbeddingDimensionsField,
			RoleStyle:       EmbeddingRoleNone,
			BatchSize:       DefaultEmbeddingBatchSize,
			MaxMemory:       MinEmbeddingMaxMemory,
		}},
		DBPath:  dbPath,
		Scopes:  []PersonaScope{{Persona: "lobby", Class: "owner", Collections: []string{"faq"}}},
		Secrets: &fakeSecrets{},
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if mod.VectorLoader() == nil || mod.VectorIndex() == nil {
		t.Fatal("VectorLoader/VectorIndex nil with configured embedding")
	}
	if err := mod.Close(); err != nil {
		t.Fatalf("Close without running VectorLoader: %v", err)
	}
}

func TestModuleReadPoolRetainsAllWarmedIdleConnections(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	mod, err := New(t.Context(), &ModuleDeps{
		DBPath:  dbPath,
		Scopes:  []PersonaScope{{Persona: "lobby", Class: "owner", Collections: []string{"faq"}}},
		Secrets: &fakeSecrets{},
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = mod.Close() })

	conns := make([]*sql.Conn, readPoolConns)
	for i := range readPoolConns {
		conn, err := mod.pool.Conn(t.Context())
		if err != nil {
			t.Fatalf("Conn %d: %v", i, err)
		}
		var one int
		if err := conn.QueryRowContext(t.Context(), `SELECT 1`).Scan(&one); err != nil {
			_ = conn.Close()
			t.Fatalf("SELECT 1 on conn %d: %v", i, err)
		}
		conns[i] = conn
	}
	for i, conn := range conns {
		if err := conn.Close(); err != nil {
			t.Fatalf("close conn %d: %v", i, err)
		}
	}

	if got := mod.pool.Stats().Idle; got != readPoolConns {
		t.Fatalf("read pool idle connections = %d, want %d", got, readPoolConns)
	}
}
