//go:build !gui

// Package webui omits the console in the default build, so binaries need neither Node nor a prior gui build.
package webui

import "io/fs"

var assets fs.FS
