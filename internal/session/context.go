package session

import (
	"math"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/chiefdir"
)

// ContextBrief is the wire shape of the fill, in ps rows and stats.
type ContextBrief struct {
	ContextFill
	Percent float64 `json:"percent"` // not capped at 100
}

// briefOf is the zero value for nil.
func briefOf(c *ContextFill) ContextBrief {
	if c == nil {
		return ContextBrief{}
	}
	b := ContextBrief{ContextFill: *c}
	if c.Window > 0 {
		b.Percent = math.Round(1000*float64(c.Used)/float64(c.Window)) / 10
	}
	return b
}

// windowOf is the window of the session's model: the one window the harness gave, else the entry
// the model names, else the only entry, else the adapter's own window for the model, else 0.
func windowOf(c adapter.Context, model string, a adapter.Adapter) int {
	if c.Window > 0 {
		return c.Window
	}
	if w := c.Windows[model]; w > 0 {
		return w
	}
	if len(c.Windows) == 1 {
		for _, w := range c.Windows {
			return w
		}
	}
	if mw, ok := a.(adapter.ModelWindower); ok {
		return mw.ModelWindow(model)
	}
	return 0
}

// cappedWindow is the window the harness works within: the model's window, lowered to the cap the
// session folder's settings set. It stays 0 when the tool reports no window.
func cappedWindow(window int, dir string) int {
	if window <= 0 || dir == "" {
		return window
	}
	if c := chiefdir.WindowCap(dir); c > 0 && c < window {
		return c
	}
	return window
}
