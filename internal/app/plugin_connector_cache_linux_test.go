//go:build linux

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

type cachedConnectorEntry struct {
	once sync.Once
	path string
	err  error
}

var (
	connectorCacheMu  sync.Mutex
	connectorCacheDir string
	connectorCacheMap = map[string]*cachedConnectorEntry{}
)

func ensureConnectorCacheDir() (string, error) {
	connectorCacheMu.Lock()
	defer connectorCacheMu.Unlock()
	if connectorCacheDir != "" {
		return connectorCacheDir, nil
	}
	dir, err := os.MkdirTemp("", "aura-connector-cache-*")
	if err != nil {
		return "", fmt.Errorf("create connector cache dir: %w", err)
	}
	connectorCacheDir = dir
	return dir, nil
}

func cleanupCachedConnectors() {
	connectorCacheMu.Lock()
	dir := connectorCacheDir
	connectorCacheDir = ""
	connectorCacheMu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func cachedConnectorBinaryPath(name, pkg string) (string, error) {
	connectorCacheMu.Lock()
	entry, ok := connectorCacheMap[name]
	if !ok {
		entry = &cachedConnectorEntry{}
		connectorCacheMap[name] = entry
	}
	connectorCacheMu.Unlock()

	entry.once.Do(func() {
		goBinary, err := exec.LookPath("go")
		if err != nil {
			entry.err = fmt.Errorf("find go toolchain: %w", err)
			return
		}
		dir, err := ensureConnectorCacheDir()
		if err != nil {
			entry.err = err
			return
		}
		outPath := filepath.Join(dir, name)
		build := exec.CommandContext(context.Background(), goBinary, "build", "-trimpath", "-o", outPath, pkg)
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if output, err := build.CombinedOutput(); err != nil {
			entry.err = fmt.Errorf("build %s: %w\n%s", name, err, output)
			return
		}
		if err := os.Chmod(outPath, 0o700); err != nil {
			entry.err = fmt.Errorf("chmod %s: %w", name, err)
			return
		}
		entry.path = outPath
	})
	return entry.path, entry.err
}

func linkCachedConnector(t *testing.T, name, pkg, dstPath string) {
	t.Helper()
	srcPath, err := cachedConnectorBinaryPath(name, pkg)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if err := os.Link(srcPath, dstPath); err != nil {
		if symErr := os.Symlink(srcPath, dstPath); symErr != nil {
			t.Fatalf("link %s: %v (symlink: %v)", name, err, symErr)
		}
	}
}
