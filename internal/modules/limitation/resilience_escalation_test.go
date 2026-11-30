package limitation_test

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestObserveToolResilienceEscalation(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	vault := secret.New()
	vault.Set("token", "super-secret-token-42")
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  store,
		Config: limitation.Default(),
		Vault:  vault,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	mod.ObserveTool(t.Context(), &toolbroker.Observation{
		ToolName:       "web_fetch",
		OperationID:    "web.fetch",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "upstream_unavailable",
		RetryAttempts:  2,
		RetryExhausted: true,
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-1",
		TurnID:         "turn-1",
		IdempotencyKey: "call-1",
	})

	mod.ObserveTool(t.Context(), &toolbroker.Observation{
		ToolName:       "mcp_docs_search",
		OperationID:    "mcp.docs.search",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      string(resilience.ErrCircuitOpen),
		DependencyID:   "docs-super-secret-token-42",
		PrincipalClass: principal.ClassPublic,
		Tainted:        true,
		TaintSource:    "external_message",
		SessionID:      "sess-2",
		TurnID:         "turn-2",
		IdempotencyKey: "call-2",
	})

	entries, err := store.List(t.Context(), &limitation.ListFilter{Limit: 20})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries len = %d, want 2", len(entries))
	}

	bySubject := map[string]limitation.Entry{}
	for i := range entries {
		bySubject[entries[i].SubjectKey] = entries[i]
	}

	retryEntry, ok := bySubject["web.fetch:upstream_unavailable:retries_exhausted"]
	if !ok {
		t.Fatalf("missing retry exhausted entry; got keys=%v", bySubject)
	}
	if retryEntry.Severity != limitation.SeverityHigh ||
		retryEntry.Status != limitation.StatusOpen ||
		retryEntry.Category != limitation.CategoryToolFailure ||
		retryEntry.SignalKind != limitation.SignalToolError {
		t.Fatalf("retryEntry = %+v", retryEntry)
	}

	circuitEntry, ok := bySubject["mcp.docs.search:dependency_circuit_open"]
	if !ok {
		t.Fatalf("missing circuit open entry; got keys=%v", bySubject)
	}
	if circuitEntry.Severity != limitation.SeverityHigh ||
		circuitEntry.Status != limitation.StatusOpen ||
		circuitEntry.Category != limitation.CategoryToolFailure ||
		circuitEntry.SignalKind != limitation.SignalToolError {
		t.Fatalf("circuitEntry = %+v", circuitEntry)
	}
	if strings.Contains(circuitEntry.Summary, "super-secret-token-42") {
		t.Fatalf("circuitEntry summary leaked secret: %q", circuitEntry.Summary)
	}
	detail, err := store.Show(t.Context(), circuitEntry.ID, 5)
	if err != nil {
		t.Fatalf("Show(%s): %v", circuitEntry.ID, err)
	}
	if len(detail.RecentOccurrences) != 1 || !detail.RecentOccurrences[0].Tainted || detail.RecentOccurrences[0].TaintSource != "external_message" {
		t.Fatalf("circuitEntry occurrence taint = %+v, want tainted external_message", detail.RecentOccurrences)
	}
}

func TestRecordDependencyQuarantineRedactsAndDeduplicates(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	vault := secret.New()
	vault.Set("key", "top-secret-key-99")
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  store,
		Config: limitation.Default(),
		Vault:  vault,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	mod.RecordDependencyQuarantine(t.Context(), "mcp", "svc-top-secret-key-99", "crash with Bearer top-secret-key-99", 1)
	mod.RecordDependencyQuarantine(t.Context(), "mcp", "svc-top-secret-key-99", "crash with Bearer top-secret-key-99", 1)

	entries, err := store.List(t.Context(), &limitation.ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries len = %d, want 1", len(entries))
	}
	entry := entries[0]
	if entry.Severity != limitation.SeverityHigh ||
		entry.Status != limitation.StatusOpen ||
		entry.Category != limitation.CategoryToolFailure ||
		entry.CapabilityGroup != "runtime" ||
		entry.SignalKind != limitation.SignalToolError ||
		entry.OccurrenceCount != 1 {
		t.Fatalf("entry = %+v", entry)
	}
	if strings.Contains(entry.SubjectKey, "top-secret-key-99") || strings.Contains(entry.Summary, "top-secret-key-99") {
		t.Fatalf("quarantine entry leaked secret: subject=%q summary=%q", entry.SubjectKey, entry.Summary)
	}
}
