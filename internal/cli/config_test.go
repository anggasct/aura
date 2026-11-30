package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigCheckReportsOKAndFailures(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AURA_CONFIG", "")
	twoProblems := filepath.Join(t.TempDir(), "two.yaml")
	if err := os.WriteFile(twoProblems, []byte("version: 1\nserver:\n  typo: true\nlogging:\n  other: true\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "absent", "config.yaml")
	nestedRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(nestedRoot, "nested.yaml")
	data := filepath.Join(nestedRoot, "data")
	workspace := filepath.Join(data, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("version: 1\ntools:\n  workspace: "+workspace+"\nstorage:\n  path: "+data+"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cases := []struct {
		name     string
		path     string
		wantCode int
		wantOut  string
		wantErr  []string
	}{
		{name: "valid", path: "../../testdata/config/valid.yaml", wantCode: 0, wantOut: "config ok: valid.yaml\n"},
		{name: "invalid", path: twoProblems, wantCode: 1, wantErr: []string{"server.typo (line 3, column 3): config_unknown_key", "logging.other (line 5, column 3): config_unknown_key"}},
		{name: "workspace inside the data directory", path: nested, wantCode: 1, wantErr: []string{"tools.workspace (line 3, column 14): config_invalid", workspace, data, "set tools.workspace to a directory outside the data directory"}},
		{name: "explicit path missing", path: missing, wantCode: 1, wantErr: []string{"file not found: " + missing}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"config", "check", "--config", tc.path}
			out, err := execute(t, args...)
			if code := exitCodeOf(t, args...); code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (err %v)", code, tc.wantCode, err)
			}
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("config check: %v", err)
				}
				if !strings.Contains(out, tc.wantOut) {
					t.Fatalf("output = %q, want it to contain %q", out, tc.wantOut)
				}
				return
			}
			if err == nil {
				t.Fatal("config check succeeded, want a failure")
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error missing %q:\n%v", want, err)
				}
			}
		})
	}

	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an explicit missing path was created: stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory of an explicit missing path was created: stat err = %v", err)
	}
}

func TestConfigInitEndToEndAndExitCodes(t *testing.T) {
	home := t.TempDir()
	xdgConfig := filepath.Join(home, "xdg-config")
	xdgData := filepath.Join(home, "xdg-data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("ANTHROPIC_API_KEY", "")

	outDir := t.TempDir()
	for _, profile := range []string{"minimal", "full"} {
		t.Run("roundtrip_"+profile, func(t *testing.T) {
			dest := filepath.Join(outDir, profile+".yaml")
			out, err := execute(t, "config", "init", "--out", dest, "--profile", profile, "--json")
			if err != nil {
				t.Fatalf("config init (%s): %v", profile, err)
			}
			var payload struct {
				Path         string `json:"path"`
				Profile      string `json:"profile"`
				BytesWritten int64  `json:"bytes_written"`
				Overwritten  bool   `json:"overwritten"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("unmarshal --json output %q: %v", out, err)
			}
			if payload.Path != dest || payload.Profile != profile || payload.BytesWritten <= 0 || payload.Overwritten {
				t.Fatalf("unexpected json payload: %+v", payload)
			}
			checkOut, err := execute(t, "config", "check", "--config", dest)
			if err != nil {
				t.Fatalf("config check (%s): %v", profile, err)
			}
			if !strings.Contains(checkOut, "config ok: "+profile+".yaml") {
				t.Fatalf("check output = %q, want config ok", checkOut)
			}
		})
	}

	if _, err := os.Stat(filepath.Join(xdgConfig, "aura", "config.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config init --out unexpectedly created default config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(xdgData, "aura")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config init --out unexpectedly created data directory: %v", err)
	}

	viaFlag := filepath.Join(outDir, "via-flag.yaml")
	if _, err := execute(t, "config", "init", "--config", viaFlag); err != nil {
		t.Fatalf("config init --config: %v", err)
	}
	if _, err := os.Stat(viaFlag); err != nil {
		t.Fatalf("expected file at --config path: %v", err)
	}

	viaEnv := filepath.Join(outDir, "via-env.yaml")
	t.Setenv("AURA_CONFIG", viaEnv)
	if _, err := execute(t, "config", "init"); err != nil {
		t.Fatalf("config init via AURA_CONFIG: %v", err)
	}
	if _, err := os.Stat(viaEnv); err != nil {
		t.Fatalf("expected file at AURA_CONFIG path: %v", err)
	}

	precOut := filepath.Join(outDir, "prec-out.yaml")
	precCfg := filepath.Join(outDir, "prec-cfg.yaml")
	precEnv := filepath.Join(outDir, "prec-env.yaml")
	t.Setenv("AURA_CONFIG", precEnv)
	if _, err := execute(t, "config", "init", "--out", precOut, "--config", precCfg); err != nil {
		t.Fatalf("config init precedence (--out > --config > AURA_CONFIG): %v", err)
	}
	if _, err := os.Stat(precOut); err != nil {
		t.Fatalf("expected --out to win over --config and AURA_CONFIG: %v", err)
	}
	if _, err := os.Stat(precCfg); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--config should not be written when --out is set: %v", err)
	}
	if _, err := os.Stat(precEnv); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("AURA_CONFIG should not be written when --out is set: %v", err)
	}

	if _, err := execute(t, "config", "init", "--config", precCfg); err != nil {
		t.Fatalf("config init precedence (--config > AURA_CONFIG): %v", err)
	}
	if _, err := os.Stat(precCfg); err != nil {
		t.Fatalf("expected --config to win over AURA_CONFIG: %v", err)
	}
	if _, err := os.Stat(precEnv); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("AURA_CONFIG should not be written when --config is set: %v", err)
	}
	t.Setenv("AURA_CONFIG", "")

	defaultDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("os.UserConfigDir: %v", err)
	}
	defaultPath := filepath.Join(defaultDir, "aura", "config.yaml")
	if _, err := execute(t, "config", "init"); err != nil {
		t.Fatalf("config init default fallback: %v", err)
	}
	if _, err := os.Stat(defaultPath); err != nil {
		t.Fatalf("expected file at default UserConfigDir path %s: %v", defaultPath, err)
	}

	sentinel := []byte("version: 1\n# keep\n")
	if err := os.WriteFile(viaFlag, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := exitCodeOf(t, "config", "init", "--out", viaFlag); code != 1 {
		t.Fatalf("no-clobber exit code = %d, want 1", code)
	}
	gotAfterNoClobber, err := os.ReadFile(viaFlag)
	if err != nil || !bytes.Equal(gotAfterNoClobber, sentinel) {
		t.Fatalf("existing file modified on no-clobber failure")
	}
	if code := exitCodeOf(t, "config", "init", "--out", viaFlag, "--overwrite"); code != 0 {
		t.Fatalf("overwrite exit code = %d, want 0", code)
	}

	linkPath := filepath.Join(outDir, "symlink.yaml")
	if err := os.Symlink(viaFlag, linkPath); err != nil {
		t.Fatal(err)
	}
	if code := exitCodeOf(t, "config", "init", "--out", linkPath, "--overwrite"); code != 1 {
		t.Fatalf("symlink overwrite exit code = %d, want 1", code)
	}

	if code := exitCodeOf(t, "config", "init", "--out", filepath.Join(outDir, "bad.yaml"), "--profile", "unknown"); code != 2 {
		t.Fatalf("invalid --profile exit code = %d, want 2", code)
	}
	if code := exitCodeOf(t, "config", "init", "--out", ""); code != 2 {
		t.Fatalf("empty --out exit code = %d, want 2", code)
	}
	if code := exitCodeOf(t, "config", "init", "--out", outDir+"/"); code != 2 {
		t.Fatalf("trailing-slash --out exit code = %d, want 2", code)
	}
}
