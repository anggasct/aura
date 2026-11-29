package capability

import (
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestMakefileProfilesMatchSupportedProfiles(t *testing.T) {
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	makefile, err := root.ReadFile("Makefile")
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	var got []Profile
	found := false
	for line := range strings.SplitSeq(string(makefile), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "PROFILES") {
			continue
		}
		_, rhs, ok := strings.Cut(trimmed, ":=")
		if !ok {
			continue
		}
		found = true
		for field := range strings.FieldsSeq(rhs) {
			got = append(got, Profile(field))
		}
		break
	}
	if !found {
		t.Fatal("Makefile does not declare PROFILES :=")
	}
	want := SupportedProfiles()
	if !slices.Equal(got, want) {
		t.Fatalf("Makefile PROFILES = %v, want %v", got, want)
	}

	ciWorkflow, err := root.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	if !strings.Contains(string(ciWorkflow), "make build-profiles") {
		t.Fatal(".github/workflows/ci.yml does not invoke make build-profiles")
	}
}

func TestCurrentBuildMatchesInjectedProfile(t *testing.T) {
	injected := Profile(buildProfile)
	build, err := CurrentBuild()
	if injected.requiresLinux() && runtime.GOOS != "linux" {
		requireErrorCode(t, err, ErrorCodeCapabilityUnavailable)
		return
	}
	if err != nil {
		t.Fatalf("CurrentBuild(%q, %q): %v", injected, runtime.GOOS, err)
	}
	if build.Profile() != injected {
		t.Fatalf("build.Profile() = %q, want %q", build.Profile(), injected)
	}
	registry, err := BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	if _, err := registry.Resolve(build, nil, nil); err != nil {
		t.Fatalf("Resolve(%q): %v", injected, err)
	}
}
