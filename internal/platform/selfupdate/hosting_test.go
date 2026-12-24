package selfupdate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/anggasct/aura/internal/platform/selfupdate"
)

func baseLinuxSystemdOpts() selfupdate.HostingDetectOptions {
	env := map[string]string{
		"XDG_RUNTIME_DIR": "/run/user/1000",
		"INVOCATION_ID":   "inv-12345",
	}
	return selfupdate.HostingDetectOptions{
		ServiceName: "aura.service",
		BinaryPath:  "/home/user/.local/bin/aura",
		GOOS:        "linux",
		Env:         func(k string) string { return env[k] },
		FileExists:  func(string) bool { return false },
		ReadFile:    func(string) ([]byte, error) { return []byte("0::/user.slice/user-1000.slice\n"), nil },
		LookPath:    func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Geteuid:     func() int { return 1000 },
		DirOwnedBy:  func(dir string, uid int) bool { return dir == "/run/user/1000" && uid == 1000 },
		DirWritable: func(string) bool { return true },
		Executable:  func() (string, error) { return "/home/user/.local/bin/aura", nil },
		UnitActive:  func(context.Context, string, string) bool { return true },
		UnitExec: func(context.Context, string, string) (string, error) {
			return "{ path=/home/user/.local/bin/aura ; argv[]=/home/user/.local/bin/aura server }", nil
		},
	}
}

func TestDetectHostingModeSystemdBinaryAndFallback(t *testing.T) {
	t.Parallel()
	opts := baseLinuxSystemdOpts()
	got := selfupdate.DetectHostingMode(t.Context(), &opts)
	if got.Mode != selfupdate.HostingModeSystemdBinary || !got.UpdateSupported || got.Guidance != "" {
		t.Fatalf("unexpected systemd hosting status: %+v", got)
	}

	noEnv := baseLinuxSystemdOpts()
	noEnv.Env = func(string) string { return "" }
	gotFallback := selfupdate.DetectHostingMode(t.Context(), &noEnv)
	if gotFallback.Mode != selfupdate.HostingModeSystemdBinary || !gotFallback.UpdateSupported {
		t.Fatalf("expected XDG_RUNTIME_DIR fallback + ExecStart match to succeed, got %+v", gotFallback)
	}
}

func TestDetectHostingModePriorityDesktopAndContainer(t *testing.T) {
	t.Parallel()

	desktopByMode := baseLinuxSystemdOpts()
	desktopByMode.Env = func(k string) string {
		if k == "AURA_UPDATE_MODE" {
			return "desktop_sidecar"
		}
		return ""
	}
	desktopByMode.FileExists = func(string) bool { return true }
	res := selfupdate.DetectHostingMode(t.Context(), &desktopByMode)
	if res.Mode != selfupdate.HostingModeDesktopSidecar || res.UpdateSupported {
		t.Fatalf("expected desktop_sidecar priority, got %+v", res)
	}

	desktopByFlag := baseLinuxSystemdOpts()
	desktopByFlag.Env = func(k string) string {
		if k == "AURA_DESKTOP_SIDECAR" {
			return "1"
		}
		return ""
	}
	res = selfupdate.DetectHostingMode(t.Context(), &desktopByFlag)
	if res.Mode != selfupdate.HostingModeDesktopSidecar || res.UpdateSupported {
		t.Fatalf("expected AURA_DESKTOP_SIDECAR=1 to select desktop_sidecar, got %+v", res)
	}

	containerCases := []struct {
		name   string
		mutate func(*selfupdate.HostingDetectOptions)
	}{
		{name: "AURA_UPDATE_MODE=container", mutate: func(o *selfupdate.HostingDetectOptions) {
			o.Env = func(k string) string {
				if k == "AURA_UPDATE_MODE" {
					return "container"
				}
				return ""
			}
		}},
		{name: "KUBERNETES_SERVICE_HOST", mutate: func(o *selfupdate.HostingDetectOptions) {
			o.Env = func(k string) string {
				if k == "KUBERNETES_SERVICE_HOST" {
					return "10.96.0.1"
				}
				return ""
			}
		}},
		{name: "/.dockerenv", mutate: func(o *selfupdate.HostingDetectOptions) {
			o.FileExists = func(p string) bool { return p == "/.dockerenv" }
		}},
		{name: "/run/.containerenv", mutate: func(o *selfupdate.HostingDetectOptions) {
			o.FileExists = func(p string) bool { return p == "/run/.containerenv" }
		}},
		{name: "cgroup containerd", mutate: func(o *selfupdate.HostingDetectOptions) {
			o.ReadFile = func(string) ([]byte, error) { return []byte("0::/kubepods.slice/containerd-abc\n"), nil }
		}},
	}
	for _, tc := range containerCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := baseLinuxSystemdOpts()
			tc.mutate(&o)
			got := selfupdate.DetectHostingMode(t.Context(), &o)
			if got.Mode != selfupdate.HostingModeContainer || got.UpdateSupported || got.Guidance == "" {
				t.Fatalf("expected container mode for %s, got %+v", tc.name, got)
			}
		})
	}
}

func TestDetectHostingModeUnsupportedAndAntiSpoofing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		mutate   func(*selfupdate.HostingDetectOptions)
		wantMode selfupdate.HostingMode
	}{
		{
			name: "darwin unsupported",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.GOOS = "darwin"
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
		{
			name: "missing systemd-run",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.LookPath = func(name string) (string, error) {
					if name == "systemd-run" {
						return "", errors.New("not found")
					}
					return "/usr/bin/" + name, nil
				}
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
		{
			name: "inactive unit",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.UnitActive = func(context.Context, string, string) bool { return false }
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
		{
			name: "unmanaged process exec mismatch without INVOCATION_ID",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.Env = func(k string) string {
					if k == "XDG_RUNTIME_DIR" {
						return "/run/user/1000"
					}
					return ""
				}
				o.UnitExec = func(context.Context, string, string) (string, error) {
					return "{ path=/opt/other/aura ; argv[]=/opt/other/aura server }", nil
				}
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
		{
			name: "unwritable binary directory",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.DirWritable = func(string) bool { return false }
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
		{
			name: "wrong owner on /run/user fallback",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.Env = func(string) string { return "" }
				o.DirOwnedBy = func(string, int) bool { return false }
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
		{
			name: "AURA_UPDATE_MODE=systemd_binary cannot bypass container",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.Env = func(k string) string {
					if k == "AURA_UPDATE_MODE" {
						return "systemd_binary"
					}
					return ""
				}
				o.FileExists = func(p string) bool { return p == "/.dockerenv" }
			},
			wantMode: selfupdate.HostingModeContainer,
		},
		{
			name: "AURA_UPDATE_MODE=systemd_binary cannot bypass unwritable dir",
			mutate: func(o *selfupdate.HostingDetectOptions) {
				o.Env = func(k string) string {
					switch k {
					case "AURA_UPDATE_MODE":
						return "systemd_binary"
					case "XDG_RUNTIME_DIR":
						return "/run/user/1000"
					case "INVOCATION_ID":
						return "inv-1"
					default:
						return ""
					}
				}
				o.DirWritable = func(string) bool { return false }
			},
			wantMode: selfupdate.HostingModeUnsupported,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := baseLinuxSystemdOpts()
			tc.mutate(&o)
			got := selfupdate.DetectHostingMode(t.Context(), &o)
			if got.Mode != tc.wantMode || got.UpdateSupported {
				t.Fatalf("mode = %q (supported=%t), want %q", got.Mode, got.UpdateSupported, tc.wantMode)
			}
		})
	}
}
