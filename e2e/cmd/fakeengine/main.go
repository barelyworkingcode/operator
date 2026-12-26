// Command fakeengine stands in for docker in an optest run. It keeps images, volumes and containers in one state folder
// shared by every op process of the run, logs each call for the golden argv checks, and never runs an argument it is given.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/template"
)

func main() {
	dir := engineDir()
	lock, err := lockState(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeengine:", err)
		os.Exit(125)
	}
	args := os.Args[1:]
	s, err := loadState(dir)
	if err == nil {
		err = logCall(dir, filepath.Base(os.Args[0]), args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeengine:", err)
		os.Exit(125)
	}
	e := &eng{s: s}
	code := e.run(args)
	if e.dirty {
		if err := saveState(dir, s); err != nil {
			fmt.Fprintln(os.Stderr, "fakeengine:", err)
			os.Exit(125)
		}
	}
	lock.Close()
	os.Stdout.Write(e.out.Bytes())
	os.Stderr.Write(e.errb.Bytes())
	os.Exit(code)
}

type eng struct {
	s         *state
	out, errb bytes.Buffer
	dirty     bool
	args      []string
}

func (e *eng) fail(code int, format string, a ...any) int {
	fmt.Fprintf(&e.errb, format+"\n", a...)
	return code
}

func (e *eng) notModelled() int {
	return e.fail(125, "fakeengine: not modelled: docker %s", strings.Join(e.args, " "))
}

func (e *eng) run(args []string) int {
	e.args = args
	sub := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub(0) + " " + sub(1) {
	case "image inspect":
		return e.inspect(args[2:], "image")
	case "image ls":
		return e.imageLs(args[2:])
	case "image rm":
		return e.rmi(args[2:])
	case "volume create":
		return e.volumeCreate(args[2:])
	case "volume inspect":
		return e.inspect(args[2:], "volume")
	case "volume ls":
		return e.volumeLs(args[2:])
	case "volume rm":
		return e.volumeRm(args[2:])
	case "container inspect":
		return e.inspect(args[2:], "container")
	case "container ls":
		return e.ps(args[2:])
	case "container rm":
		return e.rm(args[2:])
	case "system df":
		return e.systemDf()
	}
	switch sub(0) {
	case "version":
		fmt.Fprintln(&e.out, "27.0.0-fake")
		return 0
	case "info":
		fmt.Fprintln(&e.out, arch())
		return 0
	case "build":
		return e.build(args[1:])
	case "images":
		return e.images(args[1:])
	case "rmi":
		return e.rmi(args[1:])
	case "create", "run":
		return e.create(args[1:], sub(0) == "run")
	case "start", "stop":
		return e.startStop(args[1:], sub(0) == "start")
	case "rm":
		return e.rm(args[1:])
	case "inspect":
		return e.inspect(args[1:], "")
	case "ps":
		return e.ps(args[1:])
	case "stats":
		return e.stats(args[1:])
	case "exec":
		return e.exec(args[1:])
	}
	return e.notModelled()
}

// systemDf answers `docker system df -v --format json`: one object, every item 1 MB (containers in exponent form, with a link alias first), as docker prints it.
func (e *eng) systemDf() int {
	var imgs, ctrs, vols []map[string]string
	for _, im := range e.s.Images {
		imgs = append(imgs, map[string]string{"ID": im.ID, "UniqueSize": "1MB"})
	}
	for _, c := range e.s.Containers {
		ctrs = append(ctrs, map[string]string{"Names": "linked/alias," + c.Name, "Size": "1e+03kB (virtual 2MB)"})
	}
	for _, v := range e.s.Volumes {
		vols = append(vols, map[string]string{"Name": v.Name, "Size": "1MB"})
	}
	if err := json.NewEncoder(&e.out).Encode(map[string]any{"Images": imgs, "Containers": ctrs, "Volumes": vols}); err != nil {
		return e.fail(125, "fakeengine: %v", err)
	}
	return 0
}

func arch() string {
	if runtime.GOARCH == "arm64" {
		return "aarch64"
	}
	return "x86_64"
}

// opts holds a command's flags, by the name as typed, and its operands.
type opts struct {
	flags map[string][]string
	rest  []string
}

// parse reads flags up to the first operand or "--". bools names the flags that take no value.
func parse(args []string, bools string) opts {
	o := opts{flags: map[string][]string{}}
	isBool := func(f string) bool { return slices.Contains(strings.Fields(bools), f) }
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			o.rest = append(o.rest, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			o.rest = append(o.rest, args[i:]...)
			break
		}
		name, val, hasVal := strings.Cut(a, "=")
		switch {
		case hasVal && strings.HasPrefix(a, "--"):
			o.flags[name] = append(o.flags[name], val)
		case isBool(a):
			o.flags[a] = append(o.flags[a], "true")
		case !strings.HasPrefix(a, "--") && len(a) > 2 && !strings.ContainsFunc(a[1:], func(r rune) bool { return !isBool("-" + string(r)) }):
			for _, r := range a[1:] {
				o.flags["-"+string(r)] = append(o.flags["-"+string(r)], "true")
			}
		case i+1 < len(args):
			o.flags[a] = append(o.flags[a], args[i+1])
			i++
		default:
			o.flags[a] = append(o.flags[a], "")
		}
	}
	return o
}

func (o opts) all(names ...string) []string {
	var v []string
	for _, n := range names {
		v = append(v, o.flags[n]...)
	}
	return v
}

func (o opts) get(names ...string) string {
	v := o.all(names...)
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

func (o opts) has(names ...string) bool { return len(o.all(names...)) > 0 }

func labels(kv []string) map[string]string {
	if len(kv) == 0 {
		return nil
	}
	m := map[string]string{}
	for _, l := range kv {
		k, v, _ := strings.Cut(l, "=")
		m[k] = v
	}
	return m
}

func jsonText(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return strings.TrimSpace(b.String()), err
}

// render writes one object per line with a --format template, or all of them as docker's JSON array.
func (e *eng) render(format string, objs []any) int {
	if format == "" {
		b, _ := json.MarshalIndent(objs, "", "    ")
		if objs == nil {
			b = []byte("[]")
		}
		e.out.Write(append(b, '\n'))
		return 0
	}
	tmpl, err := template.New("").Funcs(template.FuncMap{"json": jsonText}).Parse(format)
	if err != nil {
		return e.fail(125, "template parsing error: %v", err)
	}
	for _, o := range objs {
		if err := tmpl.Execute(&e.out, o); err != nil {
			return e.fail(125, "template: %v", err)
		}
		e.out.WriteByte('\n')
	}
	return 0
}

func shortID(id string) string { return strings.TrimPrefix(id, "sha256:")[:12] }

func imageMap(im *image) map[string]any {
	return map[string]any{"Id": im.ID, "RepoTags": append([]string{}, im.RepoTags...), "Created": im.Created, "Size": 0,
		"Config": map[string]any{"Labels": im.Labels}}
}

func volumeMap(v *volume) map[string]any {
	return map[string]any{"Name": v.Name, "Labels": v.Labels, "CreatedAt": v.CreatedAt, "Driver": "local",
		"Mountpoint": "/var/lib/docker/volumes/" + v.Name + "/_data"}
}

func containerMap(c *ctr) map[string]any {
	mounts := []any{}
	for _, m := range c.Mounts {
		mounts = append(mounts, map[string]any{"Type": m.Type, "Name": m.Name, "Source": m.Source, "Destination": m.Destination, "RW": m.RW})
	}
	return map[string]any{"Id": c.ID, "Name": "/" + c.Name, "Created": c.Created, "Image": c.ImageID, "Args": c.Cmd,
		"Config":     map[string]any{"Image": c.Image, "Labels": c.Labels, "Env": c.Env, "Cmd": c.Cmd},
		"State":      map[string]any{"Status": c.Status, "Running": c.Status == "running", "Paused": false, "StartedAt": c.StartedAt, "FinishedAt": c.FinishedAt},
		"HostConfig": map[string]any{"NanoCpus": c.NanoCPUs, "Memory": c.Memory},
		"Mounts":     mounts}
}

// inspect answers inspect for one kind, or for any kind when kind is "" (plain docker inspect).
func (e *eng) inspect(args []string, kind string) int {
	o := parse(args, "-s --size")
	if t := o.get("--type"); t != "" {
		kind = t
	}
	var objs []any
	code := 0
	for _, n := range o.rest {
		var obj any
		if c := e.s.container(n); c != nil && (kind == "" || kind == "container") {
			obj = containerMap(c)
		} else if im := e.s.image(n); im != nil && (kind == "" || kind == "image") {
			obj = imageMap(im)
		} else if v := e.s.volume(n); v != nil && (kind == "" || kind == "volume") {
			obj = volumeMap(v)
		}
		if obj == nil && kind == "volume" {
			code = e.fail(1, "Error response from daemon: get %s: no such volume", n)
			continue
		}
		if obj == nil {
			code = e.fail(1, "Error: No such %s: %s", cmpOr(kind, "object"), n)
			continue
		}
		objs = append(objs, obj)
	}
	if c := e.render(o.get("--format", "-f"), objs); c != 0 {
		return c
	}
	return code
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (e *eng) build(args []string) int {
	o := parse(args, "-q --quiet --no-cache --pull --rm --force-rm")
	if o.get("--file", "-f") == "-" {
		io.Copy(io.Discard, os.Stdin)
	}
	im := &image{ID: "sha256:" + newID(), Created: now(), Labels: labels(o.all("--label"))}
	e.s.Images = append(e.s.Images, im)
	for _, t := range o.all("--tag", "-t") {
		e.s.tag(im, t)
	}
	e.dirty = true
	if o.has("-q", "--quiet") {
		fmt.Fprintln(&e.out, im.ID)
		return 0
	}
	fmt.Fprintf(&e.out, "Successfully built %s\n", shortID(im.ID))
	return 0
}

func (e *eng) imageLs(args []string) int {
	o := parse(args, "-a --all --no-trunc -q --quiet --digests")
	if o.has("-q", "--quiet") {
		for _, im := range e.s.named(o.rest) {
			if o.has("--no-trunc") {
				fmt.Fprintln(&e.out, im.ID)
			} else {
				fmt.Fprintln(&e.out, shortID(im.ID))
			}
		}
		return 0
	}
	var rows []any
	for _, im := range e.s.named(o.rest) {
		tags := im.RepoTags
		if len(tags) == 0 {
			tags = []string{"<none>:<none>"}
		}
		for _, t := range tags {
			i := strings.LastIndex(t, ":")
			rows = append(rows, map[string]any{"Repository": t[:i], "Tag": t[i+1:], "ID": shortID(im.ID)})
		}
	}
	return e.render(cmpOr(o.get("--format"), "{{.Repository}}:{{.Tag}}"), rows)
}

func (e *eng) images(args []string) int {
	o := parse(args, "-a --all --no-trunc -q --quiet")
	for _, im := range e.s.Images {
		if ok := matchRef(im, o.all("--filter", "-f")); ok {
			fmt.Fprintln(&e.out, shortID(im.ID))
		}
	}
	return 0
}

func matchRef(im *image, filters []string) bool {
	for _, f := range filters {
		k, g, _ := strings.Cut(f, "=")
		if k != "reference" {
			return false
		}
		if !slices.ContainsFunc(im.RepoTags, func(t string) bool {
			a, _ := path.Match(g, t)
			b, _ := path.Match(g, t[:strings.LastIndex(t, ":")])
			return a || b
		}) {
			return false
		}
	}
	return true
}

// rmi removes a tag, and the image with its last tag or by id. An image a container uses stays unless forced.
func (e *eng) rmi(args []string) int {
	o := parse(args, "-f --force --no-prune")
	force := o.has("-f", "--force")
	code := 0
	for _, ref := range o.rest {
		im := e.s.image(ref)
		if im == nil {
			code = e.fail(1, "Error: No such image: %s", ref)
			continue
		}
		e.dirty = true
		if tagged := slices.Contains(im.RepoTags, fullRef(ref)); tagged && len(im.RepoTags) > 1 {
			im.RepoTags = remove(im.RepoTags, fullRef(ref))
			fmt.Fprintln(&e.out, "Untagged:", fullRef(ref))
			continue
		}
		if e.s.imageInUse(im) && !force {
			code = e.fail(1, "Error response from daemon: conflict: unable to remove repository reference %q (must force) - image is being used by container %s", ref, e.s.imageUser(im).ID[:12])
			continue
		}
		e.s.Images = remove(e.s.Images, im)
		fmt.Fprintln(&e.out, "Deleted:", im.ID)
	}
	return code
}

func (e *eng) volumeCreate(args []string) int {
	o := parse(args, "")
	name := newID()
	if len(o.rest) > 0 {
		name = o.rest[0]
	}
	if e.s.volume(name) == nil {
		e.s.Volumes = append(e.s.Volumes, &volume{Name: name, Labels: labels(o.all("--label")), CreatedAt: now()})
		e.dirty = true
	}
	fmt.Fprintln(&e.out, name)
	return 0
}

func (e *eng) volumeLs(args []string) int {
	o := parse(args, "-q --quiet")
	for _, v := range e.s.Volumes {
		if matchName(v.Name, v.Labels, o.all("--filter", "-f")) {
			fmt.Fprintln(&e.out, v.Name)
		}
	}
	return 0
}

func (e *eng) volumeRm(args []string) int {
	o := parse(args, "-f --force")
	code := 0
	for _, n := range o.rest {
		v := e.s.volume(n)
		switch {
		case v == nil && o.has("-f", "--force"):
		case v == nil:
			code = e.fail(1, "Error: No such volume: %s", n)
		case e.s.volumeInUse(n):
			code = e.fail(1, "Error response from daemon: remove %s: volume is in use", n)
		default:
			e.s.Volumes = remove(e.s.Volumes, v)
			e.dirty = true
			fmt.Fprintln(&e.out, n)
		}
	}
	return code
}

// matchName applies name= (a regular expression, as docker does) and label=K[=V] filters.
func matchName(name string, lbl map[string]string, filters []string) bool {
	for _, f := range filters {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case "name":
			if ok, _ := regexp.MatchString(v, name); !ok {
				return false
			}
		case "label":
			lk, lv, hasV := strings.Cut(v, "=")
			got, ok := lbl[lk]
			if !ok || hasV && got != lv {
				return false
			}
		default:
			return false
		}
	}
	return true
}

const createBools = "--init --rm -i -t --interactive --tty -d --detach --privileged --read-only"

func (e *eng) create(args []string, run bool) int {
	o := parse(args, createBools)
	if len(o.rest) == 0 {
		return e.notModelled()
	}
	ref, name := o.rest[0], o.get("--name")
	if name == "" {
		name = "fake_" + newID()[:8]
	}
	if c := e.s.container(name); c != nil && c.Name == name {
		return e.fail(1, "Error response from daemon: Conflict. The container name \"/%s\" is already in use by container \"%s\".", name, c.ID)
	}
	im := e.s.image(ref)
	if im == nil {
		if o.get("--pull") == "never" {
			return e.fail(1, "Error: No such image: %s", ref)
		}
		im = &image{ID: "sha256:" + newID(), Created: now()}
		e.s.Images = append(e.s.Images, im)
		e.s.tag(im, ref)
	}
	c := &ctr{ID: newID(), Name: name, Image: ref, ImageID: im.ID, Argv: args, Cmd: o.rest[1:], Env: o.all("--env", "-e"),
		Labels: labels(o.all("--label", "-l")), Status: "created", Created: now(), StartedAt: zeroTime, FinishedAt: zeroTime}
	if cpus, err := strconv.ParseFloat(o.get("--cpus"), 64); err == nil {
		c.NanoCPUs = int64(cpus * 1e9)
	}
	c.Memory = memBytes(o.get("--memory", "-m"))
	for _, spec := range o.all("--mount") {
		m := mount{RW: true}
		for _, kv := range strings.Split(spec, ",") {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "type":
				m.Type = v
			case "source", "src":
				m.Source = v
			case "target", "dst", "destination":
				m.Destination = v
			case "readonly", "ro":
				m.RW = false
			}
		}
		if m.Type == "volume" {
			m.Name, m.Source = m.Source, "/var/lib/docker/volumes/"+m.Source+"/_data"
			if e.s.volume(m.Name) == nil {
				e.s.Volumes = append(e.s.Volumes, &volume{Name: m.Name, CreatedAt: now()})
			}
		}
		c.Mounts = append(c.Mounts, m)
	}
	e.dirty = true
	if run {
		if !o.has("--rm") {
			c.Status, c.StartedAt, c.FinishedAt = "exited", now(), now()
			e.s.Containers = append(e.s.Containers, c)
		}
		return 0
	}
	e.s.Containers = append(e.s.Containers, c)
	fmt.Fprintln(&e.out, c.ID)
	return 0
}

// memBytes reads docker's --memory: a number with an optional b, k, m or g.
func memBytes(s string) int64 {
	s = strings.ToLower(strings.TrimSpace(s))
	mult := int64(1)
	if s != "" {
		if i := strings.IndexByte("bkmg", s[len(s)-1]); i >= 0 {
			mult = []int64{1, 1 << 10, 1 << 20, 1 << 30}[i]
			s = s[:len(s)-1]
		}
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n * mult
}

func (e *eng) startStop(args []string, start bool) int {
	o := parse(args, "-a -i --attach --interactive")
	code := 0
	for _, n := range o.rest {
		c := e.s.container(n)
		switch {
		case c == nil:
			code = e.fail(1, "Error: No such container: %s", n)
			continue
		case start && c.Status != "running":
			c.Status, c.StartedAt = "running", now()
		case !start && c.Status == "running":
			c.Status, c.FinishedAt = "exited", now()
		}
		e.dirty = true
		fmt.Fprintln(&e.out, n)
	}
	return code
}

// rm keeps named volumes: the fake has no anonymous ones for -v to remove.
func (e *eng) rm(args []string) int {
	o := parse(args, "-f --force -v --volumes -l --link")
	force := o.has("-f", "--force")
	code := 0
	for _, n := range o.rest {
		c := e.s.container(n)
		switch {
		case c == nil && force:
		case c == nil:
			code = e.fail(1, "Error: No such container: %s", n)
		case c.Status == "running" && !force:
			code = e.fail(1, "Error response from daemon: cannot remove container \"/%s\": container is running: stop the container before removing or force remove", c.Name)
		default:
			e.s.Containers = remove(e.s.Containers, c)
			e.dirty = true
			fmt.Fprintln(&e.out, n)
		}
	}
	return code
}

func (e *eng) ps(args []string) int {
	o := parse(args, "-a --all -q --quiet --no-trunc -s --size")
	var status []string
	for _, f := range o.all("--filter", "-f") {
		if k, v, _ := strings.Cut(f, "="); k == "status" {
			status = append(status, v)
		}
	}
	other := slices.DeleteFunc(o.all("--filter", "-f"), func(f string) bool { return strings.HasPrefix(f, "status=") })
	var rows []any
	for _, c := range e.s.Containers {
		// As in docker, a status filter shows every state it names; without one, only -a shows stopped containers.
		if len(status) == 0 && !o.has("-a", "--all") && c.Status != "running" {
			continue
		}
		if len(status) > 0 && !slices.Contains(status, c.Status) || !matchName(c.Name, c.Labels, other) {
			continue
		}
		id := c.ID
		if !o.has("--no-trunc") {
			id = id[:12]
		}
		if o.has("-q", "--quiet") {
			fmt.Fprintln(&e.out, id)
			continue
		}
		rows = append(rows, map[string]any{"ID": id, "Names": c.Name, "Image": c.Image, "Status": c.Status, "State": c.Status})
	}
	if o.has("-q", "--quiet") {
		return 0
	}
	return e.render(cmpOr(o.get("--format"), "{{.Names}}"), rows)
}

func (e *eng) stats(args []string) int {
	o := parse(args, "--no-stream -a --all --no-trunc")
	var rows []any
	code := 0
	for _, n := range o.rest {
		c := e.s.container(n)
		if c == nil {
			code = e.fail(1, "Error: No such container: %s", n)
			continue
		}
		if c.Status == "running" {
			rows = append(rows, map[string]any{"Name": c.Name, "MemUsage": "0B / 0B"})
		}
	}
	if c := e.render(cmpOr(o.get("--format"), "{{json .}}"), rows); c != 0 {
		return c
	}
	return code
}

// exec answers the four commands op runs only to prepare or read a container. Nothing else runs in a fake container.
func (e *eng) exec(args []string) int {
	o := parse(args, "-i -t --interactive --tty -d --detach --privileged")
	if len(o.rest) == 0 {
		return e.notModelled()
	}
	c := e.s.container(o.rest[0])
	if c == nil {
		return e.fail(1, "Error: No such container: %s", o.rest[0])
	}
	if c.Status != "running" {
		return e.fail(1, "Error response from daemon: container %s is not running", c.ID)
	}
	cmd := o.rest[1:]
	switch {
	case slices.Equal(cmd, []string{"chown", "dev:dev", "/work"}):
	case len(cmd) >= 3 && cmd[0] == "sh" && cmd[1] == "-c" && strings.Contains(cmd[2], "chown"):
	case slices.Equal(cmd, []string{"uname", "-s", "-m"}):
		fmt.Fprintln(&e.out, "Linux", arch())
	case slices.Equal(cmd, []string{"cat", "/sys/fs/cgroup/cpu.stat"}):
		fmt.Fprintln(&e.out, "usage_usec 0")
	// op's install of its binary (internal/transport/containerexec.go): the fake keeps the SHA-256 of what is
	// written, so the probe after the write matches, and nothing written is ever run.
	case len(cmd) == 5 && cmd[0] == "sh" && cmd[1] == "-c" && strings.Contains(cmd[2], "sha256sum"):
		sum, ok := c.Files[cmd[4]]
		if !ok {
			return 3
		}
		fmt.Fprintf(&e.out, "%s  %s\n", sum, cmd[4])
	case len(cmd) == 5 && cmd[0] == "sh" && cmd[1] == "-c" && strings.Contains(cmd[2], "cat >"):
		h := sha256.New()
		io.Copy(h, os.Stdin)
		e.setFile(c, cmd[4], hex.EncodeToString(h.Sum(nil)))
	case len(cmd) == 3 && c.Files[cmd[0]] != "" && cmd[1] == "version" && cmd[2] == "--json":
		fmt.Fprintf(&e.out, "{\"OS\":\"linux\",\"Arch\":%q}\n", runtime.GOARCH)
	case len(cmd) == 4 && cmd[0] == "mv" && cmd[1] == "-f":
		if sum, ok := c.Files[cmd[2]]; ok {
			delete(c.Files, cmd[2])
			e.setFile(c, cmd[3], sum)
		}
	case len(cmd) == 3 && cmd[0] == "rm" && cmd[1] == "-f":
		if _, ok := c.Files[cmd[2]]; ok {
			delete(c.Files, cmd[2])
			e.dirty = true
		}
	default:
		return e.fail(126, "fakeengine: nothing runs in a fake container")
	}
	return 0
}

func (e *eng) setFile(c *ctr, path, sum string) {
	if c.Files == nil {
		c.Files = map[string]string{}
	}
	c.Files[path] = sum
	e.dirty = true
}
