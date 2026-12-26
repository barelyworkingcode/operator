// Command fixture runs inside the box. `fixture up` brings up the per-run network of nodes; `fixture login` enrols a software passkey on a node and
// stores a login credential for it. It never prints the token or the recovery code.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/fx/passkey"
)

func main() {
	var err error
	if len(os.Args) >= 2 && (os.Args[1] == "up" || os.Args[1] == "down" || os.Args[1] == "settle") {
		if err := fx.CheckRoot(); err != nil {
			fmt.Fprintln(os.Stderr, "fixture:", err)
			os.Exit(2)
		}
	}
	switch {
	case len(os.Args) >= 2 && os.Args[1] == "login":
		err = login(os.Args[2:])
	case len(os.Args) >= 2 && os.Args[1] == "key":
		err = key(len(os.Args) == 3 && os.Args[2] == "--chief")
	case len(os.Args) == 3 && os.Args[1] == "rmdev":
		err = rmdev(os.Args[2])
	case len(os.Args) >= 2 && os.Args[1] == "hold":
		err = hold(os.Args[2:])
	case len(os.Args) >= 2 && os.Args[1] == "settle":
		err = settle(os.Args[2:])
	case len(os.Args) >= 2 && os.Args[1] == "up":
		err = up(os.Args[2:])
	case len(os.Args) >= 2 && os.Args[1] == "down":
		err = down()
	default:
		fmt.Fprintln(os.Stderr, "usage: fixture up [--nodes 3] [--net loop] [--run id] | fixture down | fixture login --home <dir> --key <file> | fixture key [--chief] (tailscale: prints one join key, tag:op or tag:op-chief) | fixture rmdev <hostname> (tailscale: deletes that device) | fixture settle (kills left nodes, stale registry entries and left sessions) | fixture hold --home <dir> (credential on stdin)")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fixture:", err)
		os.Exit(1)
	}
}

func login(args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	home := fs.String("home", "", "node HOME")
	keyFile := fs.String("key", "", "passkey file")
	fs.Parse(args)
	if *home == "" || *keyFile == "" {
		return fmt.Errorf("--home and --key are required")
	}
	env := append(os.Environ(), "HOME="+*home, "OP_CREDENTIAL=", "OP_SESSION=")
	cred := filepath.Join(*home, ".optest", "credential")
	err := loginAt(env, *keyFile, cred)
	if err != nil && strings.Contains(err.Error(), "passkey is on the chief node") {
		// A node pinned to a chief holds no login: its console is the owner.
		fmt.Println("pinned to a chief: no login")
		return writeCredential(cred, nil)
	}
	return err
}

func loginAt(env []string, keyFile, cred string) error {
	st, key, err := passkey.LoadKey(keyFile)
	if err != nil {
		st, key, err = passkey.NewStoredKey()
		if err != nil {
			return err
		}
		url, wait, err := begin(env, false, "--enroll")
		if err != nil {
			return err
		}
		if err := passkey.Enroll(url, key, st.CredID); err != nil {
			wait()
			return err
		}
		if err := wait(); err != nil {
			return err
		}
		fmt.Println("enrolled")
		if err := passkey.SaveKey(keyFile, st); err != nil {
			return err
		}
	}

	url, wait, err := begin(env, true, "--print-token")
	if err != nil {
		return err
	}
	st.Counter++
	if err := passkey.Login(url, key, st.CredID, st.Counter); err != nil {
		wait()
		return err
	}
	tok, err := waitOut(wait)
	if err != nil {
		return err
	}
	if err := passkey.SaveKey(keyFile, st); err != nil {
		return err
	}
	if err := writeCredential(cred, bytes.TrimSpace(tok)); err != nil {
		return err
	}

	c := exec.Command("op", "owner", "status", "--json")
	c.Env = append(env, "OP_CREDENTIAL="+string(bytes.TrimSpace(tok)))
	out, err := c.Output()
	if err != nil {
		return fmt.Errorf("login status: %w", err)
	}
	var s struct {
		ExpiresAt string `json:"expires_at"`
	}
	json.Unmarshal(out, &s)
	fmt.Println("logged in until", s.ExpiresAt)
	return nil
}

var lastOut *bytes.Buffer

func waitOut(w func() error) ([]byte, error) {
	err := w()
	return lastOut.Bytes(), err
}

// begin starts `op owner login <flags>` in the background and returns the flow url from its `url: ...` line.
// That line is on stderr with --print-token and on stdout otherwise. The other stream carries the token or
// the recovery code: it is held in lastOut for the token and never printed.
func begin(env []string, token bool, flags ...string) (string, func() error, error) {
	c := exec.Command("op", append([]string{"owner", "login", "--no-browser"}, flags...)...)
	c.Env = env
	out := &bytes.Buffer{}
	lastOut = out
	var said strings.Builder // the scanned stream, so a refusal reaches the error
	var r io.ReadCloser
	var err error
	if token {
		c.Stdout = out
		r, err = c.StderrPipe()
	} else {
		c.Stderr = io.MultiWriter(os.Stderr, &said)
		r, err = c.StdoutPipe()
	}
	if err != nil {
		return "", nil, err
	}
	if err := c.Start(); err != nil {
		return "", nil, err
	}
	sc := bufio.NewScanner(r)
	urlc := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sent := false
		for sc.Scan() {
			l := sc.Text()
			if token {
				said.WriteString(l + "\n")
			}
			if !sent && strings.HasPrefix(l, "url: ") {
				urlc <- strings.TrimPrefix(l, "url: ")
				sent = true
			}
		}
		if !sent {
			close(urlc)
		}
	}()
	wait := func() error { <-done; return c.Wait() }
	select {
	case u, ok := <-urlc:
		if !ok {
			wait()
			return "", nil, fmt.Errorf("op owner login printed no url: %s", said.String())
		}
		return u, wait, nil
	case <-time.After(30 * time.Second):
		c.Process.Kill()
		return "", nil, fmt.Errorf("op owner login printed no url in 30s")
	}
}

func writeCredential(path string, tok []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, tok, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
