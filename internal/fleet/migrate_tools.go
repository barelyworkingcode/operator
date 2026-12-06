package fleet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
)

// MigrateRowTools folds per-host tool records into the global (local) row on an unpinned node
// before the node begins serving.
func (s *Service) MigrateRowTools() error {
	if _, pinned, err := chiefpin.Pinned(s.o.StateDir); err != nil || pinned {
		return err
	}
	_, err := migrateRowTools(s.o.StateDir, s.o.Now(), s.log)
	return err
}

func needsRowToolMigration(f hosts.File) bool {
	for _, h := range f.Hosts {
		if h.Name == hosts.Local {
			continue
		}
		if h.Kind == hosts.KindNode && len(h.Tools) > 0 {
			return true
		}
		if h.Kind == hosts.KindContainer {
			for _, t := range h.Tools {
				if len(t.Configs) > 0 || t.Default != "" {
					return true
				}
			}
		}
	}
	return false
}

func equalToolConfig(a, b hosts.ToolConfig) bool {
	ja, err := json.Marshal(a)
	if err != nil {
		return false
	}
	jb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(ja, jb)
}

func migrateRowTools(stateDir string, now time.Time, log func(level, op, status, msg string)) ([]string, error) {
	hpath := filepath.Join(stateDir, hosts.FileName)
	var warnings []string
	var dst string
	err := hosts.WithLock(stateDir, func() error {
		var rerr error
		dst, rerr = rewriteFile(hpath, ".pre-global-tools", now, func(raw []byte, dst string) (any, bool, error) {
			var f hosts.File
			if err := json.Unmarshal(raw, &f); err != nil {
				return nil, false, fmt.Errorf("decode %s: %w", hosts.FileName, err)
			}
			if !needsRowToolMigration(f) {
				return nil, false, nil
			}

			localIdx := slices.IndexFunc(f.Hosts, func(h hosts.Host) bool { return h.Name == hosts.Local })
			if localIdx < 0 {
				f.Hosts = append([]hosts.Host{{Name: hosts.Local, Kind: hosts.KindLocal}}, f.Hosts...)
				localIdx = 0
			}

			for i := range f.Hosts {
				if i == localIdx {
					continue
				}
				h := &f.Hosts[i]
				for _, rt := range h.Tools {
					ltIdx := slices.IndexFunc(f.Hosts[localIdx].Tools, func(t hosts.Tool) bool { return t.Name == rt.Name })
					if ltIdx < 0 {
						if h.Kind == hosts.KindNode || len(rt.Configs) > 0 {
							warnings = append(warnings, fmt.Sprintf("tool %s on %s has no global record; kept in %s", rt.Name, h.Name, dst))
						}
						continue
					}
					lt := &f.Hosts[localIdx].Tools[ltIdx]
					for _, rc := range rt.Configs {
						lcIdx := slices.IndexFunc(lt.Configs, func(c hosts.ToolConfig) bool { return c.Name == rc.Name })
						if lcIdx < 0 {
							lt.Configs = append(lt.Configs, rc)
							continue
						}
						if !equalToolConfig(lt.Configs[lcIdx], rc) {
							warnings = append(warnings, fmt.Sprintf("tool %s config %s on %s differs from the global one; kept in %s", rt.Name, rc.Name, h.Name, dst))
						}
					}
					if lt.Default == "" && len(lt.Configs) > 0 {
						if rt.Default != "" && slices.ContainsFunc(lt.Configs, func(c hosts.ToolConfig) bool { return c.Name == rt.Default }) {
							lt.Default = rt.Default
						} else {
							lt.Default = lt.Configs[0].Name
						}
					}
				}
				switch h.Kind {
				case hosts.KindNode:
					h.Tools = nil
				case hosts.KindContainer:
					for j := range h.Tools {
						h.Tools[j].Configs = nil
						h.Tools[j].Default = ""
					}
				}
			}
			return f, false, nil
		})
		return rerr
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return warnings, err
	}
	if dst != "" && log != nil {
		for _, msg := range warnings {
			log("warn", "config.migrate", "warn", msg)
		}
		log("info", "config.migrate", "ok", fmt.Sprintf("backed up %s to %s", hpath, dst))
	}
	return warnings, nil
}
