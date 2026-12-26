// Package cron holds the node's wall-clock schedules: a cron expression, the stored schedules with their runs,
// and what a run executes.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type field struct {
	set  uint64
	star bool // the field starts with *, so it does not restrict the day
}

// Spec is a parsed five-field cron expression: minute, hour, day of month, month, day of week.
type Spec struct {
	min, hour, dom, mon, dow field
}

var fieldRanges = [5]struct {
	name   string
	lo, hi int
}{{"minute", 0, 59}, {"hour", 0, 23}, {"day of month", 1, 31}, {"month", 1, 12}, {"day of week", 0, 7}}

// Parse reads a standard five-field cron expression. A field takes *, N, A-B, */S, A-B/S and lists of them with
// commas; the day of week is 0 to 7 with 0 and 7 both Sunday. There are no names and no @ macros.
func Parse(expr string) (Spec, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return Spec{}, fmt.Errorf("cron %q needs 5 fields: minute hour day-of-month month day-of-week", expr)
	}
	var f [5]field
	for i, p := range parts {
		r := fieldRanges[i]
		var err error
		if f[i], err = parseField(p, r.lo, r.hi); err != nil {
			return Spec{}, fmt.Errorf("cron %q: %s: %w", expr, r.name, err)
		}
	}
	if f[4].set&(1<<7) != 0 {
		f[4].set = f[4].set&^(1<<7) | 1
	}
	return Spec{min: f[0], hour: f[1], dom: f[2], mon: f[3], dow: f[4]}, nil
}

func parseField(s string, lo, hi int) (field, error) {
	out := field{star: strings.HasPrefix(s, "*")}
	for _, item := range strings.Split(s, ",") {
		rng, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return field{}, fmt.Errorf("step %q is not a number above zero", stepText)
			}
			step = min(n, hi+1) // a larger step selects the same one value, and cannot overflow
		}
		from, to := lo, hi
		if rng != "*" {
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if from, err = strconv.Atoi(a); err != nil {
				return field{}, fmt.Errorf("%q is not a number", a)
			}
			to = from
			if isRange {
				if to, err = strconv.Atoi(b); err != nil {
					return field{}, fmt.Errorf("%q is not a number", b)
				}
			} else if hasStep {
				return field{}, fmt.Errorf("a step needs * or a range, not %q", rng)
			}
		}
		if from < lo || to > hi || from > to {
			return field{}, fmt.Errorf("%q is outside %d-%d", item, lo, hi)
		}
		for v := from; v <= to; v += step {
			out.set |= 1 << v
		}
	}
	return out, nil
}

func (f field) has(v int) bool { return f.set&(1<<v) != 0 }

func (s Spec) dayMatches(t time.Time) bool {
	dom, dow := s.dom.has(t.Day()), s.dow.has(int(t.Weekday()))
	if s.dom.star || s.dow.star {
		return dom && dow
	}
	return dom || dow
}

// Matches reports whether t's wall clock, to the minute, is one the expression names.
func (s Spec) Matches(t time.Time) bool {
	return s.min.has(t.Minute()) && s.hour.has(t.Hour()) && s.mon.has(int(t.Month())) && s.dayMatches(t)
}

// Next is the first minute after the given time that the expression names, in its zone. It is the zero time when
// there is none within 5 years. A wall minute a zone repeats counts at its first occurrence only, and one it skips
// never.
func (s Spec) Next(after time.Time) time.Time {
	loc := after.Location()
	y, m, d := after.Date()
	// The cursor is a calendar day held at noon, which no zone skips, so each step moves to the next civil date.
	day := time.Date(y, m, d, 12, 0, 0, 0, loc)
	for range 5*366 + 1 {
		if s.mon.has(int(day.Month())) && s.dayMatches(day) {
			for h := range 24 {
				for mi := range 60 {
					if !s.hour.has(h) || !s.min.has(mi) {
						continue
					}
					if c := firstOccurrence(day, h, mi); c.After(after) {
						return c
					}
				}
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}
}

// firstOccurrence is the earliest instant whose wall clock on day's date is h:mi, or the zero time when the zone
// skips it. time.Date alone may name either of two instants for a repeated minute.
func firstOccurrence(day time.Time, h, mi int) time.Time {
	loc := day.Location()
	c := time.Date(day.Year(), day.Month(), day.Day(), h, mi, 0, 0, loc)
	_, off := c.Zone()
	wall := c.Unix() + int64(off)
	var first time.Time
	for _, probe := range []time.Time{c.AddDate(0, 0, -1), c, c.AddDate(0, 0, 1)} {
		_, o := probe.Zone()
		u := time.Unix(wall-int64(o), 0).In(loc)
		if u.Day() == day.Day() && u.Month() == day.Month() && u.Hour() == h && u.Minute() == mi && (first.IsZero() || u.Before(first)) {
			first = u
		}
	}
	return first
}
