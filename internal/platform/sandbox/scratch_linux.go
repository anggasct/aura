//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
	"slices"
)

const scratchPattern = ConnectorScratchPrefix

func withScratch(spec *Spec) (*Spec, string, error) {
	if !spec.Profile.scratchDir() {
		return spec, "", nil
	}
	base, err := filepath.Abs(os.TempDir())
	if err != nil {
		return nil, "", Errorf(ErrorCodeSandboxInitFailed, "resolve temp directory: %v", pathlessCause(err))
	}
	dir, err := os.MkdirTemp(base, scratchPattern)
	if err != nil {
		return nil, "", Errorf(ErrorCodeSandboxInitFailed, "create scratch directory: %v", pathlessCause(err))
	}
	scoped := *spec
	scoped.ReadOnlyPaths = append(slices.Clone(spec.ReadOnlyPaths), spec.WorkingDir)
	scoped.ReadWritePaths = append(slices.Clone(spec.ReadWritePaths), dir)
	scoped.AllowEnv = append(slices.Clone(spec.AllowEnv), "TMPDIR="+dir)
	return &scoped, dir, nil
}

func removeScratch(dir string) {
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}
