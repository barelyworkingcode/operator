package base

import (
	"fmt"
	"strconv"
	"time"
)

// CountFlagName is the flag that carries a row or line count.
const CountFlagName = "-n"

// CountFlag reads the -n count of a verb: a whole number from 1 to max, def when the flag is absent.
func CountFlag(c Call, verb, unit string, def, max int) (int, error) {
	v, ok := c.Flags[CountFlagName]
	if !ok {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > max {
		return 0, Usage(fmt.Sprintf("pass a whole number from 1 to %d: op %s %s -n 20", max, verb, c.Args[0]),
			"%q is not a "+unit+" count from 1 to %d", v, max)
	}
	return n, nil
}

// ParseDuration reads a Go duration or a bare number of seconds.
func ParseDuration(v string) (time.Duration, error) {
	digits := v != ""
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			digits = false
			break
		}
	}
	if digits {
		return time.ParseDuration(v + "s")
	}
	return time.ParseDuration(v)
}

// ParseTimeout reads a --timeout above zero; example is the long value its hint suggests.
func ParseTimeout(v, command, example string) (time.Duration, error) {
	timeout, err := ParseDuration(v)
	if err != nil || timeout <= 0 {
		return 0, Usage("pass a duration above zero, such as 90s, "+example+" or a number of seconds: "+command+" --timeout "+example, "%q is not a timeout", v)
	}
	return timeout, nil
}
