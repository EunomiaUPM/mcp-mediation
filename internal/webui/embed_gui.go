//go:build gui

// Package webui embeds the production build of gui/ (written to dist/ by "pnpm build:embed") into binaries built
// with -tags gui. dist is a build artefact; "task build:gui" produces it before compiling.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

var assets = func() fs.FS {
	s, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return s
}()
