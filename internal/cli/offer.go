package cli

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"errors"
	"fmt"
	"io"
	"strings"

	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/session"
)

// offerLogin turns exit 14 at a terminal into a question. On yes it runs op owner login in this process and
// the verb once more, never a third time. Every prompt goes to stderr, so a verb's stdout stays its own.
func offerLogin(deps base.Deps, verbs []base.Verb, args []string, asJSON bool, trace string, stderr io.Writer, res *base.Result, err error) error {
	var e *base.Error
	if !errors.As(err, &e) || e.Code != base.CodeLoginNeeded || e.SkipLoginOffer || len(args) == 0 || (args[0] == "owner" && len(args) > 1 && args[1] == "login") {
		return err
	}
	sess, inSession := link.DepsEnv(deps, session.SessionEnv)
	inSession = inSession && sess != ""
	if _, held := link.DepsEnv(deps, owner.CredentialEnv); held && !inSession {
		e.Hint = "unset OP_CREDENTIAL, or refresh it with: op owner login --print-token"
		return err
	}
	if inSession || !link.IsTerminal(deps.Stdin) || !link.StderrIsTerminal() {
		return err
	}
	fmt.Fprint(stderr, "Log in now? [Y/n] ")
	if !answeredYes(deps.Stdin) {
		return err
	}
	loginDeps := deps
	loginDeps.Stdout = stderr
	lres, lerr := dispatch(Verbs(loginDeps), []string{"owner", "login"}, false, trace)
	if lerr != nil {
		return lerr
	}
	io.WriteString(stderr, lres.Text)
	retry, rerr := dispatch(verbs, args, asJSON, trace)
	*res = retry
	return rerr
}

// answeredYes reads one byte at a time, so it takes nothing the login or the verb reads after it.
// End of input with no answer is a no; an empty line is a yes.
func answeredYes(in io.Reader) bool {
	var line []byte
	one := make([]byte, 1)
	for len(line) < 64 {
		n, err := in.Read(one)
		if n == 0 || err != nil {
			if len(line) == 0 {
				return false
			}
			break
		}
		if one[0] == '\n' {
			break
		}
		line = append(line, one[0])
	}
	switch strings.ToLower(strings.TrimSpace(string(line))) {
	case "", "y", "yes":
		return true
	}
	return false
}
