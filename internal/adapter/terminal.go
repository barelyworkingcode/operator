package adapter

import (
	"slices"
	"strings"
)

const terminalName = "terminal"

// IsTerminal is true for an adapter that has only a terminal.
func IsTerminal(a Adapter) bool {
	return a.Caps().TerminalOnly
}

// terminal runs any command as it is. It speaks no protocol, so it reports no turns, usage or conversation.
// It receives no bound secrets: Command ignores Launch.SecretEnv and Launch.TokenFD, so no secret reaches
// its environment or a descriptor 3, whatever the caller passes.
type terminal struct{}

func (terminal) Name() string { return terminalName }

func (terminal) Caps() Capabilities { return Capabilities{TerminalOnly: true} }

func (terminal) Command(l Launch) (argv, env []string) {
	argv = append([]string{l.Path}, l.Args...)
	return argv, append(slices.Clone(l.Env), l.ConfigEnv...)
}

// Message is the keys of text: each newline is a carriage return, and one more ends the line unless the text did.
func (terminal) Message(text string) []byte {
	keys := strings.ReplaceAll(text, "\n", "\r")
	if !strings.HasSuffix(text, "\n") {
		keys += "\r"
	}
	return []byte(keys)
}

func (terminal) Parse([]byte) Record { return Record{Kind: KindOther} }
