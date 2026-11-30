package tools

import (
	"testing"
	"time"
)

func TestDefinitionIsReadCacheEligible(t *testing.T) {
	basePolicy := &ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second}
	cases := []struct {
		name string
		def  *Definition
		want bool
	}{
		{name: "nil definition", def: nil, want: false},
		{name: "nil read cache policy", def: &Definition{Name: "read_file"}, want: false},
		{name: "policy cacheable false", def: &Definition{Name: "read_file", ReadCache: &ReadCachePolicy{Cacheable: false, Domain: "workspace"}}, want: false},
		{name: "blank domain", def: &Definition{Name: "read_file", ReadCache: &ReadCachePolicy{Cacheable: true, Domain: "   "}}, want: false},
		{name: "eligible built-in", def: &Definition{Name: "read_file", ReadCache: basePolicy}, want: true},
		{name: "eligible read operation", def: &Definition{Name: "kb_list", Operation: "kb.list", Risk: RiskRead, ReadCache: &ReadCachePolicy{Cacheable: true, Domain: "kb", DefaultTTL: 30 * time.Second}}, want: true},
		{name: "non-read operation rejected", def: &Definition{Name: "kb_put", Operation: "kb.put", Risk: RiskChange, ReadCache: basePolicy}, want: false},
		{name: "effectful rejected", def: &Definition{Name: "exec", Effectful: true, ReadCache: basePolicy}, want: false},
		{name: "state changing rejected", def: &Definition{Name: "write", StateChanging: true, ReadCache: basePolicy}, want: false},
		{name: "requires approval rejected", def: &Definition{Name: "gated", RequiresApproval: true, ReadCache: basePolicy}, want: false},
		{name: "orchestration rejected", def: &Definition{Name: "handoff", Orchestration: true, ReadCache: basePolicy}, want: false},
		{name: "fresh approval rejected", def: &Definition{Name: "fresh", FreshApproval: true, ReadCache: basePolicy}, want: false},
		{name: "no standing grant rejected", def: &Definition{Name: "nostanding", NoStandingGrant: true, ReadCache: basePolicy}, want: false},
		{name: "preview until apply rejected", def: &Definition{Name: "preview", PreviewUntilApply: true, ReadCache: basePolicy}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.def.IsReadCacheEligible(); got != tc.want {
				t.Fatalf("IsReadCacheEligible() = %v, want %v", got, tc.want)
			}
		})
	}
}
