package page

// verb: page focus
// owns: internal/cli/page/, internal/page/

import "testing"

func TestPageFocusOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	startChief(t, n)
	w := n.Session(t)
	n.MustAsWorker(t, "chief", "page", "focus", w)
}
