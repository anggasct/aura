package config

import (
	"github.com/anggasct/aura/internal/platform/workspace"
)

func ContainsPath(outer, inner string) bool {
	return workspace.ContainsPath(outer, inner)
}
