package page

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/mockup"

	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/page"
)

const FixHint = "fix ~/.op/page.json"

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "page",
		Summary: "get the link to this node's page, and open it",
		Usage:   "op page link|focus|apps|counts|mockup|open",
		Subs: []base.Verb{
			{
				Name:    "link",
				Summary: "print the URL that opens the page; no key once the node serves HTTPS and holds a passkey, or on an HTTPS base with a passkey",
				Usage:   "op page link [--base <url>] [--new] [--json] | op page link --open [--json]",
				Flags: []base.Flag{
					{Name: "--base", Value: "url", Summary: "the URL a device uses to reach this page, such as http://mac.lan:7181; kept in page.json"},
					{Name: "--new", Summary: "make a new key; every link and browser signed in with the old key stops working"},
					{Name: "--open", Summary: "open the page in this machine's browser through a one-time address; not with --base or --new"},
				},
				Handler: pageLink(deps),
			},
			{
				Name:    "focus",
				Summary: "chief only: bring a session's pane to the front on every open page",
				Usage:   "op page focus <session> [--json]",
				Args:    []base.Arg{{Name: "session", Summary: "name, local/name or <host>/name", Required: true}},
				Handler: pageFocus(deps),
			},
			{
				Name:    "apps",
				Summary: "chief only: list the paired native apps and their push registrations, or remove one",
				Usage:   "op page apps [--json] | op page apps rm <id> [--json]",
				Args: []base.Arg{
					{Name: "rm", Summary: "the word rm, to remove an app"},
					{Name: "id", Summary: "the app or push id from op page apps, with rm"},
				},
				Handler: pageApps(deps),
			},
			{
				Name:    "counts",
				Summary: "print how often each screen and feature of the page and the app was used, highest first",
				Usage:   "op page counts [--days <n>] [--json]",
				Flags:   []base.Flag{{Name: "--days", Value: "n", Summary: "the last n days, today included; default 7"}},
				Handler: pageCounts(deps),
			},
			mockup.Verb(deps),
			openVerb(deps),
		},
	}
}

func pageLinkCall(deps base.Deps, c base.Call, base string, fresh bool) (page.LinkResult, error) {
	var res page.LinkResult
	params := page.LinkParams{Base: base, New: fresh}
	if !fresh {
		err := link.CallNode(deps, hosts.Local, c.Trace, "page.link", params, &res)
		return res, err
	}
	// A new key signs every browser out: the node holds the call for the owner's Allow.
	return res, link.AskedLocal(deps, c, "page.link", params, &res)
}

func pageLink(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		_, fresh := c.Flags["--new"]
		if _, open := c.Flags["--open"]; open {
			if _, hasBase := c.Flags["--base"]; hasBase || fresh {
				return base.Result{}, base.Usage("drop --base and --new, or drop --open", "--open cannot be used with --base or --new")
			}
			return openPage(deps)(c)
		}
		res, err := pageLinkCall(deps, c, c.Flags["--base"], fresh)
		if err != nil {
			return base.Result{}, err
		}
		text := res.URL + "\n"
		if res.Note != "" {
			text += res.Note + "\n"
		}
		return base.Result{Text: text, Data: res}, nil
	}
}

// openPage hands the browser a one-time address on a loopback port that redirects to the link, so the
// key is never in the arguments of the opener, where any local process could read it with ps.
func openPage(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		res, err := pageLinkCall(deps, c, "", false)
		if err != nil {
			return base.Result{}, err
		}
		opener, args := BrowserOpener()
		path, lookErr := exec.LookPath(opener)
		if opener == "" || lookErr != nil {
			return base.Result{Text: res.URL + "\nno browser opener found; open the link above\n", Data: map[string]any{"opened": false, "url": res.URL}}, nil
		}
		if err := OpenThroughRedirect(path, args, res.URL); err != nil {
			return base.Result{}, base.Failed("run: op page link, and open the link yourself", "open the browser: %v", err)
		}
		cfg, _, _ := page.LoadConfig(deps.StateDir)
		pageURL := cfg.BaseURL()
		return base.Result{Text: "opened " + pageURL + "\n", Data: map[string]any{"opened": true, "url": pageURL}}, nil
	}
}

func BrowserOpener() (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler"}
	}
	return "xdg-open", nil
}

func OpenThroughRedirect(opener string, args []string, target string) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen on loopback: %w", err)
	}
	defer ln.Close()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	route := "/" + hex.EncodeToString(nonce[:])
	hit := make(chan struct{})
	var answered atomic.Bool
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != route || !answered.CompareAndSwap(false, true) {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target, http.StatusFound)
			close(hit)
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	cmd := exec.Command(opener, append(args, "http://"+ln.Addr().String()+route)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	select {
	case <-hit:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx) // lets the redirect reach the browser before the listener closes
	case <-time.After(30 * time.Second):
		return fmt.Errorf("the browser did not ask for the page within 30s")
	}
	return nil
}

// TailnetFlags are the --tailnet-signin flags of op node up. Mode is "" when the flag is absent.
type TailnetFlags struct {
	Mode    string
	Devices []string
}

// Prepare is op node up --page before the node starts: it checks page.json and gives it a port
// where the port rule says so, then applies --tls and the tailnet sign-in flags.
func Prepare(deps base.Deps, tls bool, ts TailnetFlags) error {
	if _, _, err := page.LoadConfig(deps.StateDir); err != nil {
		return base.Usage(FixHint, "%v", err)
	}
	c, err := page.EnsurePort(deps.StateDir)
	if err != nil {
		return base.Failed("check the permissions of ~/.op", "%v", err)
	}
	changed := false
	if tls && c.TLS != page.TLSTailnet {
		c.TLS, changed = page.TLSTailnet, true
	}
	tsChanged, err := applyTailnetSignIn(&c, ts)
	if err != nil {
		return err
	}
	if changed || tsChanged {
		if err := page.SaveConfig(deps.StateDir, c); err != nil {
			return base.Failed("check the permissions of ~/.op", "save the page config: %v", err)
		}
	}
	return nil
}

const tailnetHint = "run: op node up --page --tls --tailnet-signin require --tailnet-signin-device <node>"

// applyTailnetSignIn folds the flags into c and refuses a mode the page would not load.
func applyTailnetSignIn(c *page.Config, ts TailnetFlags) (bool, error) {
	if ts.Mode == "" {
		if len(ts.Devices) > 0 && c.TailnetSignIn == "" {
			return false, base.Usage(tailnetHint, "--tailnet-signin-device needs --tailnet-signin require")
		}
		if len(ts.Devices) == 0 {
			return false, nil
		}
	}
	for _, d := range ts.Devices {
		if strings.TrimSpace(d) == "" {
			return false, base.Usage(tailnetHint, "--tailnet-signin-device needs a node name")
		}
	}
	mode := ts.Mode
	if mode == "" {
		mode = c.TailnetSignIn
	}
	switch mode {
	case "off":
		if len(ts.Devices) > 0 {
			return false, base.Usage(tailnetHint, "--tailnet-signin-device needs --tailnet-signin require, not off")
		}
		had := c.TailnetSignIn != "" || len(c.TailnetSignInDevices) > 0
		c.TailnetSignIn, c.TailnetSignInDevices = "", nil
		return had, nil
	case authz.TailnetRequire:
	default:
		return false, base.Usage(tailnetHint, "--tailnet-signin %q is not off or require", mode)
	}
	devices := c.TailnetSignInDevices
	if len(ts.Devices) > 0 {
		devices = ts.Devices
	}
	if len(devices) == 0 {
		return false, base.Usage(tailnetHint, "--tailnet-signin %s needs --tailnet-signin-device <node>: no device is listed", mode)
	}
	if c.TLS != page.TLSTailnet {
		return false, base.Usage(tailnetHint, "--tailnet-signin needs --tls: the identity check runs on the tailnet listener only")
	}
	changed := c.TailnetSignIn != mode || !slices.Equal(c.TailnetSignInDevices, devices)
	c.TailnetSignIn, c.TailnetSignInDevices = mode, slices.Clone(devices)
	return changed, nil
}

func Configured(deps base.Deps) bool {
	_, err := os.Stat(page.ConfigPath(deps.StateDir))
	return err == nil
}

// Start asks the running node to serve the page, and returns once its listener is bound.
func Start(deps base.Deps, c base.Call, listen []string) (page.StartResult, string, error) {
	var res page.StartResult
	if err := link.CallNode(deps, hosts.Local, c.Trace, "page.start", page.StartParams{Listen: listen}, &res); err != nil {
		return res, "", err
	}
	return res, "page: " + res.Base + "\n", nil
}

func pageFocus(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		var res page.FocusResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "page.focus", page.FocusParams{Session: t.String()}, &res); err != nil {
			return base.Result{}, err
		}
		text := "focused " + res.Session + " on the page\n"
		if res.Viewers == 0 {
			text = "no page is open: run op page link --open\n"
		}
		return base.Result{Text: text, Data: res}, nil
	}
}

type appDevice struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Device    string `json:"device"`
	NodeID    string `json:"node_id"`
	CreatedAt string `json:"created_at"`
}

type appPush struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Device    string `json:"device"`
	NodeID    string `json:"node_id"`
	Env       string `json:"env"`
	CreatedAt string `json:"created_at"`
}

type appsResult struct {
	Apps []appDevice `json:"apps"`
	Push []appPush   `json:"push"`
}

func pageApps(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) > 0 {
			return pageAppsRm(deps)(c)
		}
		var res appsResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "page.apps", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		if len(res.Apps) == 0 && len(res.Push) == 0 {
			return base.Result{Text: "no paired apps\n", Data: res}, nil
		}
		var b strings.Builder
		for _, a := range res.Apps {
			created, _, _ := strings.Cut(a.CreatedAt, "T")
			fmt.Fprintf(&b, "%s  %s  %s  created %s\n", a.ID, a.Label, a.Device, created)
		}
		for _, p := range res.Push {
			created, _, _ := strings.Cut(p.CreatedAt, "T")
			fmt.Fprintf(&b, "%s  %s  %s  push %s  registered %s\n", p.ID, p.Label, p.Device, p.Env, created)
		}
		return base.Result{Text: b.String(), Data: res}, nil
	}
}

func pageAppsRm(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) != 2 || c.Args[0] != "rm" {
			return base.Result{}, base.Usage("run: op page apps rm <id>", "usage: op page apps [rm <id>]")
		}
		var res struct {
			Removed string `json:"removed"`
		}
		if err := link.CallNode(deps, hosts.Local, c.Trace, "page.apps.rm", map[string]string{"id": c.Args[1]}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: "removed " + res.Removed + "\n", Data: res}, nil
	}
}

func pageCounts(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		days := 7
		if v, ok := c.Flags["--days"]; ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return base.Result{}, base.Usage("run: op page counts --days 7", "--days %q is not a whole number above zero", v)
			}
			days = n
		}
		res, err := page.ReadCounts(deps.StateDir, days, time.Now())
		if err != nil {
			return base.Result{}, base.Failed("check ~/.op/counts.json", "read the counts: %v", err)
		}
		highestFirst(res.Counts)
		if len(res.Counts) == 0 {
			return base.Result{Text: "no counts\n", Data: res}, nil
		}
		var sums []page.CountRow
		for _, row := range res.Counts {
			i := slices.IndexFunc(sums, func(s page.CountRow) bool { return s.Name == row.Name && s.Client == row.Client })
			if i < 0 {
				sums = append(sums, row)
				continue
			}
			sums[i].N += row.N
		}
		highestFirst(sums)
		var b strings.Builder
		for _, s := range sums {
			fmt.Fprintf(&b, "%s  %s  %d\n", s.Name, s.Client, s.N)
		}
		return base.Result{Text: b.String(), Data: res}, nil
	}
}

func highestFirst(rows []page.CountRow) {
	slices.SortFunc(rows, func(a, b page.CountRow) int {
		return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Client, b.Client), cmp.Compare(b.Day, a.Day))
	})
}

func openVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "open",
		Summary: "operator and root chief only: open a read-only file from this node or a mesh peer as a pane on every open page",
		Usage:   "op page open [<node>:]<path> [--json]",
		Args:    []base.Arg{{Name: "path", Summary: "[<node>:]<path>; a leading ~ is the home folder of that node; a relative path is read against the working directory", Required: true}},
		Handler: pageOpen(deps),
	}
}

// SplitFileTarget separates a leading node name from the path. A prefix with a slash, or a Windows drive letter, is part of the path.
func SplitFileTarget(arg string) (host, path string) {
	prefix, rest, ok := strings.Cut(arg, ":")
	if !ok || prefix == "" || strings.ContainsAny(prefix, `/\`) {
		return hosts.Local, arg
	}
	if len(prefix) == 1 && (prefix[0]|0x20 >= 'a' && prefix[0]|0x20 <= 'z') && (strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)) {
		return hosts.Local, arg
	}
	return prefix, rest
}

func pageOpen(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) != 1 || c.Args[0] == "" {
			return base.Result{}, base.Usage("run: op page open [<node>:]<path>", "pass one file path")
		}
		host, path := SplitFileTarget(c.Args[0])
		if path == "" {
			return base.Result{}, base.Usage("run: op page open [<node>:]<path>", "pass one file path")
		}
		if host == hosts.Local && !strings.HasPrefix(path, "~") && !filepath.IsAbs(path) {
			abs, err := filepath.Abs(path)
			if err != nil {
				return base.Result{}, base.Failed("pass an absolute path", "resolve %s: %v", path, err)
			}
			path = abs
		}
		var res page.FileOpenResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "page.open", page.FileOpenParams{Host: host, Path: path}, &res); err != nil {
			var be *base.Error
			if errors.As(err, &be) && be.Code == base.CodeNotFound {
				be.Code, be.Wire = base.CodeFailed, "not_found"
			}
			return base.Result{}, err
		}
		where := res.Path
		if res.Host != hosts.Local {
			where = res.Host + ":" + res.Path
		}
		text := fmt.Sprintf("opened %s on the page\n", where)
		if res.Viewers == 0 {
			text = fmt.Sprintf("registered %s; no page is open yet: run op page link --open\n", where)
		}
		return base.Result{Text: text, Data: res}, nil
	}
}
