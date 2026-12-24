package selfupdate

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type HostingMode string

const (
	HostingModeSystemdBinary  HostingMode = "systemd_binary"
	HostingModeDesktopSidecar HostingMode = "desktop_sidecar"
	HostingModeContainer      HostingMode = "container"
	HostingModeUnsupported    HostingMode = "unsupported"
)

const (
	guidanceDesktopSidecar = "Use Aura Desktop's built-in updater in Settings to update Aura."
	guidanceContainer      = "docker compose pull && docker compose up -d"
	guidanceUnsupported    = "Run `aura update` on the server host to update Aura."
)

type HostingStatus struct {
	Mode            HostingMode `json:"update_mode"`
	UpdateSupported bool        `json:"update_supported"`
	Guidance        string      `json:"update_guidance"`
}

type HostingDetectOptions struct {
	ServiceName string
	BinaryPath  string
	GOOS        string
	Env         func(string) string
	FileExists  func(string) bool
	ReadFile    func(string) ([]byte, error)
	LookPath    func(string) (string, error)
	Geteuid     func() int
	DirOwnedBy  func(dir string, uid int) bool
	DirWritable func(dir string) bool
	Executable  func() (string, error)
	UnitActive  func(ctx context.Context, serviceName, runtimeDir string) bool
	UnitExec    func(ctx context.Context, serviceName, runtimeDir string) (string, error)
}

func DetectHostingMode(ctx context.Context, opts *HostingDetectOptions) HostingStatus {
	if opts == nil {
		opts = &HostingDetectOptions{}
	}
	env := opts.Env
	if env == nil {
		env = os.Getenv
	}
	fileExists := opts.FileExists
	if fileExists == nil {
		fileExists = defaultFileExists
	}
	readFile := opts.ReadFile
	if readFile == nil {
		readFile = readProcCgroup
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	geteuid := opts.Geteuid
	if geteuid == nil {
		geteuid = os.Geteuid
	}
	dirOwnedBy := opts.DirOwnedBy
	if dirOwnedBy == nil {
		dirOwnedBy = defaultDirOwnedBy
	}
	dirWritable := opts.DirWritable
	if dirWritable == nil {
		dirWritable = defaultDirWritable
	}
	executable := opts.Executable
	if executable == nil {
		executable = os.Executable
	}
	unitActive := opts.UnitActive
	if unitActive == nil {
		unitActive = defaultSystemdUnitActive
	}
	unitExec := opts.UnitExec
	if unitExec == nil {
		unitExec = defaultSystemdUnitExecStart
	}

	updateModeEnv := strings.ToLower(strings.TrimSpace(env("AURA_UPDATE_MODE")))
	if updateModeEnv == string(HostingModeDesktopSidecar) || strings.TrimSpace(env("AURA_DESKTOP_SIDECAR")) == "1" {
		return HostingStatus{
			Mode:            HostingModeDesktopSidecar,
			UpdateSupported: false,
			Guidance:        guidanceDesktopSidecar,
		}
	}

	if updateModeEnv == string(HostingModeContainer) ||
		strings.TrimSpace(env("KUBERNETES_SERVICE_HOST")) != "" ||
		fileExists("/.dockerenv") ||
		fileExists("/run/.containerenv") ||
		cgroupIndicatesContainer(readFile) {
		return HostingStatus{
			Mode:            HostingModeContainer,
			UpdateSupported: false,
			Guidance:        guidanceContainer,
		}
	}

	goos := cmp.Or(strings.TrimSpace(opts.GOOS), runtime.GOOS)
	if goos != "linux" {
		return unsupportedHostingStatus()
	}
	if updateModeEnv != "" && updateModeEnv != string(HostingModeSystemdBinary) {
		return unsupportedHostingStatus()
	}
	if _, err := lookPath("systemctl"); err != nil {
		return unsupportedHostingStatus()
	}
	if _, err := lookPath("systemd-run"); err != nil {
		return unsupportedHostingStatus()
	}

	runtimeDir := resolveRuntimeDir(env, geteuid, dirOwnedBy)
	if runtimeDir == "" {
		return unsupportedHostingStatus()
	}
	serviceName := cmp.Or(strings.TrimSpace(opts.ServiceName), DefaultServiceName)
	if !validServiceNamePattern.MatchString(serviceName) {
		return unsupportedHostingStatus()
	}
	if !unitActive(ctx, serviceName, runtimeDir) {
		return unsupportedHostingStatus()
	}

	binaryPath, err := resolveHostingBinaryPath(opts.BinaryPath, executable)
	if err != nil || binaryPath == "" {
		return unsupportedHostingStatus()
	}

	managedByUnit := strings.TrimSpace(env("INVOCATION_ID")) != ""
	if !managedByUnit {
		rawExec, execErr := unitExec(ctx, serviceName, runtimeDir)
		if execErr == nil {
			unitBin := extractSystemdExecPath(rawExec)
			managedByUnit = sameExecutablePath(binaryPath, unitBin)
		}
	}
	if !managedByUnit {
		return unsupportedHostingStatus()
	}
	if !dirWritable(filepath.Dir(binaryPath)) {
		return unsupportedHostingStatus()
	}
	return HostingStatus{
		Mode:            HostingModeSystemdBinary,
		UpdateSupported: true,
		Guidance:        "",
	}
}

func unsupportedHostingStatus() HostingStatus {
	return HostingStatus{
		Mode:            HostingModeUnsupported,
		UpdateSupported: false,
		Guidance:        guidanceUnsupported,
	}
}

func resolveRuntimeDir(env func(string) string, geteuid func() int, dirOwnedBy func(string, int) bool) string {
	if runtimeDir := strings.TrimSpace(env("XDG_RUNTIME_DIR")); runtimeDir != "" {
		return runtimeDir
	}
	uid := geteuid()
	if uid < 0 {
		return ""
	}
	fallback := "/run/user/" + strconv.Itoa(uid)
	if dirOwnedBy(fallback, uid) {
		return fallback
	}
	return ""
}

func resolveHostingBinaryPath(explicit string, executable func() (string, error)) (string, error) {
	p := strings.TrimSpace(explicit)
	if p == "" {
		exe, err := executable()
		if err != nil {
			return "", err
		}
		p = exe
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved, nil
	}
	return filepath.Abs(p)
}

func extractSystemdExecPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, "path="); idx >= 0 {
		rest := trimmed[idx+len("path="):]
		end := strings.IndexAny(rest, ";}")
		if end >= 0 {
			rest = rest[:end]
		}
		return strings.TrimSpace(rest)
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimLeft(fields[0], "-@+!:")
}

func sameExecutablePath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	} else if aa, absErr := filepath.Abs(a); absErr == nil {
		a = aa
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	} else if ab, absErr := filepath.Abs(b); absErr == nil {
		b = ab
	}
	return a == b
}

func cgroupIndicatesContainer(readFile func(string) ([]byte, error)) bool {
	data, err := readFile("/proc/1/cgroup")
	if err != nil || len(data) == 0 {
		return false
	}
	content := strings.ToLower(string(data))
	for _, marker := range []string{"docker", "containerd", "kubepods", "podman", "lxc"} {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

func readProcCgroup(path string) ([]byte, error) {
	if path != "/proc/1/cgroup" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile("/proc/1/cgroup")
}

func defaultFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
