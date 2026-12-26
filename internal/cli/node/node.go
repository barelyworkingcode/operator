package node

import (
	"barelyworkingcode/operator/internal/cli/auth"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/host"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/ls"
	"barelyworkingcode/operator/internal/cli/nodemesh"
	"barelyworkingcode/operator/internal/cli/nodeupgrade"
	clinotify "barelyworkingcode/operator/internal/cli/notify"
	clipage "barelyworkingcode/operator/internal/cli/page"
	"barelyworkingcode/operator/internal/cli/refusals"
	clistart "barelyworkingcode/operator/internal/cli/start"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/testllm"

	"barelyworkingcode/operator/internal/client"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/credslot"
	"barelyworkingcode/operator/internal/cron"
	"barelyworkingcode/operator/internal/fleet"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/notify"
	"barelyworkingcode/operator/internal/page"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/portmap"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/service"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/sweep"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/term"
	"barelyworkingcode/operator/internal/usage"
	"barelyworkingcode/operator/internal/workers"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "node",
		Summary: "run the host side of op",
		Usage:   "op node up|down|add|rm|set|show|restart|repair|join|leave|ls|refusals",
		Subs: []base.Verb{
			{
				Name:    "up",
				Summary: "start the node of this machine and return",
				Usage:   "op node up [--foreground [--service]] [--notify] [--page [--tls] [--tailnet-signin <off|require> [--tailnet-signin-device <name>]…]] [--page-listen <addr>]… [--end-with-session <duration> [--end-launch-window <duration>]] [--json]",
				Flags: []base.Flag{
					{Name: "--foreground", Summary: "run the node in this process until it is stopped"},
					{Name: "--service", Summary: "with --foreground: a service manager runs this node; an upgrade or restart ends it with exit 75 so the service starts the new build (the unit, plist and task pass it)"},
					{Name: "--notify", Summary: "make this node the notifier, and keep that role after a restart"},
					{Name: "--page", Summary: "make this node serve the page on 127.0.0.1 at the page.json port (7181 for your own ~/.op, else a free port kept in page.json), and keep that role after a restart"},
					{Name: "--tls", Summary: "with the page: turn on its tailnet HTTPS (sets \"tls\": \"tailnet\" in page.json); a tailnet that cannot serve it is named in this command's output and the http page keeps answering"},
					{Name: "--tailnet-signin", Value: "mode", Summary: "with the page: off or require. require adds a device check to the sign-in. off removes both settings; kept in page.json"},
					{Name: "--tailnet-signin-device", Value: "name", Repeat: true, Summary: "a tailnet device the mode admits, by node name as op node ls shows it; repeat for more; replaces the saved list"},
					{Name: "--end-with-session", Value: "duration", Summary: "with --foreground: exit 0 once a session has run and none has been live for this long, such as 30s or 30 (seconds); the stop of a node inside a container"},
					{Name: "--end-launch-window", Value: "duration", Summary: "with --end-with-session: exit 0 when no session starts within this long, such as 2m or 120 (seconds) (default 2m)"},
					{Name: "--page-listen", Value: "addr", Repeat: true, Summary: "also serve the page on host:port, such as 0.0.0.0:8080; kept in page.json"},
				},
				Handler: nodeUp(deps),
			},
			{
				Name:    "down",
				Summary: "stop the node of this machine and its sessions",
				Usage:   "op node down [--json]",
				Handler: nodeDown(deps),
			},
			host.NodeAddVerb(deps),
			host.NodeRmVerb(deps),
			nodeSetVerb(deps),
			nodeSweepVerb(deps),
			nodeJobsVerb(deps),
			nodeSyncVerb(deps),
			nodeShowVerb(deps),
			nodemesh.JoinVerb(deps),
			nodemesh.LeaveVerb(deps),
			nodeTopVerb(deps),
			nodeupgrade.RestartVerb(deps),
			nodeRepairVerb(deps),
			{
				Name:    "pipe",
				Hidden:  true,
				Summary: "forward protocol frames on stdin and stdout to the node, starting it if needed",
				Usage:   "op node pipe [--attach]",
				Flags:   []base.Flag{{Name: "--attach", Summary: "wait for the running node and never start one"}},
				Handler: nodePipe(deps),
			},
			ls.Verb(deps),
			refusals.Verb(deps), // the node refuses a worker and logs the decision
		},
	}
}

type nodeStarted struct {
	Started   bool   `json:"started"`
	PID       int    `json:"pid"`
	Socket    string `json:"socket"`
	OpVersion string `json:"op_version"`

	Notify *notify.StartResult `json:"notify,omitempty"`
	Page   *page.StartResult   `json:"page,omitempty"`
}

// endTimes are the two durations that end a node with its session; zero when the flag is not given.
type endTimes struct{ grace, window time.Duration }

// endOptions reads --end-with-session and --end-launch-window. Both need --foreground; the window needs the
// grace; each is a Go duration or a bare number of seconds, at least one second.
func endOptions(c base.Call) (endTimes, error) {
	var out endTimes
	graceV, hasGrace := c.Flags["--end-with-session"]
	windowV, hasWindow := c.Flags["--end-launch-window"]
	if !hasGrace && !hasWindow {
		return out, nil
	}
	if _, foreground := c.Flags["--foreground"]; !foreground {
		return out, base.Usage("run: op help node up", "--end-with-session and --end-launch-window need --foreground")
	}
	if !hasGrace {
		return out, base.Usage("run: op help node up", "--end-launch-window needs --end-with-session")
	}
	var err error
	if out.grace, err = parseEnd("--end-with-session", graceV); err != nil {
		return endTimes{}, err
	}
	if hasWindow {
		if out.window, err = parseEnd("--end-launch-window", windowV); err != nil {
			return endTimes{}, err
		}
	}
	return out, nil
}

func parseEnd(flag, v string) (time.Duration, error) {
	d, err := base.ParseDuration(v)
	if err != nil || d < time.Second {
		return 0, base.Usage("pass a duration of 1s or more, such as 30s, 2m or a number of seconds", "%s %q is not a Go duration of 1s or more", flag, v)
	}
	return d, nil
}

func nodeUp(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		end, err := endOptions(c)
		if err != nil {
			return base.Result{}, err
		}
		if err := session.CheckWatchConfig(deps.StateDir); err != nil {
			return base.Result{}, base.Usage("fix the file, or delete it for the defaults, then run: op node up", "the node does not start: %v", err)
		}
		if err := workers.Check(deps.StateDir); err != nil {
			return base.Result{}, base.Usage("fix or delete ~/.op/workers.json, then run: op node up", "the node does not start: %v", err)
		}
		if err := checkTestLLM(deps); err != nil {
			return base.Result{}, err
		}
		listens := c.Lists["--page-listen"]
		_, wantPage := c.Flags["--page"]
		if len(listens) > 0 && !wantPage && !clipage.Configured(deps) {
			return base.Result{}, base.Usage("run: op node up --page", "--page-listen needs the page: this node does not serve it")
		}
		_, wantTLS := c.Flags["--tls"]
		if wantTLS && !wantPage && !clipage.Configured(deps) {
			return base.Result{}, base.Usage("run: op node up --page --tls", "--tls needs the page: this node does not serve it")
		}
		tsMode, wantTS := c.Flags["--tailnet-signin"]
		tsDevices := c.Lists["--tailnet-signin-device"]
		if (wantTS || len(tsDevices) > 0) && !wantPage && !clipage.Configured(deps) {
			return base.Result{}, base.Usage("run: op node up --page --tls --tailnet-signin require --tailnet-signin-device <node>", "--tailnet-signin needs the page: this node does not serve it")
		}
		if err := checkPageListens(deps, listens); err != nil {
			return base.Result{}, err
		}
		_, wantNotify := c.Flags["--notify"]
		if wantNotify {
			if err := clinotify.Prepare(deps); err != nil {
				return base.Result{}, err
			}
		}
		if wantPage || wantTLS || wantTS || len(tsDevices) > 0 {
			if err := clipage.Prepare(deps, wantTLS, clipage.TailnetFlags{Mode: tsMode, Devices: tsDevices}); err != nil {
				return base.Result{}, err
			}
		}
		if _, foreground := c.Flags["--foreground"]; foreground {
			return nodeForeground(deps, c, end)
		}
		self, err := hostenv.RunningOp(deps)
		if err != nil {
			return base.Result{}, err
		}
		info, started, err := node.Ensure(context.Background(), deps.StateDir, self)
		if err != nil {
			return base.Result{}, link.NodeError("run: op node up --foreground", err)
		}
		word := "already running"
		if started {
			word = "started"
		}
		text := fmt.Sprintf("node %s, pid %d, socket %s\n", word, info.PID, info.Socket)
		data := nodeStarted{Started: started, PID: info.PID, Socket: info.Socket, OpVersion: info.OpVersion}
		if wantNotify || clinotify.Configured(deps) {
			res, line, err := clinotify.Start(deps, c)
			if err != nil {
				return base.Result{}, err
			}
			text += line
			data.Notify = &res
		}
		if wantPage || clipage.Configured(deps) {
			res, line, err := clipage.Start(deps, c, listens)
			if err != nil {
				return base.Result{}, err
			}
			if len(res.URLs) > 1 {
				line = ""
				for _, u := range res.URLs {
					line += "page: " + u + "\n"
				}
			}
			text += line + pageTLSLines(res.TLS) + pageTailnetSignInLines(res.TailnetSignIn)
			data.Page = &res
		}
		return base.Result{Text: text, Data: data}, nil
	}
}

// checkTestLLM refuses OP_TEST_LLM on the live node, a malformed value, and a pool the engine cannot serve,
// before the node binds anything.
func checkTestLLM(deps base.Deps) error {
	llm, _ := link.DepsEnv(deps, testllm.Env)
	if err := testllm.Guard(llm, node.IsLiveStateDir(deps.StateDir), deps.StateDir); err != nil {
		return base.Usage("unset "+testllm.Env, "%v", err)
	}
	if cfg, err := testllm.Parse(llm); err != nil {
		return base.Usage("set "+testllm.Env+" as openai=<url>,anthropic=<url>,model=<name>", "%v", err)
	} else if cfg != nil {
		if err := cfg.Check(false); err != nil {
			return base.Usage("lower sessions or ctx in "+testllm.Env, "%v", err)
		}
	}
	return nil
}

func nodeForeground(deps base.Deps, c base.Call, end endTimes) (base.Result, error) {
	if c.JSON {
		return base.Result{}, base.Usage("run: op help node up", "node up --foreground takes no --json: it prints a line when it is ready and a line when it stops")
	}
	// A node started from a shell that holds OP_CREDENTIAL presents nothing on its own connections.
	// node cannot import client, so the clear is here, before node.Run.
	client.SetAmbient(nil)
	client.SetAmbientToken(nil)
	if err := checkTestLLM(deps); err != nil {
		return base.Result{}, err
	}
	ready, out, err := openReady(deps)
	if err != nil {
		hint := "run: op node up"
		ready.write(map[string]any{"error": err.Error(), "hint": hint})
		return base.Result{}, base.Failed(hint, "%v", err)
	}
	// The node reads its configuration from memory, never from its own node: an empty copy first, filled by the pull.
	chiefpin.Set(&chiefpin.Bundle{})
	left, seen, lerr := node.LeftOver(deps.StateDir)
	ln, err := node.Listen(deps.StateDir)
	if errors.Is(err, node.ErrRunning) {
		info, _ := node.ReadInfo(deps.StateDir)
		ready.write(map[string]any{"started": false, "pid": info.PID})
		if info.PID == 0 {
			return base.Result{Text: "node already running\n"}, nil
		}
		return base.Result{Text: fmt.Sprintf("node already running, pid %d\n", info.PID)}, nil
	}
	if err != nil {
		e := link.NodeError("run: op help node up", err)
		ready.write(map[string]any{"error": e.Message, "hint": e.Hint})
		return base.Result{}, e
	}
	// The socket is bound and node.lock held, so no other node runs and a client that connects now
	// waits in the backlog. The ready line comes only after every leftover harness has ended.
	tap := telemetry.NewTap(deps.Logger)
	if lerr == nil && left.PID > 0 && left.PID != os.Getpid() {
		_ = tap.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Op: "node.up", Status: "error",
			Msg: fmt.Sprintf("the node with pid %d ended without a stop (killed or crashed); last seen alive at %s", left.PID, seen.UTC().Format(time.RFC3339))})
	}
	var grantTTL time.Duration
	if raw, ok := deps.LookupEnv("OP_RELEASE_GRANT_TTL"); ok && raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 && d <= owner.ReleaseGrantTTL {
			grantTTL = d
		}
	}
	ow := owner.New(owner.Options{StateDir: deps.StateDir, Logger: tap, ReleaseGrantTTL: grantTTL})
	az := authz.New(authz.Options{StateDir: deps.StateDir, Logger: tap, Owner: ow})
	slots := &credslot.Resolver{StateDir: deps.StateDir, Store: deps.Secrets}
	sessions := session.NewManager(filepath.Join(deps.StateDir, "sessions"), session.WithTokens(session.WithCredentials(session.InProcess(tap), slots.Get, slots.Put, slots.Pinned, tap)), tap)
	az.SetSessions(sessions)
	sessions.Logs(filepath.Join(deps.StateDir, "log", "op.jsonl"), tap)
	sessions.SetSecretStore(deps.Secrets)
	engine := service.NewEngine(service.NewStore(deps.StateDir), deps.StateDir, tap)
	sessions.SetSummarizer(engine)
	usageSvc := usage.NewService(tap)
	sessions.OnRateLimit(usageSvc.Observe)
	sessions.OnLaunchEnd(ow.EndSessionLogin)
	sessions.SetTopicContainerReaper(host.NewTopicReaper(deps))
	sessions.SetPeerWorkerCleaner(func(host string) {
		_ = peerworkers.Remove(deps.StateDir, host)
	})
	if err := sessions.Recover(context.Background()); err != nil {
		ln.Close()
		hint := "check the permissions of ~/.op/sessions"
		ready.write(map[string]any{"error": err.Error(), "hint": hint})
		return base.Result{}, base.Failed(hint, "recover the sessions: %v", err)
	}
	if runtime.GOOS == "windows" {
		logNodeUp(tap, fmt.Sprintf("node up: in a job object: %t", node.InJob()))
	}
	ready.write(map[string]any{"started": true, "pid": os.Getpid()})
	fmt.Fprintf(out, "node running, pid %d, socket %s\n", os.Getpid(), ln.Addr())
	meshSvc := mesh.NewService(deps.StateDir, deps.NewNet, tap)
	slots.Dial, slots.Find = meshSvc, meshSvc.ChiefPeer
	usageSvc.SetRelay(usageRelay(deps.StateDir, meshSvc, tap))
	sessions.SetPeers(meshSvc)
	sessions.SetNames(meshSvc)
	sessions.SetChiefFinder(meshSvc)
	meshSvc.SetLeadTopic(sessions.LeadTopicOf)
	meshSvc.SetTopicOf(sessions.TopicOf)
	meshSvc.SetPinned(sessions.PinnedToChief)
	sessions.SetWorkerStarter(clistart.NewWorkerStarter(deps, meshSvc.DialAs))
	sessions.SetWaitDialer(meshSvc.DialAs)
	pageSrc := clipage.NewSource(deps, meshSvc)
	pageCred := ow.MintPage()
	pageSrc.Local.SetCredential(pageCred)
	scheduler := schedule.New(tap)
	notifySvc := notify.NewService(notify.Options{
		StateDir: deps.StateDir,
		Store:    deps.Secrets,
		Logger:   tap,
		Sources:  []notify.Source{notify.NewLocalSource(deps.StateDir, clipage.DialNode, clipage.MeshNodeName), clinotify.MeshSource{Svc: meshSvc}},
		DialNode: clipage.DialNode,
		NodeName: clipage.MeshNodeName,
		PageBase: clipage.Base(meshSvc.Name),
		Pushes:   ow.AppPushes,
		Prune: func(r owner.AppPush, reason string) {
			e := telemetry.Entry{Time: time.Now(), Level: "info", Op: "notify.apns.prune", Status: "ok", Trace: telemetry.NewTrace(),
				Msg: fmt.Sprintf("pruned push registration %s (%s): %s", r.ID, r.Label, reason)}
			if err := ow.RemoveAppPush(r.ID); err != nil {
				e.Level, e.Status, e.Error = "error", "error", err.Error()
			}
			_ = tap.Log(e)
		},
		Add: scheduler.Add,
	})
	ow.SetAskHook(notifySvc.AskOwner)
	ow.SetReleaseGrantHook(notifySvc.ReleaseAutoApproved)
	ow.SetAskLabel(sessions.LeadOf)
	ow.SetAnswerHook(func(a owner.Ask, answer string) {
		sessions.NoticeApproval(a.ID, a.Session, a.Method, a.Command, answer)
	})
	mcpSvc := mcp.NewService(deps.StateDir, deps.Secrets, tap)
	mcpSvc.ProjectExists = func(name string) bool {
		f, err := project.Load(deps.StateDir)
		if err != nil {
			return false
		}
		return slices.ContainsFunc(f.Projects, func(p project.Project) bool { return p.Name == name })
	}
	if os.Getenv("OP_CONTAINER") != "1" {
		mcpSvc.SessionProject = func(c protocol.Caller) string {
			if c.WorkerNode() {
				return containerProject(deps.StateDir, c)
			}
			if c.Remote() || c.Session == "" || c.Node == protocol.NodeUnknown || c.GUID == "" {
				return ""
			}
			rec, _, err := sessions.Lookup(c.Session)
			if err != nil {
				return ""
			}
			meta := rec.Meta()
			if meta.GUID != c.GUID {
				return ""
			}
			if meta.ProjectStart {
				return meta.Project
			}
			return meta.MCPProject
		}
	}
	mcpSvc.Dial = meshSvc.DialPeer
	mcpSvc.ProjectReaches = func(name, device string) bool {
		return fleet.ProjectReaches(deps.StateDir, name, strings.TrimPrefix(device, mesh.DevicePrefix))
	}
	mcpSvc.SetTailnet(meshSvc)
	sessions.SetStatusTailnet(meshSvc)
	chiefpin.SetOnSet(func() { go mcpSvc.Reconcile() })
	chiefpin.SetContainerNode(end.grace > 0)
	sweepSvc := newSweepService(deps, tap)
	meshSvc.SetWake(func() { scheduler.Wake("outbox") })
	usageSvc.SetWake(func() { scheduler.Wake("usage") })
	if err := scheduler.Add(sweepSvc.Job()); err != nil {
		return base.Result{}, base.Failed("report this as a bug", "node jobs: %v", err)
	}
	if err := scheduler.Add(schedule.Job{Name: "trash", Every: 24 * time.Hour, Run: func(ctx context.Context) error {
		return sessions.EmptyTrash(ctx, time.Now())
	}}); err != nil {
		return base.Result{}, base.Failed("report this as a bug", "node jobs: %v", err)
	}
	if err := scheduler.Add(node.MemLogJob(deps.StateDir)); err != nil {
		return base.Result{}, base.Failed("report this as a bug", "node jobs: %v", err)
	}
	cronSvc, err := newCronService(deps.StateDir)
	if err != nil {
		return base.Result{}, base.Failed("report this as a bug", "schedules: %v", err)
	}
	if err := scheduler.Add(cronSvc.Job()); err != nil {
		return base.Result{}, base.Failed("report this as a bug", "node jobs: %v", err)
	}
	selfUpgrade := &node.SelfUpgrade{}
	fleetSvc := fleet.New(fleet.Options{StateDir: deps.StateDir, Store: deps.Secrets, Dial: meshSvc, Find: meshSvc.ChiefPeer, Zero: meshSvc.ZeroChief, Facts: func(ctx context.Context) protocol.NodeFacts {
		return nodeFacts(ctx, deps.StateDir, deps.Runtimes)
	}, Peers: meshSvc.OnlinePeers, Known: meshSvc.KnownPeer, Wake: func() { scheduler.Wake("sync") }, Upgrade: selfUpgrade, WakeUpgrade: func() { scheduler.Wake("upgrade") }, Logger: tap})
	if err := fleetSvc.MigrateRowTools(); err != nil {
		return base.Result{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run op node up again", "migrate tool records: %v", err)
	}
	chiefpin.SetOnChange(func() { go fleetSvc.Nudge(context.Background(), "") })
	meshSvc.SetJoined(func() { scheduler.Wake("sync") })
	meshSvc.OnReady(func() { go fleetSvc.NudgeIfChief(context.Background()) })
	var console *consoleStatus
	syncRun := fleetSvc.Sync
	if end.grace == 0 {
		console = &consoleStatus{out: out, stateDir: deps.StateDir, sessions: sessions, upgrade: selfUpgrade, startedAt: time.Now().UTC(), syncState: "none"}
		syncRun = func(ctx context.Context) error {
			if _, joined, _ := mesh.LoadConfig(deps.StateDir); joined && chiefpin.CurrentStatus().State == "" {
				console.SetChecking(true)
			}
			err := fleetSvc.Sync(ctx)
			console.SyncDone(err)
			return err
		}
	}
	ports := &portmap.Service{Logger: tap, StateDir: deps.StateDir, Dial: meshSvc}
	jobs := []schedule.Job{
		{Name: "sync", Every: fleet.PollEvery, Run: func(ctx context.Context) error {
			err := syncRun(ctx)
			if cfg, joined, _ := mesh.LoadConfig(deps.StateDir); !joined || !slices.Contains(cfg.Tags, protocol.TagWorker) {
				return err
			}
			// A worker container joins after a share was defined, so it asks the chief for the rules.
			chief, ferr := meshSvc.ChiefPeer(ctx, "")
			if ferr != nil {
				return errors.Join(err, ferr)
			}
			return errors.Join(err, ports.Pull(ctx, chief))
		}},
		{Name: "upgrade", Every: time.Minute, Run: func(ctx context.Context) error {
			return errors.Join(fleetSvc.StageOwn(ctx), selfUpgrade.Swap(ctx))
		}},
		meshSvc.OutboxJob(),
		usageSvc.Job(),
	}
	jobs = append(jobs, sessions.Jobs()...)
	for _, j := range jobs {
		if err := scheduler.Add(j); err != nil {
			return base.Result{}, base.Failed("report this as a bug", "node jobs: %v", err)
		}
	}
	sessions.SetWake(scheduler.Wake)
	sessions.SetReady(fleetSvc.Ready)
	_, underService := c.Flags["--service"]
	opts := node.Options{
		StateDir: deps.StateDir,
		Logger:   tap,
		Authz:    az,
		Owner:    ow,
		Jobs:     scheduler,
		Self:     selfUpgrade,
		Service:  underService,
		Slots: func(ctx context.Context) (protocol.Slots, bool, error) {
			return projecthost.Slots(ctx, deps.StateDir, deps.Runtimes)
		},

		EndWithSession:  end.grace,
		EndLaunchWindow: end.window,
		Services: []node.Service{
			notifySvc,
			page.NewService(page.Options{
				StateDir:   deps.StateDir,
				Store:      deps.Secrets,
				Logger:     tap,
				DialNode:   clipage.DialNode,
				Source:     pageSrc,
				Credential: pageCred,
				Passkeys:   ow,
				Listen:     c.Lists["--page-listen"],
				TLS:        meshSvc,
			}),
			sessions,
			meshSvc,
			cronSvc,
			fleetSvc,
			&credslot.Service{StateDir: deps.StateDir, Store: secret.NewFileStore(deps.StateDir), Logger: tap},
			ports,
			service.NewRegistry(service.NewStore(deps.StateDir), tap),
			engine,
			mcpSvc,
			agent.NewService(deps.StateDir, tap),
			auth.LoginService{Owner: ow, Sessions: sessions},
			usageSvc,
			sweepSvc,
			host.NewRunService(deps),
			host.NewRetireService(deps, tap),
			scheduler,
		},
	}
	if console != nil {
		opts.Services = append(opts.Services, console)
	}
	err = node.Run(context.Background(), ln, opts)
	if errors.Is(err, node.ErrServiceRestart) {
		return base.Result{}, &base.Error{Message: "the node ended so its service starts the new build", Hint: "the service manager starts it again; run: op ps", Code: base.CodeRestart}
	}
	if err != nil {
		return base.Result{}, base.Failed("read ~/.op/node/err.log", "the node stopped with an error: %v", err)
	}
	return base.Result{Text: "node stopped\n"}, nil
}

type readyPipe struct{ w io.WriteCloser }

// openReady opens where a starting op wants its ready line: the socket in OP_NODE_READY_SOCK, else the
// descriptor in OP_NODE_READY_FD. Both variables are cleared so no process the node starts inherits
// them. A node started through the socket has no standard streams, so its output goes to err.log
// and the writer for its own messages follows.
func openReady(deps base.Deps) (readyPipe, io.Writer, error) {
	out := deps.Stdout
	sock, hasSock := deps.LookupEnv(node.ReadySockEnv)
	fd, hasFD := deps.LookupEnv(node.ReadyFDEnv)
	envFlag, _ := deps.LookupEnv(node.ReadyEnvEnv)
	os.Unsetenv(node.ReadySockEnv)
	os.Unsetenv(node.ReadyFDEnv)
	os.Unsetenv(node.ReadyEnvEnv)
	if hasSock {
		if err := node.RedirectOutput(deps.StateDir); err == nil {
			out = os.Stdout
		}
		c, err := net.Dial("unix", sock)
		if err != nil {
			if envFlag == "1" {
				// The script carries only four variables: a node that cannot reach its starter must not serve with them.
				return readyPipe{}, out, fmt.Errorf("read the starter's environment: dial the ready socket: %w", err)
			}
			return readyPipe{}, out, nil
		}
		if envFlag == "1" {
			if err := applyStarterEnv(c); err != nil {
				return readyPipe{w: c}, out, fmt.Errorf("read the starter's environment: %w", err)
			}
		}
		return readyPipe{w: c}, out, nil
	}
	if !hasFD {
		return readyPipe{}, out, nil
	}
	n, err := strconv.Atoi(fd)
	if err != nil || n < 3 {
		return readyPipe{}, out, nil
	}
	return readyPipe{w: os.NewFile(uintptr(n), "node-ready")}, out, nil
}

// maxStarterEnv bounds the starter's environment line; a real environment is far smaller.
const maxStarterEnv = 1 << 20

// applyStarterEnv reads the one line {"env": [...]} the starter sends and sets each entry. The
// error never holds a value: the entries are secrets.
func applyStarterEnv(r io.Reader) error {
	raw, err := bufio.NewReader(io.LimitReader(r, maxStarterEnv)).ReadBytes('\n')
	if err != nil {
		return errors.New("no complete environment line")
	}
	var doc struct {
		Env *[]string `json:"env"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Env == nil {
		return errors.New("the environment line is not valid JSON with an env list")
	}
	for _, e := range *doc.Env {
		name, value, ok := strings.Cut(e, "=")
		if !ok || name == "" {
			continue
		}
		if os.Setenv(name, value) != nil {
			return fmt.Errorf("cannot set the variable %q", name)
		}
	}
	return nil
}

// write sends the one ready line and closes the pipe, so the descriptor does not reach the node's children.
func (r readyPipe) write(doc map[string]any) {
	if r.w == nil {
		return
	}
	b, err := json.Marshal(doc)
	if err == nil {
		_, _ = r.w.Write(append(b, '\n'))
	}
	r.w.Close()
}

func logNodeUp(l telemetry.Logger, msg string) {
	_ = l.Log(telemetry.Entry{Time: time.Now(), Level: "info", Msg: msg, Op: "node.up", Status: "ok", Trace: telemetry.NewTrace()})
}

func nodeDown(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if node.IsLiveStateDir(deps.StateDir) {
			if err := link.AllowSensitive(deps, c, "op node down"); err != nil {
				return base.Result{}, err
			}
		}
		session, err := link.SessionEnv(deps)
		if err != nil {
			return base.Result{}, err
		}
		credential := link.AmbientProof(deps)(hosts.KindLocal)
		res, err := node.Down(context.Background(), deps.StateDir, c.Trace, session, link.AmbientToken(deps)(hosts.KindLocal), credential)
		if errors.Is(err, node.ErrNotRunning) {
			return base.Result{Text: "no node is running\n", Data: map[string]any{"stopped": false}}, nil
		}
		var perr *protocol.Error
		if errors.As(err, &perr) && (perr.Code == protocol.CodeForbidden || perr.Code == protocol.CodeLoginNeeded) {
			return base.Result{}, link.MapNodeError(perr, "")
		}
		if err != nil {
			return base.Result{}, link.NodeError("run: op node up --foreground to see the node's own output", err)
		}
		noun := "sessions"
		if res.SessionsStopped == 1 {
			noun = "session"
		}
		return base.Result{
			Text: fmt.Sprintf("node stopped, pid %d, %d %s ended\n", res.PID, res.SessionsStopped, noun),
			Data: map[string]any{"stopped": true, "pid": res.PID, "sessions_stopped": res.SessionsStopped},
		}, nil
	}
}

func nodePipe(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if c.JSON {
			return base.Result{}, base.Usage("run: op help node pipe", "node pipe takes no --json: stdout carries protocol frames")
		}
		if f, ok := deps.Stdin.(*os.File); ok && term.IsTerminal(f) {
			fmt.Fprintln(os.Stderr, "op node pipe waits for protocol frames on stdin; it is for a remote op, not for typing")
		}
		if _, attach := c.Flags["--attach"]; attach {
			conn, err := node.Attach(context.Background(), deps.StateDir)
			if err != nil {
				return base.Result{}, link.NodeError("run: op container up", err)
			}
			return forward(deps, conn)
		}
		self, err := hostenv.RunningOp(deps)
		if err != nil {
			return base.Result{}, err
		}
		if _, _, err := node.Ensure(context.Background(), deps.StateDir, self); err != nil {
			return base.Result{}, link.NodeError("run: op node up --foreground", err)
		}
		conn, err := node.Dial(context.Background(), deps.StateDir)
		if err != nil {
			return base.Result{}, link.NodeError("run: op node up", err)
		}
		return forward(deps, conn)
	}
}

// forward copies stdin to the node and the node to stdout. The node closes the connection after
// stdin ends; a close before that is a dropped connection.
func forward(deps base.Deps, conn *net.UnixConn) (base.Result, error) {
	defer conn.Close()
	var stdinDone atomic.Bool
	go func() {
		_, _ = io.Copy(conn, deps.Stdin)
		stdinDone.Store(true)
		_ = conn.CloseWrite()
	}()
	_, err := io.Copy(deps.Stdout, conn)
	if err != nil || !stdinDone.Load() {
		return base.Result{}, base.Failed("run: op node up", "the node closed the connection before stdin ended%s", base.ErrSuffix(err))
	}
	return base.Result{}, nil
}

// checkPageListens rejects a bad address, or one that repeats the page's loopback port, before anything is written.
func checkPageListens(deps base.Deps, addrs []string) error {
	if len(addrs) == 0 {
		return nil
	}
	cfg, _, err := page.LoadConfig(deps.StateDir)
	if err != nil {
		return base.Usage(clipage.FixHint, "%v", err)
	}
	for _, a := range addrs {
		if err := page.ValidListenFor(a, cfg); err != nil {
			return base.Usage("run: op help node up", "--page-listen %q %s", a, listenErrText(err))
		}
	}
	return nil
}

func listenErrText(err error) string {
	if strings.HasPrefix(err.Error(), "not an address") {
		return "is " + err.Error()
	}
	return err.Error()
}

// pageTailnetSignInLines is one line for the tailnet sign-in mode, and its note when it has one.
func pageTailnetSignInLines(t *page.TailnetSignInStatus) string {
	if t == nil {
		return ""
	}
	text := "page tailnet sign-in: " + t.Mode + " for " + strings.Join(t.Devices, ", ") + "\n"
	if t.Note != "" {
		text += "page tailnet sign-in: " + t.Note + "\n"
	}
	return text
}

// pageTLSLines tells the person where the HTTPS page answers. It never edits /etc/hosts.
func pageTLSLines(t page.TLSStatus) string {
	text := ""
	switch t.State {
	case "pending":
		text = "page tls: pending, the node is still joining the tailnet\n"
	case "refused":
		text = fmt.Sprintf("page tls refused: %s; %s\n", t.Error, t.Hint)
	case "listening":
		for _, u := range t.URLs {
			text += "page tls: " + u + "\n"
		}
	default:
		return ""
	}
	// A listener bound earlier keeps answering while the tailnet side is pending or refused, so this line stays.
	if len(t.Listen) > 0 {
		text += "page tls listens on: " + strings.Join(t.Listen, ", ")
		if strings.HasPrefix(t.Listen[0], "0.0.0.0:") {
			text += " (open to the network: anyone who reaches it sees the sign-in page)"
		}
		text += "\n"
	}
	if t.ListenError != "" {
		text += "page tls: tls_listen all did not bind: " + t.ListenError + "\n"
	}
	if t.State == "listening" {
		text += "add to /etc/hosts: 127.0.0.1 " + t.Name + "\n"
	}
	return text
}

// nodeFacts is what this node reports to its chief in each pull: its machine, op version, engine and the
// tools of the copy it holds that are present here.
func nodeFacts(ctx context.Context, stateDir string, resolve container.Resolver) protocol.NodeFacts {
	f := protocol.NodeFacts{OS: runtime.GOOS, Arch: runtime.GOARCH, OpVersion: buildinfo.Version, Tools: []protocol.NodeTool{}}
	iso, _ := workers.Record(stateDir)
	if iso != nil && workers.Mode(iso.Minimum).Contained() {
		f.Engine = iso.Offers[iso.Minimum]
	}
	if iso != nil && iso.Offers[string(workers.Container)] != "" {
		if rt, err := resolve(iso.Offers[string(workers.Container)]); err == nil {
			if id, err := authz.NodeID(stateDir); err == nil {
				if n, ok, err := sweep.Disk(ctx, rt, id); err == nil && ok {
					f.DiskBytes = &n
				}
			}
		}
	}
	if free, total, ok := sweep.DiskFree(stateDir); ok {
		f.DiskFreeBytes = &free
		f.DiskTotalBytes = &total
	}
	var held []hosts.Tool
	if raw := chiefpin.Held().Tools; len(raw) > 0 && json.Unmarshal(raw, &held) == nil {
		queries := make([]protocol.ToolQuery, 0, len(held))
		for _, t := range held {
			queries = append(queries, protocol.ToolQuery{Name: t.Name, Path: t.Path})
		}
		f.Tools = fleet.ToolVersions(ctx, queries)
	}
	return f
}

// containerProject is the project whose MCP grants a worker container of this node may use; "" for none.
// The tailnet's device id decides, because a container could take a device name that is free.
func containerProject(stateDir string, c protocol.Caller) string {
	file, err := hosts.Load(stateDir)
	if err != nil {
		return ""
	}
	h, ok := file.Find(strings.TrimPrefix(c.Device, mesh.DevicePrefix))
	if !ok || h.Container == nil || !h.Container.MCPGrants || c.DeviceID == "" || h.Container.PeerID != c.DeviceID {
		return ""
	}
	return h.Container.Project
}

// usageRelay carries a claude report of this node's sessions to the chief node: the pinned chief when this node has
// one, else the one peer that answers as chief. A node with no chief to reach relays nothing.
func usageRelay(stateDir string, peers *mesh.Service, tap telemetry.Logger) func(string, []adapter.RateLimit) {
	return func(adapterName string, rls []adapter.RateLimit) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		chief, pinned, _ := chiefpin.Pinned(stateDir)
		if !pinned {
			var err error
			if chief, err = peers.ChiefPeer(ctx, ""); err != nil {
				return
			}
		}
		type window struct {
			Window   string  `json:"window"`
			Used     float64 `json:"used"`
			ResetsAt int64   `json:"resets_at"`
		}
		p := struct {
			Adapter string   `json:"adapter"`
			Windows []window `json:"windows"`
		}{Adapter: adapterName}
		for _, rl := range rls {
			p.Windows = append(p.Windows, window{rl.Window, rl.Used, rl.ResetsAt})
		}
		err := func() error {
			conn, err := peers.DialPeer(ctx, chief)
			if err != nil {
				return err
			}
			defer conn.Close()
			return conn.Call(ctx, "usage.observe", p, nil)
		}()
		if err != nil {
			_ = tap.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Op: "usage.relay", Status: "error", Msg: "usage.relay", Error: chief + ": " + err.Error(), Trace: telemetry.NewTrace()})
		}
	}
}

// newCronService makes the schedules service whose runs execute as child ops of this node. A child never inherits
// the node's session credentials, so it acts as the operator at a shell.
func newCronService(stateDir string) (*cron.Service, error) {
	op, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the op executable: %w", err)
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		for _, name := range []string{session.TokenEnv, session.SessionEnv, session.RoleEnv, owner.CredentialEnv} {
			if strings.HasPrefix(kv, name+"=") {
				return true
			}
		}
		return false
	})
	exe := cron.Exec{Op: op, Env: env}
	return cron.New(stateDir, exe.Run, exe.Notice), nil
}
