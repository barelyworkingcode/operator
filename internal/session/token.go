package session

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sync"

	"barelyworkingcode/operator/internal/adapter"
)

// tokenRunner mints a token for each launch and keeps it until that launch ends.
type tokenRunner struct {
	runner Runner

	mu    sync.Mutex
	live  map[string]*Record // token to the record it was minted for
	onEnd func(guid string)  // set once, before any launch
}

func newTokenRunner(r Runner) *tokenRunner {
	return &tokenRunner{runner: r, live: map[string]*Record{}}
}

func (r *tokenRunner) mint(rec *Record) (end func()) {
	var b [32]byte
	rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	rec.token.Store(&token)
	r.mu.Lock()
	r.live[token] = rec
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.live, token)
			onEnd := r.onEnd
			r.mu.Unlock()
			if onEnd != nil {
				onEnd(rec.Meta().GUID)
			}
		})
	}
}

func (r *tokenRunner) Start(ctx context.Context, rec *Record, a adapter.Adapter, resume bool, secrets []Secret) (Running, error) {
	end := r.mint(rec)
	run, err := r.runner.Start(ctx, rec, a, resume, secrets)
	if err != nil {
		end()
		return nil, err
	}
	go func() { <-run.Done(); end() }()
	return run, nil
}

func (r *tokenRunner) StartTerminal(ctx context.Context, rec *Record, a adapter.Adapter, spec TerminalSpec, secrets []Secret) (Terminal, error) {
	end := r.mint(rec)
	t, err := r.runner.StartTerminal(ctx, rec, a, spec, secrets)
	if err != nil {
		end()
		return nil, err
	}
	go func() { <-t.Done(); end() }()
	return t, nil
}

// SessionOfToken gives the current name of the live session holding token. It is false for "" and for a
// token whose launch has ended.
func (m *Manager) SessionOfToken(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	tr, ok := m.runner.(*tokenRunner)
	if !ok {
		return "", false
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var found *Record
	for t, rec := range tr.live {
		if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			found = rec
		}
	}
	if found == nil {
		return "", false
	}
	return found.Name(), true
}

// OnLaunchEnd sets what is told the session guid each time a launch's token ends. It is called once, before Register.
func (m *Manager) OnLaunchEnd(fn func(guid string)) {
	tr, ok := m.runner.(*tokenRunner)
	if !ok {
		return
	}
	tr.mu.Lock()
	tr.onEnd = fn
	tr.mu.Unlock()
}

// WithTokens wraps r so each launch of a session's harness or terminal gets a fresh token. The Manager
// built on the result answers SessionOfToken from it.
func WithTokens(r Runner) Runner { return newTokenRunner(r) }
