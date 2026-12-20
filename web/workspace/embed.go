package webworkspace

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFiles embed.FS

func DistFS() (fs.FS, error) {
	return fs.Sub(distFiles, "dist")
}
