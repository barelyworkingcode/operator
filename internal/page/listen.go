package page

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"

	"barelyworkingcode/operator/internal/protocol"
)

func (s *Service) serve(hs *http.Server, ln net.Listener) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log("error", "page.serve", err)
		}
	}()
}

// bindListen binds each configured address not yet served, behind the same SignIn, and reports every
// address. The loopback listener is already up, so a bind error leaves it answering. Caller holds s.mu.
// extra holds the addresses a caller asked for in page.start; one that binds and is not in cfg.Listen
// is saved to page.json, and only then, so a failed address never reaches the file.
func (s *Service) bindListen(cfg Config, extra []string) (StartResult, error) {
	if s.ctx.Err() != nil {
		return StartResult{}, errors.New("the page is stopping")
	}
	type entry struct {
		addr, source string
		saved        bool
	}
	var entries []entry
	for i, a := range extra {
		if !slices.Contains(extra[:i], a) {
			entries = append(entries, entry{a, "--page-listen " + a, false})
		}
	}
	for i, a := range cfg.Listen {
		if !slices.Contains(extra, a) && !slices.Contains(cfg.Listen[:i], a) {
			entries = append(entries, entry{a, fmt.Sprintf("page.json listen[%d] %s", i, a), true})
		}
	}
	var failed []error
	var added []string
	var flagFailed, savedFailed bool
	for _, e := range entries {
		a := e.addr
		if e.saved && repeatsLoopback(a, cfg) {
			failed = append(failed, fmt.Errorf("%s: repeats the page's own loopback port; remove it from listen", e.source))
			savedFailed = true
			continue
		}
		if s.lns[a] || a == s.addr {
			continue
		}
		ln, err := net.Listen("tcp", a)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %v", e.source, err))
			flagFailed, savedFailed = flagFailed || !e.saved, savedFailed || e.saved
			continue
		}
		s.lns[a] = true
		s.serve(s.http, ln)
		s.log("info", "page.listen", nil)
	}
	for _, a := range extra {
		if s.lns[a] && !slices.Contains(cfg.Listen, a) && !slices.Contains(added, a) {
			added = append(added, a)
		}
	}
	if len(added) > 0 {
		// Re-read the file: a page.link --base since the start must not be reverted.
		next := cfg
		if cur, ok, err := LoadConfig(s.opts.StateDir); err == nil && ok {
			next = cur
		}
		for _, a := range added {
			if !slices.Contains(next.Listen, a) {
				next.Listen = append(next.Listen, a)
			}
		}
		if err := SaveConfig(s.opts.StateDir, next); err != nil {
			failed = append(failed, fmt.Errorf("save the address to page.json: %v", err))
		} else {
			cfg = next
		}
	}
	// Only addresses that bound can be the base of a link.
	s.cfg.Listen = nil
	urls := []string{"http://" + s.addr}
	for _, a := range append(slices.Clone(cfg.Listen), extra...) {
		if s.lns[a] && !slices.Contains(s.cfg.Listen, a) {
			s.cfg.Listen = append(s.cfg.Listen, a)
			urls = append(urls, "http://"+a)
		}
	}
	res := StartResult{Addr: s.addr, Base: s.cfg.BaseURL(), URLs: urls, TLS: s.tlsRun.status}
	if res.TLS.State == "" {
		res.TLS.State = tlsOff
	}
	if err := errors.Join(failed...); err != nil {
		hint := "free the address and run the command again"
		if savedFailed {
			hint = "fix listen in ~/.op/page.json"
			if flagFailed {
				hint += ", and free the --page-listen address and run the command again"
			}
		}
		return res, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(),
			Hint: hint + "; the page still answers on " + s.addr}
	}
	return res, nil
}
