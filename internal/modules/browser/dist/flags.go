package dist

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var allowedStaticFlags = []string{
	"--headless",
	"--remote-debugging-pipe",
	"--proxy-bypass-list=<-loopback>",
	"--disable-gpu",
	"--disable-dev-shm-usage",
	"--disable-background-networking",
	"--disable-component-update",
	"--disable-default-apps",
	"--disable-extensions",
	"--disable-sync",
	"--metrics-recording-only",
	"--no-first-run",
	"--mute-audio",
	"--disable-features=WebRtcHideLocalIpsWithMdns,AsyncDns",
}

var forbiddenFlagPrefixes = []string{
	"--no-sandbox",
	"--disable-setuid-sandbox",
	"--disable-web-security",
	"--allow-running-insecure-content",
	"--ignore-certificate-errors",
	"--remote-debugging-port",
	"--disable-gpu-sandbox",
	"--disable-seccomp-filter-sandbox",
	"--disable-namespace-sandbox",
}

func BuildLaunchArgs(profileDir string) ([]string, error) {
	if strings.TrimSpace(profileDir) == "" || !filepath.IsAbs(profileDir) {
		return nil, Errorf(ErrorCodeInvalidArgument, "profile directory must be an absolute path")
	}
	args := make([]string, 0, len(allowedStaticFlags)+1)
	args = append(args, allowedStaticFlags...)
	args = append(args, "--user-data-dir="+filepath.Clean(profileDir))
	return args, nil
}

func ValidateLaunchArgs(args []string) error {
	if len(args) == 0 {
		return Errorf(ErrorCodeInvalidArgument, "launch args must not be empty")
	}
	for _, arg := range args {
		for _, forbidden := range forbiddenFlagPrefixes {
			if arg == forbidden || strings.HasPrefix(arg, forbidden+"=") {
				return Errorf(ErrorCodeInvalidArgument, "forbidden browser flag %q", forbidden)
			}
		}
		if slices.Contains(allowedStaticFlags, arg) {
			continue
		}
		if dir, ok := strings.CutPrefix(arg, "--user-data-dir="); ok && filepath.IsAbs(dir) {
			continue
		}
		if proxyURL, ok := strings.CutPrefix(arg, "--proxy-server="); ok && isLoopbackSocks5URL(proxyURL) {
			continue
		}
		return Errorf(ErrorCodeInvalidArgument, "unreviewed browser flag")
	}
	return nil
}

func CleanEnvironment(tempDir string) ([]string, error) {
	if strings.TrimSpace(tempDir) == "" || !filepath.IsAbs(tempDir) {
		return nil, Errorf(ErrorCodeInvalidArgument, "temp directory must be an absolute path")
	}
	clean := filepath.Clean(tempDir)
	return []string{
		"HOME=" + filepath.Join(clean, "home"),
		"TMPDIR=" + filepath.Join(clean, "tmp"),
		"XDG_CONFIG_HOME=" + filepath.Join(clean, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(clean, "cache"),
		"LANG=C.UTF-8",
		"TZ=UTC",
	}, nil
}

func isLoopbackSocks5URL(raw string) bool {
	portText, ok := strings.CutPrefix(raw, "socks5://127.0.0.1:")
	if !ok || portText == "" {
		return false
	}
	port, err := strconv.Atoi(portText)
	return err == nil && port >= 1 && port <= 65535 && strconv.Itoa(port) == portText
}
