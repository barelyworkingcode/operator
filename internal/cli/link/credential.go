package link

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/testllm"

	"os"
	"sync"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/term"
)

// AmbientProof is what op presents on a hello it does not fill itself. Only a connection to this
// machine's node carries the credential: a peer, a direct host and a container never see it.
func AmbientProof(deps base.Deps) func(kind string) string {
	return func(kind string) string {
		if kind != hosts.KindLocal {
			return ""
		}
		if cred := credentialEnv(deps); cred != "" {
			return cred
		}
		return heldLogin()
	}
}

// The login this op process took a tap for. It lives in memory only: op keeps no login on disk.
var held struct {
	mu  sync.Mutex
	tok string
}

// HoldLogin keeps a login token for the rest of this op process, so a verb retried after the login presents it.
func HoldLogin(token string) {
	held.mu.Lock()
	held.tok = token
	held.mu.Unlock()
}

func heldLogin() string {
	held.mu.Lock()
	defer held.mu.Unlock()
	return held.tok
}

func DepsEnv(deps base.Deps, name string) (string, bool) {
	return deps.LookupEnv(name)
}

// credentialEnv is the OP_CREDENTIAL this op holds, or "".
func credentialEnv(deps base.Deps) string {
	if cred, ok := DepsEnv(deps, owner.CredentialEnv); ok {
		return cred
	}
	return ""
}

func StderrIsTerminal() bool { return term.IsTerminal(os.Stderr) }

// RefuseTestLLM refuses a verb that acts on the live node while OP_TEST_LLM is set in its environment.
// No flag overrides it: a lab switch never reaches the owner's node.
func RefuseTestLLM(deps base.Deps, live bool) error {
	v, _ := DepsEnv(deps, testllm.Env)
	if err := testllm.Guard(v, live, deps.StateDir); err != nil {
		return base.Usage("unset "+testllm.Env, "%v", err)
	}
	return nil
}

// AmbientToken is the session token op presents on a hello it does not fill itself: this process's OP_TOKEN,
// to this machine's node only. A peer, a direct host and a container never see it.
func AmbientToken(deps base.Deps) func(kind string) string {
	return func(kind string) string {
		if kind != hosts.KindLocal {
			return ""
		}
		tok, _ := DepsEnv(deps, session.TokenEnv)
		return tok
	}
}
