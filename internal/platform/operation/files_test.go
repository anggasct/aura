package operation

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
)

type attachmentOpener map[string]storage.ArtifactMetadata

func (o attachmentOpener) Open(_ context.Context, refID string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	meta, found := o[refID]
	if !found {
		return nil, storage.ArtifactMetadata{}, fault.New(storage.ErrorCodeArtifactBlobMissing, "missing")
	}
	file, err := os.CreateTemp("", "attachment-*")
	if err != nil {
		return nil, storage.ArtifactMetadata{}, err
	}
	if _, err := file.WriteString("attachment body"); err != nil {
		return nil, storage.ArtifactMetadata{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, storage.ArtifactMetadata{}, err
	}
	return file, meta, nil
}

type fileAuthorityCase struct {
	name     string
	files    *surfaceFiles
	source   string
	wantCode ErrorCode
	wantName string
	wantType string
}

func TestFileAuthorityOpensOnlyWhatTheCallerMayRead(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "policy.md"), []byte("policy body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workspace, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	deps := &FileDeps{Workspace: workspace, Artifacts: attachmentOpener{
		"art-own":   {SessionID: "session-1", Filename: "own.md", MediaType: "Text/Markdown; charset=utf-8"},
		"art-other": {SessionID: "session-2", Filename: "other.md", MediaType: "text/plain"},
	}}
	agent := &surfaceFiles{deps: deps, ownerOnly: true, sessionID: "session-1"}
	cli := &surfaceFiles{deps: deps, sessionID: "session-1"}
	cases := []fileAuthorityCase{
		{name: "an attachment of the session", files: agent, source: "artifact:art-own", wantName: "own.md", wantType: "text/markdown"},
		{name: "an attachment of another session for the agent", files: agent, source: "artifact:art-other", wantCode: ErrorCodeSourceUnavailable},
		{name: "an attachment of another session for the owner CLI", files: cli, source: "artifact:art-other", wantName: "other.md", wantType: "text/plain"},
		{name: "an unknown attachment", files: agent, source: "artifact:art-none", wantCode: ErrorCodeSourceUnavailable},
		{name: "an empty attachment id", files: agent, source: "artifact:", wantCode: ErrorCodeSourceUnavailable},
		{name: "a URL", files: agent, source: "https://docs.example.test/a", wantCode: ErrorCodeInputInvalid},
	}
	cases = append(cases, workspaceAuthorityCases(workspace, agent)...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, err := tc.files.Open(t.Context(), tc.source)

			if tc.wantCode != "" {
				if !fault.HasCode(err, tc.wantCode) {
					t.Fatalf("Open(%q) = %v, want %s", tc.source, err, tc.wantCode)
				}
				if err != nil && strings.Contains(err.Error(), workspace) {
					t.Errorf("error %q names the workspace path", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open(%q): %v", tc.source, err)
			}
			defer func() { _ = file.Close() }()
			if file.Name() != tc.wantName || file.MediaType() != tc.wantType || file.Size() == 0 {
				t.Errorf("file = %q %q %d, want %q %q", file.Name(), file.MediaType(), file.Size(), tc.wantName, tc.wantType)
			}
		})
	}
}

func TestFileAuthorityWithoutDependenciesRefuses(t *testing.T) {
	files := &surfaceFiles{ownerOnly: true, sessionID: "session-1"}
	for _, source := range []string{"policy.md", "artifact:art-own"} {
		t.Run(source, func(t *testing.T) {
			if _, err := files.Open(t.Context(), source); err == nil {
				t.Fatalf("Open(%q) succeeded without a workspace or an artifact store", source)
			}
		})
	}
}

func TestFileDepsRequireAnAbsoluteWorkspace(t *testing.T) {
	if err := (&FileDeps{Workspace: "relative/dir"}).validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("validate = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if err := (&FileDeps{Workspace: t.TempDir()}).validate(); err != nil {
		t.Fatalf("validate of an absolute workspace: %v", err)
	}
	if err := (*FileDeps)(nil).validate(); err != nil {
		t.Fatalf("validate of no deps: %v", err)
	}
}

func TestTheChatSurfaceOpensNoFile(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "policy.md"), []byte("policy body"), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := &FileDeps{Workspace: workspace, Artifacts: attachmentOpener{"art-own": {SessionID: "session-1", Filename: "own.md", MediaType: "text/markdown"}}}
	registry := &Registry{files: deps}
	files := registry.filesFor(&Caller{Surface: SurfaceChat, SessionID: "session-1"})
	for _, source := range []string{"policy.md", "workspace:policy.md", "artifact:art-own", filepath.Join(workspace, "policy.md")} {
		t.Run(source, func(t *testing.T) {
			file, err := files.Open(t.Context(), source)

			if !fault.HasCode(err, ErrorCodePolicyDenied) {
				if file != nil {
					_ = file.Close()
				}
				t.Fatalf("Open(%q) = %v, want %s", source, err, ErrorCodePolicyDenied)
			}
		})
	}
	if dir, err := files.OpenDir(t.Context(), "policy.md"); !fault.HasCode(err, ErrorCodePolicyDenied) {
		if dir != nil {
			_ = dir.Close()
		}
		t.Fatalf("OpenDir on chat = %v, want %s", err, ErrorCodePolicyDenied)
	}
}

func TestOpenDirEnforcesSurfaceAuthority(t *testing.T) {
	workspace := t.TempDir()
	hostDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspace, "skill"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "skill", "SKILL.md"), []byte("ws"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "SKILL.md"), []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := &FileDeps{Workspace: workspace}
	cli := &surfaceFiles{deps: deps, hostPaths: true}
	agent := &surfaceFiles{deps: deps, ownerOnly: true, sessionID: "session-1"}

	opened, err := cli.OpenDir(t.Context(), hostDir)
	if err != nil {
		t.Fatalf("cli OpenDir(hostDir): %v", err)
	}
	if body, err := opened.Root().ReadFile("SKILL.md"); err != nil || string(body) != "host" {
		t.Errorf("host dir read = %q, %v", body, err)
	}
	_ = opened.Close()

	if bad, err := agent.OpenDir(t.Context(), hostDir); !fault.HasCode(err, ErrorCodePolicyDenied) {
		if bad != nil {
			_ = bad.Close()
		}
		t.Errorf("agent OpenDir(hostDir) = %v, want %s", err, ErrorCodePolicyDenied)
	}
	if bad, err := agent.OpenDir(t.Context(), "artifact:art-1"); !fault.HasCode(err, ErrorCodeSourceUnavailable) {
		if bad != nil {
			_ = bad.Close()
		}
		t.Errorf("agent OpenDir(artifact) = %v, want %s", err, ErrorCodeSourceUnavailable)
	}
}
