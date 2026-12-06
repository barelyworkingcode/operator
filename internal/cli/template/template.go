package template

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"

	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/software"
	"barelyworkingcode/operator/internal/sweep"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/transport"
	"barelyworkingcode/operator/internal/workers"
)

type templateSoftware struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Check  string `json:"check"`
}

type templateDoc struct {
	Name          string                 `json:"name"`
	From          string                 `json:"from"`
	CPUs          int                    `json:"cpus"`
	Memory        string                 `json:"memory"`
	Work          string                 `json:"work"`
	Software      []templateSoftware     `json:"software"`
	Refresh       string                 `json:"refresh,omitempty"`
	Recipe        string                 `json:"recipe"`
	Revision      string                 `json:"revision"`
	Image         string                 `json:"image"`
	Containerfile string                 `json:"containerfile"`
	BuiltAt       string                 `json:"built_at"`
	Built         *bool                  `json:"built,omitempty"`      // not set by ls
	Behind        *[]template.BehindHost `json:"behind,omitempty"`     // set by show only
	Nodes         *[]template.NodeState  `json:"nodes,omitempty"`      // set by show only
	Images        *[]string              `json:"images,omitempty"`     // set by show only
	Containers    *[]string              `json:"containers,omitempty"` // set by show only
}

type templateSummary struct {
	Name          string `json:"name"`
	SoftwareCount int    `json:"software_count"`
	Recipe        string `json:"recipe"`
	Revision      string `json:"revision"`
}

func Verb(deps base.Deps, apply func(base.Deps) func(base.Call) (base.Result, error)) base.Verb {
	nameArg := base.Arg{Name: "name", Summary: "the template name", Required: true}
	softwareArg := base.Arg{Name: "software", Summary: "software names, in list order", Required: true, Variadic: true}
	return base.Verb{
		Name:    "template",
		Summary: "describe a container as a list of software",
		Usage:   "op template <create|add|rm|show|build|update|apply|destroy|ls> ...",
		Subs: []base.Verb{
			{
				Name:    "create",
				Summary: "write a new template",
				Usage:   "op template create <name> [--from <image>] [--cpus <n>] [--memory <size>] [--json]",
				Args:    []base.Arg{nameArg},
				Flags: []base.Flag{
					{Name: "--from", Value: "image", Summary: "base image (default " + template.DefaultFrom + ")"},
					{Name: "--cpus", Value: "n", Summary: "CPU cap"},
					{Name: "--memory", Value: "size", Summary: "memory cap, such as 4g"},
				},
				Handler: templateCreate(deps),
			},
			{
				Name:    "add",
				Summary: "append software to a template",
				Usage:   "op template add <name> <software>... [--json]",
				Args:    []base.Arg{nameArg, softwareArg},
				Handler: templateAdd(deps),
			},
			{
				Name:    "rm",
				Summary: "remove software from a template",
				Usage:   "op template rm <name> <software>... [--json]",
				Args:    []base.Arg{nameArg, softwareArg},
				Handler: templateRm(deps),
			},
			{
				Name:    "show",
				Summary: "show a template, its revision and its software",
				Usage:   "op template show <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: templateShow(deps),
			},
			{
				Name:    "build",
				Summary: "build the image of a template",
				Usage:   "op template build <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: templateBuild(deps),
			},
			{
				Name:    "update",
				Summary: "refresh floating tools or rebuild a template on this node",
				Usage:   "op template update <name> [--no-cache] [--json]",
				Args:    []base.Arg{nameArg},
				Flags: []base.Flag{
					{Name: "--no-cache", Summary: "rebuild every layer without cache"},
				},
				Handler: templateUpdate(deps),
			},
			{
				Name:    "apply",
				Summary: "bring one host up to date with its template",
				Usage:   "op template apply <name> <host> [--json]",
				Args:    []base.Arg{nameArg, {Name: "host", Summary: "the host to update", Required: true}},
				Handler: apply(deps),
			},
			{
				Name:    "destroy",
				Summary: "delete a template and its images",
				Usage:   "op template destroy <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: templateDestroy(deps),
			},
			{
				Name:    "ls",
				Summary: "list every template",
				Usage:   "op template ls [--json]",
				Handler: templateLs(deps),
			},
		},
	}
}

// Error maps a package error to the exit code and hint a person acts on.
func Error(deps base.Deps, sub string, err error) *base.Error {
	help := "run: op help template " + sub
	var fe *software.FileError
	switch {
	case errors.As(err, &fe):
		return base.Failed("fix "+fe.Path+", then run the command again", "%v", err)
	case errors.Is(err, software.ErrUnsafe):
		return base.Usage(help, "%v", err)
	case errors.Is(err, template.ErrNotFound):
		return &base.Error{Message: err.Error(), Hint: "run: op template ls", Code: base.CodeNotFound}
	case errors.Is(err, template.ErrExists):
		return &base.Error{Message: err.Error(), Hint: "pick another name, or run: op template show <name>", Code: base.CodeExists}
	case errors.Is(err, template.ErrInvalidName), errors.Is(err, template.ErrInvalid),
		errors.Is(err, software.ErrInvalidName), errors.Is(err, software.ErrInvalidRecipe):
		return base.Usage(help, "%v", err)
	}
	return base.Failed("check that "+template.Dir(deps.StateDir)+" is writable, then run the command again", "%v", err)
}

func NeedState(deps base.Deps) error {
	if deps.StateDir == "" {
		return base.Failed("run: op help template", "cannot find the state folder: no home folder")
	}
	return nil
}

// buildDoc describes t for the architecture of rt; a nil rt means this machine's own.
func buildDoc(deps base.Deps, rt container.Runtime, t template.Template) (templateDoc, error) {
	resolved, err := template.Resolve(deps.StateDir, t)
	if err != nil {
		return templateDoc{}, err
	}
	arch := template.HostArch()
	if rt != nil {
		arch = hostenv.RuntimeArch(context.Background(), rt)
	}
	cf, err := template.Containerfile(deps.StateDir, t, arch)
	if err != nil {
		return templateDoc{}, err
	}
	rev := template.Revision(t, cf)
	doc := templateDoc{
		Name: t.Name, From: t.From, CPUs: t.CPUs, Memory: t.Memory, Work: t.Work,
		Software: make([]templateSoftware, 0, len(resolved)),
		Refresh:  t.Refresh,
		Recipe:   template.Recipe(t), Revision: rev, Image: template.Image(t.Name, rev),
		Containerfile: template.ContainerfilePath(deps.StateDir, t.Name),
	}
	for _, r := range resolved {
		doc.Software = append(doc.Software, templateSoftware{r.Name, r.Recipe.Kind, r.Source, r.Recipe.Check})
	}
	return doc, nil
}

func fullDoc(deps base.Deps, rt container.Runtime, sub string, t template.Template) (templateDoc, error) {
	doc, err := buildDoc(deps, rt, t)
	if err != nil {
		return doc, Error(deps, sub, err)
	}
	if rt == nil {
		return doc, nil
	}
	built, builtAt, err := imageBuilt(deps, rt, doc.Image)
	if err != nil {
		hint := "run: " + rt.Advice(container.AdviceListImages, "")
		return doc, base.Failed(hint, "cannot check the image %s: %v", doc.Image, err)
	}
	doc.Built = &built
	doc.BuiltAt = builtAt
	return doc, nil
}

func docResult(deps base.Deps, sub string, t template.Template) (base.Result, error) {
	rt, err := docEngine(deps)
	if err != nil {
		return base.Result{}, err
	}
	doc, err := fullDoc(deps, rt, sub, t)
	if err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: templateText(doc), Data: doc}, nil
}

func templateText(d templateDoc) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name: %s\nfrom: %s\n", d.Name, d.From)
	cpus, memory := "default", "default"
	if d.CPUs > 0 {
		cpus = strconv.Itoa(d.CPUs)
	}
	if d.Memory != "" {
		memory = d.Memory
	}
	fmt.Fprintf(&b, "cpus: %s\nmemory: %s\nwork: %s\n", cpus, memory, d.Work)
	fmt.Fprintf(&b, "revision: %s\nrecipe: %s\nimage: %s\ncontainerfile: %s\n", d.Revision, d.Recipe, d.Image, d.Containerfile)
	if d.Refresh != "" {
		fmt.Fprintf(&b, "refresh: %s\n", d.Refresh)
	}
	if d.Built != nil {
		fmt.Fprintf(&b, "built: %t\nbuilt_at: %s\n", *d.Built, d.BuiltAt)
	}
	if d.Images != nil {
		fmt.Fprintf(&b, "images: %d\n", len(*d.Images))
	}
	if d.Containers != nil {
		fmt.Fprintf(&b, "containers: %d\n", len(*d.Containers))
	}
	for _, s := range d.Software {
		fmt.Fprintf(&b, "software: %s  %s  %s  check: %s\n", s.Name, s.Kind, s.Source, s.Check)
	}
	if d.Behind != nil {
		for _, h := range *d.Behind {
			fmt.Fprintf(&b, "behind: %s  %s\n", h.Host, h.Revision)
		}
	}
	if d.Nodes != nil && len(*d.Nodes) > 0 {
		b.WriteString("nodes:\n")
		for _, n := range *d.Nodes {
			fmt.Fprintf(&b, "  %s  %s  recipe: %s  built_at: %s\n", n.Node, n.State, n.Recipe, n.BuiltAt)
		}
	}
	return b.String()
}

func templateCreate(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		t := template.New(c.Args[0])
		if err := template.ValidName(t.Name); err != nil {
			return base.Result{}, Error(deps, "create", err)
		}
		if v, ok := c.Flags["--from"]; ok {
			t.From = v
		}
		if v, ok := c.Flags["--cpus"]; ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return base.Result{}, base.Usage("run: op help template create", "--cpus %q must be a whole number of 1 or more", v)
			}
			t.CPUs = n
		}
		if v, ok := c.Flags["--memory"]; ok {
			t.Memory = v
		}
		if err := t.Validate(); err != nil {
			return base.Result{}, Error(deps, "create", err)
		}
		if err := template.Create(deps.StateDir, t); err != nil {
			return base.Result{}, Error(deps, "create", err)
		}
		return docResult(deps, "create", t)
	}
}

func templateAdd(deps base.Deps) func(base.Call) (base.Result, error) {
	return editTemplateSoftware(deps, "add", func(t *template.Template, names []string) error {
		have := map[string]bool{}
		for _, s := range t.Software {
			have[s] = true
		}
		for _, n := range names {
			if have[n] {
				return &base.Error{
					Message: fmt.Sprintf("template %q already lists %q: %v", t.Name, n, template.ErrExists),
					Hint:    "run: op template show " + t.Name, Code: base.CodeExists,
				}
			}
			have[n] = true
		}
		t.Software = append(t.Software, names...)
		return nil
	})
}

func templateRm(deps base.Deps) func(base.Call) (base.Result, error) {
	return editTemplateSoftware(deps, "rm", func(t *template.Template, names []string) error {
		drop := map[string]bool{}
		for _, n := range names {
			if !slices.Contains(t.Software, n) {
				return &base.Error{
					Message: fmt.Sprintf("template %q does not list %q: %v", t.Name, n, template.ErrNotFound),
					Hint:    "run: op template show " + t.Name, Code: base.CodeNotFound,
				}
			}
			drop[n] = true
		}
		kept := make([]string, 0, len(t.Software))
		for _, s := range t.Software {
			if !drop[s] {
				kept = append(kept, s)
			}
		}
		t.Software = kept
		return nil
	})
}

func editTemplateSoftware(deps base.Deps, sub string, edit func(*template.Template, []string) error) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		t, err := template.Load(deps.StateDir, c.Args[0])
		if err != nil {
			return base.Result{}, Error(deps, sub, err)
		}
		names := c.Args[1:]
		for _, n := range names {
			if err := software.ValidName(n); err != nil {
				return base.Result{}, Error(deps, sub, err)
			}
		}
		if err := edit(&t, names); err != nil {
			return base.Result{}, err
		}
		if err := template.Save(deps.StateDir, t); err != nil {
			return base.Result{}, Error(deps, sub, err)
		}
		return docResult(deps, sub, t)
	}
}

func templateShow(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		t, err := template.Load(deps.StateDir, c.Args[0])
		if err != nil {
			return base.Result{}, Error(deps, "show", err)
		}
		rt, err := docEngine(deps)
		if err != nil {
			return base.Result{}, err
		}
		doc, err := fullDoc(deps, rt, "show", t)
		if err != nil {
			return base.Result{}, err
		}
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		behind := template.Behind(file, t.Name, doc.Revision)
		doc.Behind = &behind
		nodes, err := template.LoadNodes(deps.StateDir, t.Name)
		if err != nil {
			return base.Result{}, Error(deps, "show", err)
		}
		doc.Nodes = &nodes
		images := []string{}
		if rt != nil {
			if images, err = templateImages(context.Background(), rt, t.Name); err != nil {
				return base.Result{}, err
			}
		}
		doc.Images = &images
		containers := []string{}
		for _, h := range file.Hosts {
			if h.Kind == hosts.KindContainer && h.Container != nil && h.Container.Template == t.Name {
				containers = append(containers, h.Name)
			}
		}
		doc.Containers = &containers
		return base.Result{Text: templateText(doc), Data: doc}, nil
	}
}

// templateImageRefs returns the image references in rt's store belonging to template name.
func templateImageRefs(ctx context.Context, rt container.Runtime, name string) ([]string, error) {
	refs, err := rt.ImageRefs(ctx)
	if err != nil {
		return nil, base.Failed("run: "+rt.Advice(container.AdviceListImages, ""), "cannot list images: %v", err)
	}
	images := []string{}
	for _, ref := range refs {
		if strings.HasPrefix(ref, template.ImagePrefix(name)) {
			images = append(images, ref)
		}
	}
	return images, nil
}

// templateImages lists the images of a template in rt's store: none when the runtime is not there.
func templateImages(ctx context.Context, rt container.Runtime, name string) ([]string, error) {
	if err := rt.Check(ctx); err != nil {
		if errors.Is(err, container.ErrUnavailable) {
			return []string{}, nil
		}
		return nil, err
	}
	return templateImageRefs(ctx, rt, name)
}

// imageBuilt is false when rt is not there: no runtime holds no image.
func imageBuilt(deps base.Deps, rt container.Runtime, image string) (bool, string, error) {
	ctx := context.Background()
	if err := rt.Check(ctx); err != nil {
		if errors.Is(err, container.ErrUnavailable) {
			return false, "", nil
		}
		return false, "", err
	}
	labels, err := rt.ImageLabels(ctx, image)
	if errors.Is(err, container.ErrNotFound) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, labels[container.BuiltLabel], nil
}

type buildDocument struct {
	Template      string   `json:"template"`
	Recipe        string   `json:"recipe"`
	Revision      string   `json:"revision"`
	Image         string   `json:"image"`
	Containerfile string   `json:"containerfile"`
	BuildLog      string   `json:"build_log"`
	Runtime       string   `json:"runtime"`
	RemovedImages []string `json:"removed_images"`
}

type buildFunc func(context.Context, container.Runtime, string, template.Template, string, io.Writer, func() time.Time) (template.Built, error)

// ShowError maps a template or software error to an exit code and a "run: op template show <name>" hint.
func ShowError(name string, err error) *base.Error {
	var fe *software.FileError
	if errors.As(err, &fe) {
		return base.Failed("fix "+fe.Path+", then run the command again", "%v", err)
	}
	return base.Failed("run: op template show "+name, "%v", err)
}

// ResolvedImage is a template's target image for a container runtime and whether it already exists.
type ResolvedImage struct {
	Arch, Rev, Image string
	Built            bool
}

// ResolveImage computes t's revision and image name for rt and checks whether it exists in rt's store.
// mapErr formats errors from template.Containerfile; nil uses ShowError.
func ResolveImage(ctx context.Context, deps base.Deps, rt container.Runtime, t template.Template, mapErr func(error) error) (ResolvedImage, error) {
	arch, err := rt.Arch(ctx)
	if err != nil {
		return ResolvedImage{}, hostenv.HostRuntimeError(rt, err)
	}
	cf, err := template.Containerfile(deps.StateDir, t, arch)
	if err != nil {
		if mapErr != nil {
			return ResolvedImage{}, mapErr(err)
		}
		return ResolvedImage{}, ShowError(t.Name, err)
	}
	rev := template.Revision(t, cf)
	image := template.Image(t.Name, rev)
	built, err := rt.ImageExists(ctx, image)
	if err != nil {
		return ResolvedImage{}, hostenv.HostRuntimeError(rt, err)
	}
	return ResolvedImage{Arch: arch, Rev: rev, Image: image, Built: built}, nil
}

// EnsureBuilt resolves t's image for rt and builds it once if absent, printing one line on stderr
// naming first ("start" or "launch"). mapErr maps template errors; nil uses ShowError.
func EnsureBuilt(ctx context.Context, deps base.Deps, rt container.Runtime, t template.Template, first string, mapErr func(error) error) (ResolvedImage, error) {
	img, err := ResolveImage(ctx, deps, rt, t, mapErr)
	if err != nil || img.Built {
		return img, err
	}
	opPath, err := findLinuxOp(deps, img.Arch)
	if err != nil {
		return ResolvedImage{}, err
	}
	fmt.Fprintf(os.Stderr, "building image %s for template %s (first %s of this template; log: %s)\n",
		img.Image, t.Name, first, template.BuildLogPath(deps.StateDir, t.Name))
	_, err = template.Build(ctx, rt, deps.StateDir, t, opPath, nil, time.Now)
	var be *template.BuildError
	switch {
	case errors.Is(err, container.ErrUnavailable):
		return ResolvedImage{}, hostenv.HostRuntimeError(rt, err)
	case errors.As(err, &be):
		return ResolvedImage{}, base.Failed("read "+be.Log+", fix the software that failed, then run: op template build "+t.Name, "%v", err)
	case err != nil:
		if mapErr != nil {
			return ResolvedImage{}, mapErr(err)
		}
		return ResolvedImage{}, ShowError(t.Name, err)
	}
	PruneOld(ctx, deps, rt, t.Name)
	img.Built = true
	return img, nil
}

func findLinuxOp(deps base.Deps, arch string) (string, error) {
	self, err := hostenv.RunningOp(deps)
	if err != nil {
		return "", err
	}
	opPath, err := install.FindForImage(self, transport.Platform{OS: "linux", Arch: arch})
	if err != nil {
		return "", base.Failed("run: scripts/build.sh", "the image needs a Linux op: %v", err)
	}
	return opPath, nil
}

// buildImage checks rt, finds the Linux op the image carries and runs build. Its errors are not yet
// words a person acts on: buildError maps a *template.BuildError and the runtime's own errors.
func buildImage(deps base.Deps, rt container.Runtime, t template.Template, live io.Writer, build buildFunc) (template.Built, error) {
	ctx := context.Background()
	if err := hostenv.RuntimeCheck(ctx, rt); err != nil {
		return template.Built{}, err
	}
	arch, err := rt.Arch(ctx)
	if err != nil {
		return template.Built{}, hostenv.HostRuntimeError(rt, err)
	}
	opPath, err := findLinuxOp(deps, arch)
	if err != nil {
		return template.Built{}, err
	}
	return build(ctx, rt, deps.StateDir, t, opPath, live, time.Now)
}

func templateBuild(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if link.OnChiefNode(deps, c.Trace) {
			return templateBuildNodes(deps, c)
		}
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		if err := refuseWorker(deps, c.Trace, "template build"); err != nil {
			return base.Result{}, err
		}
		t, err := template.Load(deps.StateDir, c.Args[0])
		if err != nil {
			return base.Result{}, Error(deps, "build", err)
		}
		var live io.Writer
		if !c.JSON {
			live = os.Stderr
		}
		rt, err := hostenv.NodeRuntime(deps, workers.Container)
		if err != nil {
			return base.Result{}, err
		}
		res, err := buildImage(deps, rt, t, live, template.Build)
		var be *template.BuildError
		var ready *base.Error // from buildImage, already in words a person acts on
		switch {
		case errors.As(err, &ready):
			return base.Result{}, ready
		case errors.Is(err, container.ErrUnavailable):
			return base.Result{}, &base.Error{Message: err.Error(), Hint: hostenv.UnavailableHint(rt, err), Code: base.CodeRuntimeUnavailable}
		case errors.As(err, &be):
			return base.Result{}, base.Failed("read "+be.Log+", fix the software that failed, then run: op template build "+t.Name, "%v", err)
		case err != nil:
			return base.Result{}, Error(deps, "build", err)
		}
		removed := PruneOld(context.Background(), deps, rt, t.Name)
		text := fmt.Sprintf("built %s\nbuild log: %s\n", res.Image, res.Log)
		for _, ref := range removed {
			text += "removed image " + ref + "\n"
		}
		return base.Result{
			Text: text,
			Data: buildDocument{t.Name, template.Recipe(t), res.Revision, res.Image, res.Containerfile, res.Log, rt.Name(), removed},
		}, nil
	}
}

// templateBuildNodes is the build on the chief node: each node row pulls the chief's config, then builds. The chief builds nothing.
func templateBuildNodes(deps base.Deps, c base.Call) (base.Result, error) {
	name := c.Args[0]
	legs, err := link.EachNode(context.Background(), deps, c.Trace, func(ctx context.Context, conn *client.Conn) (updateDocument, error) {
		var doc updateDocument
		if err := conn.Call(ctx, "config.sync", map[string]bool{"wait": true}, nil); err != nil {
			return doc, fmt.Errorf("config.sync: %w", err)
		}
		if err := conn.Call(ctx, "template.build", buildParams{Template: name}, &doc); err != nil {
			return doc, fmt.Errorf("template.build: %w", err)
		}
		return doc, nil
	})
	if err != nil {
		return base.Result{}, err
	}
	out := updateDocument{Template: name, Nodes: []updateNode{}}
	var b strings.Builder
	answered, failed := false, false
	for _, leg := range legs {
		nodes := slices.Clone(leg.Value.Nodes)
		switch {
		case leg.Offline:
			nodes = []updateNode{{Node: leg.Node, State: stateSkipped, Reason: "offline"}}
		case leg.Err != nil:
			nodes = []updateNode{{Node: leg.Node, State: stateFailed, Reason: leg.Err.Error()}}
		default:
			answered = true
			out.Recipe = leg.Value.Recipe
		}
		for i := range nodes {
			nodes[i].Node = leg.Node
		}
		for _, n := range nodes {
			out.Nodes = append(out.Nodes, n)
			b.WriteString(nodeUpdateLine(n) + "\n")
			failed = failed || n.State == stateFailed
		}
	}
	if !answered {
		b.WriteString("no container node answered\n")
	}
	if failed || !answered {
		return base.Result{Text: b.String(), Data: out, Exit: base.CodeFailed}, nil
	}
	return base.Result{Text: b.String(), Data: out}, nil
}

func nodeUpdateLine(n updateNode) string {
	var l string
	switch n.State {
	case stateSkipped:
		if n.Reason != "" {
			l = n.Node + " skipped (" + n.Reason + ")"
		} else {
			l = n.Node + " skipped (no container engine)"
		}
	case stateBehind:
		l = n.Node + " behind (offline)"
	case stateFailed:
		l = n.Node + " failed: " + n.Reason
	default:
		l = n.Node + " " + n.State
	}
	if n.Warning != "" {
		l += " (" + n.Warning + ")"
	}
	return l
}

// PruneOld keeps the current image of a template and the newest older one (by the built label), and
// removes the older images that no container uses, dangling ones included. It returns what it removed:
// the reference, or the id of a dangling image. The engine refuses to remove an image a container was
// made from, and that refusal keeps the image. It touches only images this node built (the built-by
// label); one built before the label or by another node is kept. A runtime without an inventory prunes nothing.
func PruneOld(ctx context.Context, deps base.Deps, rt container.Runtime, name string) []string {
	removed := []string{}
	inv, ok := rt.(container.Inventory)
	if !ok {
		return removed
	}
	t, err := template.Load(deps.StateDir, name)
	if err != nil {
		return removed
	}
	arch, err := rt.Arch(ctx)
	if err != nil {
		return removed
	}
	cf, err := template.Containerfile(deps.StateDir, t, arch)
	if err != nil {
		return removed
	}
	nodeID, err := authz.NodeID(deps.StateDir)
	if err != nil {
		return removed
	}
	current := template.Image(name, template.Revision(t, cf))
	images, err := inv.Images(ctx)
	if err != nil {
		return removed
	}
	var older []container.HeldImage
	for _, im := range images {
		if slices.Contains(im.Refs, current) || !ownsTemplateImage(im, name, nodeID) {
			continue
		}
		older = append(older, im)
	}
	sort.Slice(older, func(i, j int) bool {
		bi, bj := older[i].Labels[container.BuiltLabel], older[j].Labels[container.BuiltLabel]
		if bi != bj {
			return bi > bj
		}
		return older[i].ID > older[j].ID
	})
	for _, im := range older[min(sweep.KeepImages-1, len(older)):] {
		if err := removeHeldImage(ctx, rt, inv, im, name); err == nil {
			removed = append(removed, cmp.Or(firstRef(im), im.ID))
		}
	}
	return removed
}

// ownsTemplateImage says whether im is an image of template name that this node made.
func ownsTemplateImage(im container.HeldImage, name, nodeID string) bool {
	return im.Labels[container.BuiltByLabel] == nodeID && im.Labels[container.TemplateLabel] == name
}

func firstRef(im container.HeldImage) string {
	if len(im.Refs) == 0 {
		return ""
	}
	return im.Refs[0]
}

// removeHeldImage removes the op-<name>: references of im, or the image by id when it is dangling.
func removeHeldImage(ctx context.Context, rt container.Runtime, inv container.Inventory, im container.HeldImage, name string) error {
	if len(im.Refs) == 0 {
		return inv.RemoveImageID(ctx, im.ID)
	}
	for _, ref := range im.Refs {
		if !strings.HasPrefix(ref, template.ImagePrefix(name)) {
			continue // a tag the owner added keeps the image
		}
		if err := rt.RemoveImage(ctx, ref); err != nil {
			return err
		}
	}
	return nil
}

// removeTemplateImages removes the images of a template from a runtime. A missing or silent runtime
// answers with its error, so the caller can tell "not installed" from a failed removal.
func removeTemplateImages(ctx context.Context, rt container.Runtime, name string) ([]string, error) {
	if err := rt.Check(ctx); err != nil {
		if errors.Is(err, container.ErrNotInstalled) {
			return nil, err
		}
		return nil, &base.Error{Message: err.Error(), Hint: hostenv.UnavailableHint(rt, err), Code: base.CodeRuntimeUnavailable}
	}
	refs, err := templateImageRefs(ctx, rt, name)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, ref := range refs {
		if err := rt.RemoveImage(ctx, ref); err != nil && !errors.Is(err, container.ErrNotFound) {
			return nil, base.Failed("run: op template destroy "+name+" again", "cannot remove image %s: %v; the template files are kept", ref, err)
		}
		removed = append(removed, ref)
	}
	return removed, nil
}

type destroyDocument struct {
	Template string   `json:"template"`
	Images   []string `json:"images"`
	Files    []string `json:"files"`
}

// templateDestroy removes images before files: a failed image removal leaves the template to retry.
func templateDestroy(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		if c.Args[0] == "worker" {
			exists, err := template.Exists(deps.StateDir, c.Args[0])
			if err != nil {
				return base.Result{}, Error(deps, "destroy", err)
			}
			if !exists {
				return base.Result{}, Error(deps, "destroy", fmt.Errorf("template %q: %w", c.Args[0], template.ErrNotFound))
			}
		}
		t, err := template.Load(deps.StateDir, c.Args[0])
		if err != nil {
			return base.Result{}, Error(deps, "destroy", err)
		}
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		var users []string
		for _, h := range file.Hosts {
			if h.Container != nil && h.Container.Template == t.Name {
				users = append(users, h.Name)
			}
		}
		if len(users) > 0 {
			return base.Result{}, base.Failed("run: op container rm "+users[0],
				"template %q is used by host %s; nothing was deleted", t.Name, strings.Join(users, ", "))
		}
		ctx := context.Background()
		images := []string{}
		noRuntime := false
		def, err := hostenv.NodeRuntime(deps, workers.Container)
		if err != nil {
			return base.Result{}, err
		}
		removed, err := removeTemplateImages(ctx, def, t.Name)
		switch {
		case errors.Is(err, container.ErrNotInstalled):
			noRuntime = true
		case err != nil:
			return base.Result{}, err
		}
		images = append(images, removed...)
		files, err := template.Remove(deps.StateDir, t.Name)
		if err != nil {
			return base.Result{}, Error(deps, "destroy", err)
		}
		var b strings.Builder
		if noRuntime {
			b.WriteString("no container runtime: no image removed\n")
		}
		for _, ref := range images {
			fmt.Fprintf(&b, "removed image %s\n", ref)
		}
		for _, f := range files {
			fmt.Fprintf(&b, "removed %s\n", f)
		}
		return base.Result{Text: b.String(), Data: destroyDocument{t.Name, images, files}}, nil
	}
}

func templateLs(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(base.Call) (base.Result, error) {
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		names, err := template.List(deps.StateDir)
		if err != nil {
			return base.Result{}, Error(deps, "ls", err)
		}
		rows := make([]templateSummary, 0, len(names))
		var b strings.Builder
		w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, n := range names {
			t, err := template.Load(deps.StateDir, n)
			if err != nil {
				return base.Result{}, Error(deps, "ls", err)
			}
			doc, err := buildDoc(deps, nil, t)
			if err != nil {
				return base.Result{}, Error(deps, "ls", err)
			}
			rows = append(rows, templateSummary{n, len(t.Software), doc.Recipe, doc.Revision})
			fmt.Fprintf(w, "%s\t%d software\t%s\t%s\n", n, len(t.Software), doc.Revision, doc.Recipe)
		}
		w.Flush()
		return base.Result{Text: b.String(), Data: map[string]any{"templates": rows}}, nil
	}
}

// userRecipeRefusal is the refusal of a template that names software only this node's software.json
// defines: another node cannot build it, so nothing is sent.
func userRecipeRefusal(deps base.Deps, t template.Template) error {
	user, err := software.LoadUser(deps.StateDir)
	if err != nil {
		return Error(deps, "update", err)
	}
	for _, name := range t.Software {
		if _, ok := t.Aliases[name]; ok {
			continue
		}
		if _, ok := user[name]; ok {
			return base.Failed("move "+name+" into the template's aliases",
				"template %q names %q, a recipe from this node's software.json that other nodes do not have", t.Name, name)
		}
	}
	return nil
}

type updateNode struct {
	Node     string `json:"node"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	BuildLog string `json:"build_log"`
	Warning  string `json:"warning,omitempty"`
}

type updateDocument struct {
	Template string       `json:"template"`
	Recipe   string       `json:"recipe"`
	Nodes    []updateNode `json:"nodes"`
}

const (
	stateUpdated = "updated"
	stateSkipped = "skipped"
	stateBehind  = "behind"
	stateFailed  = "failed"
)

type updateOutcome struct {
	updateNode
	recipe, builtAt string
	skip            string // why a node was skipped: "none" or "no_engine"
}

// withReason is the node as reported: a skipped node carries why.
func (o updateOutcome) withReason() updateNode {
	n := o.updateNode
	if n.State == stateSkipped {
		if o.skip == "none" {
			n.Reason = "offers host only"
		} else {
			n.Reason = "no container engine"
		}
	}
	return n
}

// buildLogOf is the path a template.BuildError message ends with, which is on the node that built.
func buildLogOf(reason string) string {
	const mark = "(full output: "
	i := strings.LastIndex(reason, mark)
	if i < 0 {
		return ""
	}
	return strings.TrimSuffix(reason[i+len(mark):], ")")
}

// updateLocal builds t on this node using build (cached or no-cache).
func updateLocal(deps base.Deps, name string, t template.Template, build buildFunc) updateOutcome {
	out := updateOutcome{updateNode: updateNode{Node: name}}
	iso, err := workers.Record(deps.StateDir)
	if err != nil {
		out.State, out.Reason = stateFailed, err.Error()
		return out
	}
	if iso == nil || len(iso.Offers) == 0 {
		out.State, out.skip = stateSkipped, "none"
		return out
	}
	rt, err := hostenv.NodeRuntime(deps, workers.Container)
	if err != nil {
		out.State, out.Reason = stateFailed, err.Error()
		return out
	}
	if err := rt.Check(context.Background()); errors.Is(err, container.ErrNotInstalled) {
		out.State, out.skip = stateSkipped, "no_engine"
		return out
	}
	res, err := buildImage(deps, rt, t, nil, build)
	if err != nil {
		out.State, out.Reason = stateFailed, err.Error()
		out.BuildLog = buildLogOf(out.Reason)
		return out
	}
	PruneOld(context.Background(), deps, rt, t.Name)
	out.State, out.recipe = stateUpdated, template.Recipe(t)
	if labels, err := rt.ImageLabels(context.Background(), res.Image); err == nil {
		out.builtAt = labels[container.BuiltLabel]
	}
	return out
}

func templateUpdate(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if err := NeedState(deps); err != nil {
			return base.Result{}, err
		}
		if err := refuseWorker(deps, c.Trace, "template update"); err != nil {
			return base.Result{}, err
		}
		t, err := template.Load(deps.StateDir, c.Args[0])
		if err != nil {
			return base.Result{}, Error(deps, "update", err)
		}
		if err := userRecipeRefusal(deps, t); err != nil {
			return base.Result{}, err
		}
		_, noCache := c.Flags["--no-cache"]
		_, pinned, _ := chiefpin.Pinned(deps.StateDir)
		hasFloating, err := template.HasFloating(deps.StateDir, t)
		if err != nil {
			return base.Result{}, Error(deps, "update", err)
		}
		buildFn := template.BuildNoCache
		if !pinned && hasFloating && !noCache {
			now := time.Now().UTC()
			stamp := now.Format(time.RFC3339Nano)
			if stamp == t.Refresh {
				stamp = now.Add(time.Nanosecond).Format(time.RFC3339Nano)
			}
			t.Refresh = stamp
			if err := template.Save(deps.StateDir, t); err != nil {
				return base.Result{}, Error(deps, "update", err)
			}
			buildFn = template.Build
		}
		self := hosts.Local
		if cfg, joined, err := mesh.LoadConfig(deps.StateDir); err == nil && joined {
			self = cmp.Or(cfg.Name, self)
		}
		// This node only: the nodes that use the template rebuild it when its definition reaches them by their pull.
		outs := []updateOutcome{updateLocal(deps, self, t, buildFn)}
		doc := updateDocument{Template: t.Name, Recipe: template.Recipe(t), Nodes: make([]updateNode, len(outs))}
		nodes := make([]template.NodeState, len(outs))
		var b strings.Builder
		exit := 0
		for i, o := range outs {
			doc.Nodes[i] = o.updateNode
			nodes[i] = template.NodeState{Node: o.Node, State: o.State, Recipe: o.recipe, BuiltAt: o.builtAt}
			b.WriteString(nodeUpdateLine(o.withReason()) + "\n")
			if o.State == stateFailed {
				exit = base.CodeFailed
			}
		}
		// A node that holds the chief's copy records nothing: a templates/<name>.nodes.json would make it hold config of its own.
		if !pinned {
			if err := template.SaveNodes(deps.StateDir, t.Name, nodes); err != nil {
				fmt.Fprintf(&b, "cannot record the update for op template show: %v\n", err)
				exit = base.CodeFailed
			}
		}
		return base.Result{Text: b.String(), Data: doc, Exit: exit}, nil
	}
}

func refuseWorker(deps base.Deps, trace, verb string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, ok := link.ProbeLocal(ctx, deps, trace)
	if !ok {
		return nil
	}
	who := conn.Hello.Caller
	_ = conn.Close()
	if who.Role == protocol.RoleWorker {
		msg, hint := authz.Refusal(who.Session, "worker", verb)
		return &base.Error{Message: msg, Hint: hint, Code: base.CodeForbidden}
	}
	return nil
}

var rebuildMu sync.Mutex

// RebuildUsed rebuilds, with layer cache, the image of each template in changed that this node uses: an image
// of it exists on the node's engine (or VM worker runtime when workers: vm) and the current revision is missing.
// When changed is nil, all local templates plus the built-in worker template are checked.
func RebuildUsed(deps base.Deps, changed []template.Template) {
	rebuildMu.Lock()
	defer rebuildMu.Unlock()
	ctx := context.Background()
	logf := func(level, status, msg string) {
		if deps.Logger != nil {
			_ = deps.Logger.Log(telemetry.Entry{Time: time.Now(), Level: level, Op: "template.build", Status: status, Msg: msg, Trace: telemetry.NewTrace()})
		}
	}
	iso, err := workers.Record(deps.StateDir)
	if err != nil {
		logf("warn", "failed", "rebuild changed templates: "+err.Error())
		return
	}
	if iso == nil || len(iso.Offers) == 0 {
		logf("info", "skipped", "changed templates are not rebuilt: this node offers no containers")
		return
	}
	if !slices.ContainsFunc(changed, func(t template.Template) bool { return t.Name == "worker" }) {
		if w, err := template.Load(deps.StateDir, "worker"); err == nil {
			changed = append(changed, w)
		}
	}
	rt, err := hostenv.NodeRuntime(deps, workers.Container)
	if err != nil {
		logf("warn", "failed", "rebuild changed templates: "+err.Error())
		return
	}
	if err := rt.Check(ctx); err != nil {
		if errors.Is(err, container.ErrNotInstalled) {
			logf("info", "skipped", "changed templates are not rebuilt: no container engine is installed")
		}
		return
	}
	arch, err := rt.Arch(ctx)
	if err != nil {
		return
	}
	for _, t := range changed {
		if images, err := templateImages(ctx, rt, t.Name); err != nil || len(images) == 0 {
			continue
		}
		if cf, err := template.Containerfile(deps.StateDir, t, arch); err == nil {
			if ok, _ := rt.ImageExists(ctx, template.Image(t.Name, template.Revision(t, cf))); ok {
				continue
			}
		}
		if _, err := buildImage(deps, rt, t, nil, template.Build); err != nil {
			logf("warn", "failed", "template "+t.Name+" not rebuilt: "+err.Error())
		} else {
			PruneOld(ctx, deps, rt, t.Name)
			logf("info", "ok", "template "+t.Name+" rebuilt")
		}
	}
}

// docEngine is the engine a template document reads its built state from. A node that offers none (the
// chief) still holds and edits templates, so it returns a nil runtime and the document leaves built out.
func docEngine(deps base.Deps) (container.Runtime, error) {
	rt, err := hostenv.NodeRuntime(deps, workers.Container)
	var refused *base.Error
	if errors.As(err, &refused) && refused.Code == base.CodeRuntimeUnavailable {
		return nil, nil
	}
	return rt, err
}
