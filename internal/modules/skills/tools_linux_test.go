//go:build linux

package skills

import "testing"

func TestSkillRunScriptWorkspaceTaintPropagation(t *testing.T) {
	for _, tc := range skillScriptTaintCases {
		t.Run(tc.name, func(t *testing.T) {
			taintStore := runSkillScriptTaintCase(t, tc)
			records, err := taintStore.List(t.Context(), tc.outFile)
			if err != nil {
				t.Fatalf("taintStore.List: %v", err)
			}
			if len(records) != 1 || records[0].Path != tc.outFile || records[0].Source != tc.wantSourcePart {
				t.Fatalf("taint records = %+v, want 1 record for %q with source %q", records, tc.outFile, tc.wantSourcePart)
			}
		})
	}
}
