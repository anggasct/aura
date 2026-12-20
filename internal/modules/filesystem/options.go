package filesystem

import (
	"context"
	"errors"
	"io"
	"path/filepath"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/vision"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type UnconfinedFunc func(ctx context.Context, class principal.Class, origin turn.Origin) bool

type VisionIngester interface {
	Ingest(ctx context.Context, req *vision.IngestRequest) (vision.ImagePart, error)
	MaxEncodedBytes() int64
}

type SessionArtifactOpener interface {
	OpenForSession(ctx context.Context, sessionID, refID string) (io.ReadCloser, string, error)
}

type Options struct {
	Workspace     string
	MaxFileBytes  int64
	MaxDirEntries int
	TaintTracker  *workspace.Tracker
	Vision        VisionIngester
	Artifacts     SessionArtifactOpener
	Unconfined    UnconfinedFunc
}

func validateOptions(options *Options) error {
	if options.Workspace != "" && !filepath.IsAbs(options.Workspace) {
		return errors.New("filesystem: workspace must be an absolute path")
	}
	if options.MaxFileBytes <= 0 {
		options.MaxFileBytes = 8 << 20
	}
	if options.MaxDirEntries <= 0 {
		options.MaxDirEntries = 10000
	}
	return nil
}
