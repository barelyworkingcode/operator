package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// FileReadCap is the largest file file.read serves.
const FileReadCap = 25 << 20

type fileReadParams struct {
	Path     string `json:"path"`
	StatOnly bool   `json:"stat_only"`
}

type fileReadMeta struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mode uint32 `json:"mode"`
}

func fileReadBad() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: `file.read params are {"path": "<absolute or ~/ path>", "stat_only": false}`}
}

// expandHome turns a leading ~ into this node's home folder.
func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") && !(runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, p[1:]), nil
}

// fileReadHandler is the file.read method: the bytes of one regular file on this node, up to FileReadCap.
// Its authz row is chiefOnly: the operator and the root chief.
func fileReadHandler(logger telemetry.Logger) serve.BytesHandler {
	return func(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
		var p fileReadParams
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Path == "" || strings.ContainsRune(p.Path, 0) {
			return nil, fileReadBad()
		}
		path, err := expandHome(p.Path)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "find the home folder: " + err.Error()}
		}
		if !filepath.IsAbs(path) {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "file.read needs an absolute path or one that starts with ~", Hint: "run: op help page open"}
		}
		path = filepath.Clean(path)
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, fileReadErr(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, fileReadErr(err)
		}
		if !st.Mode().IsRegular() {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "not a regular file"}
		}
		if st.Size() > FileReadCap {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "file exceeds 25 MiB limit"}
		}
		meta := fileReadMeta{Path: path, Name: filepath.Base(path), Size: st.Size(), Mode: uint32(st.Mode().Perm())}
		if err := b.Control(meta); err != nil {
			return nil, err
		}
		if !p.StatOnly {
			if err := streamFile(ctx, b, f); err != nil {
				return nil, err
			}
		}
		_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Msg: "file read, " + strconv.FormatInt(meta.Size, 10) + " bytes", Op: "node.file.read", Status: "ok", Trace: req.Trace})
		return meta, nil
	}
}

func streamFile(ctx context.Context, b *serve.Bytes, f *os.File) error {
	lr := io.LimitReader(f, FileReadCap+1)
	buf := make([]byte, protocol.MaxDataBytes)
	var total int64
	for ctx.Err() == nil {
		n, err := lr.Read(buf)
		total += int64(n)
		if total > FileReadCap {
			return &protocol.Error{Code: protocol.CodeFailed, Message: "file exceeds 25 MiB limit"}
		}
		if n > 0 {
			if werr := b.Data(buf[:n]); werr != nil {
				return werr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return &protocol.Error{Code: protocol.CodeFailed, Message: "read the file: " + err.Error()}
		}
	}
	return ctx.Err()
}

func fileReadErr(err error) *protocol.Error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "no such file"}
	case errors.Is(err, os.ErrPermission):
		return &protocol.Error{Code: protocol.CodeForbidden, Message: "the file is not readable by this node's account"}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: "open the file: " + err.Error()}
}
