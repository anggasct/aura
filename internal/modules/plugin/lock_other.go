//go:build !unix

package plugin

import (
	"context"

	"github.com/anggasct/aura/internal/platform/fault"
)

func (s *Service) acquireLock(context.Context) (func(), error) {
	return nil, fault.New(ErrStorage, "the plugin lock is not supported on this operating system")
}
