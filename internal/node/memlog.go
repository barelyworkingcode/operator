package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/schedule"
)

const (
	memLogFullAge   = 12 * time.Hour
	memLogMaxAge    = 30 * 24 * time.Hour
	memLogBucket    = 10 * time.Minute
	memLogMaxBytes  = 20 << 20
	memLogLineRoom  = 4096
	memLogRewriteIn = time.Hour
)

type MemLogSetting struct {
	MemLog bool `json:"mem_log"`
}

type MemLogSetResult struct {
	MemLog   bool `json:"mem_log"`
	Previous bool `json:"previous"`
}

func memLogSettingPath(stateDir string) string {
	return filepath.Join(stateDir, "node", "memlog.json")
}

func ReadMemLog(stateDir string) (bool, error) {
	data, err := os.ReadFile(memLogSettingPath(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var s MemLogSetting
	if json.Unmarshal(data, &s) != nil {
		return false, fmt.Errorf("%s must contain {\"mem_log\":true}", memLogSettingPath(stateDir))
	}
	return s.MemLog, nil
}

func SetMemLog(stateDir string, on bool) (previous bool, err error) {
	if previous, err = ReadMemLog(stateDir); err != nil {
		return false, err
	}
	path := memLogSettingPath(stateDir)
	if on {
		err = atomicfile.WriteJSON(path, MemLogSetting{MemLog: true}, 0o600)
	} else if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return previous, err
}

// MemLogJob appends one memory line to <state>/node/mem.jsonl when the setting is on.
func MemLogJob(stateDir string) schedule.Job {
	var lastRewrite time.Time
	return schedule.Job{Name: "memlog", Every: time.Minute, Run: func(context.Context) error {
		on, err := ReadMemLog(stateDir)
		if err != nil || !on {
			return err
		}
		path := filepath.Join(stateDir, "node", "mem.jsonl")
		now := time.Now()
		if st, err := os.Stat(path); err == nil && (lastRewrite.IsZero() || now.Sub(lastRewrite) >= memLogRewriteIn || st.Size() > memLogMaxBytes) {
			if err := trimMemLog(path, now); err != nil {
				return err
			}
			lastRewrite = now
		}
		line, err := json.Marshal(sampleMem(now))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	}}
}

// trimMemLog drops unparseable lines and lines over 30 days, keeps the first line per
// 10-minute bucket past 12 hours, then drops the oldest lines until the file leaves room for one more.
func trimMemLog(path string, now time.Time) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var kept [][]byte
	seen := map[int64]bool{}
	for _, l := range bytes.Split(data, []byte("\n")) {
		var p struct {
			T time.Time `json:"t"`
		}
		if json.Unmarshal(l, &p) != nil || p.T.IsZero() {
			continue
		}
		age := now.Sub(p.T)
		if age > memLogMaxAge {
			continue
		}
		if age > memLogFullAge {
			b := p.T.UTC().Truncate(memLogBucket).Unix()
			if seen[b] {
				continue
			}
			seen[b] = true
		}
		kept = append(kept, l)
	}
	size := 0
	for _, l := range kept {
		size += len(l) + 1
	}
	for len(kept) > 0 && size > memLogMaxBytes-memLogLineRoom {
		size -= len(kept[0]) + 1
		kept = kept[1:]
	}
	out := bytes.Join(kept, []byte("\n"))
	if len(kept) > 0 {
		out = append(out, '\n')
	}
	return atomicfile.Write(path, out, 0o600)
}

func sampleMem(now time.Time) map[string]any {
	pid := os.Getpid()
	m := map[string]any{"t": now.UTC().Format(time.RFC3339), "pid": pid, "version": buildinfo.Version}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m["heap_alloc_kb"], m["go_sys_kb"], m["goroutines"] = ms.HeapAlloc>>10, ms.Sys>>10, runtime.NumGoroutine()
	self := procKB(fmt.Sprintf("/proc/%d/status", pid))
	if v, ok := self["VmRSS"]; ok {
		m["rss_kb"], m["swap_kb"] = v, self["VmSwap"]
	}
	if mi := procKB("/proc/meminfo"); len(mi) > 0 {
		m["mem_avail_kb"], m["swap_free_kb"] = mi["MemAvailable"], mi["SwapFree"]
	}
	if dirs, err := filepath.Glob("/proc/[0-9]*"); err == nil {
		var kids, kidsRSS int64
		for _, d := range dirs {
			stat, err := os.ReadFile(d + "/stat")
			i := bytes.LastIndexByte(stat, ')')
			if err != nil || i < 0 {
				continue
			}
			if f := strings.Fields(string(stat[i+1:])); len(f) > 1 && f[1] == strconv.Itoa(pid) {
				kids++
				kidsRSS += procKB(d + "/status")["VmRSS"]
			}
		}
		if len(dirs) > 0 {
			m["kids"], m["kids_rss_kb"] = kids, kidsRSS
		}
	}
	return m
}

// procKB reads the "Name:  123 kB" lines of a /proc file; a missing file gives an empty map.
func procKB(path string) map[string]int64 {
	out := map[string]int64{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if f := strings.Fields(v); ok && len(f) > 0 {
			if n, err := strconv.ParseInt(f[0], 10, 64); err == nil {
				out[k] = n
			}
		}
	}
	return out
}
