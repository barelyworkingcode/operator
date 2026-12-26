package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/logtail"
	"tailscale.com/tsnet"
	"tailscale.com/types/views"
)

// Status is the JSON snapshot returned by op_tsnet_status.
type Status struct {
	State              string `json:"state"`
	ProxyAddr          string `json:"proxy_addr,omitempty"`
	ProxyUser          string `json:"proxy_user,omitempty"`
	ProxyPass          string `json:"proxy_pass,omitempty"`
	SelfDNS            string `json:"self_dns,omitempty"`
	SelfIP             string `json:"self_ip,omitempty"`
	NodeID             string `json:"node_id,omitempty"`
	Tailnet            string `json:"tailnet,omitempty"`
	AuthURL            string `json:"auth_url,omitempty"`
	DiscoveredChiefURL string `json:"discovered_chief_url,omitempty"`
	Error              string `json:"error,omitempty"`
}

type instance struct {
	srv    *tsnet.Server
	proxy  *ConnectProxy
	cancel context.CancelFunc

	mu     sync.RWMutex
	status Status
	mockup *ConnectProxy // the mockup viewer's proxy, tunnelling to the chief alone
}

// MockupProxy is the JSON answer of op_tsnet_mockup_proxy.
type MockupProxy struct {
	Addr  string `json:"addr,omitempty"`
	User  string `json:"user,omitempty"`
	Pass  string `json:"pass,omitempty"`
	Error string `json:"error,omitempty"`
}

var (
	disableLogtailOnce sync.Once
	registryMu         sync.Mutex
	registry           = map[int64]*instance{}
	nextHandle         int64
)

func startInstance(hostname, stateDir, authKey, controlURL string) (int64, error) {
	if err := ValidateHostname(hostname); err != nil {
		return 0, err
	}
	if strings.TrimSpace(stateDir) == "" {
		return 0, errors.New("state_dir is required")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return 0, fmt.Errorf("create state dir: %w", err)
	}
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return 0, fmt.Errorf("chmod state dir: %w", err)
	}

	disableLogtailOnce.Do(func() {
		logtail.Disable()
	})

	srv := &tsnet.Server{
		Hostname:   hostname,
		Dir:        stateDir,
		AuthKey:    authKey,
		ControlURL: controlURL,
		Ephemeral:  false,
		Logf:       func(string, ...any) {},
		UserLogf:   func(string, ...any) {},
	}

	proxy, err := NewConnectProxy(srv.Dial)
	if err != nil {
		_ = srv.Close()
		return 0, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	inst := &instance{
		srv:    srv,
		proxy:  proxy,
		cancel: cancel,
		status: Status{
			State:     "starting",
			ProxyAddr: proxy.Addr(),
			ProxyUser: proxy.Username(),
			ProxyPass: proxy.Password(),
		},
	}

	registryMu.Lock()
	nextHandle++
	handle := nextHandle
	registry[handle] = inst
	registryMu.Unlock()

	go inst.run(ctx)
	return handle, nil
}

func (inst *instance) run(ctx context.Context) {
	lc, err := inst.srv.LocalClient()
	if err != nil {
		inst.setError(fmt.Errorf("start local client: %w", err))
		return
	}

	watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		if ctx.Err() == nil {
			inst.setError(fmt.Errorf("watch tailnet state: %w", err))
		}
		return
	}
	defer watcher.Close()

	// Kick off Up in parallel so the server joins and reaches Running.
	upDone := make(chan error, 1)
	go func() {
		st, upErr := inst.srv.Up(ctx)
		if upErr == nil && st != nil {
			inst.applyIPNStatus(st, "running")
		}
		upDone <- upErr
	}()

	for {
		n, err := watcher.Next()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case upErr := <-upDone:
				if upErr != nil {
					inst.setError(upErr)
					return
				}
			default:
			}
			inst.setError(fmt.Errorf("tailnet watcher: %w", err))
			return
		}
		if !inst.applyNotify(n) {
			continue
		}
		stCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		st, stErr := lc.Status(stCtx)
		cancel()
		if stErr == nil && st != nil {
			inst.applyIPNStatus(st, "running")
		} else {
			inst.setState("running", "")
		}
	}
}

// applyNotify folds one IPN bus message into the status and reports whether
// the node just reached Running. With no auth key, tsnet starts an interactive
// login and the bus carries the login URL as BrowseToURL; the status keeps it
// as auth_url in state needs_login until the node is Running.
func (inst *instance) applyNotify(n ipn.Notify) (running bool) {
	if n.ErrMessage != nil && *n.ErrMessage != "" {
		inst.setError(errors.New(*n.ErrMessage))
		return false
	}
	if n.BrowseToURL != nil && *n.BrowseToURL != "" {
		inst.setAuthURL(*n.BrowseToURL)
	}
	if n.State == nil {
		return false
	}
	switch *n.State {
	case ipn.Running:
		return true
	case ipn.NeedsLogin:
		inst.setState("needs_login", "")
	case ipn.Starting:
		inst.setState("starting", "")
	case ipn.Stopped:
		inst.setState("stopped", "")
	}
	return false
}

func (inst *instance) applyIPNStatus(st *ipnstate.Status, state string) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.status.State = state
	inst.status.Error = ""
	inst.status.AuthURL = ""
	if st.Self != nil {
		inst.status.SelfDNS = strings.TrimSuffix(st.Self.DNSName, ".")
		inst.status.NodeID = string(st.Self.ID)
		for _, ip := range st.Self.TailscaleIPs {
			if inst.status.SelfIP == "" || ip.Is4() {
				inst.status.SelfIP = ip.String()
				if ip.Is4() {
					break
				}
			}
		}
	}
	if st.CurrentTailnet != nil {
		inst.status.Tailnet = st.CurrentTailnet.Name
	}
	inst.status.DiscoveredChiefURL = discoverChiefURL(st)
}

func (inst *instance) setState(state, errMsg string) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.status.State = state
	inst.status.Error = errMsg
}

func (inst *instance) setAuthURL(url string) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.status.AuthURL = url
	inst.status.Error = ""
	if inst.status.State != "running" {
		inst.status.State = "needs_login"
	}
}

func (inst *instance) setError(err error) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.status.State = "error"
	inst.status.Error = err.Error()
}

func (inst *instance) snapshot() Status {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	return inst.status
}

func getStatus(handle int64) Status {
	registryMu.Lock()
	inst := registry[handle]
	registryMu.Unlock()
	if inst == nil {
		return Status{State: "stopped", Error: "unknown handle"}
	}
	return inst.snapshot()
}

func stopInstance(handle int64) error {
	registryMu.Lock()
	inst := registry[handle]
	delete(registry, handle)
	registryMu.Unlock()
	if inst == nil {
		return nil
	}
	inst.cancel()
	inst.setState("stopped", "")
	proxyErr := inst.proxy.Close()
	mockupErr := inst.closeMockup()
	srvErr := inst.srv.Close()
	return errors.Join(proxyErr, mockupErr, srvErr)
}

// rebindInstance replaces the node's UDP sockets and re-STUNs, for sockets the OS reclaimed while the app was suspended.
func rebindInstance(handle int64) error {
	registryMu.Lock()
	inst := registry[handle]
	registryMu.Unlock()
	if inst == nil {
		return errors.New("unknown handle")
	}
	lc, err := inst.srv.LocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return lc.DebugAction(ctx, "rebind")
}

func logoutInstance(handle int64) error {
	registryMu.Lock()
	inst := registry[handle]
	delete(registry, handle)
	registryMu.Unlock()
	if inst == nil {
		return nil
	}
	var logoutErr error
	if lc, err := inst.srv.LocalClient(); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		logoutErr = lc.Logout(ctx)
		cancel()
	}
	inst.cancel()
	inst.setState("stopped", "")
	proxyErr := inst.proxy.Close()
	mockupErr := inst.closeMockup()
	srvErr := inst.srv.Close()
	return errors.Join(logoutErr, proxyErr, mockupErr, srvErr)
}

const (
	chiefTag      = "tag:op-chief"
	chiefHostname = "op-chief"
	chiefPort     = "8443"
)

// discoverChiefURL picks the chief among the tailnet peers and returns its
// page URL. Peers tagged tag:op-chief win over peers only named op-chief;
// within a rank an online peer wins, then the lowest MagicDNS name.
func discoverChiefURL(st *ipnstate.Status) string {
	type candidate struct {
		dns    string
		tagged bool
		online bool
	}
	var best *candidate
	better := func(a, b candidate) bool {
		if a.tagged != b.tagged {
			return a.tagged
		}
		if a.online != b.online {
			return a.online
		}
		return a.dns < b.dns
	}
	for _, p := range st.Peer {
		if p == nil {
			continue
		}
		dns := strings.TrimSuffix(p.DNSName, ".")
		if dns == "" {
			continue
		}
		tagged := p.Tags != nil && views.SliceContains(*p.Tags, chiefTag)
		firstLabel, _, _ := strings.Cut(dns, ".")
		named := strings.EqualFold(p.HostName, chiefHostname) || strings.EqualFold(firstLabel, chiefHostname)
		if !tagged && !named {
			continue
		}
		c := candidate{dns: dns, tagged: tagged, online: p.Online}
		if best == nil || better(c, *best) {
			best = &c
		}
	}
	if best == nil {
		return ""
	}
	return "https://" + best.dns + ":" + chiefPort + "/"
}

// mockupProxy returns the instance's mockup proxy for target (the chief's host:port), starting it on first use and
// replacing one that tunnels elsewhere.
func mockupProxy(handle int64, target string) (MockupProxy, error) {
	registryMu.Lock()
	inst := registry[handle]
	registryMu.Unlock()
	if inst == nil {
		return MockupProxy{}, errors.New("unknown handle")
	}
	return inst.mockupProxy(target)
}

func (inst *instance) mockupProxy(target string) (MockupProxy, error) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.mockup != nil {
		host, port, err := net.SplitHostPort(target)
		if err == nil && inst.mockup.Target() == net.JoinHostPort(strings.ToLower(host), port) {
			return MockupProxy{Addr: inst.mockup.Addr(), User: inst.mockup.Username(), Pass: inst.mockup.Password()}, nil
		}
	}
	p, err := NewTargetConnectProxy(inst.srv.Dial, target)
	if err != nil {
		return MockupProxy{}, err
	}
	if inst.mockup != nil {
		_ = inst.mockup.Close()
	}
	inst.mockup = p
	return MockupProxy{Addr: p.Addr(), User: p.Username(), Pass: p.Password()}, nil
}

func (inst *instance) closeMockup() error {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.mockup == nil {
		return nil
	}
	err := inst.mockup.Close()
	inst.mockup = nil
	return err
}
