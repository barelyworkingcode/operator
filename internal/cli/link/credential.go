package link

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/testllm"

	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/credstore"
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
		return storedLogin(deps)
	}
}

// AmbientEnvOnly is AmbientProof without the store read: a command that must keep the store untouched.
func AmbientEnvOnly(deps base.Deps) func(kind string) string {
	return func(kind string) string {
		if kind != hosts.KindLocal {
			return ""
		}
		return credentialEnv(deps)
	}
}

// storedLogin is the login in the login store, read only at a terminal with no session
// and no OP_CREDENTIAL: a detached job or a session never gets the owner's login (D7).
func storedLogin(deps base.Deps) string {
	if sess, ok := DepsEnv(deps, session.SessionEnv); ok && sess != "" {
		return ""
	}
	if !IsTerminal(deps.Stdin) && !StderrIsTerminal() {
		return ""
	}
	account, err := StoreAccount(deps)
	if err != nil {
		return ""
	}
	tok, err := credstore.Get(deps.StateDir, account)
	if err != nil {
		return ""
	}
	return tok
}

// StoreAccount is the node id on disk. It mints none: a machine with no node has no login to keep.
func StoreAccount(deps base.Deps) (string, error) {
	b, err := os.ReadFile(filepath.Join(deps.StateDir, "authz", "node.id"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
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
