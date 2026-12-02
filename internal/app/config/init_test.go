package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestStarterTemplatesValidateUnderCoreAndExecLinuxProfiles(t *testing.T) {
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("ANTHROPIC_API_KEY", "")

	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	coreBuild, err := capability.ParseBuild(string(capability.ProfileCore), "", "linux")
	if err != nil {
		t.Fatalf("ParseBuild(core): %v", err)
	}
	execBuild, err := capability.ParseBuild(string(capability.ProfileExecLinux), "exec-linux", "linux")
	if err != nil {
		t.Fatalf("ParseBuild(exec-linux): %v", err)
	}

	for _, profile := range []string{InitProfileMinimal, InitProfileFull} {
		t.Run(profile, func(t *testing.T) {
			data, err := RenderStarterConfig(profile)
			if err != nil {
				t.Fatalf("RenderStarterConfig(%s): %v", profile, err)
			}
			if secret.ContainsCredentialPattern(string(data)) {
				t.Fatalf("%s template contains a credential pattern", profile)
			}
			out := filepath.Join(t.TempDir(), profile+".yaml")
			if err := os.WriteFile(out, data, 0o600); err != nil {
				t.Fatalf("write template: %v", err)
			}
			if _, err := LoadWithOptions(out, LoadOptions{Build: coreBuild, Registry: registry}); err != nil {
				t.Fatalf("LoadWithOptions(%s, core): %v", profile, err)
			}
			if _, err := LoadWithOptions(out, LoadOptions{
				Build:        execBuild,
				Registry:     registry,
				Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true},
			}); err != nil {
				t.Fatalf("LoadWithOptions(%s, exec-linux): %v", profile, err)
			}
		})
	}

	if _, err := RenderStarterConfig("bogus"); !fault.HasCode(err, ErrorCodeInvalidInitInput) {
		t.Fatalf("RenderStarterConfig(bogus) = %v, want %s", err, ErrorCodeInvalidInitInput)
	}

	for _, profile := range []string{InitProfileMinimal, InitProfileFull} {
		t.Run("uncommented_"+profile, func(t *testing.T) {
			data, err := RenderStarterConfig(profile)
			if err != nil {
				t.Fatalf("RenderStarterConfig(%s): %v", profile, err)
			}
			uncommented := uncommentYAMLConfigSnippets(string(data))
			out := filepath.Join(t.TempDir(), profile+"-uncommented.yaml")
			if err := os.WriteFile(out, []byte(uncommented), 0o600); err != nil {
				t.Fatalf("write uncommented template: %v", err)
			}
			if _, err := LoadWithOptions(out, LoadOptions{
				Build:        execBuild,
				Registry:     registry,
				Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true},
			}); err != nil {
				t.Fatalf("LoadWithOptions(uncommented %s, exec-linux): %v", profile, err)
			}
		})
	}
}

func TestDeployExampleValidatesUnderCoreAndExecLinuxProfiles(t *testing.T) {
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("AURA_BRAVE_API_KEY", "")
	t.Setenv("AURA_TAVILY_API_KEY", "")

	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	coreBuild, err := capability.ParseBuild(string(capability.ProfileCore), "", "linux")
	if err != nil {
		t.Fatalf("ParseBuild(core): %v", err)
	}
	execBuild, err := capability.ParseBuild(string(capability.ProfileExecLinux), "exec-linux", "linux")
	if err != nil {
		t.Fatalf("ParseBuild(exec-linux): %v", err)
	}

	examplePath := filepath.Join("..", "..", "..", "deploy", "aura.example.yaml")
	data, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("read deploy/aura.example.yaml: %v", err)
	}
	if secret.ContainsCredentialPattern(string(data)) {
		t.Fatal("deploy/aura.example.yaml contains a credential pattern")
	}

	if _, err := LoadWithOptions(examplePath, LoadOptions{Build: coreBuild, Registry: registry}); err != nil {
		t.Fatalf("LoadWithOptions(aura.example.yaml, core): %v", err)
	}
	if _, err := LoadWithOptions(examplePath, LoadOptions{
		Build:        execBuild,
		Registry:     registry,
		Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true},
	}); err != nil {
		t.Fatalf("LoadWithOptions(aura.example.yaml, exec-linux): %v", err)
	}

	uncommented := uncommentYAMLConfigSnippets(string(data))
	out := filepath.Join(t.TempDir(), "aura.example.uncommented.yaml")
	if err := os.WriteFile(out, []byte(uncommented), 0o600); err != nil {
		t.Fatalf("write uncommented example: %v", err)
	}
	if _, err := LoadWithOptions(out, LoadOptions{
		Build:        execBuild,
		Registry:     registry,
		Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true},
	}); err != nil {
		t.Fatalf("LoadWithOptions(uncommented aura.example.yaml, exec-linux): %v", err)
	}
}

func uncommentYAMLConfigSnippets(raw string) string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		idx := strings.Index(line, "# ")
		if idx >= 0 && strings.TrimSpace(line[:idx]) == "" {
			candidate := line[idx+2:]
			trimmed := strings.TrimSpace(candidate)
			key, _, hasColon := strings.Cut(trimmed, ":")
			isYAMLKey := hasColon && key != "" && key[0] >= 'a' && key[0] <= 'z' && !strings.ContainsAny(key, " \t")
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") && (strings.HasPrefix(trimmed, "- ") || isYAMLKey) {
				out = append(out, line[:idx]+candidate)
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func TestWriteStarterConfigHardeningAndNoClobber(t *testing.T) {
	base := t.TempDir()
	nestedDir := filepath.Join(base, "sub1", "sub2")
	target := filepath.Join(nestedDir, "config.yaml")

	res, err := WriteStarterConfig(target, InitProfileMinimal, false)
	if err != nil {
		t.Fatalf("WriteStarterConfig: %v", err)
	}
	if res.Path != target || res.Profile != InitProfileMinimal || res.BytesWritten <= 0 || res.Overwritten {
		t.Fatalf("unexpected InitResult: %+v", res)
	}
	dirInfo, err := os.Stat(nestedDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("parent dir perm = %v (err %v), want 0700", dirInfo.Mode().Perm(), err)
	}
	fileInfo, err := os.Stat(target)
	if err != nil || fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("config file perm = %v (err %v), want 0600", fileInfo.Mode().Perm(), err)
	}

	sentinel := []byte("version: 1\n# custom sentinel\n")
	if err := os.WriteFile(target, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteStarterConfig(target, InitProfileFull, false); !fault.HasCode(err, ErrorCodeConfigExists) {
		t.Fatalf("no-clobber WriteStarterConfig = %v, want %s", err, ErrorCodeConfigExists)
	}
	afterNoClobber, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(afterNoClobber, sentinel) {
		t.Fatalf("existing file mutated on no-clobber failure")
	}

	overRes, err := WriteStarterConfig(target, InitProfileFull, true)
	if err != nil {
		t.Fatalf("overwrite WriteStarterConfig: %v", err)
	}
	if !overRes.Overwritten || overRes.Profile != InitProfileFull {
		t.Fatalf("overwrite result = %+v", overRes)
	}

	relDir := t.TempDir()
	t.Chdir(relDir)
	relRes, err := WriteStarterConfig("aura-rel.yaml", InitProfileMinimal, false)
	if err != nil {
		t.Fatalf("relative WriteStarterConfig: %v", err)
	}
	if !filepath.IsAbs(relRes.Path) || filepath.Base(relRes.Path) != "aura-rel.yaml" {
		t.Fatalf("relative path not normalized: %q", relRes.Path)
	}

	symlinkTarget := filepath.Join(base, "link.yaml")
	if err := os.Symlink(target, symlinkTarget); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteStarterConfig(symlinkTarget, InitProfileMinimal, true); err == nil {
		t.Fatal("symlink destination must be refused even with overwrite=true")
	}

	dirTarget := filepath.Join(base, "as-dir")
	if err := os.Mkdir(dirTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteStarterConfig(dirTarget, InitProfileMinimal, true); err == nil {
		t.Fatal("directory destination must be refused even with overwrite=true")
	}

	if runtime.GOOS != "windows" {
		fifoTarget := filepath.Join(base, "pipe.yaml")
		if err := syscall.Mkfifo(fifoTarget, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteStarterConfig(fifoTarget, InitProfileMinimal, true); err == nil {
			t.Fatal("FIFO destination must be refused even with overwrite=true")
		}
	}

	realParent := filepath.Join(base, "real-parent")
	if err := os.Mkdir(realParent, 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkParent := filepath.Join(base, "symlink-parent")
	if err := os.Symlink(realParent, symlinkParent); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteStarterConfig(filepath.Join(symlinkParent, "config.yaml"), InitProfileMinimal, false); err == nil {
		t.Fatal("direct symlink parent directory must be refused")
	}
	if _, err := WriteStarterConfig(filepath.Join(symlinkParent, "child", "config.yaml"), InitProfileMinimal, false); err == nil {
		t.Fatal("ancestor symlink parent directory must be refused")
	}

	for _, bad := range []string{"", "   ", "bad\x00path.yaml", filepath.Join(base, "dir") + "/", ".", ".."} {
		if _, err := WriteStarterConfig(bad, InitProfileMinimal, false); !fault.HasCode(err, ErrorCodeInvalidInitInput) {
			t.Fatalf("WriteStarterConfig(%q) = %v, want %s", bad, err, ErrorCodeInvalidInitInput)
		}
	}

	entries, err := os.ReadDir(nestedDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".aura-config-init-") {
			t.Fatalf("leftover temp file %s", ent.Name())
		}
	}
}
