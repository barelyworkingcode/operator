// Package credstore keeps op's own login token: in a mode-0600 file under the op home, or in the
// program OP_CREDSTORE_CMD names.
package credstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/secret"
)

const (
	// Service is the login store service name for op's login.
	Service = "op-login"
	// SwitchEnv picks the store: unset is the file store, "none" is a missing store, any other value a program.
	SwitchEnv = "OP_CREDSTORE_CMD"
)

// ErrMissing means there is no usable store or no entry in it.
var ErrMissing = errors.New("no login store entry")

// Get returns the token kept for account.
func Get(stateDir, account string) (string, error) {
	out, err := dispatch(stateDir, "get", account, "")
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(out)
	if tok == "" {
		return "", ErrMissing
	}
	return tok, nil
}

// Put keeps value for account. A program gets the value on stdin, never in argv.
func Put(stateDir, account, value string) error {
	_, err := dispatch(stateDir, "put", account, value)
	return err
}

func dispatch(stateDir, op, account, value string) (string, error) {
	switch cmd := os.Getenv(SwitchEnv); cmd {
	case "none":
		return "", fmt.Errorf("%w: OP_CREDSTORE_CMD=none", ErrMissing)
	case "":
		return fileStore(stateDir, op, account, value)
	default:
		return runTool(cmd, []string{op, Service, account}, value)
	}
}

// fileStore keeps the token apart from the owner's secrets.json: a folder of its own under the op home.
// The store's own message and hint (chmod 600) reach the person through ErrMissing.
func fileStore(stateDir, op, account, value string) (string, error) {
	if stateDir == "" {
		return "", fmt.Errorf("%w: no state folder", ErrMissing)
	}
	st := secret.NewFileStore(filepath.Join(stateDir, "login"))
	var err error
	switch op {
	case "get":
		var v string
		if v, err = st.Get(account); err == nil {
			return v, nil
		}
	case "put":
		err = st.Put(account, value)
	}
	if err == nil {
		return "", nil
	}
	var se *secret.Error
	if errors.As(err, &se) && se.Hint != "" {
		return "", fmt.Errorf("%w: %s (%s)", ErrMissing, se.Message, se.Hint)
	}
	return "", fmt.Errorf("%w: %v", ErrMissing, err)
}

// toolTimeout bounds one store call: a locked keychain waiting on a prompt counts as a missing store.
const toolTimeout = 5 * time.Second

// runTool runs one store program with value on stdin and returns its stdout. Stderr names a failure.
func runTool(cmd string, args []string, stdin string) (string, error) {
	path, err := exec.LookPath(cmd)
	if err != nil {
		return "", fmt.Errorf("%w: %s not found", ErrMissing, cmd)
	}
	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, path, args...)
	c.WaitDelay = time.Second
	c.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if ctx.Err() != nil {
			msg = "timed out"
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%w: %s: %s", ErrMissing, cmd, msg)
	}
	return out.String(), nil
}
