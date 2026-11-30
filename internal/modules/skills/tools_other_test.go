//go:build !linux

package skills

import "testing"

func TestSkillRunScriptWorkspaceTaintPropagation(t *testing.T) {
	for _, tc := range skillScriptTaintCases {
		t.Run(tc.name, func(t *testing.T) {
			taintStore := runSkillScriptTaintCase(t, tc)
			wide, err := taintStore.HasWorkspaceWide(t.Context())
			if err != nil {
				t.Fatalf("taintStore.HasWorkspaceWide: %v", err)
			}
			if !wide {
				t.Fatalf("HasWorkspaceWide = false, want true (fail-closed on non-Linux)")
			}
		})
	}
}
