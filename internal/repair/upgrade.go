package repair

import (
	"context"
	"fmt"
)

// finishBinaries settles the files of an interrupted upgrade by rename only: a left-over <op>.new is
// moved aside. A good installed build stays where it is: that is the roll forward.
func (u *runner) finishBinaries(_ context.Context) {
	n := u.self
	if n == "" {
		return
	}
	fresh := n + ".new"
	if exists(fresh) {
		if to, err := moveAside(fresh, "aside", u.stamp); err != nil {
			u.r.Add(&u.r.CouldNotFix, "aside_new", fmt.Sprintf("could not move %s aside: %v", fresh, err), "")
		} else {
			u.r.Add(&u.r.Fixed, "aside_new", fmt.Sprintf("moved the left-over %s to %s", fresh, to), "")
		}
	}
}
