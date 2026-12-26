package start

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/host"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/hostjoin"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/projectrun"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/driver"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/tools"
	"barelyworkingcode/operator/internal/workers"
)

const (
	workerHome  = "/home/dev" // the image user's home, as the template's Containerfile makes it
	hostNameMax = 41
	workersHint = "run on the chief: op node set <name|local> --isolation host"
)

// containerMode asks the local node how workers run and which project set the mode.
func containerMode(deps base.Deps, trace, dir, project string) (workers.Mode, string, error) {
	var st node.StatsResult
	if err := link.CallNode(deps, hosts.Local, trace, "node.stats", node.StatsParams{Dir: dir, Project: project}, &st); err != nil {
		return "", "", err
	}
	return workers.Mode(st.Workers), st.WorkersProject, nil
}

// workerStart is one start in a container: what it made, so a failure removes exactly that.
type workerStart struct {
	deps    base.Deps
	trace   string
	ctx     context.Context
	rt      container.Runtime
	host    string
	refresh string // the start command that replaces this worker: op start local <tool> (--project|--dir) ... --refresh
	made    projectrun.Made
	started bool // reuse started the stopped container, so its node bound op.sock before any agent ran
}

// workerConfig picks the configuration from this machine's own record of the tool.
// A configuration that binds secrets is refused: no secret reaches a container worker by this door.
func workerConfig(deps base.Deps, tool, name string) (hosts.ToolConfig, error) {
	rec, err := sessions.HostToolOrBlank(deps, hosts.Local, tool)
	if err != nil {
		return hosts.ToolConfig{}, err
	}
	cfg, err := sessions.ResolveToolConfig(deps.StateDir, hosts.Local, tool, rec, "", name)
	if err != nil {
		return hosts.ToolConfig{}, err
	}
	if len(cfg.Secrets) > 0 {
		return hosts.ToolConfig{}, base.Usage("start with a configuration that binds no secrets, or run: op tool config default "+tool+" <config>",
			"configuration %s of %s binds secrets; a worker in a container takes a configuration without secrets", cfg.Name, tool)
	}
	return cfg, nil
}

// startInContainer makes the worker's container and host row, then runs SendStart on that host.
// A refusal costs nothing; a failure after a create removes what this call made.
// Order: acquire the launch lock, create or reuse the topic's container, run, probe, clone, record the tool,
// join the tailnet, send. The deferred undo runs only while !sent.
func startInContainer(ctx context.Context, deps base.Deps, c base.Call, plan StartPlan, mode workers.Mode, decidingProject, namedProject string) (started SessionStarted, err error) {
	hostHint := workersHint
	cfg, err := workerConfig(deps, plan.params.Tool.Name, plan.params.Tool.Config)
	if err != nil {
		return SessionStarted{}, err
	}
	var rt container.Runtime
	if mode == workers.VM {
		rt, err = hostenv.NodeRuntime(deps, mode)
		if err != nil {
			return SessionStarted{}, err
		}
	}
	var ls session.ProjectLsResult
	if err := link.CallNode(deps, hosts.Local, c.Trace, "project.ls", session.ProjectLsParams{}, &ls); err != nil {
		return SessionStarted{}, err
	}
	remoteGit := plan.git != nil
	dir := plan.params.Dir
	explicitProject := cmp.Or(namedProject, plan.projectName, plan.params.WorkerProject)
	matchedProject := explicitProject
	if matchedProject == "" && dir != "" && !plan.managedCheckout && !remoteGit {
		home, _ := os.UserHomeDir()
		if p, ok := (project.File{Projects: ls.Projects}).ForDir(home, dir); ok {
			matchedProject = p.Name
		}
	}
	unmatched := matchedProject == "" && plan.params.Workers == "" && !plan.managedCheckout && !remoteGit

	var (
		key      string
		secrets  []session.Secret
		branch   string
		commit   string
		origin   string
		gitName  string
		gitEmail string
		mounted  string // the project's own folder, bound at /work; "" = the worker clones a mirror
	)
	ll := &launchLock{dir: deps.StateDir}
	if unmatched {
		// No project matched: empty /work, no host mount, no mirror, no cache, no secrets.
		if dir != "" {
			fmt.Fprintf(os.Stderr, "note: %s matches no project, so /work starts empty and the folder is not delivered; to deliver it: op project create <name> --dir %s --tool <tool>\n", dir, dir)
		}
		dir = ""
		key = project.Default
	} else {
		if remoteGit {
			dir = ""
		} else if !plan.managedCheckout {
			dir, err = resolveWorkerDir(deps, dir)
			if err != nil {
				return SessionStarted{}, err
			}
			if p, ok := (project.File{Projects: ls.Projects}).Find(matchedProject); ok && p.Mount {
				if err := checkMountDir(p, dir); err != nil {
					return SessionStarted{}, err
				}
				mounted = dir
			}
		}
		if remoteGit {
			key = cmp.Or(namedProject, plan.git.Project)
		} else {
			key = namedProject
			if key == "" || (!plan.managedCheckout && plan.projectName == "") {
				projects := ls.Projects
				if p, ok := (project.File{Projects: projects}).Find(matchedProject); ok {
					projects = append([]project.Project{p}, projects...) // two projects can share a folder: the named one wins
				}
				key = projecthost.WorkerKey(projects, dir)
			}
		}
		secretProject := key
		if namedProject != "" {
			secretProject = namedProject
		}
		secrets, err = vault.WorkerSecrets(deps, ls.Projects, secretProject)
		if err != nil {
			return SessionStarted{}, err
		}
		if len(plan.delivered) > 0 {
			type secretKey struct{ name, deliver, env string }
			bound := make(map[secretKey]bool, len(secrets))
			for _, sec := range secrets {
				bound[secretKey{sec.Name, sec.Deliver, sec.Env}] = true
			}
			for _, sec := range plan.delivered {
				if !bound[secretKey{sec.Name, sec.Deliver, sec.Env}] {
					secrets = append(secrets, sec)
				}
			}
			bindings := make([]hosts.SecretBinding, 0, len(secrets))
			for _, sec := range secrets {
				bindings = append(bindings, hosts.SecretBinding{Name: sec.Name, Deliver: sec.Deliver, Env: sec.Env})
			}
			if err := vault.CheckBindings(nil, bindings); err != nil {
				return SessionStarted{}, err
			}
		}
		if !remoteGit {
			if err := clearMounts(ctx, deps, ll, plan, key, dir, mounted); err != nil {
				return SessionStarted{}, err
			}
		}
		if !remoteGit && mounted == "" {
			branch, commit, origin, err = projecthost.Checkout(ctx, dir)
			if errors.Is(err, projecthost.ErrNotGit) {
				return SessionStarted{}, base.Usage("run git init in the folder, or pass a folder that is in a git repository",
					"a container worker needs a git folder: %s is not in a git repository", dir)
			}
			if errors.Is(err, projecthost.ErrNoCommits) {
				return SessionStarted{}, base.Usage("commit once in the folder, then start the worker again",
					"a container worker needs a git folder with a commit: %s has no commits", dir)
			}
			if err != nil {
				return SessionStarted{}, base.Failed("check that the folder is a healthy git repository", "%v", err)
			}
			if plan.managedCheckout && branch != "" {
				if tip := managedRemoteTip(ctx, dir, branch); tip != "" {
					commit = tip
				}
			}
			gitName, gitEmail = projecthost.Identity(ctx, dir)
		}
	}
	if rt == nil {
		rt, err = hostenv.NodeRuntime(deps, mode)
		if err != nil {
			return SessionStarted{}, err
		}
	}
	if err := rt.Check(ctx); err != nil {
		if mode == workers.VM {
			return SessionStarted{}, vmRuntimeUnavailable(rt.Name()+" is not available: "+err.Error(), hostenv.UnavailableHint(rt, err)+"; or "+hostHint)
		}
		return SessionStarted{}, noRuntime(rt, err, hostHint)
	}
	_, isDriver := driver.ParseEngine(rt.Name())
	// The image is built under a lock of its own, so a start of another env never waits for it.
	// Driver-managed runtimes with build:true invoke "<driver> build" under a per-hash lock; an existing pinned container reuses it and needs no image.
	var img workerImage
	var envSpec *project.Env
	if eb, ok := rt.(container.EnvBuilder); ok && eb.SupportsBuild() {
		projects := ls.Projects
		if plan.params.Workers != "" {
			projects = nil
		}
		envSpec = workerEnv(projects, explicitProject, dir, plan.params.Env)
		if plan.params.Refresh || !pinnedRowExists(deps, key, plan.topic, isDriver) {
			if img, err = prepareEnvImage(ctx, deps, rt, eb, key, *envSpec); err != nil {
				return SessionStarted{}, err
			}
		}
	}
	if err := ll.acquire(ctx); err != nil {
		return SessionStarted{}, base.Failed("check that "+deps.StateDir+" is writable, then run the command again", "cannot take the launch lock: %v", err)
	}
	defer ll.release()
	if err := clearMounts(ctx, deps, ll, plan, key, dir, mounted); err != nil { // again: a worker may have been made since
		return SessionStarted{}, err
	}
	var mirror string
	if !unmatched && !remoteGit && mounted == "" {
		mirror, err = projecthost.SyncMirror(ctx, deps.StateDir, key, dir)
		if err != nil {
			return SessionStarted{}, base.Failed("check that the folder is a healthy git repository with a commit", "%v", err)
		}
	}
	w := &workerStart{deps: deps, trace: c.Trace, ctx: ctx, rt: rt, refresh: refreshCommand(plan.params.Tool.Name, key, plan.params.Dir, plan.topic, unmatched)}
	sent := false
	defer func() {
		if err != nil && !sent {
			// The undo edits hosts.json, so it runs under the launch lock whatever the failure left released.
			if lerr := ll.acquire(context.Background()); lerr != nil {
				err = fmt.Errorf("%w; the launch lock was not taken, so nothing was removed: %v", err, lerr)
				return
			}
			err = w.made.Undo(w.deps, w.rt, w.host, true, err)
		}
	}()
	if plan.topic != "" && plan.topicNode == "" {
		var st node.StatsResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "node.stats", node.StatsParams{}, &st); err != nil {
			return SessionStarted{}, err
		}
		plan.topicNode = st.Name
	}
	if plan.params.Message != "" && !tailnetReady(deps, plan.tailnetKey) {
		return SessionStarted{}, base.Failed("run: op setup",
			"this machine is not set up for the tailnet, so a verified caller cannot reach a worker to brief it; nothing was started")
	}
	var reused hosts.Host
	var isReuse bool
	if plan.topic != "" || isDriver {
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return SessionStarted{}, err
		}
		reused, isReuse = findPinnedHost(file, key, plan.topic, isDriver)
	}
	if isReuse && plan.params.Refresh {
		if err := host.DestroyPinnedWorker(ctx, deps, reused); err != nil {
			return SessionStarted{}, err
		}
		reused, isReuse = hosts.Host{}, false
	}
	var (
		row     hosts.Host
		conn    *client.Conn
		release func()
	)
	if isReuse {
		row = reused
		w.host = row.Name
		conn, release, err = w.reuse(row)
		if errors.Is(err, errTopicHostGone) {
			if id := row.Container.DeviceID; id != "" {
				if derr := vault.HostDeleteDevice(ctx, deps, row.Name, id); derr != nil {
					return SessionStarted{}, derr
				}
			}
			if rerr := hosts.Remove(deps.StateDir, row.Name); rerr != nil && !errors.Is(rerr, hosts.ErrNotFound) {
				return SessionStarted{}, base.Failed("run: op container rm "+row.Name+" --destroy --yes", "cannot drop the stale host row %q: %v", row.Name, rerr)
			}
			isReuse, w.host = false, ""
		}
	}
	if !isReuse {
		if err := checkWorkerSlots(ctx, deps, c.Trace, ""); err != nil {
			return SessionStarted{}, err
		}
		conn, release, row, err = w.create(plan, key, dir, mirror, mounted, img, envSpec, rt)
	}
	if err != nil {
		return SessionStarted{}, err
	}
	name := row.Name
	defer release()
	defer conn.Close()
	// A pinned worker's first start keeps the lock through clone and join so a concurrent start reuses it.
	holdThroughStart := !isReuse && (plan.topic != "" || isDriver)
	if !holdThroughStart {
		ll.release()
	}
	rec, err := w.probeTool(conn, plan)
	if err != nil {
		return SessionStarted{}, err
	}
	if !isReuse && mirror != "" {
		if err := w.clone(conn, branch, commit, origin, gitName, gitEmail); err != nil {
			return SessionStarted{}, err
		}
	}
	if err := ll.locked(ctx, func() error {
		_, err := hosts.PutTool(deps.StateDir, name, rec)
		return err
	}); err != nil {
		return SessionStarted{}, base.Failed("check that "+deps.StateDir+" is writable, then run the command again", "cannot record tool %q on host %q: %v", rec.Name, name, err)
	}
	tn, err := w.joinTailnet(row, conn, plan.tailnetKey, ll)
	if tn.Fresh {
		w.made.Device = tn.DeviceID
	}
	if err != nil {
		return SessionStarted{}, err
	}
	fmt.Fprint(os.Stderr, tn.Text())
	joined := tn.Joined
	if !holdThroughStart {
		ll.release()
	}
	if (plan.params.Message != "" || plan.coordinated) && !joined {
		msg := "host %q is not on the tailnet, so a verified caller cannot reach it to brief a session; nothing was started"
		if plan.params.Message == "" {
			msg = "host %q is not on the tailnet, so the coordinating node cannot reach it; nothing was started"
		}
		return SessionStarted{}, base.Failed("run: op setup", msg, name)
	}
	plan.host = name
	plan.record = rec
	var launchMCP *mcp.LaunchInfo
	if plan.params.MCPProject != "" && plan.params.MCPProject == row.Container.Project {
		var args []string
		launchMCP, args = w.deliverMCP(row, conn, rec.Adapter, joined, ll)
		plan.record.Args = append(slices.Clone(rec.Args), args...)
	}
	if cfg.Name != "" {
		plan.record.Configs, plan.record.Default = []hosts.ToolConfig{cfg}, cfg.Name // in memory only: hosts.json keeps the probed record
	}
	plan.params.Tool = session.ToolSpec{Name: rec.Name, Path: rec.Path, Adapter: rec.Adapter, Args: rec.Args, Config: cfg.Name} // the image's tool, not this machine's record
	plan.params.Secrets = secrets
	if unmatched {
		plan.params.BoundProject = ""
	} else if remoteGit {
		plan.params.BoundProject = cmp.Or(namedProject, plan.git.Project)
	} else {
		plan.params.BoundProject = namedProject
	}
	if rec.Adapter == "terminal" {
		plan.params.Secrets = nil
		plan.params.BoundProject = ""
	}
	plan.params.Workers = ""
	plan.params.Env = nil
	plan.params.Dir = projecthost.Work
	if remoteGit {
		g := *plan.git
		plan.params.Git = &g
	}
	plan.workerMode = mode
	// Once the node has accepted the start the session is the owner's: a refused brief or topic join leaves it and its host.
	started, err = sendStart(deps, c.Trace, plan, func() {
		sent = true
		ll.release() // a topic's first start holds the lock until its session is accepted
	})
	if sent {
		setTopic := err == nil && started.Topic != "" && !plan.coordinated
		if !isReuse || setTopic {
			updateErr := ll.locked(ctx, func() error {
				return hosts.Update(deps.StateDir, name, func(c *hosts.Container) {
					c.Starting = false
					if setTopic {
						c.Topic = started.Topic
					}
				})
			})
			if updateErr != nil {
				fmt.Fprintf(os.Stderr, "warning: cannot update the row of worker %s: %v\n", name, updateErr)
			}
		}
	}
	if err == nil {
		started.Host = name
		started.MCP = launchMCP
		brief := sessions.BriefOf(row, hosts.Local)
		started.Container = &session.WorkerContainer{
			Name: brief.Name, Image: row.Container.Image, Runtime: brief.Runtime, Mounts: brief.Mounts,
		}
		if deps.Logger != nil {
			_ = deps.Logger.Log(telemetry.Entry{
				Time: time.Now(), Level: "info", Op: "worker.container", Status: "ok",
				Msg:     "host=" + name + " project_key=" + key + " mounts=" + sessions.MountsText(brief.Mounts),
				Session: started.Name, Trace: c.Trace,
			})
		}
	}
	return started, err
}

func checkWorkerSlots(ctx context.Context, deps base.Deps, trace, excludeName string) error {
	limits, err := node.ReadLimits(deps.StateDir)
	if err != nil {
		return base.Failed(node.LimitsHint, "%v", err)
	}
	if limits.MaxWorkers == 0 {
		return nil
	}
	conn, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	for attempt := 0; attempt < 2; attempt++ {
		var st node.StatsResult
		if err := conn.Call(ctx, "node.stats", node.StatsParams{}, &st); err != nil {
			return link.NodeCallError(hosts.Local, err)
		}
		if st.Slots == nil {
			return link.MapNodeError(node.WorkerSlotCountError(errors.New("node.stats did not report slots")), "")
		}
		if st.Slots.Used < st.Slots.Limit {
			return nil
		}
		var busy []string
		if attempt == 0 {
			stopped, live, serr := host.StopIdlePinnedWorker(ctx, deps, excludeName)
			if serr == nil && stopped != "" {
				fmt.Fprintf(os.Stderr, "stopped idle pinned worker %s to free a worker slot\n", stopped)
				continue
			}
			busy = live
		}
		limitErr := node.WorkerLimitError(st.Name, *st.Slots)
		if len(busy) > 0 {
			limitErr.Message += "; running with live sessions: " + strings.Join(busy, ", ")
		}
		return link.MapNodeError(limitErr, "")
	}
	return nil
}

// managedRemoteTip resolves refs/remotes/origin/<branch> in a managed checkout, or "" when absent.
func managedRemoteTip(ctx context.Context, dir, branch string) string {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch+"^{commit}")
	cmd.Dir = dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// resolveWorkerDir expands ~ and resolves --dir through its symlinks, refusing a folder a worker must not mirror.
func resolveWorkerDir(deps base.Deps, dir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", base.Failed("pass an absolute --dir", "cannot find the home folder: %v", err)
	}
	dir, err = project.ExpandDir(home, dir)
	if err != nil {
		return "", base.Usage("pass the git folder the worker works on", "%v", err)
	}
	resolved, err := projecthost.CheckDir(home, deps.StateDir, dir)
	var de *projecthost.DirError
	switch {
	case errors.As(err, &de) && de.Missing:
		return "", &base.Error{Message: err.Error(), Hint: "pass a folder that exists", Code: base.CodeNotFound}
	case err != nil:
		return "", base.Usage("pass the git folder the worker works on", "%v", err)
	}
	return resolved, nil
}

// checkMountDir refuses to mount a folder that is not p's own, or one reached through a symlink.
func checkMountDir(p project.Project, resolved string) error {
	home, _ := os.UserHomeDir()
	own, err := project.ExpandDir(home, p.Dir)
	if err != nil || filepath.Clean(own) != resolved {
		return base.Usage("run: op project set "+p.Name+" --dir <the real path>, or start in the project's own folder",
			"project %q mounts its folder %s, and this start resolves to %s", p.Name, p.Dir, resolved)
	}
	return nil
}

// clearMounts refuses a start whose kept worker has another /work, and one that would run host git in a folder some
// worker still mounts. A refresh destroys the kept worker here when it holds a mount, before that git.
func clearMounts(ctx context.Context, deps base.Deps, ll *launchLock, plan StartPlan, key, dir, mounted string) error {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return err
	}
	pinned, kept := findPinnedHost(file, key, plan.topic, true)
	if kept && !plan.params.Refresh && projecthost.WorkMount(pinned) != mounted {
		return base.Failed("run: "+refreshCommand(plan.params.Tool.Name, key, plan.params.Dir, plan.topic, false),
			"worker %s was made with another /work", pinned.Name)
	}
	if mounted != "" {
		return nil
	}
	if h, ok := projecthost.MountedBy(file, dir, pinned.Name); ok {
		return base.Failed("run: op container rm "+h.Name+" --destroy --yes", "worker %s still mounts %s, and op runs no git in a folder a worker can write", h.Name, projecthost.WorkMount(h))
	}
	if kept && projecthost.WorkMount(pinned) != "" {
		return ll.locked(ctx, func() error { return host.DestroyPinnedWorker(ctx, deps, pinned) })
	}
	return nil
}

func noRuntime(rt container.Runtime, err error, hostHint string) *base.Error {
	return runtimeUnavailable(rt.Name(), hostenv.UnavailableHint(rt, err)+"; or "+hostHint)
}

func runtimeUnavailable(name, hint string) *base.Error {
	return &base.Error{
		Message: fmt.Sprintf("no container runtime for workers: %s is not available", name),
		Hint:    hint, Code: base.CodeRuntimeUnavailable,
	}
}

func vmRuntimeUnavailable(reason, hint string) *base.Error {
	return &base.Error{
		Message: "no VM engine for workers: " + reason,
		Hint:    hint, Code: base.CodeRuntimeUnavailable,
	}
}

// tailnetReady reports whether this machine can give a worker host a tailnet identity.
func tailnetReady(deps base.Deps, key string) bool {
	_, ok, err := mesh.LoadConfig(deps.StateDir)
	if err != nil || !ok {
		return false
	}
	if key != "" {
		return true
	}
	stored, err := vault.SecretStored(deps, vault.OAuthSecret)
	return err == nil && stored
}

// prepareCache makes the project's cache where the engine keeps storage: a labelled volume, a 0700 folder
// under the state folder, or nothing when the engine mounts nothing from the host.
func prepareCache(ctx context.Context, deps base.Deps, rt container.Runtime, key string) (string, error) {
	switch rt.Capabilities().Storage {
	case container.StorageNone:
		return "", nil
	case container.StorageFolder:
		dir := filepath.Join(deps.StateDir, "cache", key)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", base.Failed("check that "+deps.StateDir+" is writable", "cannot create the cache folder %s: %v", dir, err)
		}
		return dir, nil
	}
	vol := "op-cache-" + key
	state, err := rt.Volume(ctx, vol)
	if err != nil {
		return "", hostenv.HostRuntimeError(rt, err)
	}
	switch state {
	case container.VolumeForeign:
		return "", &base.Error{
			Message: fmt.Sprintf("volume %s exists and op did not make it", vol),
			Hint:    "remove it yourself with: " + rt.Advice(container.AdviceRemoveVolume, vol), Code: base.CodeExists,
		}
	case container.VolumeAbsent:
		labels, err := hostenv.NodeLabels(deps)
		if err != nil {
			return "", err
		}
		if err := rt.CreateVolume(ctx, vol, labels); err != nil {
			return "", hostenv.HostRuntimeError(rt, err)
		}
	}
	return vol, nil
}

// workerHostName is <key>-<node>-<n> on a joined node (or <key>-<n> when unjoined) for the lowest n that no host row or container holds, cut to the host-name limit.
func workerHostName(ctx context.Context, deps base.Deps, rt container.Runtime, key string) (string, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return "", err
	}
	cfg, joined, err := mesh.LoadConfig(deps.StateDir)
	if err != nil {
		return "", base.Failed("fix "+deps.StateDir+"/mesh.json", "%v", err)
	}
	for n := 1; ; n++ {
		tail := "-" + strconv.Itoa(n)
		if joined {
			node := cfg.Name
			if maxNode := hostNameMax - len(tail) - 2; len(node) > maxNode {
				node = cmp.Or(strings.TrimRight(node[:maxNode], "-"), node[:1])
			}
			tail = "-" + node + tail
		}
		name := key + tail
		if len(name) > hostNameMax {
			if joined {
				name = cmp.Or(strings.TrimRight(key[:hostNameMax-len(tail)], "-"), key[:1]) + tail
			} else {
				name = key[:hostNameMax-len(tail)] + tail
			}
		}
		if _, held := file.Find(name); held {
			continue
		}
		_, err = rt.Inspect(ctx, name)
		switch {
		case errors.Is(err, container.ErrNotFound):
			return name, nil
		case err != nil:
			return "", hostenv.HostRuntimeError(rt, err)
		}
	}
}

// run creates and starts the container and connects to its node. A container that exits before hello
// is destroyed and made once more; the second failure is the error.
func (w *workerStart) run(spec container.CreateSpec, row hosts.Host) (*client.Conn, func(), error) {
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if err := w.rt.Destroy(w.ctx, w.host); err != nil && !errors.Is(err, container.ErrNotFound) {
				return nil, nil, hostenv.HostRuntimeError(w.rt, err)
			}
		}
		w.made.Ctr = true // set before the call: a Create that fails halfway may still leave a container
		if err := w.rt.Create(w.ctx, spec); err != nil {
			return nil, nil, hostenv.HostRuntimeError(w.rt, err)
		}
		if err := w.rt.Start(w.ctx, w.host); err != nil {
			// A container that exits as it starts makes Start fail; a runtime that does not answer fails at once.
			if state, serr := hostenv.HostState(w.ctx, w.rt, w.host); serr != nil || state == "running" {
				return nil, nil, hostenv.HostRuntimeError(w.rt, err)
			}
			last = err
			continue
		}
		conn, release, err := hostenv.HostConnect(w.ctx, w.deps, row, w.trace)
		if err == nil {
			return conn, release, nil
		}
		last = err
		if state, serr := hostenv.HostState(w.ctx, w.rt, w.host); serr == nil && state == "running" {
			// the container lives and its node refuses: a fresh one will not differ
			return nil, nil, base.Failed(w.recoverHint(), "worker container %s started but its node refused the connection: %v", w.host, err)
		}
	}
	reason := "its node ended before it answered"
	if last != nil {
		reason = last.Error()
		var be *base.Error
		if errors.As(last, &be) {
			reason = be.Message
		}
		reason, _, _ = strings.Cut(reason, "\n")
	}
	return nil, nil, base.Failed("run: container logs "+w.host, "worker container %s exited at start: %s", w.host, reason)
}

// probeTool looks for the tool in the image as the image user. The record it returns has the tool's default
// arguments and no configuration: the host's own arguments and configuration are not the worker's.
func (w *workerStart) probeTool(conn *client.Conn, plan StartPlan) (hosts.Tool, error) {
	name := plan.params.Tool.Name
	if plan.record.Adapter == "terminal" && name == "shell" {
		return hosts.Tool{Name: "shell", Adapter: "terminal"}, nil // the container's node resolves its login shell
	}
	rec, err := projectrun.ProbeTool(w.ctx, conn, w.host, name, "", fmt.Sprintf("tool %s is not in the worker image", name))
	if err != nil {
		return hosts.Tool{}, err
	}
	adapterName := plan.record.Adapter
	if known, ok := tools.Lookup(name); ok && adapterName == "" {
		adapterName = known.Adapter
	}
	rec.Adapter = adapterName
	rec.Args = tools.DefaultArgs(name)
	return rec, nil
}

// clone makes /work in the container from the read-only mirror, through its node's host door.
func (w *workerStart) clone(conn *client.Conn, branch, commit, origin, name, email string) error {
	p := node.WorkerCloneParams{Branch: branch, Commit: commit, Origin: origin, Name: name, Email: email}
	if err := conn.Call(w.ctx, "worker.clone", p, nil); err != nil {
		return w.guestFailed(err, "worker %s could not clone the project: %s")
	}
	return nil
}

// guestFailed words an error of a worker node's git call; an image whose op predates the call is rebuilt.
func (w *workerStart) guestFailed(err error, format string) error {
	reason, hint := err.Error(), "run: container logs "+w.host
	var perr *protocol.Error
	if errors.As(err, &perr) {
		reason = perr.Message
		if perr.Code == protocol.CodeUnknownMethod {
			hint = w.recoverHint()
		}
	}
	return base.Failed(hint, format, w.host, reason)
}

// create makes the container, history and host row of a first start in a topic or of any start outside one.
func (w *workerStart) create(plan StartPlan, key, dir, mirror, mounted string, img workerImage, envSpec *project.Env, rt container.Runtime) (*client.Conn, func(), hosts.Host, error) {
	ctx, deps := w.ctx, w.deps
	if eb, ok := rt.(container.EnvBuilder); ok && eb.SupportsBuild() && envSpec != nil && img.image == "" {
		var err error
		if img, err = prepareEnvImage(ctx, deps, rt, eb, key, *envSpec); err != nil {
			return nil, nil, hosts.Host{}, err
		}
	}
	if img.image == "" {
		img.image = rt.Name()
		if plan.params.Env != nil {
			eff := plan.params.Env.WithDefaults()
			img.cpus, img.memory = eff.CPUs, eff.Memory
		}
	}
	nodeLabels, err := hostenv.NodeLabels(deps)
	if err != nil {
		return nil, nil, hosts.Host{}, err
	}
	var cache string
	if key != project.Default {
		cache, err = prepareCache(ctx, deps, rt, key)
		if err != nil {
			return nil, nil, hosts.Host{}, err
		}
	}
	sweep, sweepErr := host.RetireIdleProjectWorkers(ctx, deps, key)
	if sweepErr != nil {
		fmt.Fprintf(os.Stderr, "warning: cannot sweep workers: %s\n", strings.Join(strings.Fields(sweepErr.Error()), " "))
	}
	for _, removed := range sweep.Removed {
		if removed.SavedWork != "" {
			fmt.Fprintf(os.Stderr, "removed idle worker %s (saved unpushed work to %s)\n", removed.Host, removed.SavedWork)
		} else {
			fmt.Fprintf(os.Stderr, "removed idle worker %s\n", removed.Host)
		}
	}
	for _, kept := range sweep.Kept {
		fmt.Fprintf(os.Stderr, "kept worker %s: %s\n", kept.Host, kept.Reason)
	}
	name, err := workerHostName(ctx, deps, rt, key)
	if err != nil {
		return nil, nil, hosts.Host{}, err
	}
	w.host = name
	var nodeName string
	if plan.topic != "" {
		var st node.StatsResult
		if err := link.CallNode(deps, hosts.Local, w.trace, "node.stats", node.StatsParams{}, &st); err != nil {
			return nil, nil, hosts.Host{}, err
		}
		nodeName = st.Name
	}
	row, spec := projecthost.WorkerSpec(projecthost.WorkerOptions{
		Key: key, Host: name, CPUs: img.cpus, Memory: img.memory, Image: img.image, Runtime: rt.Name(),
		Mirror: mirror, Mount: mounted, Cache: cache, Home: workerHome, Dir: dir,
		Topic: plan.topic, Node: nodeName, NodeID: nodeLabels[container.NodeIDLabel],
	})
	if img.image != rt.Name() {
		spec.Labels[container.TemplateLabel] = img.image // up.template carries the built ref to the driver
	}
	row.Container.Starting = true // the idle sweep of another start leaves it until its session is accepted
	if err := hosts.Add(deps.StateDir, row); err != nil {
		return nil, nil, hosts.Host{}, base.Failed("check that "+deps.StateDir+" is writable, then run the command again", "cannot record host %q: %v", name, err)
	}
	w.made.Row = true
	conn, release, err := w.run(spec, row)
	return conn, release, row, err
}

// findPinnedHost finds the worker row pinned to (key, topic), or to key alone when pinByProject is true
// (used by driver:* engines to reuse one warm VM per project).
func findPinnedHost(file hosts.File, key, topic string, pinByProject bool) (hosts.Host, bool) {
	for _, h := range file.Hosts {
		c := h.Container
		if h.Kind != hosts.KindContainer || c == nil || !c.Worker || c.Project != key {
			continue
		}
		if topic != "" {
			if c.Topic == topic {
				return h, true
			}
			continue
		}
		if pinByProject && c.Topic == "" {
			if _, isDriver := driver.ParseEngine(c.RuntimeName()); isDriver {
				return h, true
			}
		}
	}
	return hosts.Host{}, false
}

// errTopicHostGone is reuse's answer when the remembered container no longer exists: start makes a new one.
var errTopicHostGone = errors.New("topic container is gone")

// reuse connects to a pinned container/VM from an earlier start, starting it when stopped. It makes and
// removes nothing: a container that is gone or whose labels do not match is an error, never a new one under its name.
func (w *workerStart) reuse(row hosts.Host) (*client.Conn, func(), error) {
	hint := "run: op container rm " + row.Name + " --destroy --yes"
	info, err := w.rt.Inspect(w.ctx, row.Name)
	if errors.Is(err, container.ErrNotFound) {
		return nil, nil, fmt.Errorf("%w: the container of host %q", errTopicHostGone, row.Name)
	}
	if err != nil {
		return nil, nil, hostenv.HostRuntimeError(w.rt, err)
	}
	if row.Container.Topic != "" {
		if info.Labels[container.TopicLabel] != row.Container.Topic {
			return nil, nil, base.Failed(hint, "container %q is not the container of topic %s", row.Name, row.Container.Topic)
		}
	} else if info.Labels[container.ProjectLabel] != row.Container.Project {
		return nil, nil, base.Failed(hint, "container %q is not the container of project %s", row.Name, row.Container.Project)
	}
	ctx := w.ctx
	if info.State == "stopped" {
		if err := checkWorkerSlots(ctx, w.deps, w.trace, row.Name); err != nil {
			return nil, nil, err
		}
		ctx = link.WithStart(ctx)
		w.started = true
	}
	conn, err := link.ConnectHostVia(ctx, w.deps, row.Name, w.trace, false)
	if err != nil {
		return nil, nil, w.pinnedConnectError(err)
	}
	return conn, func() {}, nil
}

// launchLock is the lab's launch lock, taken and released more than once by one start.
type launchLock struct {
	dir    string
	unlock func()
}

func (l *launchLock) acquire(ctx context.Context) error {
	if l.unlock != nil {
		return nil
	}
	unlock, err := projecthost.Lock(ctx, l.dir)
	if err != nil {
		return err
	}
	l.unlock = unlock
	return nil
}

func (l *launchLock) release() {
	if l.unlock != nil {
		l.unlock()
		l.unlock = nil
	}
}

// locked runs fn under the launch lock and leaves it as it found it, serializing worker row updates with slot state.
func (l *launchLock) locked(ctx context.Context, fn func() error) error {
	held := l.unlock != nil
	if err := l.acquire(ctx); err != nil {
		return err
	}
	if !held {
		defer l.release()
	}
	return fn()
}

// workerEnv returns the worker env the start RPC or the matched project sets, else the default env.
func workerEnv(projects []project.Project, name, resolvedDir string, override *project.Env) *project.Env {
	if override != nil {
		e := override.WithDefaults()
		return &e
	}
	file := project.File{Projects: projects}
	if name != "" {
		if p, ok := file.Find(name); ok && p.Env != nil {
			e := p.Env.WithDefaults()
			return &e
		}
	}
	if resolvedDir != "" {
		home, _ := os.UserHomeDir()
		if p, ok := file.ForDir(home, resolvedDir); ok && p.Env != nil {
			e := p.Env.WithDefaults()
			return &e
		}
	}
	e := project.DefaultEnv()
	return &e
}

// joinTailnet joins the worker's container to the tailnet like hostjoin.HostJoinTailnet, but takes the
// launch lock only for the write of the device id, never for the join.
func (w *workerStart) joinTailnet(row hosts.Host, conn *client.Conn, key string, ll *launchLock) (hostjoin.HostTailnet, error) {
	supplied := key != ""
	ephemeral := supplied || row.Container.Lifetime == hosts.Ephemeral
	recorded := !w.started && (row.Container.DeviceID != "" || row.Container.PeerID != "")
	if recorded {
		key = ""
	}
	want := hostjoin.JoinWant{
		Name: row.Name, Tag: vault.WorkerTag, Ephemeral: ephemeral, Key: key,
		Retry:    "op container down " + row.Name + ", then op container up " + row.Name,
		Recorded: recorded, Trace: w.trace,
	}
	tn, err := hostjoin.JoinNode(w.ctx, w.deps, row.Name, want, conn)
	if tn.DeviceID != "" && row.Container.PeerID != tn.DeviceID {
		id := tn.DeviceID
		if perr := ll.locked(w.ctx, func() error {
			return hosts.Update(w.deps.StateDir, row.Name, func(c *hosts.Container) { c.PeerID = id })
		}); perr != nil {
			fmt.Fprintf(os.Stderr, "warning: the device id of worker %s was not recorded, so it can call no service: %v\n", row.Name, perr)
		}
	}
	if supplied {
		tn.DeviceID = ""
	}
	if tn.DeviceID != "" && row.Container.DeviceID != tn.DeviceID {
		uerr := ll.locked(w.ctx, func() error {
			return hosts.Update(w.deps.StateDir, row.Name, func(c *hosts.Container) { c.DeviceID = tn.DeviceID })
		})
		if uerr != nil {
			return hostjoin.HostTailnet{}, base.Failed("check that "+hosts.Path(w.deps.StateDir)+" is writable; rm --destroy cannot delete a device with no recorded id, so remove the device "+tn.Device+" in the admin console, run: op container rm "+row.Name+", then add the host again",
				"host %q is on the tailnet as %s but its device id was not recorded: %v", row.Name, tn.Device, uerr)
		}
	}
	return tn, err
}

// deliverMCP opens the project's MCP grants to the worker's container and returns the tool arguments that name them.
// The container's node learns only which node to ask, so no credential enters it. It never fails the launch.
func (w *workerStart) deliverMCP(row hosts.Host, conn *client.Conn, adapterName string, joined bool, ll *launchLock) (*mcp.LaunchInfo, []string) {
	servers, err := mcp.GrantedMCPs(w.deps.StateDir, row.Container.Project)
	if err != nil {
		return &mcp.LaunchInfo{State: mcp.LaunchSkipped, Note: "cannot read this node's MCP grants"}, nil
	}
	if len(servers) == 0 {
		return nil, nil
	}
	slices.Sort(servers)
	servers = slices.Compact(servers)
	skipped := func(why string) (*mcp.LaunchInfo, []string) {
		return &mcp.LaunchInfo{State: mcp.LaunchSkipped, Servers: servers, Note: why}, nil
	}
	if !joined {
		return skipped("the worker is not on the tailnet")
	}
	cfg, _, err := mesh.LoadConfig(w.deps.StateDir)
	if err != nil {
		return skipped(err.Error())
	}
	if err := ll.locked(w.ctx, func() error {
		return hosts.Update(w.deps.StateDir, row.Name, func(c *hosts.Container) { c.MCPGrants = true })
	}); err != nil {
		return skipped("cannot record the MCP access of host " + row.Name + ": " + err.Error())
	}
	if err := conn.Call(w.ctx, "mcp.hold", mcp.HoldParams{Host: cfg.Name}, nil); err != nil {
		return skipped("the worker's node did not take the MCP access: " + err.Error())
	}
	args, ok := adapter.MCPArgs(adapterName, projecthost.NodeCmd[0], servers)
	if !ok {
		return skipped("the " + adapterName + " adapter cannot take MCP servers")
	}
	return &mcp.LaunchInfo{State: mcp.LaunchDelivered, Servers: servers}, args
}

// pinnedRowExists peeks at hosts.json with no lock: a true answer only lets the start skip an image it
// would not use, and the start looks again under the lock.
func pinnedRowExists(deps base.Deps, key, topic string, pinByProject bool) bool {
	if topic == "" && !pinByProject {
		return false
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return false
	}
	_, found := findPinnedHost(file, key, topic, pinByProject)
	return found
}

// localWorkerMode is containerMode for a start on this node. A node that cannot resolve its mode because it holds
// no isolation record refuses (exit 5): the start never falls back to the host.
func localWorkerMode(deps base.Deps, trace, dir, project string) (workers.Mode, string, error) {
	mode, deciding, err := containerMode(deps, trace, dir, project)
	if err == nil && mode == "invalid" {
		if _, rerr := workers.Record(deps.StateDir); errors.Is(rerr, workers.ErrNoRecord) {
			return "", "", hostenv.NoRecord()
		}
	}
	return mode, deciding, err
}

// workerImage is the image a worker starts from and the size it asks for.
type workerImage struct {
	cpus          int
	memory, image string
}

// prepareEnvImage builds env into an image of the worker.
func prepareEnvImage(ctx context.Context, deps base.Deps, rt container.Runtime, eb container.EnvBuilder, key string, env project.Env) (workerImage, error) {
	img, err := projectrun.PrepareEnvImage(ctx, deps, rt, eb, key, env)
	return workerImage{cpus: img.CPUs, memory: img.Memory, image: img.Image}, err
}

// refreshCommand is the start that replaces a project's idle worker.
func refreshCommand(tool, key, dir, topic string, unmatched bool) string {
	target := "--project " + key
	if unmatched {
		target = "--dir " + shellQuote(cmp.Or(dir, "<dir>"))
	}
	if topic != "" {
		target += " --topic " + shellQuote(topic)
	}
	return fmt.Sprintf("op start local %s %s --refresh", cmp.Or(tool, "<tool>"), target)
}

// recoverHint is the recovery for a worker whose node does not answer or predates a call.
func (w *workerStart) recoverHint() string {
	return "replace the idle worker with a current image: change the project env if needed, then run: " + w.refresh
}

// shellQuote single-quotes s unless it is plain.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/@:+-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// pinnedConnectError keeps the error and its exit code. A guest that needs replacing (exit 6) gets the
// worker's refresh hint in place of the manual host's; any other refusal, such as an outdated caller, is unchanged.
func (w *workerStart) pinnedConnectError(err error) error {
	var be *base.Error
	if errors.As(err, &be) && be.Code == base.CodeInstallNeeded {
		fixed := *be
		fixed.Hint = w.recoverHint()
		return &fixed
	}
	return err
}
