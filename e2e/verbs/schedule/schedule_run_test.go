package schedule

// verb: schedule run
// owns: internal/cli/schedule/schedule.go, internal/cron/, internal/mesh/forward.go, internal/client/through.go

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestScheduleRunOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "sched", fx.NoJoin())
	n.StartChief(t)
	proj, other := fx.Name(t, "sp"), fx.Name(t, "spt")
	n.AddTool(t, "local", other, "--adapter", "claude", "--path", fx.Load(t).Standin)
	n.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", other)
	// runs adds a schedule that fires at 04:00 and runs it now; a project session is stopped when the run returns.
	runs := func(name string, args ...string) (run, fx.Row) {
		n.MustOp(t, append([]string{"schedule", "add", name, "--cron", "0 4 * * *"}, args...)...)
		var done run
		n.MustOpJSON(t, &done, "schedule", "run", name, "--json")
		if done.Result != "ok" {
			t.Fatalf("run %s: %+v, want ok", name, done)
		}
		if done.Session == "" {
			return done, fx.Row{}
		}
		if !strings.HasPrefix(done.Session, "local/") {
			t.Fatalf("run %s session %q, want local/<name>", name, done.Session)
		}
		return done, n.MustPsRow(t, done.Session[strings.LastIndex(done.Session, "/")+1:])
	}
	runs("hi", "--script", "true")
	runs("ping", "--prompt", "scheduled ping")
	if p := n.MustOp(t, "peek", "chief", "-n", "200"); !strings.Contains(p.Stdout, "scheduled ping") {
		t.Fatalf("chief did not get the prompt: %s", p.Stdout)
	}
	_, row := runs("launch", "--prompt", "scheduled ping", "--project", proj)
	if row.State != "exited" || row.Project != proj || row.Tool != other {
		t.Fatalf("launched session: %+v, want exited %s in %s", row, other, proj)
	}
	_, row = runs("tool", "--prompt", "scheduled ping", "--project", proj, "--tool", "claude", "--model", "opus", "--effort", "high")
	if row.State != "exited" || row.Tool != "claude" || row.Model != "opus" || row.Effort != "high" {
		t.Fatalf("tool override session: %+v, want exited claude opus high", row)
	}
	fifo := fx.MkFIFO(t, "", "hold")
	n.MustOp(t, "schedule", "add", "hold", "--cron", "0 4 * * *", "--script", "cat "+fifo)
	n.Bg(t, "schedule", "run", "hold")
	fx.Eventually(t, 20*time.Second, func() bool {
		l, ok := lsOf(t, n, "hold")
		return ok && len(l.Schedules) == 1 && l.Schedules[0].Running
	})
	// The one refusal test: a running schedule refuses a second run and names where to look.
	if r := n.Op(t, "schedule", "run", "hold"); r.Exit != 1 || !strings.Contains(r.Stdout+r.Stderr, "op schedule ls hold") {
		t.Fatalf("second run while running: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.WriteString("go\n")
	w.Close()
	fx.Eventually(t, 20*time.Second, func() bool {
		l, ok := lsOf(t, n, "hold")
		return ok && len(l.Runs) == 1 && l.Runs[0].Result == "ok"
	})

	net := fx.LoopNet(t.TempDir())
	a, b := fx.Load(t).StartNode(t, "sched", net), fx.Load(t).StartNode(t, "sched", net)

	// A raw forward that half-closes still gets a reply that comes more than 5 s later, the limit of an op command's own
	// close: forward 2 ends by its end frame while stdin is open, forward 3, sent once 2 is over, by the end of stdin.
	hello := `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}` + "\n"
	forward := func(id string) string {
		b.MustOp(t, "schedule", "add", "slow"+id, "--cron", "0 4 * * *", "--script", "sleep 6")
		inner := hello + `{"id":"run","type":"request","method":"schedule.run","params":{"name":"slow` + id + `"}}` + "\n"
		return `{"id":"` + id + `","type":"request","method":"forward","params":{"host":"` + b.Name + `"}}` + "\n" +
			`{"id":"` + id + `","type":"data","data":"` + base64.StdEncoding.EncodeToString([]byte(inner)) + `"}` + "\n"
	}
	pipe := exec.Command(fx.Bin("op"), "node", "pipe", "--attach")
	pipe.Env = append(os.Environ(), "HOME="+a.Home, "OP_SESSION=")
	in, _ := pipe.StdinPipe()
	out, _ := pipe.StdoutPipe()
	if err := pipe.Start(); err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(30*time.Second, func() { pipe.Process.Kill() }).Stop()
	io.WriteString(in, hello+forward("2")+`{"id":"2","type":"end"}`+"\n")
	replies := map[string]string{}
	for sc := bufio.NewScanner(out); sc.Scan(); {
		var f struct {
			ID, Type string
			Data     []byte
		}
		json.Unmarshal(sc.Bytes(), &f)
		if replies[f.ID] += string(f.Data); f.ID == "2" && f.Type == "end" {
			io.WriteString(in, forward("3"))
			in.Close()
		}
	}
	if err := pipe.Wait(); err != nil || !strings.Contains(replies["2"], `"result":"ok"`) || !strings.Contains(replies["3"], `"result":"ok"`) {
		t.Fatalf("half-closed forwards: %v, replies %q", err, replies)
	}

	// A run whose peer stops answering without closing its connection still ends and is recorded.
	b.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
	var up struct{ PID int }
	b.MustOpJSON(t, &up, "node", "up", "--json")
	if up.PID == 0 {
		t.Fatal("node up gave no pid")
	}
	a.MustOp(t, "schedule", "add", "frozen", "--cron", "0 4 * * *", "--prompt", "standin hold "+fx.MkFIFO(t, "", "peer"), "--project", b.Name+"/"+proj)
	ended := make(chan fx.Result, 1)
	go func() { ended <- a.Op(t, "schedule", "run", "frozen", "--json") }()
	seen := map[time.Time][]int{}
	fx.Eventually(t, 20*time.Second, func() bool { return waitAccepted(t, b, "op-"+a.Name, seen) })
	if err := syscall.Kill(up.PID, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(up.PID, syscall.SIGCONT) })
	var r fx.Result
	select {
	case r = <-ended:
	case <-time.After(80 * time.Second):
		t.Fatal("the run of a frozen peer did not end")
	}
	var got run
	if err := json.Unmarshal([]byte(r.Stdout), &got); err != nil || r.Exit != 1 || got.Result != "failed" || got.Session == "" {
		t.Fatalf("run of a frozen peer: exit %d, %+v (%v), want 1 and failed: %s", r.Exit, got, err, r.Stderr)
	}
	if l, ok := lsOf(t, a, "frozen"); !ok || len(l.Runs) != 1 || l.Runs[0] != got || l.Schedules[0].Running {
		t.Fatalf("history after the frozen run: %+v, want only %+v and not running", l, got)
	}
}

// waitAccepted renames n's one session, which must be busy, and reports whether one connection of device has now grown twice
// since its hello answer: a wait streams each rename, while a start's connection gets one answer. seen lists each
// connection's bytes sent, one entry per growth.
func waitAccepted(t *testing.T, n *fx.Node, device string, seen map[time.Time][]int) bool {
	rows := n.PsRows(t, "local")
	if len(rows) != 1 || rows[0].State != "busy" {
		return false
	}
	n.MustOp(t, "slash", rows[0].Name, "/name", fx.Name(t, "title"))
	var top struct {
		Connections []struct {
			Device   string
			Since    time.Time
			BytesOut int `json:"bytes_out"`
		}
	}
	n.MustOpJSON(t, &top, "node", "top", "--json")
	accepted := false
	for _, c := range top.Connections {
		if s := seen[c.Since]; c.Device == device && c.BytesOut > 0 && (len(s) == 0 || c.BytesOut > s[len(s)-1]) {
			seen[c.Since] = append(s, c.BytesOut)
		}
		accepted = accepted || len(seen[c.Since]) > 2
	}
	return accepted
}
