package base

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/term"
)

// Confirm lets a delete that cannot be undone go on only after --yes or a typed y on a terminal.
func Confirm(deps Deps, c Call, verb, question, yesHint string) error {
	if _, yes := c.Flags["--yes"]; yes {
		return nil
	}
	f, ok := deps.Stdin.(*os.File)
	if !ok || !term.IsTerminal(f) || c.JSON {
		return Usage(yesHint, "%s deletes for good and asks first; stdin is not a terminal", verb)
	}
	fmt.Fprint(os.Stderr, question+" [y/N] ")
	line, _ := bufio.NewReader(f).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a == "y" || a == "yes" {
		return nil
	}
	return Failed("run it again and answer y, or pass --yes", "kept: not confirmed")
}
