package sandbox

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	ChildSentinel          = "__aura-sandbox-child"
	ConnectorScratchPrefix = "aura-scratch-"
)

func IsChild(args []string) bool {
	return len(args) > 1 && args[1] == ChildSentinel
}

type ErrorCode string

const (
	ErrorCodeInvalidArgument         ErrorCode = "invalid_argument"
	ErrorCodeSandboxUnavailable      ErrorCode = "sandbox_unavailable"
	ErrorCodeSandboxViolation        ErrorCode = "sandbox_violation"
	ErrorCodeSandboxInitFailed       ErrorCode = "sandbox_init_failed"
	ErrorCodeSandboxPathDenied       ErrorCode = "sandbox_path_denied"
	ErrorCodeSandboxSyscallDenied    ErrorCode = "sandbox_syscall_denied"
	ErrorCodeSandboxResourceExceeded ErrorCode = "sandbox_resource_exceeded"
	ErrorCodeSandboxTimeout          ErrorCode = "sandbox_timeout"
	ErrorCodeSandboxOutputExceeded   ErrorCode = "sandbox_output_exceeded"
	ErrorCodeSessionClosed           ErrorCode = "session_closed"
	ErrorCodeSessionBroken           ErrorCode = "session_broken"
	ErrorCodeApprovalInvalid         ErrorCode = "approval_invalid"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

type Limits struct {
	MemoryBytes    int64         `json:"memory_bytes"`
	CPUTime        time.Duration `json:"cpu_time"`
	MaxOutputBytes int64         `json:"max_output_bytes"`
	MaxOpenFiles   int64         `json:"max_open_files"`
	MaxProcesses   int64         `json:"max_processes"`
	MaxCoreSize    int64         `json:"max_core_size"`
	FileBytes      int64         `json:"file_bytes"`
	Timeout        time.Duration `json:"timeout"`

	NoProcessRlimit bool  `json:"no_process_rlimit"`
	RunDirBytes     int64 `json:"run_dir_bytes"`
	CPUQuotaPercent int   `json:"cpu_quota_percent,omitempty"`
}

type Spec struct {
	Profile            Profile
	WorkingDir         string
	WorkingDirReadOnly bool
	Subdir             string
	ReadOnlyPaths      []string
	ReadWritePaths     []string
	AllowEnv           []string
	AllowNetwork       bool
	Stdin              []byte
	Limits             Limits
}

func (s *Spec) validate() error {
	if strings.TrimSpace(s.WorkingDir) == "" {
		return Errorf(ErrorCodeInvalidArgument, "working directory must not be empty")
	}
	if s.Subdir != "" {
		if strings.HasPrefix(s.Subdir, "/") || strings.ContainsAny(s.Subdir, "\\\x00") {
			return Errorf(ErrorCodeInvalidArgument, "subdir must be a relative path")
		}
		for _, part := range strings.Split(s.Subdir, "/") {
			if part == ".." {
				return Errorf(ErrorCodeInvalidArgument, "subdir must not traverse outside working directory")
			}
		}
	}
	if s.Limits.Timeout <= 0 {
		return Errorf(ErrorCodeInvalidArgument, "timeout must be positive")
	}
	if err := s.Profile.validate(); err != nil {
		return err
	}
	if s.Profile == ProfileReadOnly && len(s.ReadWritePaths) > 0 {
		return Errorf(ErrorCodeInvalidArgument, "read_only profile must not set read_write_paths")
	}
	return s.Profile.requireLimits(&s.Limits)
}

type Result struct {
	ExitCode        int
	Signal          int
	Output          string
	Stdout          string
	Stderr          string
	Terminated      bool
	TimedOut        bool
	Truncated       bool
	StdoutTruncated bool
	StderrTruncated bool
	OOMKilled       bool
	PidsLimited     bool
	DiskLimited     bool
	FileLimited     bool
	CPUTime         time.Duration
}

func Run(ctx context.Context, spec *Spec, command string, args ...string) (Result, error) {
	if spec == nil {
		return Result{}, Errorf(ErrorCodeInvalidArgument, "spec must not be nil")
	}
	if err := spec.validate(); err != nil {
		return Result{}, err
	}
	primitives, err := negotiate()
	if err != nil {
		return Result{}, err
	}
	if err := Require(primitives); err != nil {
		return Result{}, err
	}
	return run(ctx, spec, primitives, command, args...)
}

type Primitives struct {
	UserNamespace       bool
	PidNamespace        bool
	Seccomp             bool
	CgroupV2            bool
	Landlock            bool
	ProcessGroups       bool
	CgroupDetail        string
	UserNamespaceDetail string
}

func Negotiate() (Primitives, error) {
	return negotiate()
}

type HostPreparation struct {
	CgroupRoot string
	Mode       string
}

func PrepareHost() (HostPreparation, error) {
	return prepareHost()
}

func AccountingCgroup() (string, bool) {
	return accountingCgroup()
}

func MissingMandatory(have Primitives) []string {
	var missing []string
	if !have.UserNamespace {
		missing = append(missing, "user_namespace")
	}
	if !have.PidNamespace {
		missing = append(missing, "pid_namespace")
	}
	if !have.Landlock {
		missing = append(missing, "landlock")
	}
	if !have.Seccomp {
		missing = append(missing, "seccomp")
	}
	if !have.CgroupV2 {
		missing = append(missing, "cgroup_v2")
	}
	if !have.ProcessGroups {
		missing = append(missing, "process_groups")
	}
	slices.Sort(missing)
	return missing
}

func Require(have Primitives) error {
	missing := MissingMandatory(have)
	if len(missing) == 0 {
		return nil
	}
	return Errorf(ErrorCodeSandboxUnavailable, "missing mandatory containment primitive(s): %s", strings.Join(missing, ", "))
}

type ContainmentProbeResult struct {
	Locked bool
	Reason string
}

func ProbeContainment(ctx context.Context) ContainmentProbeResult {
	if ctx == nil {
		return ContainmentProbeResult{Locked: false, Reason: "invalid_context"}
	}
	return probeContainment(ctx)
}

func CapabilityDependencies() capability.Dependencies {
	deps := capability.Dependencies{}
	primitives, err := Negotiate()
	if err == nil && len(MissingMandatory(primitives)) == 0 {
		deps[capability.DependencyProcessContainment] = true
	}
	return deps
}
