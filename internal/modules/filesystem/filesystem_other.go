//go:build !linux

package filesystem

import (
	"errors"

	"github.com/anggasct/aura/internal/platform/toolbroker"
)

// Supported reports whether this platform has the race-safe path resolution the file tools need.
const Supported = false

func NewAdapters(options *Options) (map[string]toolbroker.Adapter, error) {
	if options == nil {
		return nil, errors.New("filesystem: options must not be nil")
	}
	opts := *options
	if err := validateOptions(&opts); err != nil {
		return nil, err
	}
	return nil, errors.New("filesystem: race-safe workspace access requires Linux")
}
