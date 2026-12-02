package agent

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ReadFolder reads an agent folder with Lstat. It refuses a link, a file that is not regular, a path D5
// rejects and anything over the caps. Files come back sorted by path. A missing folder returns the
// os error; every other refusal is a *DefinitionError.
func ReadFolder(dir string) ([]File, error) {
	name := filepath.Base(dir)
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, defErr(name, ".", "not a folder")
	}
	var files []File
	total := 0
	seen := map[string]string{}
	var walk func(abs, rel string, depth int) error
	walk = func(abs, rel string, depth int) error {
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		for _, e := range entries {
			p := e.Name()
			if rel != "" {
				p = rel + "/" + e.Name()
			}
			info, err := e.Info() // lstat: a link is not followed
			if err != nil {
				return err
			}
			switch {
			case info.IsDir():
				if depth+1 >= maxSegments {
					return defErr(name, p, "folder nested more than %d levels", maxSegments)
				}
				if err := walk(filepath.Join(abs, e.Name()), p, depth+1); err != nil {
					return err
				}
			case info.Mode().IsRegular():
				if err := ValidPath(p); err != nil {
					return defErr(name, p, "%v", err)
				}
				if len(files) >= MaxFiles {
					return defErr(name, p, "more than %d files", MaxFiles)
				}
				if info.Size() > MaxFileBytes {
					return defErr(name, p, "%d bytes; at most %d", info.Size(), MaxFileBytes)
				}
				if prev, dup := seen[strings.ToLower(p)]; dup {
					return defErr(name, p, "differs only by case from %s", prev)
				}
				seen[strings.ToLower(p)] = p
				data, err := readCapped(filepath.Join(abs, e.Name()))
				if err != nil {
					return defErr(name, p, "%v", err)
				}
				total += len(data)
				if total > MaxTotalBytes {
					return defErr(name, p, "more than %d bytes in total", MaxTotalBytes)
				}
				files = append(files, File{Path: p, Data: data})
			default:
				return defErr(name, p, "a link or a file that is not regular")
			}
		}
		return nil
	}
	if err := walk(dir, "", 0); err != nil {
		return nil, err
	}
	return sortedFiles(files), nil
}

func readCapped(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("more than %d bytes", MaxFileBytes)
	}
	return data, nil
}
