package mesh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// PeerStamp is a hash of the op- peers' device, address and online flag, read from the tailnet's local status.
// It dials no peer. It is "" when the node is not on a tailnet.
func (s *Service) PeerStamp(ctx context.Context) (string, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return "", nil
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return "", fmt.Errorf("list the tailnet peers: %w", err)
	}
	var rows []string
	for _, p := range list {
		if !strings.HasPrefix(p.Device, DevicePrefix) {
			continue
		}
		online := p.Online == nil || *p.Online
		rows = append(rows, fmt.Sprintf("%s|%s|%t", p.Device, p.Addr, online))
	}
	slices.Sort(rows)
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n")))
	return "up:" + hex.EncodeToString(sum[:]), nil
}
