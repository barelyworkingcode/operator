package mesh

// OwnerLoginSet reports whether this node has an owner_login, and nil with no mesh.json.
func (s *Service) OwnerLoginSet() *bool {
	s.mu.Lock()
	cfg, has := s.cfg, s.hasCfg
	s.mu.Unlock()
	if !has {
		return nil
	}
	set := cfg.OwnerLogin != ""
	return &set
}
