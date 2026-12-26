// Package cp is op cp: copy one file between this node and mesh peers.
package cp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/page"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
)

const usage = "op cp [<node>:]<src> [<node>:]<dst> [--force] [--json]"

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "cp",
		Summary: "operator and root chief only: copy one file between this node and mesh peers, up to 25 MiB",
		Usage:   usage,
		Args: []base.Arg{
			{Name: "src", Summary: "[<node>:]<path> of the file to read; a leading ~ is the home folder of that node", Required: true},
			{Name: "dst", Summary: "[<node>:]<path> of the file to write; its folder must exist", Required: true},
		},
		Flags:   []base.Flag{{Name: "--force", Summary: "replace the destination if it exists"}},
		Handler: run(deps),
	}
}

type end struct {
	Node string `json:"node"`
	Path string `json:"path"`
}

type result struct {
	Src  end   `json:"src"`
	Dst  end   `json:"dst"`
	Size int64 `json:"size"`
}

type fileMeta struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Mode int    `json:"mode"`
}

type target struct{ host, path string }

func parse(arg string) (target, error) {
	host, path := page.SplitFileTarget(arg)
	if path == "" {
		return target{}, base.Usage("run: op help cp", "usage: "+usage)
	}
	if host == hosts.Local && !strings.HasPrefix(path, "~") && !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return target{}, base.Failed("pass an absolute path", "resolve %s: %v", path, err)
		}
		path = abs
	}
	return target{host, path}, nil
}

func run(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) != 2 {
			return base.Result{}, base.Usage("run: op help cp", "usage: "+usage)
		}
		src, err := parse(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		dst, err := parse(c.Args[1])
		if err != nil {
			return base.Result{}, err
		}
		_, force := c.Flags["--force"]
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// One connection per end: an undrained read stream holds its connection's reader.
		sconn, err := link.ConnectHost(ctx, deps, src.host, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer sconn.Close()
		dconn, err := link.ConnectHost(ctx, deps, dst.host, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer dconn.Close()
		res, err := copyFile(ctx, sconn, dconn, src, dst, force)
		if err != nil {
			return base.Result{}, err
		}
		text := fmt.Sprintf("copied %s to %s, %d bytes\n", c.Args[0], c.Args[1], res.Size)
		return base.Result{Text: text, Data: res}, nil
	}
}

func copyFile(ctx context.Context, sconn, dconn *client.Conn, src, dst target, force bool) (result, error) {
	r, err := sconn.OpenBytes(ctx, "file.read", map[string]any{"path": src.path})
	if err != nil {
		return result{}, link.NodeCallError(src.host, err)
	}
	var w *client.ByteStream
	var wframes <-chan protocol.Frame
	rframes := r.Frames()
	var meta fileMeta
	res := result{Src: end{src.host, src.path}, Dst: end{dst.host, dst.path}}
	for {
		select {
		case f, ok := <-rframes:
			if !ok {
				return result{}, base.Failed("run: op node ls", "the connection to %s ended before the copy finished", src.host)
			}
			switch f.Type {
			case protocol.TypeControl:
				_ = json.Unmarshal(f.Control, &meta)
				res.Src.Path = meta.Path
				if w, err = dconn.OpenBytes(ctx, "file.write", map[string]any{"path": dst.path, "size": meta.Size, "mode": meta.Mode, "force": force}); err != nil {
					return result{}, link.NodeCallError(dst.host, err)
				}
				wframes = w.Frames()
			case protocol.TypeData:
				if err := w.Data(f.Data); err != nil {
					return result{}, link.NodeCallError(dst.host, err)
				}
			case protocol.TypeError:
				return result{}, link.NodeCallError(src.host, f.Error)
			case protocol.TypeResponse:
				rframes = nil
				if err := w.End(); err != nil {
					return result{}, link.NodeCallError(dst.host, err)
				}
			}
		case f, ok := <-wframes:
			if !ok {
				return result{}, base.Failed("run: op node ls", "the connection to %s ended before the copy finished", dst.host)
			}
			switch f.Type {
			case protocol.TypeError:
				return result{}, link.NodeCallError(dst.host, f.Error)
			case protocol.TypeResponse:
				var out struct {
					Path string `json:"path"`
					Size int64  `json:"size"`
				}
				if err := json.Unmarshal(f.Result, &out); err != nil {
					return result{}, base.Failed("", "unexpected answer from %s", dst.host)
				}
				res.Dst.Path, res.Size = out.Path, out.Size
				return res, nil
			}
		}
	}
}
