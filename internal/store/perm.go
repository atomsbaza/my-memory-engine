package store

import (
	"errors"
	"fmt"
	"os"
)

// The memory home holds personal notes, prompt excerpts and an index of both,
// so what the engine creates in it is readable by its owner only.
const (
	DirPerm  os.FileMode = 0o700
	FilePerm os.FileMode = 0o600
)

// CreatePrivate makes sure path exists, creating it empty with FilePerm. For
// files another library opens, such as SQLite, which would create them with
// the process default. An existing file keeps its content and mode.
func CreatePrivate(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, FilePerm)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: create %s: %w", path, err)
	}
	return f.Close()
}
