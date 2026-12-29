package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestFormatSandboxStatusAvailable(t *testing.T) {
	t.Parallel()
	all := sandbox.Primitives{UserNamespace: true, PidNamespace: true, Seccomp: true, CgroupV2: true, Landlock: true, ProcessGroups: true}
	text, available := formatSandboxStatus(all, nil)
	if !available || text != "sandbox: available" {
		t.Fatalf("got %q available=%v", text, available)
	}
}

func TestFormatSandboxStatusNamesMissing(t *testing.T) {
	t.Parallel()
	partial := sandbox.Primitives{ProcessGroups: true}
	text, available := formatSandboxStatus(partial, nil)
	if available {
		t.Fatal("want unavailable")
	}
	for _, want := range []string{"cgroup_v2", "landlock", "seccomp", "user_namespace"} {
		if !strings.Contains(text, want) {
			t.Errorf("status %q missing primitive %q", text, want)
		}
	}
	if strings.Contains(text, "process_groups") {
		t.Errorf("status should not list a present primitive:\n%s", text)
	}
}

func TestFormatSandboxStatusReasonOnProbeError(t *testing.T) {
	t.Parallel()
	text, available := formatSandboxStatus(sandbox.Primitives{}, errors.New("sandbox requires Linux"))
	if available || !strings.Contains(text, "sandbox requires Linux") {
		t.Fatalf("got %q available=%v", text, available)
	}
}

func TestStatusCmdReportsMissingPrimitive(t *testing.T) {
	t.Parallel()
	negotiate := func() (sandbox.Primitives, error) {
		return sandbox.Primitives{ProcessGroups: true}, nil
	}
	cmd := newStatusCmdForTest(t, negotiate, false)
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.RunE(cmd, nil); err == nil {
		t.Fatal("want error when sandbox unavailable")
	}
	if !strings.Contains(out.String(), "user_namespace") {
		t.Errorf("output missing primitive name:\n%s", out.String())
	}
}

func TestStatusCmdAvailableExitsClean(t *testing.T) {
	t.Parallel()
	negotiate := func() (sandbox.Primitives, error) {
		return sandbox.Primitives{UserNamespace: true, PidNamespace: true, Seccomp: true, CgroupV2: true, Landlock: true, ProcessGroups: true}, nil
	}
	cmd := newStatusCmdForTest(t, negotiate, true)
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("RunE: %v", err)
	}
	if !strings.Contains(out.String(), "sandbox: available") {
		t.Errorf("output=%q", out.String())
	}
}

func newStatusCmdForTest(t *testing.T, negotiate func() (sandbox.Primitives, error), healthyStorage bool) *cobra.Command {
	t.Helper()
	dataRoot := t.TempDir()
	if healthyStorage {
		seedHealthyStorage(t, dataRoot)
	}
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	ignoreHostDiskHeadroom(&cfg)
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(t.Context())
	cmd.RunE = func(c *cobra.Command, _ []string) error {
		return runStatus(c, &cfg, capability.Report{}, negotiate, true, false, pinnedProcessProbe)
	}
	return cmd
}

func ignoreHostDiskHeadroom(cfg *appconfig.Config) {
	cfg.Health.DiskWarningPercent = 0
	cfg.Health.DiskCriticalPercent = 0
	cfg.Health.DiskCriticalFloorBytes = 0
}

func pinnedProcessProbe() (health.ProcessStatus, bool) {
	return health.ProcessStatus{FDsOpen: 10, FDsLimit: 4096, MemoryUsedBytes: 1 << 20, MemoryLimitBytes: 1 << 30, MemoryLimitKnown: true}, true
}

func seedStorageIfAbsent(t testing.TB, storagePath string) {
	t.Helper()
	if strings.TrimSpace(storagePath) == "" {
		return
	}
	dbPath := filepath.Join(storagePath, liveDatabaseFilename)
	if _, err := os.Stat(dbPath); err == nil {
		return
	}
	sqlitetest.Seed(t, dbPath, Schemas()...)
}

func seedOptionsStorage(t testing.TB, opts *Options) {
	t.Helper()
	if opts == nil || opts.Config == nil || opts.Config.Config == nil {
		return
	}
	seedStorageIfAbsent(t, opts.Config.Config.Storage.Path)
}

func seedConfiguredStorage(t *testing.T, configPath string) {
	t.Helper()
	loaded, err := appconfig.Load(configPath)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	if loaded.Config.Storage.Path == "" {
		return
	}
	dbPath, _, _, err := storagePaths(loaded.Config)
	if err != nil {
		t.Fatalf("storagePaths: %v", err)
	}
	if _, err := os.Stat(dbPath); err == nil {
		return
	}
	sqlitetest.Seed(t, dbPath, Schemas()...)
}

func seedHealthyStorage(t *testing.T, dataRoot string) {
	t.Helper()
	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(t.Context(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	backups := filepath.Join(dataRoot, "backups")
	if err := os.MkdirAll(filepath.Join(backups, "latest"), 0o700); err != nil {
		t.Fatalf("seed backup: %v", err)
	}
}

func TestStatusOfflineDeterministicOutputAndExitCodes(t *testing.T) {
	t.Parallel()
	negotiate := func() (sandbox.Primitives, error) {
		return sandbox.Primitives{UserNamespace: true, PidNamespace: true, Seccomp: true, CgroupV2: true, Landlock: true, ProcessGroups: true}, nil
	}
	cmd := newStatusCmdForTest(t, negotiate, false)
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := cmd.RunE(cmd, nil)
	if code, ok := clikit.ExitCodeOf(err); !ok || code != exitCritical {
		t.Fatalf("RunE err = %v, want critical exit (no db, no backup)", err)
	}
	text := out.String()
	if !strings.Contains(text, "live: unreachable") {
		t.Errorf("offline output must label live unreachable:\n%s", text)
	}
	if !strings.Contains(text, "critical backup backup_missing") {
		t.Errorf("backup finding missing:\n%s", text)
	}
}

func TestStatusJSONEncodesContract(t *testing.T) {
	t.Parallel()
	negotiate := func() (sandbox.Primitives, error) {
		return sandbox.Primitives{UserNamespace: true, PidNamespace: true, Seccomp: true, CgroupV2: true, Landlock: true, ProcessGroups: true}, nil
	}
	dataRoot := t.TempDir()
	seedHealthyStorage(t, dataRoot)
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	ignoreHostDiskHeadroom(&cfg)
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runStatus(cmd, &cfg, capability.Report{}, negotiate, true, true, pinnedProcessProbe); err != nil {
		t.Fatalf("runStatus json: %v", err)
	}
	var decoded struct {
		Status   string `json:"status"`
		Severity string `json:"severity"`
		Live     struct {
			Reachable bool `json:"reachable"`
		} `json:"live"`
		Findings []struct {
			ID       string `json:"id"`
			Severity string `json:"severity"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("decode json output: %v\n%s", err, out.String())
	}
	if decoded.Status != "up" || decoded.Severity != "info" {
		t.Errorf("status = %s/%s, want up/info", decoded.Status, decoded.Severity)
	}
	if decoded.Live.Reachable {
		t.Error("offline json must report live unreachable")
	}
	if len(decoded.Findings) != 8 {
		t.Fatalf("findings = %d, want 8 (migration, backup, storage intake, disk, sandbox, capability, process, provider): %v", len(decoded.Findings), decoded.Findings)
	}
	for _, f := range decoded.Findings {
		if f.ID == "" || f.Severity == "" {
			t.Errorf("finding lacks id/severity: %+v", f)
		}
	}
}

func TestDoctorFiltersByCheck(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	seedHealthyStorage(t, dataRoot)
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}
	negotiate := func() (sandbox.Primitives, error) {
		return sandbox.Primitives{UserNamespace: true, PidNamespace: true, Seccomp: true, CgroupV2: true, Landlock: true, ProcessGroups: true}, nil
	}
	registry, err := buildHealthRegistry(&cfg, nil, sandboxSupport(negotiate), pinnedProcessProbe)
	if err != nil {
		t.Fatalf("buildHealthRegistry: %v", err)
	}
	findings := registry.Evaluate(t.Context())
	filtered := filterFindingsByCheck(findings, "backup")
	if len(filtered) != 1 {
		t.Fatalf("filtered = %d, want 1: %+v", len(filtered), filtered)
	}
	if filtered[0].Component != "backup" || filtered[0].ID != "backup/ok" {
		t.Fatalf("filtered finding = %+v", filtered[0])
	}
	if len(filterFindingsByCheck(findings, "no-such-check")) != 0 {
		t.Fatal("unknown check id must filter to nothing")
	}
}

func TestDoctorFormatCarriesContractFields(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 24, 10, 0, 0, 0, time.UTC)
	finding := health.Finding{
		ID:          "backup/backup_missing",
		Component:   "backup",
		Scope:       health.ScopeLocal,
		Code:        "backup_missing",
		Status:      health.StatusDown,
		Severity:    health.SeverityCritical,
		Detail:      "no backup found",
		Remediation: health.RemediationRestoreBackup,
		FirstSeen:   now,
		LastSeen:    now,
		CheckedAt:   now,
	}
	text := formatDoctorFinding(&finding)
	for _, want := range []string{"backup/backup_missing", "critical", "remediation: restore-backup", "first_seen:", "last_seen:", "checked_at:"} {
		if !strings.Contains(text, want) {
			t.Errorf("doctor output missing %q:\n%s", want, text)
		}
	}
}

func TestStatusUsesBuiltinCapabilityRegistry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_TOOLS_WORKSPACE", t.TempDir())
	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	statuses := mapCapabilityStatuses(loaded.CapabilityReport)
	names := make([]string, 0, len(statuses))
	for _, s := range statuses {
		names = append(names, s.Name)
	}
	slices.Sort(names)
	want := []string{"browser-linux", "code-interpreter", "desktop-linux", "exec-linux", "matrix-native", "provider-search", "public-web", "voice-native", "workspace-read", "workspace-write"}
	if !slices.Equal(names, want) {
		t.Fatalf("capability statuses = %v, want %v", names, want)
	}
	if loaded.CapabilityStateError != nil {
		t.Fatalf("default build CapabilityStateError = %v, want nil", loaded.CapabilityStateError)
	}
	defaultBuild, err := capability.CurrentBuild()
	if err != nil {
		t.Fatalf("capability.CurrentBuild: %v", err)
	}
	wantCompiled := defaultBuild.CompiledCapabilities()
	for _, s := range statuses {
		expectCompiled := slices.Contains(wantCompiled, s.Name)
		if s.Compiled != expectCompiled {
			t.Fatalf("default build reports %q as compiled=%v, want %v", s.Name, s.Compiled, expectCompiled)
		}
		if s.Available && !s.Enabled {
			t.Fatalf("default build reports available capability %q as enabled=false, want true", s.Name)
		}
		if !s.Available && s.Enabled {
			t.Fatalf("default build reports unavailable capability %q as enabled=true, want false", s.Name)
		}
	}
}

func loadCapabilityConfig(t *testing.T, enabled []string, options appconfig.LoadOptions) appconfig.LoadResult {
	t.Helper()
	dir := t.TempDir()
	dataRoot := t.TempDir()
	seedHealthyStorage(t, dataRoot)
	cfgPath := filepath.Join(dir, "config.yaml")
	content := "version: 1\n" +
		"capabilities:\n  enabled: [" + strings.Join(enabled, ", ") + "]\n" +
		"storage:\n  path: " + dataRoot + "\n" +
		"tools: {}\n" +
		"skills:\n  roots: [" + t.TempDir() + "]\n" +
		"context:\n  recent_complete_turns: 5\n" +
		"profile: {}\n" +
		"children:\n  recovery: interrupt\n" +
		"vision: {}\n" +
		"models:\n  definitions:\n    primary:\n" +
		"      protocol: anthropic_messages\n" +
		"      api_key_ref: env://AURA_TEST_ANTHROPIC_KEY\n" +
		"      model: claude-sonnet-4\n" +
		"      capabilities:\n        context_tokens: 200000\n        tokenizer: anthropic\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if options.Build.Profile() == "" {
		build, err := capability.CurrentBuild()
		if err != nil {
			t.Fatal(err)
		}
		options.Build = build
	}
	loaded, err := appconfig.LoadWithOptions(cfgPath, options)
	if err != nil {
		t.Fatalf("appconfig.LoadWithOptions: %v", err)
	}
	return loaded
}

func statusFromLoadedConfig(t *testing.T, enabled []string, options appconfig.LoadOptions) (*cobra.Command, string, error) {
	t.Helper()
	loaded := loadCapabilityConfig(t, enabled, options)
	ignoreHostDiskHeadroom(loaded.Config)
	cmd := &cobra.Command{Use: "status"}
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetContext(t.Context())
	runErr := runStatus(cmd, loaded.Config, loaded.CapabilityReport, func() (sandbox.Primitives, error) {
		return sandbox.Primitives{UserNamespace: true, PidNamespace: true, Seccomp: true, CgroupV2: true, Landlock: true, ProcessGroups: true}, nil
	}, true, false, pinnedProcessProbe)
	return cmd, out.String(), runErr
}

func TestStatusReportsEnabledCapabilityMissingDependency(t *testing.T) {
	t.Parallel()
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatal(err)
	}
	build, err := capability.ParseBuild("exec-linux", "exec-linux", "linux")
	if err != nil {
		t.Fatal(err)
	}
	_, output, runErr := statusFromLoadedConfig(t, []string{"exec-linux"}, appconfig.LoadOptions{
		Build:        build,
		Registry:     registry,
		Dependencies: capability.Dependencies{},
	})
	code, ok := clikit.ExitCodeOf(runErr)
	if !ok {
		t.Fatalf("runStatus error = %v, want exit code error", runErr)
	}
	if code != exitCritical {
		t.Fatalf("exit code = %d, want %d for a down capability finding", code, exitCritical)
	}
	if !strings.Contains(output, "capability/exec-linux") || !strings.Contains(output, "missing dependency: process-containment") {
		t.Fatalf("status output missing the capability finding:\n%s", output)
	}
}

func TestStatusReportsEnabledCapabilityNotCompiled(t *testing.T) {
	t.Parallel()
	build, err := capability.ParseBuild("core", "", "linux")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_, output, runErr := statusFromLoadedConfig(t, []string{"public-web"}, appconfig.LoadOptions{Build: build, Registry: registry})
	code, ok := clikit.ExitCodeOf(runErr)
	if !ok {
		t.Fatalf("runStatus error = %v, want exit code error", runErr)
	}
	if code != exitCritical {
		t.Fatalf("exit code = %d, want %d for a down capability finding", code, exitCritical)
	}
	if !strings.Contains(output, "capability/public-web") || !strings.Contains(output, "capability_not_compiled") {
		t.Fatalf("status output missing the not-compiled finding:\n%s", output)
	}
}

func TestStatusUnknownCapabilityIsAConfigError(t *testing.T) {
	t.Parallel()
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatal(err)
	}
	build, err := capability.ParseBuild("core", "", "linux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	content := "version: 1\ncapabilities:\n  enabled: [typo-cap]\ntools: {}\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = appconfig.LoadWithOptions(cfgPath, appconfig.LoadOptions{Build: build, Registry: registry})
	if err == nil || !strings.Contains(err.Error(), "capability_unknown") {
		t.Fatalf("load error = %v, want capability_unknown config error", err)
	}
}

func TestStatusReportsProfileExclusionReason(t *testing.T) {
	t.Parallel()
	build, err := capability.ParseBuild("core", "workspace-write", "linux")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_, output, runErr := statusFromLoadedConfig(t, []string{"workspace-write"}, appconfig.LoadOptions{Build: build, Registry: registry})
	code, ok := clikit.ExitCodeOf(runErr)
	if !ok {
		t.Fatalf("runStatus error = %v, want exit code error", runErr)
	}
	if code != exitCritical {
		t.Fatalf("exit code = %d, want %d for a down capability finding", code, exitCritical)
	}
	if !strings.Contains(output, "capability/workspace-write") || !strings.Contains(output, "not included in profile core") {
		t.Fatalf("status output missing the profile-exclusion reason:\n%s", output)
	}
}

func TestStatusReportsNonLinuxReasonForEffectfulCapability(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "linux" {
		t.Skip("OS reason requires a non-Linux build parse; exercised on darwin/windows CI legs")
	}
	build, err := capability.ParseBuild("exec-linux", "exec-linux", runtime.GOOS)
	if err != nil {
		t.Skipf("profile invalid on %s: %v", runtime.GOOS, err)
	}
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_, output, runErr := statusFromLoadedConfig(t, []string{"exec-linux"}, appconfig.LoadOptions{Build: build, Registry: registry, Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true}})
	code, ok := clikit.ExitCodeOf(runErr)
	if !ok {
		t.Fatalf("runStatus error = %v, want exit code error", runErr)
	}
	if code != exitCritical {
		t.Fatalf("exit code = %d, want %d for a down capability finding", code, exitCritical)
	}
	if !strings.Contains(output, "effectful capabilities require Linux") {
		t.Fatalf("status output missing the OS reason:\n%s", output)
	}
}

func TestStatusReportsInterpreterRuntimeStates(t *testing.T) {
	t.Parallel()
	build, err := capability.NewBuild("exec-linux", []string{"code-interpreter"}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatal(err)
	}
	dependencies := capability.Dependencies{capability.DependencyProcessContainment: true, capability.DependencyInterpreterRuntime: true}
	_, output, runErr := statusFromLoadedConfig(t, []string{"code-interpreter"}, appconfig.LoadOptions{Build: build, Registry: registry, Dependencies: dependencies})
	if code, ok := clikit.ExitCodeOf(runErr); !ok || code != exitDegraded {
		t.Fatalf("runStatus error = %v, want a degraded exit", runErr)
	}
	manifest, err := interpreter.DefaultManifest()
	if err != nil {
		t.Fatal(err)
	}
	store, err := interpreter.NewStore(t.TempDir(), manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range store.HostIDs() {
		if !strings.Contains(output, "interpreter interpreter_runtime_absent") || !strings.Contains(output, "aura interpreter install "+id) {
			t.Errorf("status output omits the absent %s runtime:\n%s", id, output)
		}
	}

	_, output, _ = statusFromLoadedConfig(t, []string{}, appconfig.LoadOptions{Build: build, Registry: registry, Dependencies: dependencies})
	if strings.Contains(output, "interpreter_runtime") {
		t.Errorf("status reports interpreter runtimes while the capability is disabled:\n%s", output)
	}
}

func TestDoctorUnknownCheckListsAvailableChecks(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	seedHealthyStorage(t, dataRoot)
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}
	_, err := evaluateHealthRecord(t.Context(), &cfg, nil, capability.Report{}, nil, "does-not-exist")
	if err == nil {
		t.Fatal("evaluateHealthRecord with unknown check returned nil error")
	}
	if !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("error = %v, want operation_input_invalid", err)
	}
	for _, want := range []string{`unknown health check "does-not-exist"`, "available:", "backup", "migration"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err.Error(), want)
		}
	}

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.yaml")
	rawCfg := []byte("version: 1\nstorage:\n  path: " + dataRoot + "\n")
	if wErr := os.WriteFile(cfgPath, rawCfg, 0o600); wErr != nil {
		t.Fatalf("write cfg: %v", wErr)
	}
	cmd := &cobra.Command{Use: "doctor"}
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cliErr := RunDoctor(cmd, &GlobalFlags{ConfigPath: cfgPath}, DoctorCommandFlags{CheckID: "does-not-exist"})
	if code, ok := clikit.ExitCodeOf(cliErr); !ok || code != health.ExitCommand {
		t.Fatalf("RunDoctor error = %v, want exit code %d", cliErr, health.ExitCommand)
	}
	for _, want := range []string{`unknown health check "does-not-exist"`, "available:", "backup", "migration"} {
		if !strings.Contains(cliErr.Error(), want) {
			t.Errorf("CLI error %q missing %q", cliErr.Error(), want)
		}
	}
}
