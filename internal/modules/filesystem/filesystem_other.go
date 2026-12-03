//go:build !linux

package filesystem

import (
	"errors"

	"github.com/anggasct/aura/internal/platform/toolbroker"
)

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
