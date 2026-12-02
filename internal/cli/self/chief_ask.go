package self

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"fmt"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/session"
)

// askRoute reads --to and --no-forward: the session to also send the question to, whether that is
// the bare chief, which may be on another node, and whether to skip the chief.
func askRoute(c base.Call) (to string, bare, noForward bool, err error) {
	if v, ok := c.Flags["--to"]; ok {
		t, b, _, err := sessions.ParseReachTarget(v)
		if err != nil {
			return "", false, false, err
		}
		if t.Host != hosts.Local {
			return "", false, false, base.Usage("op ask --to reaches this node only", "%q is on another host", v)
		}
		to, bare = t.Name, b
	}
	_, noForward = c.Flags["--no-forward"]
	if _, ok := c.Flags["--to"]; ok && noForward {
		return "", false, false, base.Usage("pass one of them", "--to sends the question and --no-forward does not")
	}
	return to, bare, noForward, nil
}

// askChiefOn records the question on this node, then sends it to the chief of another node as the
// asking session. The chief answers with op answer <this node>/<asker> <id>.
func askChiefOn(deps base.Deps, c base.Call, name, host string, p session.AskParams) (session.AskResult, error) {
	var res session.AskResult
	p.To, p.NoForward = "", true
	if err := callSelf(deps, c, name, "ask", p, &res); err != nil {
		return res, err
	}
	cfg, _, err := mesh.LoadConfig(deps.StateDir)
	if err != nil {
		return res, base.Failed("run: op node ls", "the question was recorded as %s, but this node's name is unreadable: %v", res.QuestionID, err)
	}
	text := session.QuestionMessage(cfg.Name, res.Name, res.QuestionID, p.Question, p.Recommendation)
	var sent session.SendResult
	if err := link.CallNode(deps, host, c.Trace, "send", session.SendParams{Name: session.ChiefAlias, Text: text}, &sent); err != nil {
		return res, base.Failed(fmt.Sprintf(`send it again: op send %s/%s "…"`, host, session.ChiefAlias),
			"the question was recorded as %s, but sending it to %s/%s failed: %s", res.QuestionID, host, session.ChiefAlias, err.Error())
	}
	res.To, res.MessageID, res.Queued = sent.Name, sent.MessageID, sent.Queued
	return res, nil
}

func checkAskForwarded(to string, res session.AskResult) error {
	if to != "" && res.To == "" {
		return base.Failed("run op node down, then op node up, when its sessions are idle",
			"the question was recorded, but the node ignored --to: it runs an older op")
	}
	return nil
}
