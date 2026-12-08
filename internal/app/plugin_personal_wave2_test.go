package app

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/internal/platform/tools"
	caldavconn "github.com/anggasct/aura/plugins/caldav/connector"
	carddavconn "github.com/anggasct/aura/plugins/carddav/connector"
	gcontacts "github.com/anggasct/aura/plugins/google-contacts/connector"
	gtasks "github.com/anggasct/aura/plugins/google-tasks/connector"
)

func TestGoogleWave2ConnectorManifestsAndExactDisplaySchemas(t *testing.T) {
	t.Parallel()
	calSvc, err := caldavconn.New("https://dav.example.com/")
	if err != nil {
		t.Fatalf("caldav.New: %v", err)
	}
	cardSvc, err := carddavconn.New("https://dav.example.com/")
	if err != nil {
		t.Fatalf("carddav.New: %v", err)
	}
	cases := []struct {
		name         string
		manifestPath string
		wantID       string
		liveTools    []wire.Tool
	}{
		{
			name:         "google-contacts",
			manifestPath: "../../plugins/google-contacts/plugin.yaml",
			wantID:       "google-contacts",
			liveTools:    gcontacts.New().Tools(),
		},
		{
			name:         "google-tasks",
			manifestPath: "../../plugins/google-tasks/plugin.yaml",
			wantID:       "google-tasks",
			liveTools:    gtasks.New().Tools(),
		},
		{
			name:         "caldav",
			manifestPath: "../../plugins/caldav/plugin.yaml",
			wantID:       "caldav",
			liveTools:    calSvc.Tools(),
		},
		{
			name:         "carddav",
			manifestPath: "../../plugins/carddav/plugin.yaml",
			wantID:       "carddav",
			liveTools:    cardSvc.Tools(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(tc.manifestPath)
			if err != nil {
				t.Fatalf("read manifest: %v", err)
			}
			manifest, err := plugin.ParseManifest(data)
			if err != nil {
				t.Fatalf("ParseManifest: %v", err)
			}
			if manifest.ID != tc.wantID || manifest.Backend.Kind != plugin.BackendConnector {
				t.Fatalf("manifest = %+v", manifest)
			}
			byName := make(map[string]json.RawMessage, len(tc.liveTools))
			for _, lt := range tc.liveTools {
				byName[lt.Name] = lt.InputSchema
			}
			if len(manifest.Tools) != len(tc.liveTools) {
				t.Fatalf("manifest tools = %d, live tools = %d", len(manifest.Tools), len(tc.liveTools))
			}
			for i := range manifest.Tools {
				mt := &manifest.Tools[i]
				schema, ok := byName[mt.Name]
				if !ok {
					t.Fatalf("manifest tool %q missing from connector.Tools()", mt.Name)
				}
				if len(tools.PluginToolWireName(manifest.ID, mt.Name)) > tools.MaxPluginToolWireLen {
					t.Fatalf("wire name too long for %s.%s", manifest.ID, mt.Name)
				}
				if mt.Tier == plugin.TierEffect {
					if !mt.ExactDisplay || !mt.NoStandingGrant {
						t.Fatalf("effect tool %q must set exact_display and no_standing_grant", mt.Name)
					}
					if err := tools.CheckExactDisplaySchema(mt.Display, mt.ExactDisplay, schema); err != nil {
						t.Fatalf("CheckExactDisplaySchema(%q): %v", mt.Name, err)
					}
				}
			}
		})
	}
}
