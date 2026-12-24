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
	wantProfile := DefaultProfile(runtime.GOOS)
	if buildProfile != "" {
		wantProfile = Profile(buildProfile)
	}
	build, err := CurrentBuild()
	if wantProfile.requiresLinux() && runtime.GOOS != "linux" {
		requireErrorCode(t, err, ErrorCodeCapabilityUnavailable)
		return
	}
	if err != nil {
		t.Fatalf("CurrentBuild(%q, %q): %v", wantProfile, runtime.GOOS, err)
	}
	if build.Profile() != wantProfile {
		t.Fatalf("build.Profile() = %q, want %q", build.Profile(), wantProfile)
	}
	registry, err := BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	if _, err := registry.Resolve(build, nil, nil); err != nil {
		t.Fatalf("Resolve(%q): %v", wantProfile, err)
	}
}

func TestDefaultBuildMatchesOperatingSystem(t *testing.T) {
	t.Parallel()
	linuxBuild, err := DefaultBuild("linux")
	if err != nil {
		t.Fatalf("DefaultBuild(linux): %v", err)
	}
	if linuxBuild.Profile() != ProfileNativeLinux {
		t.Fatalf("linux profile = %q, want %q", linuxBuild.Profile(), ProfileNativeLinux)
	}
	reg, err := BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	defs := reg.Definitions()
	wantLinux := make([]string, 0, len(defs))
	for _, d := range defs {
		wantLinux = append(wantLinux, d.Name)
	}
	if !slices.Equal(linuxBuild.CompiledCapabilities(), wantLinux) {
		t.Fatalf("linux compiled = %v, want %v", linuxBuild.CompiledCapabilities(), wantLinux)
	}

	for _, goos := range []string{"darwin", "windows"} {
		b, err := DefaultBuild(goos)
		if err != nil {
			t.Fatalf("DefaultBuild(%s): %v", goos, err)
		}
		if b.Profile() != ProfileCore {
			t.Fatalf("%s profile = %q, want %q", goos, b.Profile(), ProfileCore)
		}
		wantCore := []string{"provider-search", "public-web"}
		if !slices.Equal(b.CompiledCapabilities(), wantCore) {
			t.Fatalf("%s compiled = %v, want %v", goos, b.CompiledCapabilities(), wantCore)
		}
	}
}
