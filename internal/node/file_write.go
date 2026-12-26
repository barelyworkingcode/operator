package node

import (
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

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type fileWriteParams struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mode  int    `json:"mode"`
	Force bool   `json:"force"`
}

type fileWriteResult struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// fileWriteHandler is the file.write method: the caller's bytes become one regular file on this node, up to FileReadCap.
// The bytes go to a temp file in the destination folder, which replaces the destination only after the caller ends the
// stream cleanly. Its authz row is chiefOnly: the operator and the root chief.
func fileWriteHandler(logger telemetry.Logger) serve.BytesHandler {
	return func(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
		var p fileWriteParams
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Path == "" || strings.ContainsRune(p.Path, 0) || p.Size < 0 || p.Mode < 0 || p.Mode > 0o777 {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `file.write params are {"path": "<absolute or ~/ path>", "size": 0, "mode": 420, "force": false}`}
		}
		if p.Size > FileReadCap {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "file exceeds 25 MiB limit"}
		}
		path, err := expandHome(p.Path)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "find the home folder: " + err.Error()}
		}
		if !filepath.IsAbs(path) {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "file.write needs an absolute path or one that starts with ~", Hint: "run: op help cp"}
		}
		path = filepath.Clean(path)
		if st, err := os.Stat(path); err == nil {
			if st.IsDir() {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "destination is a folder", Hint: "name the file inside the folder, such as " + filepath.Join(path, "<name>")}
			}
			if !p.Force {
				return nil, &protocol.Error{Code: protocol.CodeExists, Message: "destination exists; pass --force to replace it"}
			}
		}
		tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".op-cp-*")
		if err != nil {
			return nil, fileWriteErr(err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tmp.Close()
				_ = os.Remove(tmp.Name())
			}
		}()
		var size int64
		for f := range b.Recv() {
			if f.Type != protocol.TypeData {
				continue
			}
			if size += int64(len(f.Data)); size > p.Size {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "more bytes than size"}
			}
			if _, err := tmp.Write(f.Data); err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "write the file: " + err.Error()}
			}
		}
		if size != p.Size {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("transfer incomplete: got %d of %d bytes", size, p.Size)}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := tmp.Sync(); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "write the file: " + err.Error()}
		}
		if err := tmp.Close(); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "write the file: " + err.Error()}
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(tmp.Name(), os.FileMode((p.Mode&0o755)|0o600)); err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "set the file mode: " + err.Error()}
			}
		}
		if err := os.Rename(tmp.Name(), path); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "replace the destination: " + err.Error()}
		}
		committed = true
		_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Msg: "file written, " + strconv.FormatInt(size, 10) + " bytes", Op: "node.file.write", Status: "ok", Trace: req.Trace})
		return fileWriteResult{Path: path, Size: size}, nil
	}
}

func fileWriteErr(err error) *protocol.Error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "no such folder"}
	case errors.Is(err, os.ErrPermission):
		return &protocol.Error{Code: protocol.CodeForbidden, Message: "the folder is not writable by this node's account"}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: "create the temp file: " + err.Error()}
}
