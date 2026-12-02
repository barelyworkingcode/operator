package page

import "context"

// CloseFor frees the page's ports for the new node of an upgrade, which binds them at register.
// Unlike Close it keeps s.ctx alive, so Reopen can serve again after a rollback.
func (s *Service) CloseFor(ctx context.Context, reason string) error {
	s.mu.Lock()
	hs := s.http
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.reopen = true
	if s.tlsRun.stopRefresh != nil {
		s.tlsRun.stopRefresh()
	}
	socks := make([]*wsConn, 0, len(s.sockets))
	for w := range s.sockets {
		socks = append(socks, w)
	}
	s.mu.Unlock()
	_ = hs.Close()
	for _, w := range socks {
		w.close(closeNormal)
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.logMsg("warn", "page.closefor", "the page did not stop all its goroutines before the wait ended; skipped")
	}
	s.mu.Lock()
	s.running, s.http, s.lns = false, nil, nil
	s.tlsRun = tlsRun{}
	s.tlsUp.Store(false)
	s.mu.Unlock()
	return nil
}

// Reopen serves the page again from the saved config after CloseFor, for a node that keeps
// running after a rolled-back upgrade.
func (s *Service) Reopen() {
	s.mu.Lock()
	again := s.reopen
	s.reopen = false
	cfg := s.cfg
	s.mu.Unlock()
	if !again {
		return
	}
	if _, err := s.start(cfg, nil); err != nil {
		s.log("error", "page.up", err)
	}
}
