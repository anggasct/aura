package tools

import "testing"

func TestDefinitionIsExternalSink(t *testing.T) {
	cases := []struct {
		name       string
		definition Definition
		want       bool
	}{
		{name: "local tool", definition: Definition{Name: "read_file", Version: Version}, want: false},
		{name: "explicit external sink", definition: Definition{Name: "web_fetch", Version: Version, ExternalSink: true}, want: true},
		{name: "channel tool", definition: Definition{Name: "email_send", Version: Version, Channel: "email"}, want: true},
		{name: "mcp server tool", definition: Definition{Name: "mcp_docs_search", Version: Version, Server: "docs"}, want: true},
		{name: "plugin tool", definition: Definition{Name: "plugin_weather_get", Version: Version, Plugin: &PluginRef{ID: "weather"}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.definition.IsExternalSink(); got != tc.want {
				t.Errorf("IsExternalSink() = %t, want %t", got, tc.want)
			}
		})
	}
}
