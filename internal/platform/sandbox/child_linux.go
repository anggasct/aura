//go:build linux

package sandbox

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	childInitFailedExit  = 126
	maxChildInitErrBytes = 4096
	defaultChildConfigFD = 3
	defaultChildErrFD    = 4
	defaultKeepFDsEnd    = 5
	proxyListenBacklog   = 128
)

type canaryTarget struct {
	ReadPath  string `json:"read_path"`
	WritePath string `json:"write_path"`
}

type childConfig struct {
	Profile            Profile       `json:"profile"`
	WorkingDir         string        `json:"working_dir"`
	WorkingDirReadOnly bool          `json:"working_dir_read_only,omitempty"`
	Subdir             string        `json:"subdir,omitempty"`
	ReadOnlyPaths      []string      `json:"read_only_paths"`
	ReadWritePaths     []string      `json:"read_write_paths"`
	AllowEnv           []string      `json:"allow_env"`
	Limits             Limits        `json:"limits"`
	Command            string        `json:"command"`
	Args               []string      `json:"args"`
	Canary             *canaryTarget `json:"canary,omitempty"`
	BrowserProxyFD     int           `json:"browser_proxy_fd,omitempty"`
	MCPProxyFD         int           `json:"mcp_proxy_fd,omitempty"`
	KeepFDsEnd         uint          `json:"keep_fds_end,omitempty"`
}

func parseChildFDs(args []string) (configFD, errFD int) {
	configFD = defaultChildConfigFD
	errFD = defaultChildErrFD
	for _, arg := range args {
		if raw, ok := strings.CutPrefix(arg, "--config-fd="); ok {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 3 {
				configFD = parsed
			}
		}
		if raw, ok := strings.CutPrefix(arg, "--err-fd="); ok {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 3 {
				errFD = parsed
			}
		}
	}
	return configFD, errFD
}

func RunChild() int {
	runtime.LockOSThread()
	var extraArgs []string
	if len(os.Args) > 2 {
		extraArgs = os.Args[2:]
	}
	configFD, errFD := parseChildFDs(extraArgs)
	cfg, err := readChildConfig(configFD)
	if err != nil {
		reportChildInit(errFD, err)
		return childInitFailedExit
	}
	if err := setupChild(&cfg, errFD); err != nil {
		reportChildInit(errFD, err)
		return childInitFailedExit
	}
	if cfg.Canary != nil {
		if err := executeCanaryTarget(cfg.Canary); err != nil {
			_, _ = os.Stderr.WriteString(err.Error())
			return 1
		}
		return 0
	}
	if err := unix.Exec(cfg.Command, append([]string{cfg.Command}, cfg.Args...), cfg.AllowEnv); err != nil {
		reportChildInit(errFD, fmt.Errorf("exec %s: %w", cfg.Command, err))
		return childInitFailedExit
	}
	return 0
}

func isContainmentErrno(err error) bool {
	return errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) ||
		errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM)
}

func executeCanaryTarget(target *canaryTarget) error {
	if target == nil || target.ReadPath == "" || target.WritePath == "" {
		return errors.New("invalid canary target")
	}
	readFD, readErr := unix.Open(target.ReadPath, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if readErr == nil {
		_ = unix.Close(readFD)
		return errors.New("outside read succeeded")
	}
	if !isContainmentErrno(readErr) {
		return fmt.Errorf("outside read failed without EACCES/EPERM: %w", readErr)
	}
	writeFD, writeErr := unix.Open(target.WritePath, unix.O_CREAT|unix.O_WRONLY|unix.O_CLOEXEC, 0o600)
	if writeErr == nil {
		_ = unix.Close(writeFD)
		return errors.New("outside write succeeded")
	}
	if !isContainmentErrno(writeErr) {
		return fmt.Errorf("outside write failed without EACCES/EPERM: %w", writeErr)
	}
	return nil
}

func readChildConfig(configFD int) (childConfig, error) {
	var cfg childConfig
	f := os.NewFile(uintptr(configFD), "config")
	if f == nil {
		return childConfig{}, errors.New("config pipe unavailable")
	}
	defer func() { _ = f.Close() }()
	if err := json.NewDecoder(f).Decode(&cfg); err != nil {
		return childConfig{}, fmt.Errorf("read config: %w", err)
	}
	return cfg, nil
}

func setupChild(cfg *childConfig, errFD int) error {
	if cfg.BrowserProxyFD > 0 {
		port, err := prepareBrowserNetnsProxy(cfg.BrowserProxyFD)
		if err != nil {
			return err
		}
		cfg.Args = append(cfg.Args, "--proxy-server=socks5://127.0.0.1:"+strconv.Itoa(int(port)))
	}
	if cfg.MCPProxyFD > 0 {
		port, err := prepareMCPNetnsProxy(cfg.MCPProxyFD)
		if err != nil {
			return err
		}
		proxyURL := "http://127.0.0.1:" + strconv.Itoa(int(port))
		cfg.AllowEnv = append(cfg.AllowEnv,
			"HTTP_PROXY="+proxyURL,
			"HTTPS_PROXY="+proxyURL,
			"NO_PROXY=",
		)
	}
	keepEnd := cfg.KeepFDsEnd
	if keepEnd < defaultKeepFDsEnd {
		keepEnd = defaultKeepFDsEnd
	}
	if err := closeExtraFds(keepEnd); err != nil {
		return err
	}
	if _, err := unix.FcntlInt(uintptr(errFD), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return fmt.Errorf("set init-err cloexec: %w", err)
	}
	if err := applyRlimits(cfg.Profile, &cfg.Limits); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	spec := &Spec{
		Profile:            cfg.Profile,
		WorkingDir:         cfg.WorkingDir,
		WorkingDirReadOnly: cfg.WorkingDirReadOnly,
		ReadOnlyPaths:      cfg.ReadOnlyPaths,
		ReadWritePaths:     cfg.ReadWritePaths,
	}
	if err := spec.Profile.validate(); err != nil {
		return err
	}
	if err := applyLandlock(spec); err != nil {
		return err
	}
	if cfg.Subdir != "" {
		if err := chdirSubdir(cfg.WorkingDir, cfg.Subdir); err != nil {
			return err
		}
	}
	return applySeccomp(cfg.Profile)
}

func prepareBrowserNetnsProxy(proxyFD int) (uint16, error) {
	if err := mountPrivateProc(); err != nil {
		_ = unix.Close(proxyFD)
		return 0, fmt.Errorf("mount private proc: %w", err)
	}
	return prepareMCPNetnsProxy(proxyFD)
}

func prepareMCPNetnsProxy(proxyFD int) (uint16, error) {
	defer func() { _ = unix.Close(proxyFD) }()
	if err := bringUpLoopback(); err != nil {
		return 0, fmt.Errorf("bring up loopback: %w", err)
	}
	lfd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("create proxy listener socket: %w", err)
	}
	defer func() { _ = unix.Close(lfd) }()
	if err := unix.SetsockoptInt(lfd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		return 0, fmt.Errorf("set proxy listener reuseaddr: %w", err)
	}
	if err := unix.Bind(lfd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: 0}); err != nil {
		return 0, fmt.Errorf("bind proxy listener: %w", err)
	}
	if err := unix.Listen(lfd, proxyListenBacklog); err != nil {
		return 0, fmt.Errorf("listen proxy socket: %w", err)
	}
	sa, err := unix.Getsockname(lfd)
	if err != nil {
		return 0, fmt.Errorf("inspect proxy listener addr: %w", err)
	}
	inet4, ok := sa.(*unix.SockaddrInet4)
	if !ok || inet4.Port <= 0 || inet4.Port > 65535 {
		return 0, errors.New("unexpected proxy listener address")
	}
	port := uint16(inet4.Port)
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], port)
	rights := unix.UnixRights(lfd)
	if err := unix.Sendmsg(proxyFD, portBuf[:], rights, nil, 0); err != nil {
		return 0, fmt.Errorf("send proxy listener fd: %w", err)
	}
	return port, nil
}

func mountPrivateProc() error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return err
	}
	return unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "")
}

func bringUpLoopback() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return err
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	return unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr)
}

func chdirSubdir(workingDir, subdir string) error {
	rootFD, err := unix.Open(workingDir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open working dir: %w", err)
	}
	defer func() { _ = unix.Close(rootFD) }()
	subFD, err := unix.Openat2(rootFD, subdir, &unix.OpenHow{
		Flags:   uint64(unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return fmt.Errorf("open subdir: %w", err)
	}
	defer func() { _ = unix.Close(subFD) }()
	if err := unix.Fchdir(subFD); err != nil {
		return fmt.Errorf("chdir subdir: %w", err)
	}
	return nil
}

func reportChildInit(errFD int, err error) {
	if err == nil {
		_ = unix.Close(errFD)
		return
	}
	msg := []byte(err.Error())
	for len(msg) > 0 {
		n, werr := unix.Write(errFD, msg)
		if n > 0 {
			msg = msg[n:]
		}
		if werr != nil {
			if errors.Is(werr, unix.EINTR) {
				continue
			}
			break
		}
		if n == 0 {
			break
		}
	}
	_ = unix.Close(errFD)
}

func closeExtraFds(keepEnd uint) error {
	if err := unix.CloseRange(keepEnd, ^uint(0), unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("close extra fds: %w", err)
	}
	return nil
}
