package plugins

import (
	"embed"
	"io/fs"
	"slices"
)

//go:embed caldav/plugin.yaml carddav/plugin.yaml github/plugin.yaml gmail/plugin.yaml google-calendar/plugin.yaml google-contacts/plugin.yaml google-drive/plugin.yaml google-sheets/plugin.yaml google-tasks/plugin.yaml
var embeddedManifests embed.FS

var officialConnectorIDs = []string{
	"caldav",
	"carddav",
	"github",
	"gmail",
	"google-calendar",
	"google-contacts",
	"google-drive",
	"google-sheets",
	"google-tasks",
}

func BuiltInIDs() []string {
	return slices.Clone(officialConnectorIDs)
}

func BuiltInManifest(id string) ([]byte, bool) {
	if !slices.Contains(officialConnectorIDs, id) {
		return nil, false
	}
	data, err := fs.ReadFile(embeddedManifests, id+"/plugin.yaml")
	if err != nil {
		return nil, false
	}
	return data, true
}

func BuiltInManifests() map[string][]byte {
	out := make(map[string][]byte, len(officialConnectorIDs))
	for _, id := range officialConnectorIDs {
		if data, ok := BuiltInManifest(id); ok {
			out[id] = data
		}
	}
	return out
}
