package auth

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/page"
	"barelyworkingcode/operator/internal/cli/vault"

	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/term"
)

func loginSub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "login",
		Summary: "log in with a passkey, or enrol one",
		Usage:   "op owner login [--enroll | --recover [--code-stdin]] [--no-browser] [--print-token] [--json]",
		Flags: []base.Flag{
			{Name: "--enroll", Summary: "enrol a passkey: print a code and a login URL, then wait for the ceremony"},
			{Name: "--recover", Summary: "enrol a new passkey with the recovery code and log in; a terminal prompts for the code with no echo"},
			{Name: "--code-stdin", Summary: "with --recover: read the recovery code from stdin"},
			{Name: "--no-browser", Summary: "open nothing; print the same lines (also the case with no terminal)"},
			{Name: "--print-token", Summary: "print the login token alone, for OP_CREDENTIAL"},
		},
		Handler: loginHandler(deps),
	}
}

func loginHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()
		_, enroll := c.Flags["--enroll"]
		_, recover := c.Flags["--recover"]
		_, printToken := c.Flags["--print-token"]
		kind := "login"
		params := map[string]string{}
		switch {
		case enroll && recover:
			return base.Result{}, base.Usage("use one of --enroll and --recover", "--enroll and --recover cannot go together")
		case enroll:
			kind = "enroll"
		case recover:
			kind = "recover"
			// The node refuses a worker at login.begin, after the code; refuse here so no code is asked for.
			if who := conn.Hello.Caller; who.Role == protocol.RoleWorker {
				msg, hint := authz.Refusal(who.Session, "worker", "owner login --recover")
				return base.Result{}, link.NodeCallError(hosts.Local, &protocol.Error{Code: protocol.CodeForbidden, Message: msg, Hint: hint})
			}
			code, err := readRecoveryCode(deps, c)
			if err != nil {
				return base.Result{}, err
			}
			params["recovery_code"] = code
		}
		params["kind"] = kind
		var info owner.FlowInfo
		if enroll {
			if err := link.AskedCall(conn, "login.begin", params, &info); err != nil {
				return base.Result{}, err
			}
		} else if err := conn.Call(context.Background(), "login.begin", params, &info); err != nil {
			return base.Result{}, link.NodeCallError(hosts.Local, err)
		}
		st, err := waitPasskeyCeremony(deps, c, conn, info, printToken)
		if err != nil {
			return base.Result{}, err
		}
		data := struct {
			owner.FlowInfo
			State         string `json:"state"`
			HardExpiresAt string `json:"hard_expires_at,omitempty"`
			RecoveryCode  string `json:"recovery_code,omitempty"`
		}{info, st.State, st.HardExpiresAt, st.RecoveryCode}
		recoveryNote := recoveryText(st.RecoveryCode)
		switch {
		case enroll && st.State == owner.FlowEnrolled:
			if printToken {
				fmt.Fprint(os.Stderr, recoveryNote)
				recoveryNote = ""
			}
			return base.Result{Text: "passkey enrolled\n" + recoveryNote, Data: data}, nil
		case !enroll && st.State == owner.FlowLoggedIn && st.Token == "":
			// A shell's login: the node holds it for this session and hands out no token.
			data.ExpiresAt = st.ExpiresAt
			return base.Result{Text: fmt.Sprintf("Logged in in this shell until %s.\n", st.ExpiresAt), Data: data}, nil
		case !enroll && st.State == owner.FlowLoggedIn:
			if printToken {
				fmt.Fprint(os.Stderr, recoveryNote) // stdout carries the token alone
				return base.Result{Text: st.Token + "\n", Data: data}, nil
			}
			link.HoldLogin(st.Token) // for a verb this process runs next; op keeps no login on disk
			data.ExpiresAt = st.ExpiresAt
			return base.Result{Text: fmt.Sprintf("Logged in until %s.\n", st.ExpiresAt) + recoveryNote, Data: data}, nil
		case st.State == owner.FlowExpired:
			return base.Result{}, &base.Error{Message: "the code expired before the passkey was used", Hint: "run: op owner login", Code: base.CodeTimedOut}
		case recover:
			return base.Result{}, base.Failed("run: op owner login --recover", "the recovery did not finish: %s", st.Error)
		case enroll:
			return base.Result{}, base.Failed("run: op owner login --enroll", "the passkey was not enrolled: %s", st.Error)
		}
		return base.Result{}, base.Failed("run: op owner login", "the login did not finish: %s", st.Error)
	}
}

// waitPasskeyCeremony prints the code and URL, opens the browser unless --no-browser,
// and waits on login.wait for the passkey ceremony to finish.
func waitPasskeyCeremony(deps base.Deps, c base.Call, conn *client.Conn, info owner.FlowInfo, stderrOnly bool) (owner.FlowStatus, error) {
	lines := fmt.Sprintf("code: %s\nurl: %s\n", info.Code, info.URL)
	if stderrOnly {
		fmt.Fprint(os.Stderr, lines)
	} else if !c.JSON {
		if _, err := io.WriteString(deps.Stdout, lines); err != nil {
			return owner.FlowStatus{}, base.Failed("check where stdout goes", "write to stdout: %v", err)
		}
	}
	if _, no := c.Flags["--no-browser"]; !no && (link.IsTerminal(deps.Stdin) || link.StderrIsTerminal()) {
		openEnrolPage(info.URL)
	}
	var st owner.FlowStatus
	if err := conn.Stream(context.Background(), "login.wait", map[string]string{"flow": info.Flow}, func(json.RawMessage) error { return nil }, &st); err != nil {
		return owner.FlowStatus{}, link.NodeCallError(hosts.Local, err)
	}
	return st, nil
}

// recoveryText is the one place a recovery code is printed.
func recoveryText(code string) string {
	if code == "" {
		return ""
	}
	return "recovery code: " + code + "\nWrite it down now. It is shown once and works once.\n"
}

// readRecoveryCode takes the code from stdin with --code-stdin, else from a no-echo prompt. It never echoes it.
func readRecoveryCode(deps base.Deps, c base.Call) (string, error) {
	_, fromStdin := c.Flags["--code-stdin"]
	f, isFile := deps.Stdin.(*os.File)
	var raw string
	switch {
	case !fromStdin && isFile && term.IsTerminal(f):
		text, err := vault.ReadHidden(f, "recovery code: ")
		if err != nil {
			return "", err
		}
		raw = text
	case deps.Stdin == nil || !fromStdin:
		return "", base.Usage("pipe the code on stdin with --code-stdin, or run op owner login --recover at a terminal", "no terminal to prompt for the recovery code")
	default:
		b, err := io.ReadAll(io.LimitReader(deps.Stdin, 4096))
		if err != nil {
			return "", base.Failed("pipe the code on stdin", "cannot read stdin: %v", err)
		}
		raw = string(b)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", base.Usage("pipe the code on stdin with --code-stdin", "the recovery code is empty")
	}
	return raw, nil
}

// openEnrolPage is best effort: the URL is already printed, so a missing opener or a failed open costs nothing.
func openEnrolPage(url string) {
	opener, args := page.BrowserOpener()
	if path, err := exec.LookPath(opener); err == nil {
		_ = page.OpenThroughRedirect(path, args, url)
	}
}

// LoginService registers the login methods on the node.
type LoginService struct {
	Owner    *owner.Store
	Sessions authz.SessionView
}

func (s LoginService) Register(srv *serve.Server) {
	srv.Handle("login.begin", func(_ context.Context, req serve.Request) (any, error) {
		var p struct {
			Kind         string `json:"kind"`
			RecoveryCode string `json:"recovery_code"`
			Repo         string `json:"repo"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Kind == "peer" {
			if !peerLoginCaller(req.Caller) {
				return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "a peer login is raised only by a host node's own terminal caller"}
			}
			return s.Owner.BeginPeerLogin(req.Caller.Device)
		}
		if p.Kind == "release_grant" && req.Caller.Session != "" {
			// A session reaches here only after the owner's passkey signed the grant on the page.
			g := s.Owner.ReleaseGrantStatus()
			if g == nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "no release grant is active", Hint: "run: op owner approve --release-grant"}
			}
			return map[string]any{"release_grant": g}, nil
		}
		if guid, ok := s.shellOf(req.Caller); ok && p.Kind == "login" {
			return s.Owner.BeginShellLogin(guid)
		}
		return s.Owner.BeginFlow(p.Kind, p.RecoveryCode, p.Repo, (req.Caller.Role == protocol.RoleWorker || req.Caller.Session != "") && p.Kind == "login")
	})
	srv.Handle("passkey.recovery", func(_ context.Context, req serve.Request) (any, error) {
		if req.Caller.Remote() {
			return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "a recovery code is made only at the node's own console",
				Hint: "run op owner recovery --new on that node, after op owner login"}
		}
		code, err := s.Owner.NewRecovery()
		if err != nil {
			return nil, err
		}
		return map[string]string{"recovery_code": code}, nil
	})
	srv.HandleStream("login.wait", func(ctx context.Context, req serve.Request, _ *serve.Stream) (any, error) {
		if peerLoginCaller(req.Caller) {
			return s.Owner.WaitPeerFlow(ctx, flowParam(req), req.Caller.Device)
		}
		return s.Owner.WaitFlow(ctx, flowParam(req))
	})
	srv.Handle("login.status", func(_ context.Context, req serve.Request) (any, error) {
		if flowParam(req) == "" { // no flow: the caller's own login
			st := owner.LoginStatus{}
			if req.Caller.Proof == authz.ProofLogin {
				st = s.Owner.LoginOf(req.Caller.GUID)
			}
			st.Hint = s.Owner.SetupHint()
			return st, nil
		}
		return s.Owner.FlowStatus(flowParam(req))
	})
}

// peerLoginCaller is true for a host node's own caller with no session: the only caller a peer login is minted for.
func peerLoginCaller(c protocol.Caller) bool { return c.HostNode() && c.Session == "" }

// shellOf gives the guid of the local terminal-adapter session the caller is, if it is one.
func (s LoginService) shellOf(c protocol.Caller) (string, bool) {
	if c.Remote() || c.Session == "" || s.Sessions == nil {
		return "", false
	}
	guid, _, terminal, held := s.Sessions.GUIDOf(c.Session)
	return guid, held && terminal && guid != "" && guid == c.GUID
}

func (LoginService) Close(context.Context) error { return nil }

func flowParam(req serve.Request) string {
	var p struct {
		Flow string `json:"flow"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Flow == "" {
		return ""
	}
	return p.Flow
}
