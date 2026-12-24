package selfupdate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseWorkflowsAlignNativeLinuxProfileAndMinisignSigning(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	serverReleaseRaw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "server-release.yml"))
	if err != nil {
		t.Fatalf("read server-release.yml: %v", err)
	}
	serverRelease := string(serverReleaseRaw)

	releaseWorkflowRaw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	releaseWorkflow := string(releaseWorkflowRaw)

	goreleaserRaw, err := os.ReadFile(filepath.Join(repoRoot, ".goreleaser.yaml"))
	if err != nil {
		t.Fatalf("read .goreleaser.yaml: %v", err)
	}
	goreleaser := string(goreleaserRaw)

	requiredCaps := "browser-linux,code-interpreter,desktop-linux,exec-linux,matrix-native,provider-search,public-web,voice-native,workspace-read,workspace-write"

	for _, needle := range []string{
		"PROFILE: native-linux",
		"CAPABILITIES: " + requiredCaps,
		"pinnedReleasePubKeyB64",
		"AURA_SERVER_MINISIGN_KEY",
		"AURA_SERVER_MINISIGN_PUBKEY secret is required",
		"minisign -S",
		"SHA256SUMS.txt.minisig",
		"aura-release-v1 repo=",
		"tag=server-latest",
		"profile=${PROFILE}",
		"timestamp=",
	} {
		if !strings.Contains(serverRelease, needle) {
			t.Errorf(".github/workflows/server-release.yml missing %q", needle)
		}
	}

	for _, needle := range []string{
		"AURA_SERVER_MINISIGN_KEY",
		"AURA_SERVER_MINISIGN_PUBKEY",
		"AURA_SERVER_MINISIGN_PUBKEY secret is required",
		"AURA_MINISIGN_KEY_FILE",
		"minisign",
	} {
		if !strings.Contains(releaseWorkflow, needle) {
			t.Errorf(".github/workflows/release.yml missing %q", needle)
		}
	}

	for _, needle := range []string{
		"buildProfile=native-linux",
		"buildCapabilities=" + requiredCaps,
		"pinnedReleasePubKeyB64",
		"cmd: cosign",
		"cmd: minisign",
		"${artifact}.minisig",
		"aura-release-v1 repo=anggasct/aura tag={{ .Tag }} version={{ .Version }} commit={{ .FullCommit }} profile=native-linux timestamp={{ .Timestamp }}",
	} {
		if !strings.Contains(goreleaser, needle) {
			t.Errorf(".goreleaser.yaml missing %q", needle)
		}
	}
}
