package codex

import (
	"embed"
	"io/fs"
	"path"
)

//go:embed ui
var uiFiles embed.FS

type uiFolder struct{}

func (uiFolder) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return uiFiles.Open(path.Join("ui", name))
}
