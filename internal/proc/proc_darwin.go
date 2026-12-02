//go:build darwin

package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Read asks ps once. The locale and zone are fixed so the start time text does not change with
// the environment of the node.
func Read(pid int) (Identity, error) {
	cmd := exec.Command("/bin/ps", "-ww", "-o", "stat=,lstart=,command=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 && strings.TrimSpace(string(out)) == "" {
			return Identity{}, ErrGone
		}
		return Identity{}, fmt.Errorf("read process %d with ps: %w", pid, err)
	}
	return parsePS(strings.TrimRight(string(out), "\r\n"))
}

// parsePS splits "<stat> <five-word start time> <command line>". The command line keeps its own spacing.
func parsePS(line string) (Identity, error) {
	rest := strings.TrimLeft(line, " ")
	if rest == "" {
		return Identity{}, ErrGone
	}
	words := make([]string, 0, 6)
	for len(words) < 6 {
		i := strings.IndexByte(rest, ' ')
		if i < 0 {
			if rest == "" {
				break
			}
			words, rest = append(words, rest), ""
			break
		}
		words, rest = append(words, rest[:i]), strings.TrimLeft(rest[i:], " ")
	}
	if len(words) < 6 {
		return Identity{}, fmt.Errorf("cannot parse the ps line of a process: %d words", len(words))
	}
	if strings.HasPrefix(words[0], "Z") {
		return Identity{}, ErrGone
	}
	return Identity{Start: strings.Join(words[1:], " "), Cmdline: rest}, nil
}
