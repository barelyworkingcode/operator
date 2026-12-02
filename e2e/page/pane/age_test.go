// feature: B16
// cli: ps, send, stats

package pane

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

type cacheRow struct {
	Tier      string  `json:"tier"`
	TTL       float64 `json:"ttl_s"`
	ExpiresAt string  `json:"expires_at"`
	ReadPct   float64 `json:"read_pct"`
}

type clockRow struct {
	LastMessageAt string    `json:"last_message_at"`
	Cache         *cacheRow `json:"cache"`
	ColdDueAt     string    `json:"cold_due_at"`
}

// skippedBelow is op stats's cold_restart.skipped_below for the session (ps carries only cold_due_at).
func skippedBelow(t *testing.T, node *fx.Node, name string) int {
	t.Helper()
	var d struct {
		ColdRestart *struct {
			SkippedBelow int `json:"skipped_below"`
		} `json:"cold_restart"`
	}
	node.Op(t, "stats", name, "--json").JSON(t, &d)
	if d.ColdRestart == nil {
		return 0
	}
	return d.ColdRestart.SkippedBelow
}

func clockRowOf(t *testing.T, node *fx.Node, name string) clockRow {
	t.Helper()
	var d struct {
		Sessions []struct {
			Name string `json:"name"`
			clockRow
		} `json:"sessions"`
	}
	node.Op(t, "ps", "local", "--json").JSON(t, &d)
	for _, s := range d.Sessions {
		if s.Name == name {
			return s.clockRow
		}
	}
	t.Fatalf("op ps lists no %s", name)
	return clockRow{}
}

// pageNow is the tab's clock in ms.
func pageNow(t *testing.T, tab *page.Tab) int64 {
	t.Helper()
	var ms float64
	tab.Eval(t, "Date.now()", &ms)
	return int64(ms)
}

// wantAge is the label CLI.md "Message age" gives for secs: the floored unit that fits.
func wantAge(secs int64) string {
	switch {
	case secs < 60:
		return fmt.Sprintf("%ds ago", secs)
	case secs < 3600:
		return fmt.Sprintf("%dm ago", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%dh ago", secs/3600)
	}
	return fmt.Sprintf("%dd ago", secs/86400)
}

func parseRFC(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("time %q: %v", s, err)
	}
	return ts
}

// TestMessageAge: after a turn the pane head shows the age of op ps's last_message_at as "Ns ago"; each jump of the browser clock moves
// it to the unit that fits (seconds, minutes, hours, days, floored), and the label equals the one computed from the ps field and the tab's
// own clock at that instant. The jumps land mid-unit so the page's one-second tick cannot straddle a boundary.
func TestMessageAge(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		if r := op1.Op(t, "send", name, "hello"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var last time.Time
		fx.Eventually(t, 30*time.Second, func() bool {
			r := clockRowOf(t, op1, name)
			if r.LastMessageAt == "" {
				return false
			}
			last = parseRFC(t, r.LastMessageAt)
			return true
		})
		op1.WaitState(t, name, "idle")

		tab, pane := openPaneWith(t, v, op1, name, v.OpenClocked)
		age := pane + " time.age"
		tab.WaitSel(t, age)
		if got := tab.Text(t, age); !strings.HasSuffix(got, "s ago") || strings.ContainsAny(got, "mhd") {
			t.Fatalf("age right after the turn %q, want seconds", got)
		}

		for _, target := range []time.Duration{30 * time.Second, 90 * time.Second, 90 * time.Minute, 36 * time.Hour} {
			cur := time.Duration(pageNow(t, tab)-last.UnixMilli()) * time.Millisecond
			tab.Clock(t, target-cur)
			want := wantAge(int64(math.Floor(float64(pageNow(t, tab)-last.UnixMilli()) / 1000)))
			tab.Wait(t, `(a) => document.querySelector(a[0]).textContent === a[1]`, []string{age, want})
			var aria string
			tab.Eval(t, `document.querySelector('`+age+`').getAttribute("aria-label")`, &aria)
			if !strings.HasPrefix(aria, "Last message ") || !strings.HasSuffix(aria, " ago") {
				t.Fatalf("aria-label %q at %s", aria, want)
			}
		}
	})
}

// TestCacheMarker: with the 5m tier the marker follows op ps's cache: warm (data-cache green) while more than half the lifetime is left,
// cooling below half, ending below a sixth, cold once expires_at has passed on the tab's clock. Each state equals the one CLI.md's
// thresholds give for ps's expires_at and ttl_s at the tab's instant; the tier, the read share and the cold wording show in the popover.
func TestCacheMarker(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		if r := op1.Op(t, "send", name, "standin ctx 1000 4000 5000 200000\nstandin cache 5m"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var c *cacheRow
		fx.Eventually(t, 30*time.Second, func() bool { c = clockRowOf(t, op1, name).Cache; return c != nil && c.Tier != "" })
		op1.WaitState(t, name, "idle")
		if c.Tier != "5m" || c.TTL != 300 {
			t.Fatalf("ps cache tier %q ttl_s %v, want 5m and 300", c.Tier, c.TTL)
		}
		exp := parseRFC(t, c.ExpiresAt)

		tab, pane := openPaneWith(t, v, op1, name, v.OpenClocked)
		mark := pane + " .mark"
		tab.WaitSel(t, mark+"[data-cache]")
		state := func(left time.Duration) string {
			ttl := time.Duration(c.TTL) * time.Second
			switch {
			case left*2 > ttl:
				return "green"
			case left*6 >= ttl:
				return "yellow"
			case left > 0:
				return "red"
			}
			return "cold"
		}
		left := func() time.Duration { return time.Duration(exp.UnixMilli()-pageNow(t, tab)) * time.Millisecond }
		check := func(want string) {
			t.Helper()
			if got := state(left()); got != want {
				t.Fatalf("ps expires_at gives %s, expected %s", got, want)
			}
			tab.Wait(t, `(a) => document.querySelector(a[0]).dataset.cache === a[1]`, []string{mark, want})
			var tier string
			tab.Eval(t, `document.querySelector('`+mark+`').dataset.tier`, &tier)
			if tier != c.Tier {
				t.Fatalf("data-tier %q, ps tier %q", tier, c.Tier)
			}
		}

		check("green")
		tab.Tap(t, mark)
		detail := pane + " .mark-detail .mark-cache"
		tab.Wait(t, `(s) => document.querySelector(s).textContent.includes("Tier: 5 minutes")`, detail)
		tab.WaitText(t, detail, fmt.Sprintf("Last turn read %.1f%% from the cache", c.ReadPct))
		tab.Tap(t, mark)

		for _, step := range []struct {
			left time.Duration
			want string
		}{{120 * time.Second, "yellow"}, {30 * time.Second, "red"}, {-10 * time.Second, "cold"}} {
			tab.Clock(t, left()-step.left)
			check(step.want)
		}
		if n := tab.Count(t, mark+"[data-left]"); n != 0 {
			t.Fatal("a cold marker still counts time left")
		}
		tab.WaitText(t, detail, "Cache cold")
		tab.Wait(t, `(s) => document.querySelector(s).getAttribute("aria-label").includes("Prompt cache cold. Tier 5 minutes")`, mark)
	})
}

// TestColdTime: only a chief the node will clear carries cold_due_at in op ps. After a turn that fills less than 50000 tokens op ps
// reports the skip and no due time, and the popover shows no "Cold restart" line; after a turn of 50000 or more it carries cold_due_at
// and the popover shows "Cold restart at" the local time of that field. The chief is node-wide, so the two views run one after the other.
func TestColdTime(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1.WaitState(t, "chief", "idle")
			send := func(ctx string) {
				t.Helper()
				if r := op1.Op(t, "send", "chief", ctx+"\nstandin cache 1h"); r.Exit != 0 {
					t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
			}
			send("standin ctx 1000 0 20000 200000")
			var r clockRow
			fx.Eventually(t, 30*time.Second, func() bool {
				r = clockRowOf(t, op1, "chief")
				return skippedBelow(t, op1, "chief") == 50000 && r.ColdDueAt == ""
			})
			op1.WaitState(t, "chief", "idle")
			if r.ColdDueAt != "" {
				t.Fatalf("ps carries cold_due_at %q below 50000 tokens", r.ColdDueAt)
			}
			tab, pane := openPaneWith(t, &v, op1, "chief", v.Open)
			tab.Tap(t, pane+" .mark")
			detail := pane + " .mark-detail"
			tab.WaitText(t, detail, "Tier: 1 hour")
			if got := tab.Text(t, detail); strings.Contains(got, "Cold restart") {
				t.Fatalf("popover shows a cold restart below 50000 tokens: %q", got)
			}
			tab.Close()

			send("standin ctx 1000 0 60000 200000")
			fx.Eventually(t, 30*time.Second, func() bool { r = clockRowOf(t, op1, "chief"); return r.ColdDueAt != "" })
			op1.WaitState(t, "chief", "idle")
			due := parseRFC(t, r.ColdDueAt)
			tab, pane = openPaneWith(t, &v, op1, "chief", v.Open)
			tab.Tap(t, pane+" .mark")
			var want string
			tab.Eval(t, fmt.Sprintf(`new Date(%d).toLocaleTimeString([],{hour:"2-digit",minute:"2-digit"})`, due.UnixMilli()), &want)
			tab.WaitText(t, pane+" .mark-detail", "Cold restart at "+want)
		})
	}
}
