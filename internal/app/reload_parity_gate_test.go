package app

import (
	"encoding/json"
	"slices"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/secret"
)

func schemaSubtreeHasHotReload(node map[string]any) bool {
	if node == nil {
		return false
	}
	if reload, _ := node["x-aura-reload"].(string); reload == appconfig.ReloadHot {
		return true
	}
	if props, ok := node["properties"].(map[string]any); ok {
		for _, child := range props {
			if childMap, ok := child.(map[string]any); ok && schemaSubtreeHasHotReload(childMap) {
				return true
			}
		}
	}
	if addProps, ok := node["additionalProperties"].(map[string]any); ok {
		if schemaSubtreeHasHotReload(addProps) {
			return true
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		if schemaSubtreeHasHotReload(items) {
			return true
		}
	}
	return false
}

func TestReloadCoordinatorParityWithSchemaHotSections(t *testing.T) {
	t.Parallel()

	raw, err := appconfig.Schema()
	if err != nil {
		t.Fatalf("appconfig.Schema: %v", err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	props, ok := tree["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema missing top-level properties")
	}

	var schemaHotSections []string
	for section, rawNode := range props {
		node, ok := rawNode.(map[string]any)
		if !ok {
			continue
		}
		if schemaSubtreeHasHotReload(node) {
			schemaHotSections = append(schemaHotSections, section)
		}
	}
	slices.Sort(schemaHotSections)

	wired := appconfig.WiredHotReloadSections()
	if !slices.Equal(schemaHotSections, wired) {
		t.Fatalf("schema hot sections %v != WiredHotReloadSections() %v", schemaHotSections, wired)
	}

	coordinator := buildReloadCoordinator(&configControlWiring{}, secret.New())
	handled := coordinator.HandledSections()

	for _, section := range schemaHotSections {
		if !slices.Contains(handled, section) {
			t.Errorf("ReloadHot section %q has no registered hook in buildReloadCoordinator (handled=%v)", section, handled)
		}
	}
}
