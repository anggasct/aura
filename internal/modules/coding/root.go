package coding

import (
	"context"
	"os"

	"github.com/anggasct/aura/internal/platform/secret"
)

type repoRoot interface {
	openFile(relPath string) (*os.File, error)
	openDir(relPath string) (*os.File, error)
	close() error
}

func snapshotSecretScreen(ctx context.Context, src secret.Source) (secret.Screen, error) {
	if src == nil {
		return nil, errorf(ErrorCodeUnavailable, "secret screen source is unavailable")
	}
	screen, err := src.Snapshot(ctx)
	if err != nil {
		return nil, errorf(ErrorCodeUnavailable, "secret screen snapshot failed")
	}
	return screen, nil
}
