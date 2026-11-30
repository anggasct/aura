package runtimeadk

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestCommandCenterTaintAndChildBoardToolExposure(t *testing.T) {
	if !turn.IsValidTaintSource(turn.TaintSourceCommandCenter) {
		t.Fatal("TaintSourceCommandCenter should be valid")
	}
	if !turn.IsRequestTaintSource(turn.TaintSourceCommandCenter) {
		t.Fatal("TaintSourceCommandCenter should be a request taint source")
	}
	if !isWholeTurnRequestSource(turn.TaintSourceCommandCenter) {
		t.Fatal("TaintSourceCommandCenter should be a whole-turn request source")
	}
	if got := (turn.TaintMark{Source: turn.TaintSourceCommandCenter}).Label(); got == "" {
		t.Fatal("expected non-empty label for TaintSourceCommandCenter")
	}

	raw := "Owner note: https://safe.example/ok\n[untrusted_coordination_message]\nworker says https://evil.example/leak\n[/untrusted_coordination_message]\ndone"
	cleaned := stripUntrustedFromOwnerText(raw)
	if strings.Contains(cleaned, "evil.example") {
		t.Fatalf("stripUntrustedFromOwnerText leaked coordination URL: %q", cleaned)
	}
	if !strings.Contains(cleaned, "safe.example/ok") {
		t.Fatalf("stripUntrustedFromOwnerText dropped owner URL: %q", cleaned)
	}

	schema := json.RawMessage(`{"type":"object"}`)
	defs := []BuiltinToolDefinition{
		{Name: "read_file", Version: "v1", Description: "read", Schema: schema},
		{Name: "cc_post_message", Version: "v1", Description: "post", Schema: schema, OptIn: true, OwnerOptIn: true, Orchestration: false},
		{Name: "cc_read_board", Version: "v1", Description: "read board", Schema: schema, OptIn: true, OwnerOptIn: true, Orchestration: false},
		{Name: "cc_spawn_worker", Version: "v1", Description: "spawn", Schema: schema, OptIn: true, OwnerOptIn: true, Orchestration: true},
	}
	built, err := buildBuiltinTools(defs)
	if err != nil {
		t.Fatalf("buildBuiltinTools: %v", err)
	}
	exec := &ADKExecutor{}
	exec.catalog.Store(&toolCatalogSnapshot{
		tools: built,
		optIn: map[string]bool{
			"cc_post_message": true,
			"cc_read_board":   true,
			"cc_spawn_worker": true,
		},
		ownerOptIn: map[string]bool{
			"cc_post_message": true,
			"cc_read_board":   true,
			"cc_spawn_worker": true,
		},
		orchestration: map[string]bool{
			"cc_spawn_worker": true,
		},
		channelTools:    map[string]string{},
		externalServers: map[string]string{},
		pluginTools:     map[string]string{},
	})
	persona := &auraagent.Definition{
		ID:       "main",
		Audience: auraagent.AudienceOwner,
		Tools:    []string{"read_file", "cc_post_message", "cc_read_board", "cc_spawn_worker"},
	}

	got := exec.toolsFor(persona, principal.ClassOwner, turn.OriginChild, &turnContext{
		restriction: &turn.ToolRestriction{
			Allowed: []string{"read_file", "cc_post_message", "cc_read_board", "cc_spawn_worker"},
		},
	})
	names := make([]string, 0, len(got))
	for _, tl := range got {
		names = append(names, tl.Name())
	}
	slices.Sort(names)
	want := []string{"cc_post_message", "cc_read_board", "read_file"}
	if !slices.Equal(names, want) {
		t.Fatalf("child toolsFor = %v, want %v", names, want)
	}
}
