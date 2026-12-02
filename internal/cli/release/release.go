// Package release is op release: the builds a chief node hands to the nodes that pull from it.
package release

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/release"
)

const versionWait = 20 * time.Second

type releaseList struct {
	Releases []release.Row `json:"releases"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "release",
		Summary: "keep the op builds the nodes upgrade to",
		Usage:   "op release <add|ls> ...",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "add op builds; a node that pulls from this one then replaces its op when no session is in a turn",
				Usage:   "op release add <file>... [--json]",
				Args:    []base.Arg{{Name: "file", Summary: "a build named op-<os>-<arch> (the scripts/build.sh output)", Required: true, Variadic: true}},
				Handler: releaseAdd(deps),
			},
			{
				Name:    "ls",
				Summary: "list the builds, one per platform",
				Usage:   "op release ls [--json]",
				Handler: releaseLs(deps),
			},
		},
	}
}

func releaseAdd(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		platforms := make([]string, len(c.Args))
		for i, path := range c.Args {
			p, err := release.PlatformOf(filepath.Base(path))
			if err != nil {
				return base.Result{}, base.Usage("name the file as scripts/build.sh does: op-<os>-<arch>", "%v", err)
			}
			platforms[i] = p
		}
		if err := chiefpin.Guard(deps.StateDir); err != nil {
			return base.Result{}, managed(err)
		}
		bases := make([]string, len(c.Args))
		absPaths := make([]string, len(c.Args))
		for i, path := range c.Args {
			abs, err := filepath.Abs(path)
			if err != nil {
				return base.Result{}, base.Failed("check the file path", "resolve %s: %v", path, err)
			}
			if _, err := os.Stat(abs); err != nil {
				return base.Result{}, base.Failed("check the file path", "stat %s: %v", path, err)
			}
			absPaths[i] = abs
			bases[i] = filepath.Base(path)
		}
		if err := allowReleaseAdd(deps, c, "op release add "+strings.Join(bases, " "), absPaths); err != nil {
			return base.Result{}, err
		}
		store := release.New(deps.StateDir)
		added := make([]release.Row, 0, len(c.Args))
		var text strings.Builder
		for i, path := range c.Args {
			version, err := buildVersion(path, platforms[i])
			if err != nil {
				return base.Result{}, base.Failed("pass a build of op for "+platforms[i], "%v", err)
			}
			row, err := store.Add(path, platforms[i], version, time.Now())
			if err != nil {
				return base.Result{}, base.Failed("check the file and "+deps.StateDir+" are readable and writable", "add %s: %v", filepath.Base(path), err)
			}
			added = append(added, row)
			fmt.Fprintf(&text, "%s %s %s\n", row.Platform, row.Version, row.SHA256[:12])
		}
		chiefpin.Changed()
		wakeUpgrade(deps, c)
		return base.Result{Text: text.String(), Data: releaseList{added}}, nil
	}
}

// allowReleaseAdd sends owner.allow with the resolved build paths so a valid standing release grant can verify them.
func allowReleaseAdd(deps base.Deps, c base.Call, command string, files []string) error {
	conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	var out struct{}
	return link.AskedCall(conn, "owner.allow", map[string]any{"command": command, "files": files}, &out)
}

// wakeUpgrade runs job upgrade now, so this node takes a build for its own platform at once. It is best
// effort: the node may hand over before it answers, and the job's own round catches up.
func wakeUpgrade(deps base.Deps, c base.Call) {
	_ = link.CallLocal(deps, c, "node.jobs.run", map[string]string{"name": "upgrade"}, &struct{}{})
}

func managed(err error) error {
	if m, ok := err.(*chiefpin.ManagedError); ok {
		return base.Failed("run it on "+m.Chief, "%v", err)
	}
	return base.Failed("run: op node top", "%v", err)
}

// buildVersion is what the build says its version is when it runs here, else the stamp it was linked with.
func buildVersion(path, platform string) (string, error) {
	if platform != runtime.GOOS+"-"+runtime.GOARCH {
		return install.BuiltVersion(path), nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, abs, "version", "--json").Output()
	if err != nil {
		if _, serr := os.Stat(abs); serr != nil {
			return "", serr
		}
		return "", fmt.Errorf("%s does not run here (version --json): %v", filepath.Base(path), err)
	}
	var info buildinfo.Info
	if err := json.Unmarshal(out, &info); err != nil || info.Version == "" {
		return "", fmt.Errorf("%s does not answer version --json", filepath.Base(path))
	}
	if got := info.OS + "-" + info.Arch; got != platform {
		return "", fmt.Errorf("%s is a build for %s, not %s as its name says", filepath.Base(path), got, platform)
	}
	return info.Version, nil
}

func releaseLs(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(base.Call) (base.Result, error) {
		rows, err := release.New(deps.StateDir).List()
		if err != nil {
			return base.Result{}, base.Failed("fix or remove "+deps.StateDir+"/releases/releases.json", "%v", err)
		}
		if len(rows) == 0 {
			return base.Result{Text: "no releases\n", Data: releaseList{rows}}, nil
		}
		var b strings.Builder
		w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, r := range rows {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Platform, r.Version, r.SHA256[:12], r.AddedAt.Format(time.RFC3339))
		}
		w.Flush()
		return base.Result{Text: b.String(), Data: releaseList{rows}}, nil
	}
}
