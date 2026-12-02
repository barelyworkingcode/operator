package client

import "sync/atomic"

// ambientFn holds a func of a transport kind that cli.Run sets; nil clears it.
type ambientFn struct {
	p atomic.Pointer[func(kind string) string]
}

func (a *ambientFn) set(f func(kind string) string) {
	if f == nil {
		a.p.Store(nil)
		return
	}
	a.p.Store(&f)
}

func (a *ambientFn) get(kind string) string {
	if f := a.p.Load(); f != nil {
		return (*f)(kind)
	}
	return ""
}

var ambient, ambientTok ambientFn

// SetAmbient sets what ConnectHello adds to a hello it does not fill itself, by transport kind.
// cli.Run sets it. The node process clears it with nil, so a node started from a shell presents nothing.
func SetAmbient(f func(kind string) string) { ambient.set(f) }

// SetAmbientToken sets what ConnectHello puts in a hello's token when the caller left it empty, by transport
// kind. cli.Run sets it. The node process clears it with nil.
func SetAmbientToken(f func(kind string) string) { ambientTok.set(f) }
