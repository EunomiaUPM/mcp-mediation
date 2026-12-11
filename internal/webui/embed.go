// Package webui embeds the production build of gui/ (written to dist/ by "pnpm build:embed"). Every binary embeds
// dist; a build made without the console still compiles and simply reports it as missing.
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
	if _, err := fs.Stat(s, "index.html"); err != nil {
		return nil
	}
	return s
}()
