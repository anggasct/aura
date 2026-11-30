//go:build linux

package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	childInitFailedExit  = 126
	maxChildInitErrBytes = 4096
)

type childConfig struct {
	Profile        Profile  `json:"profile"`
	WorkingDir     string   `json:"working_dir"`
	Subdir         string   `json:"subdir,omitempty"`
	ReadOnlyPaths  []string `json:"read_only_paths"`
	ReadWritePaths []string `json:"read_write_paths"`
	AllowEnv       []string `json:"allow_env"`
	Limits         Limits   `json:"limits"`
	Command        string   `json:"command"`
	Args           []string `json:"args"`
}

func RunChild() int {
	runtime.LockOSThread()
	cfg, err := readChildConfig()
	if err != nil {
		reportChildInit(err)
		return childInitFailedExit
	}
	if err := setupChild(&cfg); err != nil {
		reportChildInit(err)
		return childInitFailedExit
	}
	if err := unix.Exec(cfg.Command, append([]string{cfg.Command}, cfg.Args...), cfg.AllowEnv); err != nil {
		reportChildInit(fmt.Errorf("exec %s: %w", cfg.Command, err))
		return childInitFailedExit
	}
	return 0
}

func readChildConfig() (childConfig, error) {
	var cfg childConfig
	f := os.NewFile(3, "config")
	if f == nil {
		return childConfig{}, errors.New("config pipe unavailable")
	}
	defer func() { _ = f.Close() }()
	if err := json.NewDecoder(f).Decode(&cfg); err != nil {
		return childConfig{}, fmt.Errorf("read config: %w", err)
	}
	return cfg, nil
}

func setupChild(cfg *childConfig) error {
	if err := closeExtraFds(); err != nil {
		return err
	}
	if _, err := unix.FcntlInt(4, unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return fmt.Errorf("set init-err cloexec: %w", err)
	}
	if err := applyRlimits(cfg.Profile, &cfg.Limits); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	spec := &Spec{Profile: cfg.Profile, WorkingDir: cfg.WorkingDir, ReadOnlyPaths: cfg.ReadOnlyPaths, ReadWritePaths: cfg.ReadWritePaths}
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

func reportChildInit(err error) {
	if err == nil {
		_ = unix.Close(4)
		return
	}
	msg := []byte(err.Error())
	for len(msg) > 0 {
		n, werr := unix.Write(4, msg)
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
	_ = unix.Close(4)
}

func closeExtraFds() error {
	if err := unix.CloseRange(5, ^uint(0), unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("close extra fds: %w", err)
	}
	return nil
}
