package host

// verb: start
// owns: internal/session/topic_chief.go, internal/session/topic_log.go, internal/mesh/forward.go, internal/cli/sessions/chief_reach.go

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestPeerTopicWorkerReachesPM: a topic's worker on a node other than the one its PM started it on reaches the topic's PM
// with op send chief and op ask, not the root chief, and its turn is logged on the PM's node.
// evidence: container workers' op send chief arrived at the root chief and the topic stalled.
func TestPeerTopicWorkerReachesPM(t *testing.T) {
	f := fx.Load(t)
	fx.LoopOnly(t, "the holding node is a loopnet name in front of the peer")
	peer := f.StartNode(t, "op4", fx.NoJoin(), fx.ContainerNode(t))
	if r := peer.Op(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", peer.Name, "--tag", "tag:op-worker"); r.Exit != 0 {
		t.Fatalf("node join %s: exit %d: %s%s", peer.Name, r.Exit, r.Stdout, r.Stderr)
	}
	root := f.Node(0)
	holder := oldPeerProxy(t, peer)
	var lead struct {
		ID   string `json:"id"`
		Lead string `json:"lead"`
	}
	lr := root.Op(t, "topic", "new", fx.Name(t, "ptw"), "--json")
	lr.JSON(t, &lead)
	if lr.Exit != 0 || lead.ID == "" || lead.Lead == "" {
		t.Fatalf("topic new: exit %d: %s%s", lr.Exit, lr.Stdout, lr.Stderr)
	}
	name := fx.Name(t, "ptw")
	tag := strings.TrimPrefix(name, "ptw-")
	t.Cleanup(func() {
		peer.Op(t, "kill", name)
		root.Op(t, "topic", "done", lead.ID)
	})
	if r := root.AsWorker(t, lead.Lead, "start", holder, "claude", "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
		t.Fatalf("PM start %s/%s: exit %d: %s%s", holder, name, r.Exit, r.Stdout, r.Stderr)
	}
	peeked := func(session string) string {
		r := root.Op(t, "peek", session, "-n", "200")
		return r.Stdout + r.Stderr
	}
	leadRe := regexp.MustCompile(`^lead-[0-9a-f]{6}$`)

	// Criterion 1: op send chief from the worker lands at the PM, not the root chief.
	sr := peer.AsWorker(t, name, "send", "chief", "--json", "r1-"+tag)
	var send struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(sr.Stdout), &send); sr.Exit != 0 || err != nil || send.Name != lead.Lead || !leadRe.MatchString(send.Name) {
		t.Fatalf("worker's op send chief: exit %d, printed %q, want name %q (err %v): %s", sr.Exit, sr.Stdout, lead.Lead, err, sr.Stderr)
	}
	fx.Eventually(t, 15*time.Second, func() bool { return strings.Contains(peeked(lead.Lead), "r1-"+tag) })
	if got := peeked("chief"); strings.Contains(got, "r1-"+tag) {
		t.Fatalf("the root chief received the worker's op send chief r1-%s: %s", tag, got)
	}

	// Criterion 2: op ask from the worker goes to the PM.
	ar := peer.AsWorker(t, name, "ask", "--json", "q1-"+tag+"?")
	var ask struct {
		To string `json:"to"`
	}
	if err := json.Unmarshal([]byte(ar.Stdout), &ask); ar.Exit != 0 || err != nil || ask.To != root.Name+"/"+lead.Lead {
		t.Fatalf("worker's op ask: exit %d, printed %q, want to %q (err %v): %s", ar.Exit, ar.Stdout, root.Name+"/"+lead.Lead, err, ar.Stderr)
	}
	fx.Eventually(t, 15*time.Second, func() bool { return strings.Contains(peeked(lead.Lead), "q1-"+tag) })
	if got := peeked("chief"); strings.Contains(got, "q1-"+tag) {
		t.Fatalf("the root chief received the worker's op ask q1-%s: %s", tag, got)
	}

	// Criterion 3: the worker's completed turn is in the topic log on the PM's node.
	reply := regexp.MustCompile(`^reply/[0-9a-f]{32}/[1-9][0-9]*$`)
	fx.Eventually(t, 30*time.Second, func() bool {
		r := root.Op(t, "topic", "log", lead.ID, "--json")
		for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
			var l struct {
				ID          string `json:"id"`
				FromSession string `json:"from_session"`
			}
			if json.Unmarshal([]byte(line), &l) == nil && reply.MatchString(l.ID) && strings.HasSuffix(l.FromSession, "/"+name) {
				return true
			}
		}
		return false
	})
}
