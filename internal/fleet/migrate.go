package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
)

func backupPath(base, suffix string, now time.Time) string {
	dst := base + suffix
	if _, err := os.Lstat(dst); err == nil {
		dst += "." + fmt.Sprint(now.Unix())
	}
	return dst
}

// migrateLocalConfig backs up and drops leftover node-local templates (*.json only), projects,
// software recipes, local host tools/secrets, and non-own secrets after a successful pull.
func migrateLocalConfig(stateDir string, now time.Time, log func(level, op, status, msg string)) ([]string, error) {
	var migrated []string
	var errs []error
	note := func(label, src, dst string, err error) {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		if dst != "" {
			migrated = append(migrated, label)
			if log != nil {
				log("info", "config.migrate", "ok", fmt.Sprintf("backed up %s to %s", src, dst))
			}
		}
	}

	// templates/: move only *.json; leave *.Containerfile and build outputs in place.
	tdir := filepath.Join(stateDir, "templates")
	if entries, err := os.ReadDir(tdir); err != nil {
		note("templates/", tdir, "", err)
	} else {
		var dst string
		moved := 0
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if dst == "" {
				dst = backupPath(tdir, ".pre-chiefpin", now)
				if err := os.MkdirAll(dst, 0o700); err != nil {
					note("templates/", tdir, "", err)
					dst = ""
					break
				}
			}
			if err := os.Rename(filepath.Join(tdir, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				errs = append(errs, err)
			} else {
				moved++
			}
		}
		if moved > 0 {
			_ = os.Remove(tdir)
			note("templates/", tdir, dst, nil)
		}
	}

	for _, name := range []string{"projects.json", "software.json", mcp.FileName, mcp.GrantFileName} {
		src := filepath.Join(stateDir, name)
		if _, err := os.Lstat(src); err != nil {
			note(name, src, "", err)
			continue
		}
		dst := backupPath(src, ".pre-chiefpin", now)
		if err := os.Rename(src, dst); err != nil {
			note(name, src, "", err)
		} else {
			note(name, src, dst, nil)
		}
	}

	hpath := filepath.Join(stateDir, hosts.FileName)
	var dst string
	err := hosts.WithLock(stateDir, func() error {
		var rerr error
		dst, rerr = rewriteFile(hpath, ".pre-chiefpin", now, func(raw []byte, _ string) (any, bool, error) {
			var f hosts.File
			if err := json.Unmarshal(raw, &f); err != nil {
				return nil, false, fmt.Errorf("decode %s: %w", hosts.FileName, err)
			}
			changed := false
			for i := range f.Hosts {
				if f.Hosts[i].Name == hosts.Local && (len(f.Hosts[i].Tools) > 0 || len(f.Hosts[i].Secrets) > 0) {
					f.Hosts[i].Tools, f.Hosts[i].Secrets, changed = nil, nil, true
				}
			}
			if !changed {
				return nil, false, nil
			}
			return f, false, nil
		})
		return rerr
	})
	note(hosts.FileName, hpath, dst, err)

	spath := filepath.Join(stateDir, "secrets.json")
	dst, err = rewriteFile(spath, ".pre-chiefpin", now, func(raw []byte, _ string) (any, bool, error) {
		var doc struct {
			Secrets []json.RawMessage `json:"secrets"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return nil, false, errors.New("decode secrets.json")
		}
		var kept []json.RawMessage
		for _, rec := range doc.Secrets {
			var h struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(rec, &h) == nil && ownName(h.Name) {
				kept = append(kept, rec)
			}
		}
		if len(kept) == len(doc.Secrets) {
			return nil, false, nil
		}
		doc.Secrets = kept
		return doc, len(kept) == 0, nil
	})
	note("secrets.json", spath, dst, err)

	return migrated, errors.Join(errs...)
}

func rewriteFile(path, suffix string, now time.Time, strip func(raw []byte, dst string) (any, bool, error)) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	dst := backupPath(path, suffix, now)
	out, remove, err := strip(raw, dst)
	if err != nil || (out == nil && !remove) {
		return "", err
	}
	if err := atomicfile.Write(dst, raw, 0o600); err != nil {
		return "", fmt.Errorf("backup %s: %w", filepath.Base(path), err)
	}
	if remove {
		err = os.Remove(path)
	} else {
		err = atomicfile.WriteJSON(path, out, 0o600)
	}
	if err != nil {
		return "", fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return dst, nil
}
