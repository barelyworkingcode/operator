package vault

import (
	"barelyworkingcode/operator/internal/cli/base"

	"errors"
	"io"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/term"
)

const maxSecretBytes = 64 << 10

// ReadHidden reads one line from the terminal f with echo off and gives a failure its hint.
func ReadHidden(f *os.File, prompt string) (string, error) {
	text, err := term.ReadHidden(f, prompt, maxSecretBytes)
	switch {
	case errors.Is(err, term.ErrInterrupted):
		return "", base.Failed("run the command again", "interrupted")
	case err != nil:
		return "", base.Failed("pipe the value on stdin", "%v", err)
	}
	return text, nil
}

// SecretFailure maps a store error to the exit code and hint a person acts on.
func SecretFailure(err error) *base.Error {
	var se *secret.Error
	var pathErr *secret.PathReadError
	var replaceErr *secret.PathReplaceError
	switch {
	case errors.As(err, &pathErr):
		return &base.Error{Message: pathErr.Error(), Hint: pathErr.Hint(), Code: base.CodeNotFound}
	case errors.As(err, &replaceErr):
		return &base.Error{Message: replaceErr.Error(), Code: base.CodeUsage}
	case errors.Is(err, secret.ErrExists):
		return &base.Error{Message: err.Error(), Code: base.CodeExists}
	case errors.Is(err, secret.ErrNotFound):
		return &base.Error{Message: err.Error(), Hint: "run: op secret ls", Code: base.CodeNotFound}
	case errors.As(err, &se):
		return base.Failed(se.Hint, "%s", se.Message)
	}
	return base.Failed("check the permissions of the state folder", "%v", err)
}

func SecretStored(deps base.Deps, name string) (bool, error) {
	list, err := deps.Secrets.List()
	if err != nil {
		return false, SecretFailure(err)
	}
	for _, s := range list {
		if s.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// ReadSecretValue takes the value from the hidden prompt when stdin is a terminal, else from
// all of stdin. It cuts one trailing newline and never quotes the value in an error.
func ReadSecretValue(deps base.Deps, name string) (string, error) {
	var raw string
	if f, ok := deps.Stdin.(*os.File); ok && term.IsTerminal(f) {
		text, err := ReadHidden(f, "value for "+name+": ")
		if err != nil {
			return "", err
		}
		raw = text
	} else {
		if deps.Stdin == nil {
			return "", base.Usage("pipe the value on stdin", "no value on stdin")
		}
		b, err := io.ReadAll(io.LimitReader(deps.Stdin, maxSecretBytes+4))
		if err != nil {
			return "", base.Failed("pipe the value on stdin", "cannot read stdin: %v", err)
		}
		raw = string(b)
	}
	if cut, ok := strings.CutSuffix(raw, "\n"); ok {
		raw = strings.TrimSuffix(cut, "\r")
	}
	switch {
	case raw == "":
		return "", base.Usage("pipe the value on stdin, or type it at the prompt", "the value is empty")
	case len(raw) > maxSecretBytes:
		return "", base.Usage("a secret is at most 64 KiB", "the value is longer than %d bytes", maxSecretBytes)
	case strings.ContainsRune(raw, 0):
		return "", base.Usage("a secret cannot hold a NUL byte", "the value holds a NUL byte")
	}
	return raw, nil
}
