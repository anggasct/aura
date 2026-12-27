package sandbox

import "time"

type Profile string

const (
	ProfileBase        Profile = ""
	ProfileReadOnly    Profile = "read_only"
	ProfileConnector   Profile = "connector"
	ProfileInterpreter Profile = "interpreter"
	ProfileMCPNode     Profile = "mcp_node"
	ProfileBrowser     Profile = "browser"
	ProfileDesktop     Profile = "desktop"

	browserMinMemoryBytes     = 256 << 20
	browserMinProcesses       = 32
	browserMinOpenFiles       = 256
	browserMinRunDirBytes     = 64 << 20
	browserMaxCPUQuotaPercent = 1600

	desktopMinMemoryBytes     = 512 << 20
	desktopMinProcesses       = 64
	desktopMinOpenFiles       = 256
	desktopMinRunDirBytes     = 128 << 20
	desktopMaxCPUQuotaPercent = 1600
)

func (p Profile) validate() error {
	switch p {
	case ProfileBase, ProfileReadOnly, ProfileConnector, ProfileInterpreter, ProfileMCPNode, ProfileBrowser, ProfileDesktop:
		return nil
	default:
		return Errorf(ErrorCodeInvalidArgument, "unknown sandbox profile")
	}
}

func (p Profile) workingDirReadOnly() bool {
	return p == ProfileConnector || p == ProfileReadOnly
}

func (p Profile) scratchDir() bool {
	return p == ProfileConnector || p == ProfileReadOnly
}

func ReadOnlyScratchSupported() bool {
	primitives, err := Negotiate()
	if err != nil {
		return false
	}
	return Require(primitives) == nil && ProfileReadOnly.scratchDir()
}

func (p Profile) requireLimits(limits *Limits) error {
	switch p {
	case ProfileInterpreter:
		return requireInterpreterLimits(limits)
	case ProfileBrowser:
		return requireBrowserLimits(limits)
	case ProfileDesktop:
		return requireDesktopLimits(limits)
	default:
		return nil
	}
}

func requireInterpreterLimits(limits *Limits) error {
	switch {
	case limits.MemoryBytes <= 0:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires a memory limit")
	case limits.MaxProcesses <= 0:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires a process limit")
	case limits.CPUTime < time.Second:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires a cpu limit of at least one second")
	case limits.FileBytes <= 0:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires a file size limit")
	case limits.MaxOpenFiles <= 0:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires an open file limit")
	case limits.MaxOutputBytes <= 0:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires an output limit")
	case limits.RunDirBytes <= 0:
		return Errorf(ErrorCodeInvalidArgument, "interpreter profile requires a run directory limit")
	default:
		return nil
	}
}

func requireBrowserLimits(limits *Limits) error {
	switch {
	case limits.MemoryBytes < browserMinMemoryBytes:
		return Errorf(ErrorCodeInvalidArgument, "browser profile requires a memory limit of at least 256MiB")
	case limits.MaxProcesses < browserMinProcesses:
		return Errorf(ErrorCodeInvalidArgument, "browser profile requires a process limit of at least 32")
	case limits.FileBytes <= 0:
		return Errorf(ErrorCodeInvalidArgument, "browser profile requires a file size limit")
	case limits.MaxOpenFiles < browserMinOpenFiles:
		return Errorf(ErrorCodeInvalidArgument, "browser profile requires an open file limit of at least 256")
	case limits.RunDirBytes < browserMinRunDirBytes:
		return Errorf(ErrorCodeInvalidArgument, "browser profile requires a run directory limit of at least 64MiB")
	case limits.CPUQuotaPercent < 0 || limits.CPUQuotaPercent > browserMaxCPUQuotaPercent:
		return Errorf(ErrorCodeInvalidArgument, "browser profile cpu_quota_percent must be between 0 and 1600")
	default:
		return nil
	}
}

func requireDesktopLimits(limits *Limits) error {
	switch {
	case limits.MemoryBytes < desktopMinMemoryBytes:
		return Errorf(ErrorCodeInvalidArgument, "desktop profile requires a memory limit of at least 512MiB")
	case limits.MaxProcesses < desktopMinProcesses:
		return Errorf(ErrorCodeInvalidArgument, "desktop profile requires a process limit of at least 64")
	case limits.FileBytes <= 0:
		return Errorf(ErrorCodeInvalidArgument, "desktop profile requires a file size limit")
	case limits.MaxOpenFiles < desktopMinOpenFiles:
		return Errorf(ErrorCodeInvalidArgument, "desktop profile requires an open file limit of at least 256")
	case limits.RunDirBytes < desktopMinRunDirBytes:
		return Errorf(ErrorCodeInvalidArgument, "desktop profile requires a run directory limit of at least 128MiB")
	case limits.CPUQuotaPercent < 0 || limits.CPUQuotaPercent > desktopMaxCPUQuotaPercent:
		return Errorf(ErrorCodeInvalidArgument, "desktop profile cpu_quota_percent must be between 0 and 1600")
	default:
		return nil
	}
}
