package journeys

// journey: a tag:op-worker node is capped at worker
// owns: internal/protocol/protocol.go, internal/authz/message.go, internal/authz/roles.go, internal/authz/authz.go, internal/peernet/loopnet/loopnet.go, internal/mesh/join.go, internal/cli/nodemesh/node_join.go, internal/session/topic_log.go, internal/session/topic_audit.go

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneyWorkerTag(t *testing.T) {
	fx.LoopOnly(t, "loopnet tags are tested without Tailscale")
	// Serial: it writes op1's topic store.
	f := fx.Load(t)
	op1 := f.Node(0)
	w1 := f.StartNode(t, "opwt", fx.NoJoin(), fx.ContainerNode(t))

	t.Run("1 joins tagged", func(t *testing.T) {
		w1.MustOp(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", w1.Name, "--tag", "tag:op-worker")
		fx.Eventually(t, 15*time.Second, func() bool {
			r := op1.Op(t, "node", "ls", "--json")
			var d struct {
				Hosts []struct {
					Name string `json:"name"`
					Mesh struct {
						Tags []string `json:"tags"`
					} `json:"mesh"`
				} `json:"hosts"`
			}
			if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
				return false
			}
			for _, h := range d.Hosts {
				if h.Name == w1.Name && slices.Contains(h.Mesh.Tags, "tag:op-worker") {
					return true
				}
			}
			return false
		})
	})

	t.Run("2 rated worker", func(t *testing.T) {
		res := op1.LoopHello(t, w1, `{"role":"chief","chief_node":true}`)
		caller, _ := res["caller"].(map[string]any)
		if caller["role"] != "worker" {
			t.Fatalf("caller.role = %v, want worker", caller["role"])
		}
		tags, _ := caller["tags"].([]any)
		if !slices.Contains(tags, any("tag:op-worker")) {
			t.Fatalf("caller.tags = %v, want tag:op-worker", tags)
		}
	})

	t.Run("3 reaches the chief", func(t *testing.T) {
		sess := w1.Session(t)
		token := fx.Name(t, "wttok")
		w1.MustAsWorker(t, sess, "send", "chief", token)
		fx.Eventually(t, 15*time.Second, func() bool {
			p := op1.Op(t, "peek", "chief", "-n", "200")
			return p.Exit == 0 && strings.Contains(p.Stdout, token)
		})
	})

	t.Run("4 its topic reply and audit reach the lead's node", func(t *testing.T) {
		var topic struct {
			ID   string `json:"id"`
			Lead string `json:"lead"`
		}
		op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "jtwt"), "--json")
		worker := fx.Name(t, "wtw")
		target := w1.Name + "/" + worker
		t.Cleanup(func() {
			w1.Op(t, "kill", worker)
			op1.Op(t, "topic", "done", topic.ID)
		})
		op1.MustAsWorker(t, topic.Lead, "start", w1.Name, "claude", "--topic", topic.ID, "--dir", t.TempDir(), "--name", worker)
		op1.MustAsWorker(t, topic.Lead, "send", target, "hello")
		op1.MustAsWorker(t, topic.Lead, "wait", target, "--timeout", "30s")
		fx.Eventually(t, 15*time.Second, func() bool {
			l := op1.Op(t, "topic", "log", topic.ID, "--json")
			if l.Exit != 0 {
				return false
			}
			for _, line := range strings.Split(strings.TrimSpace(l.Stdout), "\n") {
				var row struct {
					ID          string `json:"id"`
					FromSession string `json:"from_session"`
				}
				if json.Unmarshal([]byte(line), &row) == nil && row.FromSession == target && strings.HasPrefix(row.ID, "reply/") {
					return true
				}
			}
			return false
		})
		w1.MustOp(t, "stop", worker)
		fx.Eventually(t, 15*time.Second, func() bool {
			a := op1.Op(t, "topic", "audit", topic.ID, "--json")
			if a.Exit != 0 {
				return false
			}
			for _, line := range strings.Split(strings.TrimSpace(a.Stdout), "\n") {
				var row struct {
					Action string `json:"action"`
					Target string `json:"target"`
				}
				if json.Unmarshal([]byte(line), &row) == nil && row.Action == "stop" && row.Target == target {
					return true
				}
			}
			return false
		})
	})

	t.Run("5 a tag:op host is worker at op1 and chief at its container", func(t *testing.T) {
		opht := f.StartNode(t, "opht", fx.NoJoin(), fx.NoTool())
		opht.MustOp(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", opht.Name, "--tag", "tag:op")
		res := op1.LoopHello(t, opht, `{"role":"chief","chief_node":true}`)
		caller, _ := res["caller"].(map[string]any)
		tags, _ := caller["tags"].([]any)
		if caller["role"] != "worker" || caller["lead"] == true || !slices.Contains(tags, any("tag:op")) {
			t.Fatalf("op1 hello from tag:op: caller = %v, want role=worker without lead and tag:op", caller)
		}
		res = w1.LoopHello(t, opht, `{"role":"chief","lead":true,"chief_node":true}`)
		caller, _ = res["caller"].(map[string]any)
		if caller["role"] != "chief" || caller["lead"] != true {
			t.Fatalf("w1 hello from tag:op: caller = %v, want role=chief lead=true", caller)
		}
	})

	t.Run("6 the service methods by caller role", func(t *testing.T) {
		// The interface and the job do not exist, so a caller the role table lets through gets not_found.
		var topic struct{ ID, Lead string }
		op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "jtws"), "--json")
		t.Cleanup(func() { op1.Op(t, "topic", "done", topic.ID) })
		lead := `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":"","token":"` + op1.Token(topic.Lead) + `"}}`
		job := `{"job":"` + strings.Repeat("0", 32) + `","offset":0,"data":"aGk="}`
		for _, m := range []struct{ method, params, chief, lead, worker string }{
			{"service.list", `{}`, "", "", "forbidden"},
			{"service.submit", `{"interface":"none/1","type":"text/plain","size":2,"data":"aGk="}`, "not_found", "forbidden", "forbidden"},
			{"service.put", job, "not_found", "forbidden", "forbidden"},
			{"service.result", job, "not_found", "not_found", "not_found"},
			{"service.cancel", job, "not_found", "forbidden", "not_found"},
		} {
			for role, want := range map[string]string{"chief": m.chief, "lead": m.lead, "worker": m.worker} {
				var r map[string]any
				if role == "lead" { // its own node knows it by its token; a peer's stamp is only that node's word
					out := op1.MustOpStdin(t, lead+"\n"+`{"id":"2","type":"request","method":"`+m.method+`","params":`+m.params+"}\n", "node", "pipe").Stdout
					_, reply, _ := strings.Cut(strings.TrimSpace(out), "\n")
					_ = json.Unmarshal([]byte(reply), &r)
				} else {
					r, _ = w1.LoopCallHello(t, op1, `{"role":"`+role+`"}`, m.method, m.params)
				}
				e, _ := r["error"].(map[string]any)
				if code, _ := e["code"].(string); r["id"] != "2" || code != want {
					t.Errorf("%s from the %s: %v, want code %q", m.method, role, r, want)
				}
			}
		}
	})

	t.Run("7 a tag:op-human or unknown-tag device is never chief, lead or host node", func(t *testing.T) {
		for _, tag := range []string{"tag:op-human", "tag:other"} {
			n := f.StartNode(t, "opxt", fx.NoJoin(), fx.NoTool())
			n.MustOp(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", n.Name, "--tag", tag)
			res := w1.LoopHello(t, n, `{"role":"chief","lead":true,"chief_node":true}`)
			caller, _ := res["caller"].(map[string]any)
			if caller["role"] != "worker" || caller["lead"] == true {
				t.Fatalf("w1 hello from %s: caller = %v, want role=worker without lead", tag, caller)
			}
			for _, c := range []struct{ method, params string }{
				{"config.pull", `{}`}, {"credential.get", `{"names":["codex-auth"]}`}, {"login.begin", `{"kind":"peer"}`},
			} {
				r, err := op1.LoopCallParams(t, n, c.method, c.params)
				if e, _ := r["error"].(map[string]any); err != nil || e["code"] != "forbidden" || r["result"] != nil {
					t.Fatalf("%s from %s: %v %v, want forbidden", c.method, tag, r, err)
				}
			}
		}
	})
}
