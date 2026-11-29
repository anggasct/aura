package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/platform/configkit"
)

func rerankConfig(fields string) string {
	return "version: 1\nknowledge:\n  rerank:\n" + fields
}

const validRerankFields = "    base_url: https://api.cohere.com/v2\n    model: rerank-v3.5\n"

func TestLoad_KnowledgeRerankConfig(t *testing.T) {
	t.Run("absent by default", func(t *testing.T) {
		result, err := Load(writeDiscordConfig(t, "version: 1\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if result.Config.Knowledge != nil {
			t.Fatalf("Knowledge = %+v, want nil", result.Config.Knowledge)
		}
	})

	t.Run("applies defaults", func(t *testing.T) {
		result, err := Load(writeDiscordConfig(t, rerankConfig(validRerankFields)))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		rr := result.Config.Knowledge.Rerank
		if rr == nil {
			t.Fatal("Knowledge.Rerank is nil")
		}
		if rr.APIStyle != knowledge.RerankAPIStyleCohere ||
			rr.MaxCandidates != knowledge.DefaultRerankMaxCandidates ||
			rr.Timeout != knowledge.DefaultRerankTimeout ||
			rr.PublicQueries ||
			len(rr.Collections) != 0 ||
			!rr.CredentialRef.IsZero() {
			t.Fatalf("defaults = %+v", rr)
		}
	})

	t.Run("reads every field and supports voyage and tei without model", func(t *testing.T) {
		voyageFields := `    base_url: https://api.voyageai.com/v1/
    model: rerank-2
    api_style: voyage
    credential_ref: env://VOYAGE_RERANK_KEY
    max_candidates: 30
    timeout: 1500ms
    public_queries: true
    collections: [support, faq]
`
		res, err := Load(writeDiscordConfig(t, rerankConfig(voyageFields)))
		if err != nil {
			t.Fatalf("Load voyage: %v", err)
		}
		rr := res.Config.Knowledge.Rerank
		if rr.APIStyle != knowledge.RerankAPIStyleVoyage ||
			rr.Model != "rerank-2" ||
			rr.CredentialRef.String() != "env://VOYAGE_RERANK_KEY" ||
			rr.MaxCandidates != 30 ||
			rr.Timeout != configkit.Duration(1500*time.Millisecond) ||
			!rr.PublicQueries ||
			!slices.Equal(rr.Collections, []string{"support", "faq"}) {
			t.Fatalf("voyage rerank = %+v", rr)
		}
		endpoint, err := rr.Endpoint()
		if err != nil || endpoint.Path != "/v1" {
			t.Fatalf("Endpoint = %+v, %v", endpoint, err)
		}

		teiFields := "    base_url: http://127.0.0.1:8080\n    api_style: tei\n"
		teiRes, err := Load(writeDiscordConfig(t, rerankConfig(teiFields)))
		if err != nil {
			t.Fatalf("Load tei: %v", err)
		}
		if teiRes.Config.Knowledge.Rerank.APIStyle != knowledge.RerankAPIStyleTEI || teiRes.Config.Knowledge.Rerank.Model != "" {
			t.Fatalf("tei rerank = %+v", teiRes.Config.Knowledge.Rerank)
		}
	})

	t.Run("supports environment binding", func(t *testing.T) {
		t.Setenv("AURA_KNOWLEDGE_RERANK_BASE_URL", "http://127.0.0.1:8088")
		t.Setenv("AURA_KNOWLEDGE_RERANK_MODEL", "bge-reranker-v2-m3")
		t.Setenv("AURA_KNOWLEDGE_RERANK_API_STYLE", "cohere")
		t.Setenv("AURA_KNOWLEDGE_RERANK_MAX_CANDIDATES", "15")
		t.Setenv("AURA_KNOWLEDGE_RERANK_TIMEOUT", "750ms")
		t.Setenv("AURA_KNOWLEDGE_RERANK_PUBLIC_QUERIES", "true")
		t.Setenv("AURA_KNOWLEDGE_RERANK_COLLECTIONS", "faq, support")

		res, err := Load(writeDiscordConfig(t, "version: 1\n"))
		if err != nil {
			t.Fatalf("Load env: %v", err)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("unexpected env warnings: %v", res.Warnings)
		}
		rr := res.Config.Knowledge.Rerank
		if rr == nil ||
			rr.BaseURL != "http://127.0.0.1:8088" ||
			rr.Model != "bge-reranker-v2-m3" ||
			rr.APIStyle != knowledge.RerankAPIStyleCohere ||
			rr.MaxCandidates != 15 ||
			rr.Timeout != configkit.Duration(750*time.Millisecond) ||
			!rr.PublicQueries ||
			!slices.Equal(rr.Collections, []string{"faq", "support"}) {
			t.Fatalf("env rerank = %+v", rr)
		}
	})

	t.Run("rejects invalid settings", func(t *testing.T) {
		tests := map[string]struct {
			fields string
			detail string
		}{
			"missing base url":     {fields: "    model: m\n", detail: "knowledge.rerank.base_url: config_invalid: must be set"},
			"localhost base url":   {fields: "    base_url: http://localhost:8080\n    model: m\n", detail: "not a loopback name"},
			"plain http remote":    {fields: "    base_url: http://api.example.com/v1\n    model: m\n", detail: "must use https"},
			"unknown api style":    {fields: validRerankFields + "    api_style: jina\n", detail: "api_style: config_invalid: must be cohere, voyage or tei"},
			"missing model cohere": {fields: "    base_url: https://api.cohere.com/v2\n", detail: "model: config_invalid: is required"},
			"bad model on tei":     {fields: "    base_url: http://127.0.0.1:8080\n    api_style: tei\n    model: \"bad model\"\n", detail: "model: config_invalid: must be a plain model name"},
			"max candidates low":   {fields: validRerankFields + "    max_candidates: 4\n", detail: "max_candidates: config_invalid: must be between 5 and 50"},
			"max candidates high":  {fields: validRerankFields + "    max_candidates: 51\n", detail: "max_candidates: config_invalid: must be between 5 and 50"},
			"timeout too low":      {fields: validRerankFields + "    timeout: 50ms\n", detail: "timeout: config_invalid: must be between 100ms and 3s"},
			"timeout too high":     {fields: validRerankFields + "    timeout: 4s\n", detail: "timeout: config_invalid: must be between 100ms and 3s"},
			"invalid collection":   {fields: validRerankFields + "    collections: [BadCol]\n", detail: "collections: config_invalid: entries must be valid collection identifiers"},
			"duplicate collection": {fields: validRerankFields + "    collections: [faq, faq]\n", detail: "collections: config_invalid: must not list a collection twice"},
			"bad credential ref":   {fields: validRerankFields + "    credential_ref: RAW_KEY\n", detail: "credential_ref: config_invalid: secret_scope_violation"},
		}
		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				_, err := Load(writeDiscordConfig(t, rerankConfig(tc.fields)))
				if err == nil || !strings.Contains(problemText(err, tc.detail), tc.detail) {
					t.Fatalf("error = %v, want detail %q", err, tc.detail)
				}
			})
		}
	})

	t.Run("registers credential_ref as optional in AdditionalConfiguredSecrets and includes in configuredSecretValues", func(t *testing.T) {
		res, err := Load(writeDiscordConfig(t, rerankConfig(validRerankFields+"    credential_ref: env://UNSET_RERANK_OPT_KEY\n")))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		additional := AdditionalConfiguredSecrets(res.Config)
		foundOptional := false
		for _, entry := range additional {
			if entry.Name == "knowledge_rerank_credential" {
				foundOptional = entry.Optional
			}
		}
		if !foundOptional {
			t.Fatalf("knowledge_rerank_credential not registered as Optional: %+v", additional)
		}
		if _, err := BuildStrictSecretVault(res.Config); err != nil {
			t.Fatalf("BuildStrictSecretVault failed for optional unresolved rerank credential: %v", err)
		}

		const rerankSecret = "cohere-live-secret-token-value"
		t.Setenv("SET_RERANK_OPT_KEY", rerankSecret)
		resSet, err := Load(writeDiscordConfig(t, rerankConfig(validRerankFields+"    credential_ref: env://SET_RERANK_OPT_KEY\n")))
		if err != nil {
			t.Fatalf("Load with set key: %v", err)
		}
		vault, err := BuildStrictSecretVault(resSet.Config)
		if err != nil {
			t.Fatalf("BuildStrictSecretVault: %v", err)
		}
		if !vault.Contains(rerankSecret) {
			t.Fatal("BuildStrictSecretVault missing resolved rerank secret")
		}
		if !slices.Contains(configuredSecretValues(resSet.Config), rerankSecret) {
			t.Fatal("configuredSecretValues missing resolved rerank secret")
		}
		_, ownerErr := Load(writeDiscordConfig(t, rerankConfig(validRerankFields+"    credential_ref: env://SET_RERANK_OPT_KEY\n")+"owner:\n  name: "+rerankSecret+"\n"))
		if code, ok := codeOf(ownerErr); !ok || code != ErrorCodeOwnerSecret {
			t.Fatalf("owner repeating rerank secret err = %v, want %s", ownerErr, ErrorCodeOwnerSecret)
		}
	})
}
