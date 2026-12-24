//go:build !unix

package selfupdate

import (
	"context"
	"os"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func acquireUpdateLock(_ context.Context, _ *os.Root, _ bool, _ time.Duration) (func(), error) {
	return nil, fault.New(ErrorCodeUnsupportedPlatform, "self-update locking is not supported on this platform")
}
