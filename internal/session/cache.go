package session

import (
	"math"
	"time"

	"barelyworkingcode/operator/internal/adapter"
)

// CacheBrief is the wire shape of the cache clock, in ps rows and stats. It holds no time-left
// value, so a row with no new turn is the same between calls.
type CacheBrief struct {
	Tier      string     `json:"tier"`
	TTLS      int        `json:"ttl_s"`                // 300, 3600; 0 when Tier is empty
	At        *time.Time `json:"at,omitempty"`         // omitted when the cache was never touched
	ExpiresAt *time.Time `json:"expires_at,omitempty"` // At + TTLS; omitted when Tier is empty
	ReadPct   float64    `json:"read_pct"`
}

// briefOfCache is the zero value for nil.
func briefOfCache(c *CacheState) CacheBrief {
	if c == nil {
		return CacheBrief{}
	}
	b := CacheBrief{Tier: c.Tier, ReadPct: c.ReadPct}
	if !c.At.IsZero() {
		at := c.At
		b.At = &at
	}
	if ttl := tierTTL(c.Tier); ttl > 0 {
		b.TTLS = int(ttl / time.Second)
		if b.At != nil {
			exp := c.At.Add(ttl)
			b.ExpiresAt = &exp
		}
	}
	return b
}

func tierTTL(tier string) time.Duration {
	switch tier {
	case "5m":
		return 5 * time.Minute
	case "1h":
		return time.Hour
	}
	return 0
}

// readPct is the share of a turn's prompt tokens read from the cache, to one decimal.
func readPct(u adapter.Usage) float64 {
	all := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	if all <= 0 {
		return 0
	}
	return math.Round(1000*float64(u.CacheReadInputTokens)/float64(all)) / 10
}

// reportsCache is true for a session whose adapter reports a cache tier.
func reportsCache(adapterName string) bool {
	a, ok := adapter.Lookup(adapterName)
	if !ok {
		return false
	}
	return a.Caps().ReportsCache
}
