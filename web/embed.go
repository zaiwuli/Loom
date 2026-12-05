package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawDist embed.FS

func DistFS() fs.FS {
	sub, err := fs.Sub(rawDist, "dist")
	if err != nil {
		return rawDist
	}
	return sub
}
