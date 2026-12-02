package assets

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"text/tabwriter"

	"barelyworkingcode/operator/internal/session"
)

// assetIDForm is the id form the node accepts; an argument that matches it is an id, anything else a name.
var assetIDForm = regexp.MustCompile(`^a[0-9]{1,12}-[0-9]{1,2}$`)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "assets",
		Summary: "list the images and files a session's output names",
		Usage:   "op assets <session> [-n <rows>] [--json] | op assets <session> <id-or-name> [-o <file>] [--json]",
		Args: []base.Arg{
			{Name: "session", Summary: sessions.SessionArg, Required: true},
			{Name: "asset", Summary: "an id from the list, or a name (the newest asset with that name); reads that asset instead of listing"},
		},
		Flags: []base.Flag{
			{Name: base.CountFlagName, Value: "rows", Summary: fmt.Sprintf("how many of the newest assets, 1 to %d; default %d", session.MaxAssetRows, session.DefaultAssetRows)},
			{Name: "-o", Value: "file", Summary: "with an asset, write the bytes to this new file, mode 0600; an existing file is never overwritten"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			if len(c.Args) > 1 {
				if _, n := c.Flags[base.CountFlagName]; n {
					return base.Result{}, base.Usage("drop -n, or drop the asset", "-n lists assets; it cannot be used with an asset id")
				}
				return readAsset(deps)(c)
			}
			if _, o := c.Flags["-o"]; o {
				return base.Result{}, base.Usage("pass an id or name: op assets "+c.Args[0]+" <id-or-name> -o <file>", "-o needs an asset to write")
			}
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			limit, err := base.CountFlag(c, "assets", "row", session.DefaultAssetRows, session.MaxAssetRows)
			if err != nil {
				return base.Result{}, err
			}
			var res session.AssetsResult
			if err := callAsset(deps, t, c.Trace, "assets", session.AssetsParams{Name: t.Name, Limit: limit}, &res); err != nil {
				return base.Result{}, err
			}
			if res.Assets == nil {
				res.Assets = []session.AssetRow{}
			}
			text := "no assets\n"
			if len(res.Assets) > 0 {
				text = assetTable(res.Assets)
				if !c.JSON && !link.IsTerminal(deps.Stdout) {
					text = sessions.QuoteData(t.String(), fmt.Sprintf("newest %d assets", len(res.Assets)), text)
				}
			}
			doc := struct {
				Target string `json:"target"`
				session.AssetsResult
			}{t.String(), res}
			return base.Result{Text: text, Data: doc}, nil
		},
	}
}

func assetTable(rows []session.AssetRow) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tENTRY\tNAME\tTYPE\tSIZE\tSTATE")
	for _, r := range rows {
		state := r.State
		if r.Reason != "" {
			state += "/" + r.Reason
		}
		typ, size := "-", "-"
		if r.Type != "" {
			typ = sessions.OneLine(r.Type)
		}
		if r.Bytes > 0 {
			size = assetSize(r.Bytes)
		}
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", sessions.OneLine(r.ID), r.Entry, sessions.OneLine(r.Name), typ, size, sessions.OneLine(state))
	}
	w.Flush()
	return b.String()
}

func assetSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%d KB", (n+512)/1024)
}

// readAsset is op assets <session> <id-or-name>: it writes one asset's bytes to stdout or to -o.
func readAsset(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		out, toFile := c.Flags["-o"]
		if toFile && out == "" {
			return base.Result{}, base.Usage("name the file: op assets "+c.Args[0]+" "+c.Args[1]+" -o chart.png", "-o needs a file name")
		}
		if !toFile {
			if c.JSON {
				return base.Result{}, base.Usage("pass -o <file>: a --json document and the bytes cannot share stdout", "--json prints a document, not the bytes")
			}
			if link.IsTerminal(deps.Stdout) {
				return base.Result{}, base.Usage("pass -o <file>, or redirect the output: op assets "+c.Args[0]+" "+c.Args[1]+" -o <file>",
					"op assets writes the file's bytes; pass -o <file> or redirect the output")
			}
		}
		id := c.Args[1]
		if !assetIDForm.MatchString(id) {
			if id, err = assetIDByName(deps, t, c.Trace, id); err != nil {
				return base.Result{}, err
			}
		}
		var res session.AssetResult
		if err := callAsset(deps, t, c.Trace, "asset", session.AssetParams{Name: t.Name, ID: id, Download: true}, &res); err != nil {
			return base.Result{}, err
		}
		if err := assetStateError(t, id, res); err != nil {
			return base.Result{}, err
		}
		if int64(len(res.Data)) != res.Bytes {
			return base.Result{}, base.Failed("see: op assets "+t.String(), "the node sent %d bytes of asset %s, which has %d", len(res.Data), id, res.Bytes)
		}
		if !toFile {
			if _, err := deps.Stdout.Write(res.Data); err != nil {
				return base.Result{}, base.Failed("check the output the bytes go to", "cannot write the asset to stdout: %v", err)
			}
			return base.Result{}, nil
		}
		if err := writeNewFile(out, res.Data); err != nil {
			return base.Result{}, err
		}
		doc := struct {
			Target string `json:"target"`
			ID     string `json:"id"`
			Name   string `json:"name"`
			File   string `json:"file"`
			Type   string `json:"type"`
			Bytes  int64  `json:"bytes"`
			Output string `json:"output"`
		}{t.String(), res.ID, res.Name, res.File, res.Type, res.Bytes, out}
		return base.Result{Text: fmt.Sprintf("wrote %d bytes (%s) to %s\n", res.Bytes, sessions.OneLine(res.Type), out), Data: doc}, nil
	}
}

// assetIDByName finds the newest asset with the given name; the node lists oldest first.
func assetIDByName(deps base.Deps, t link.SessionTarget, trace, name string) (string, error) {
	var list session.AssetsResult
	if err := callAsset(deps, t, trace, "assets", session.AssetsParams{Name: t.Name, Limit: session.MaxAssetRows}, &list); err != nil {
		return "", err
	}
	for i := len(list.Assets) - 1; i >= 0; i-- {
		if list.Assets[i].Name == name || list.Assets[i].File == name {
			return list.Assets[i].ID, nil
		}
	}
	return "", &base.Error{
		Message: fmt.Sprintf("session %s has no asset named %s", t, sessions.OneLine(name)),
		Hint:    "run: op assets " + t.String(),
		Code:    base.CodeNotFound,
	}
}

// assetStateError turns an answer that carries no bytes into the exit code of its state.
func assetStateError(t link.SessionTarget, id string, res session.AssetResult) *base.Error {
	hint := "see: op assets " + t.String()
	why := sessions.OneLine(res.Why)
	switch res.State {
	case "ok":
		return nil
	case "missing":
		return &base.Error{Message: fmt.Sprintf("asset %s of %s is missing: %s", id, t, why), Hint: hint, Code: base.CodeNotFound}
	case "too_large", "refused":
		return base.Failed(hint, "asset %s of %s is not available: %s", id, t, why)
	}
	return base.Failed(hint, "asset %s of %s has the state %q, which this op does not know", id, t, sessions.OneLine(res.State))
}

// callAsset calls the node on the session's host.
func callAsset(deps base.Deps, t link.SessionTarget, trace, method string, params, result any) error {
	ctx := context.Background()
	conn, err := link.ConnectHost(ctx, deps, t.Host, trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(ctx, method, params, result); err != nil {
		return link.NodeCallError(t.Host, fmt.Errorf("%s: %w", method, err))
	}
	return nil
}

// writeNewFile creates path with O_EXCL: an existing file, symlink or special file is never opened, so
// nothing is overwritten or followed.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &base.Error{Message: fmt.Sprintf("%s already exists", path), Hint: "choose another file or remove it", Code: base.CodeExists}
		}
		return base.Failed("check the folder exists and you can write to it", "cannot create %s: %v", path, errors.Unwrap(err))
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return base.Failed("check the disk has room", "cannot write %s: %v", path, errors.Unwrap(err))
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return base.Failed("check the disk has room", "cannot write %s: %v", path, errors.Unwrap(err))
	}
	return nil
}
