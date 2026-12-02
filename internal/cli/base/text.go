package base

import "fmt"

// WriteLine writes s and a newline to the verb's stdout.
func WriteLine(deps Deps, s string) error {
	_, err := fmt.Fprintln(deps.Stdout, s)
	return err
}

// ErrSuffix is ": <err>" for the end of a message, or "" when err is nil.
func ErrSuffix(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}
