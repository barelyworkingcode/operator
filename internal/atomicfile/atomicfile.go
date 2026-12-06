package atomicfile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Write replaces path with data. A reader sees the old file or the new one,
// never a partial write. The temp file lives in the same folder so the rename
// cannot cross a filesystem.
func Write(path string, data []byte, mode os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if d, derr := os.Open(dir); derr == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// WriteJSON creates the folder of path (mode 0700), encodes v as JSON with a trailing newline and
// writes it with Write.
func WriteJSON(path string, v any, mode os.FileMode) error {
	return writeJSON(path, mode, func() ([]byte, error) { return json.Marshal(v) })
}

// WriteJSONIndent creates the folder of path (mode 0700), encodes v as indented JSON with a trailing
// newline and writes it with Write.
func WriteJSONIndent(path string, v any, mode os.FileMode) error {
	return writeJSON(path, mode, func() ([]byte, error) { return json.MarshalIndent(v, "", "  ") })
}

func writeJSON(path string, mode os.FileMode, encode func() ([]byte, error)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	b, err := encode()
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return Write(path, append(b, '\n'), mode)
}
