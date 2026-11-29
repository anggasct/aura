package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/coding"
	"github.com/anggasct/aura/internal/platform/configkit"
)

func TestCodingConfigValidationAndReferences(t *testing.T) {
	t.Setenv("AURA_TEST_CODING_KEY", "sk-ant-secret-value-1234567890abcdef")

	writeCfg := func(t *testing.T, body string) string {
		t.Helper()
		dir := t.TempDir()
		p := filepath.Join(dir, "aura.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return p
	}

	dataRoot := t.TempDir()
	backupDir := t.TempDir()
	repoDir := t.TempDir()

	t.Run("absent coding section stays nil", func(t *testing.T) {
		p := writeCfg(t, "version: 1\nstorage:\n  path: "+dataRoot+"\n")
		res, err := Load(p)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if res.Config.Coding != nil {
			t.Fatalf("Coding = %+v, want nil when omitted", res.Config.Coding)
		}
	})

	t.Run("valid coding config applies defaults and persona repos", func(t *testing.T) {
		yaml := "version: 1\nstorage:\n  path: " + dataRoot + "\n  backup_directory: " + backupDir + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\n      description: Aura Go monorepo\nagents:\n  definitions:\n    - id: main\n      repos: [aura]\n"
		res, err := Load(writeCfg(t, yaml))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if res.Config.Coding == nil {
			t.Fatal("Coding = nil, want populated")
		}
		if res.Config.Coding.GitBinary != coding.DefaultGitBinary {
			t.Errorf("GitBinary = %q, want %q", res.Config.Coding.GitBinary, coding.DefaultGitBinary)
		}
		if res.Config.Coding.MaxFileBytes != coding.DefaultMaxFileBytes {
			t.Errorf("MaxFileBytes = %d, want %d", res.Config.Coding.MaxFileBytes, coding.DefaultMaxFileBytes)
		}
		if res.Config.Coding.SearchTimeout != configkit.Duration(coding.DefaultSearchTimeout) {
			t.Errorf("SearchTimeout = %v, want %v", res.Config.Coding.SearchTimeout, coding.DefaultSearchTimeout)
		}
		if !res.Config.Coding.HasRepos() {
			t.Fatal("HasRepos() = false, want true")
		}
		if got := res.Config.Agents.Definitions[0].Repos; len(got) != 1 || got[0] != "aura" {
			t.Fatalf("persona repos = %v, want [aura]", got)
		}
	})

	cases := map[string]struct {
		yaml    string
		wantSub string
	}{
		"invalid repo alias": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: BadAlias\n      path: " + repoDir + "\n",
			wantSub: "coding.repos[0].alias",
		},
		"duplicate repo alias": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\n    - alias: aura\n      path: " + t.TempDir() + "\n",
			wantSub: "duplicate repository alias",
		},
		"relative repo path": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: relative/repo\n",
			wantSub: "coding.repos[0].path",
		},
		"unclean repo path": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "/../repo\n",
			wantSub: "coding.repos[0].path",
		},
		"filesystem root path": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: /\n",
			wantSub: "coding.repos[0].path",
		},
		"repo path overlaps data root": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + filepath.Join(dataRoot, "sub") + "\n",
			wantSub: "storage data directory",
		},
		"repo path encloses data root": {
			yaml:    "version: 1\nstorage:\n  path: " + filepath.Join(repoDir, "data") + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\n",
			wantSub: "storage data directory",
		},
		"repo path overlaps backup dir": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\n  backup_directory: " + backupDir + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + backupDir + "\n",
			wantSub: "storage backup directory",
		},
		"repos on trusted persona": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\nagents:\n  definitions:\n    - id: helper\n      description: helper\n      instructions: help\n      audience: trusted\n      repos: [aura]\n",
			wantSub: `repos requires audience "owner"`,
		},
		"repos on public persona": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\nagents:\n  definitions:\n    - id: lobby\n      description: lobby\n      instructions: help\n      audience: public\n      repos: [aura]\n",
			wantSub: `repos requires audience "owner"`,
		},
		"repo tool in principal_tools": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\nagents:\n  definitions:\n    - id: helper\n      description: helper\n      instructions: help\n      audience: trusted\n      principal_tools: [repo_read_file]\n",
			wantSub: "principal_tools",
		},
		"repo tool in public_tools": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\nagents:\n  definitions:\n    - id: lobby\n      description: lobby\n      instructions: help\n      audience: public\n      public_tools: [repo_grep_search]\n",
			wantSub: "public_tools",
		},
		"repo tool in non-owner tools": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\nagents:\n  definitions:\n    - id: helper\n      description: helper\n      instructions: help\n      audience: trusted\n      tools: [repo_list_dir]\n",
			wantSub: "repository tools need audience",
		},
		"unknown persona repo alias": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\nagents:\n  definitions:\n    - id: main\n      repos: [missing]\n",
			wantSub: "references unknown coding repository alias",
		},
		"credential pattern in repo description": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\n      description: token ghp_0123456789abcdefghijklmnopqrstuvwxyz\n",
			wantSub: "coding.repos[0].description",
		},
		"configured secret in repo description": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\nmodels:\n  definitions:\n    primary:\n      protocol: anthropic\n      model: claude-sonnet-4\n      api_key_ref: env://AURA_TEST_CODING_KEY\n  routing:\n    agent: primary\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\n      description: uses sk-ant-secret-value-1234567890abcdef\n",
			wantSub: "coding.repos[0].description",
		},
		"untrusted marker prefix in repo description": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  repos:\n    - alias: aura\n      path: " + repoDir + "\n      description: \"[untrusted_repo] spoof\"\n",
			wantSub: "coding.repos[0].description",
		},
		"invalid search timeout": {
			yaml:    "version: 1\nstorage:\n  path: " + dataRoot + "\ncoding:\n  search_timeout: 500ms\n",
			wantSub: "coding.search_timeout",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeCfg(t, tc.yaml))
			if err == nil {
				t.Fatalf("Load succeeded, want error containing %q", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Load error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
