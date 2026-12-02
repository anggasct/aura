package app

import (
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
)

func webSearchSecretEntry(cfg *appconfig.Config) *appconfig.ConfiguredSecret {
	for _, entry := range appconfig.AdditionalConfiguredSecrets(cfg) {
		if entry.Name == "web_search_credential" {
			return &entry
		}
	}
	return nil
}

func TestWebSearchCredentialIsOptionalOnlyAtTheSelectedProvidersDefaultReference(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		provider string
		ref      string
		present  bool
		optional bool
	}{
		"brave default":        {provider: "brave", ref: "env://AURA_BRAVE_API_KEY", present: true, optional: true},
		"brave explicit":       {provider: "brave", ref: "env://MY_BRAVE_KEY", present: true, optional: false},
		"tavily default":       {provider: "tavily", ref: "env://AURA_TAVILY_API_KEY", present: true, optional: true},
		"tavily explicit":      {provider: "tavily", ref: "env://MY_TAVILY_KEY", present: true, optional: false},
		"tavily with brave":    {provider: "tavily", ref: "env://AURA_BRAVE_API_KEY", present: true, optional: false},
		"searxng explicit":     {provider: "searxng", ref: "file:///run/secrets/searx", present: true, optional: false},
		"searxng no reference": {provider: "searxng", ref: "", present: false},
		"duckduckgo":           {provider: "duckduckgo", ref: "", present: false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := &appconfig.Config{Tools: &appconfig.Tools{WebSearch: search.Config{Provider: test.provider, CredentialRef: secrettest.Ref(test.ref)}}}
			entry := webSearchSecretEntry(cfg)
			if (entry != nil) != test.present {
				t.Fatalf("entry = %+v, want present %v", entry, test.present)
			}
			if entry != nil && entry.Optional != test.optional {
				t.Fatalf("optional = %v, want %v", entry.Optional, test.optional)
			}
		})
	}
}

func TestAdditionalConfiguredSecretsRegistersMultiProviderWebSearchCredentials(t *testing.T) {
	t.Parallel()
	cfg := &appconfig.Config{
		Tools: &appconfig.Tools{
			WebSearch: search.Config{
				Provider: search.ProviderDuckDuckGo,
				Providers: []search.ProviderConfig{
					{Provider: search.ProviderSearXNG, Endpoint: "http://127.0.0.1:8888/search", CredentialRef: secrettest.Ref("env://MY_SEARX_TOKEN")},
					{Provider: search.ProviderBrave, CredentialRef: search.DefaultCredentialRef(search.ProviderBrave)},
					{Provider: search.ProviderTavily, CredentialRef: secrettest.Ref("env://CUSTOM_TAVILY_KEY")},
					{Provider: search.ProviderDuckDuckGo},
				},
			},
		},
	}
	got := map[string]bool{}
	for _, entry := range appconfig.AdditionalConfiguredSecrets(cfg) {
		got[entry.Name] = entry.Optional
	}
	want := map[string]bool{
		"web_search_credential_0_searxng": false,
		"web_search_credential_1_brave":   true,
		"web_search_credential_2_tavily":  false,
	}
	if len(got) != len(want) {
		t.Fatalf("AdditionalConfiguredSecrets = %v, want %v", got, want)
	}
	for name, wantOpt := range want {
		opt, ok := got[name]
		if !ok || opt != wantOpt {
			t.Fatalf("secret %q: present=%v optional=%v, want present=true optional=%v", name, ok, opt, wantOpt)
		}
	}
}
