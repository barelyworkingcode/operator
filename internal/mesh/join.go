package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// JoinParams with a Key joins without a login link: Tags (the tag the key was minted for, unchecked) and Ephemeral go with it, and
// OwnerLogin is the owner the page sign-in matches, since a tagged device has none of its own.
// The key lives in this request and the join attempt only. It is never written, logged or echoed.
type JoinParams struct {
	Name       string   `json:"name"`
	ControlURL string   `json:"control_url"`
	Key        string   `json:"key,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Ephemeral  bool     `json:"ephemeral,omitempty"`
	OwnerLogin string   `json:"owner_login,omitempty"`
	// LoopDir joins the loop network whose registry folder it names, with no key and no control URL.
	LoopDir string `json:"loop_dir,omitempty"`
}

type JoinEvent struct {
	AuthURL string `json:"auth_url"`
}

type JoinResult struct {
	Name       string   `json:"name"`
	Device     string   `json:"device"`
	Login      string   `json:"login"`
	Tags       []string `json:"tags"`
	ControlURL string   `json:"control_url"`
	Joined     bool     `json:"joined"`
	DeviceID   string   `json:"device_id,omitempty"`
}

func badParams(hint, format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf(format, a...), Hint: hint}
}

// join answers once the tailnet runs. Joined is false when mesh.json existed when the request came.
func (s *Service) join(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p JoinParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, badParams("run: op help node join", "decode the join params: %v", err)
		}
	}
	if err := validKeyJoin(p); err != nil {
		return nil, err
	}
	att, hadConfig, err := s.joinAttempt(p)
	if err != nil {
		return nil, err
	}
	defer s.releaseWaiter(att)
	sent := ""
	for {
		s.mu.Lock()
		url, changed := att.authURL, att.changed
		s.mu.Unlock()
		finished := false
		select {
		case <-att.done:
			finished = true
		default:
		}
		if url != "" && url != sent && !finished {
			if err := st.Event(JoinEvent{AuthURL: url}); err != nil {
				return nil, err
			}
			sent = url
		}
		select {
		case <-att.done:
			if att.err != nil {
				msg := redact(att.err.Error(), p.Key)
				s.log("error", "mesh.join", req.Trace, errors.New(msg))
				perr := &protocol.Error{Code: protocol.CodeFailed, Message: "join the tailnet: " + msg}
				if errors.Is(att.err, peernet.ErrExists) {
					perr.Code, perr.Hint = protocol.CodeExists, "pick another name: op node join --name <name>"
				}
				if att.upFailed {
					perr.Hint = "check that the control server answers, then run op node join again"
				}
				return nil, perr
			}
			s.mu.Lock()
			cfg := s.cfg
			s.mu.Unlock()
			res := joinResult(cfg, att.identity, !hadConfig)
			s.log("info", "mesh.join", req.Trace, nil)
			s.onJoined()
			return res, nil
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// releaseWaiter ends a first join that nobody waits for any more, so a cancelled join leaves no
// half-made tailnet state. A node that had joined before keeps its attempt.
func (s *Service) releaseWaiter(att *attempt) {
	s.mu.Lock()
	att.waiters--
	abandon := att.waiters == 0 && att.fresh
	s.mu.Unlock()
	if abandon {
		att.cancel(nil)
	}
}

func redact(msg, key string) string {
	if key == "" {
		return msg
	}
	return strings.ReplaceAll(msg, key, "[key]")
}

func validKeyJoin(p JoinParams) error {
	if p.LoopDir != "" {
		if p.Key != "" || p.ControlURL != "" || p.Ephemeral || p.OwnerLogin != "" {
			return badParams("see docs/PROTOCOL.md", "a loop join takes no key, control URL, ephemeral or owner_login")
		}
		if !filepath.IsAbs(p.LoopDir) {
			return badParams("pass an absolute folder", "the loop folder %q is not an absolute path", p.LoopDir)
		}
		return nil
	}
	if p.Key == "" {
		if len(p.Tags) > 0 || p.Ephemeral || p.OwnerLogin != "" {
			return badParams("see docs/PROTOCOL.md", "tags, ephemeral and owner_login go with a key")
		}
		return nil
	}
	// A key made by hand carries no tags: the control server decides its tags.
	return nil
}

var errJoinReplaced = errors.New("a key join replaced this join")

// joinAttempt validates the request against mesh.json, then returns the attempt to wait on:
// the one in flight, or a new one when none runs or the last one failed.
func (s *Service) joinAttempt(p JoinParams) (att *attempt, hadConfig bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
retry:
	cfg := s.cfg
	if s.hasCfg {
		if (p.Name != "" && p.Name != cfg.Name) || (p.ControlURL != "" && p.ControlURL != cfg.ControlURL) {
			return nil, false, badParams("keep the name and control URL, or run: op node leave",
				"this node joined as %s", cfg.Name)
		}
	} else {
		cfg, err = s.requestedConfig(p)
		if err != nil {
			return nil, false, err
		}
	}
	if cur := s.att; cur != nil {
		select {
		case <-cur.done:
			if cur.err == nil {
				cur.waiters++
				return cur, true, nil
			}
		default:
			if s.tailnet == nil && !cur.keyed && p.Key != "" {
				cur.cancel(errJoinReplaced)
				s.mu.Unlock()
				<-cur.done
				s.mu.Lock()
				goto retry
			}
			if !s.hasCfg && (cur.cfg.Name != cfg.Name || cur.cfg.ControlURL != cfg.ControlURL || cur.cfg.OwnerLogin != cfg.OwnerLogin) {
				return nil, false, badParams("wait for it, or run op node join with the same name",
					"a join as %s is in progress", cur.cfg.Name)
			}
			cur.waiters++
			return cur, s.hasCfg && !cur.fresh, nil
		}
	}
	if s.hasCfg && s.tailnet == nil && p.Key != "" {
		if rerr := removeState(s.stateDir); rerr != nil {
			return nil, false, &protocol.Error{Code: protocol.CodeFailed, Message: "clear stale tailnet state: " + rerr.Error()}
		}
		if p.Name == "" {
			p.Name = cfg.Name
		}
		if p.ControlURL == "" {
			p.ControlURL = cfg.ControlURL
		}
		s.cfg, s.hasCfg = Config{}, false
		cfg, err = s.requestedConfig(p)
		if err != nil {
			return nil, false, err
		}
	}
	att = s.startLocked(cfg, !s.hasCfg, keyJoin{key: p.Key, tags: p.Tags, ephemeral: p.Ephemeral})
	if att == nil {
		return nil, false, &protocol.Error{Code: protocol.CodeFailed, Message: "the node is stopping", Hint: "run: op node up"}
	}
	att.waiters++
	return att, s.hasCfg, nil
}

func (s *Service) requestedConfig(p JoinParams) (Config, error) {
	name := p.Name
	if name == "" {
		host, err := os.Hostname()
		if err != nil {
			return Config{}, badParams("pass --name <name>", "cannot read the host name: %v", err)
		}
		name = DefaultName(host)
	}
	if err := ValidName(name); err != nil {
		return Config{}, badParams("pass --name <name>, using a-z, 0-9 and -", "%v", err)
	}
	if err := ValidControlURL(p.ControlURL); err != nil {
		return Config{}, badParams("pass --control-url <url>, such as https://headscale.example.com", "%v", err)
	}
	cfg := Config{Name: name, ControlURL: p.ControlURL, OwnerLogin: p.OwnerLogin}
	if p.LoopDir != "" {
		cfg.Net, cfg.LoopDir = "loop", p.LoopDir
	}
	return cfg, nil
}

func joinResult(cfg Config, id peernet.Identity, joined bool) JoinResult {
	tags := id.Tags
	if tags == nil {
		tags = []string{}
	}
	return JoinResult{
		Name: cfg.Name, Device: id.Device, Login: id.Login, Tags: tags,
		ControlURL: cfg.ControlURL, Joined: joined, DeviceID: id.ID,
	}
}

// LeaveResult is the answer of mesh.leave. Left is false when the node had not joined.
// DeviceID is Tailscale's id of the device, empty when the node never read it.
type LeaveResult struct {
	Left     bool   `json:"left"`
	Device   string `json:"device"`
	DeviceID string `json:"device_id,omitempty"`
}

// leave stops the tailnet client and removes the node's tailnet state and mesh.json, so the next
// mesh.join starts clean. The device record at the control server stays: the caller that holds the
// OAuth secret deletes it.
func (s *Service) leave(ctx context.Context, req serve.Request) (any, error) {
	var afterReply func()
	deferredClose := false
	if req.Caller.Carrier == protocol.CarrierTailnet {
		if release, ok := ctx.Value(leaveReplyKey{}).(func(string, func())); ok {
			deferredClose = true
			done := make(chan struct{})
			release(req.ID, func() {
				<-done
				if afterReply != nil {
					afterReply()
				}
			})
			defer close(done)
		}
	}
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	tn, att, cfg, had := s.tailnet, s.att, s.cfg, s.hasCfg
	s.tailnet, s.att, s.ephemeral = nil, nil, false
	s.cfg, s.hasCfg = Config{}, false
	s.mu.Unlock()
	// The service stays stopped (a join says "the node is stopping") until the state is gone.
	defer func() {
		s.mu.Lock()
		s.ctx, s.cancel = context.WithCancel(context.Background())
		s.mu.Unlock()
	}()
	res := LeaveResult{Left: had}
	if had {
		res.Device = DevicePrefix + cfg.Name
	}
	if att != nil && att.err == nil && att.identity.ID != "" {
		res.Device, res.DeviceID = att.identity.Device, att.identity.ID
	}
	closeTailnet := func() {
		if tn != nil {
			if err := tn.Close(); err != nil {
				s.log("error", "mesh.leave", req.Trace, err)
			}
			if f, ok := tn.(peernet.Forgetter); ok {
				if err := f.Forget(); err != nil {
					s.log("error", "mesh.leave", req.Trace, err)
				}
			}
		}
	}
	if deferredClose {
		afterReply = func() {
			closeTailnet()
			// The reply is already written, so cleanup failures can only be logged.
			if err := removeState(s.stateDir); err != nil {
				s.log("error", "mesh.leave", req.Trace, err)
			}
		}
	} else {
		closeTailnet()
		if err := removeState(s.stateDir); err != nil {
			s.log("error", "mesh.leave", req.Trace, err)
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "leave the tailnet: " + err.Error(),
				Hint: "close what holds " + TailnetDir(s.stateDir) + ", then run: op node leave"}
		}
	}
	s.log("info", "mesh.leave", req.Trace, nil)
	return res, nil
}

func removeState(stateDir string) error {
	if err := os.RemoveAll(TailnetDir(stateDir)); err != nil {
		return fmt.Errorf("remove %s: %w", TailnetDir(stateDir), err)
	}
	if err := os.Remove(configPath(stateDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", configPath(stateDir), err)
	}
	return nil
}
