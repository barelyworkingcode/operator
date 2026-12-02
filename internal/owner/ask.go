package owner

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	askTTL      = time.Hour
	maxAsks     = 8
	maxCommand  = 200
	keyHintSize = 12
)

// Answers an ask ends with.
const (
	AskYes       = "yes"
	AskNo        = "no"
	AskExpired   = "expired"
	AskCancelled = "cancelled"
)

// Ask is one pending request for the owner's yes. The node holds the request and never its params:
// the verb runs on its own connection after a yes, so a recovery code reaches only its caller.
type Ask struct {
	ID        string `json:"id"` // "a-" and 8 random hex; never a counter, so an old id cannot name a new ask
	Session   string `json:"session"`
	Method    string `json:"method"`
	Command   string `json:"command"`
	Effect    string `json:"effect"`
	AskedAt   string `json:"asked_at"`
	ExpiresAt string `json:"expires_at"`
	Topic     string `json:"topic,omitempty"` // the topic a topic's chief asks for; a label, never read by a decision
}

// errGrantNeedsSignature is the answer to a yes on a release-grant ask that carries no passkey signature.
var errGrantNeedsSignature = &protocol.Error{Code: protocol.CodeFailed, Message: "a release grant is signed with the passkey, not answered yes",
	Hint: "tap Allow on its card in the page, or run op owner approve --release-grant at the console"}

// AskOutcome is how a pending ask ended; Answer is one of the Ask* constants.
type AskOutcome struct{ Answer string }

type pendingAsk struct {
	Ask
	expires time.Time
	out     chan AskOutcome // holds one outcome
	trace   string

	grantRepo string // set on a release-grant ask: the cleaned repo the grant will name
	grant     *flow  // the open proposal and challenge of the page's options call; guarded by Store.mu
}

// errAskCap is returned by BeginAsk when the node already holds the most pending asks.
var errAskCap = fmt.Errorf("this node holds %d pending asks already", maxAsks)

// SetAskHook sets what runs when an ask begins; the notifier uses it.
func (m *Store) SetAskHook(f func(Ask)) {
	m.mu.Lock()
	m.askHook = f
	m.mu.Unlock()
}

// SetAnswerHook sets what runs once an ask is answered; the session manager uses it.
func (m *Store) SetAnswerHook(f func(Ask, string)) {
	m.mu.Lock()
	m.answerHook = f
	m.mu.Unlock()
}

// askWords is the command and effect text of a held method. The command is built from the method and,
// where it names one, a flag the owner needs to see; the effect is fixed text.
func askWords(method string, params json.RawMessage, grantRepo string) (command, effect string) {
	var p struct {
		Base         string   `json:"base"`
		Key          string   `json:"key"`
		Peer         string   `json:"peer"`
		Name         string   `json:"name"`
		Command      []string `json:"command"`
		URL          string   `json:"url"`
		Secret       string   `json:"secret"`
		SecretHeader string   `json:"secret_header"`
	}
	_ = json.Unmarshal(params, &p)
	switch method {
	case "passkey.add":
		command = "op owner passkey"
		if b := printable(p.Base); b != "" {
			command += " --base " + b
		}
		effect = "lets whoever opens a link add a passkey; the chief reads the link"
	case "passkey.recovery":
		command = "op owner recovery --new"
		effect = "ends the old recovery code; the chief reads the new one"
	case "owner.allow":
		var q struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(params, &q)
		command, effect = printableLine(q.Command), "runs a sensitive command"
	case "mcp.put":
		command = "op mcp add " + printable(p.Name)
		if p.URL != "" {
			command += " --url " + printable(p.URL)
			if p.Secret != "" {
				command += " --secret " + printable(p.Secret)
				if p.SecretHeader != "" {
					command += "=header:" + printable(p.SecretHeader)
				}
			}
			effect = "registers an HTTP MCP server this node connects to"
			break
		}
		for _, w := range p.Command {
			command += " " + printable(w)
		}
		effect = "registers a program the node runs as an MCP server"
	case "mesh.leave":
		command = "op node leave"
		effect = "takes this node off the tailnet"
	case "page.link":
		command = "op page link --new"
		effect = "makes a new page key; every browser signed in with the old key is signed out"
	case "login.begin":
		if grantRepo != "" {
			command = "op owner approve --release-grant --repo " + printableLine(grantRepo)
			effect = "signs a 12-hour standing grant for up to 6 op release add of clean origin/main builds"
			break
		}
		command = "op owner login --enroll"
		effect = "starts the enrolment of a new passkey"
	default:
		command, effect = "op "+strings.ReplaceAll(method, ".", " "), "runs "+method
	}
	if len(command) > maxCommand {
		command = command[:maxCommand]
	}
	return command, effect
}

// printable keeps the visible ASCII of s, so no control character or markup-looking byte of a param
// reaches a card or a log line unchecked beyond what plain text allows.
func printable(s string) string { return keepPrintable(s, 0x21) }

// printableLine is printable that keeps single spaces, for a command line.
func printableLine(s string) string { return keepPrintable(s, 0x20) }

func keepPrintable(s string, from rune) string {
	var b strings.Builder
	for _, r := range s {
		if r >= from && r < 0x7f && r != '<' && r != '>' && r != '&' && r != '"' && r != '\'' && r != '`' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SetAskLabel sets how an ask learns its topic: f gets the asking session's name. It runs once the ask is
// allowed to begin and no decision reads its answer.
func (m *Store) SetAskLabel(f func(session string) string) {
	m.mu.Lock()
	m.askLabel = f
	m.mu.Unlock()
}

// BeginAsk opens an ask for a chief's call to method and returns the channel its outcome arrives on.
// The error is errAskCap at the cap.
func (m *Store) BeginAsk(c protocol.Caller, method string, params json.RawMessage, trace string) (Ask, <-chan AskOutcome, error) {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("authz: random: %v", err))
	}
	now := m.clock()
	var grantRepo string
	if method == "login.begin" {
		var q struct{ Kind, Repo string }
		if json.Unmarshal(params, &q) == nil && q.Kind == "release_grant" {
			var err error
			if grantRepo, err = m.resolveReleaseGrantRepo(q.Repo); err != nil {
				return Ask{}, nil, err
			}
		}
	}
	command, effect := askWords(method, params, grantRepo)
	p := &pendingAsk{expires: now.Add(askTTL), out: make(chan AskOutcome, 1), trace: trace, grantRepo: grantRepo}
	p.Ask = Ask{ID: "a-" + hex.EncodeToString(raw[:]), Session: c.Session, Method: method, Command: command, Effect: effect,
		AskedAt: now.UTC().Format(time.RFC3339), ExpiresAt: p.expires.UTC().Format(time.RFC3339)}
	m.mu.Lock()
	label := m.askLabel
	m.mu.Unlock()
	if label != nil && c.Session != "" {
		p.Topic = label(c.Session) // outside the lock: it reads the session manager
	}
	m.mu.Lock()
	if len(m.asks) >= maxAsks {
		m.mu.Unlock()
		return Ask{}, nil, errAskCap
	}
	m.asks = append(m.asks, p)
	hook := m.askHook
	m.mu.Unlock()
	m.logAsk(p, "asked", "", "info")
	go m.expireAsk(p)
	if hook != nil {
		hook(p.Ask)
	}
	return p.Ask, p.out, nil
}

// expireAsk ends the ask once the manager's clock passes its expiry.
func (m *Store) expireAsk(p *pendingAsk) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		if !m.clock().Before(p.expires) {
			m.endAsk(p.ID, AskExpired, "")
			return
		}
		if !m.askOpen(p.ID) {
			return
		}
	}
}

func (m *Store) askOpen(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.asks {
		if p.ID == id {
			return true
		}
	}
	return false
}

// take removes the ask with id and returns it, or nil.
func (m *Store) takeAsk(id string) *pendingAsk {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, p := range m.asks {
		if p.ID == id {
			m.asks = append(m.asks[:i:i], m.asks[i+1:]...)
			return p
		}
	}
	return nil
}

func (m *Store) endAsk(id, answer, door string) *pendingAsk {
	p := m.takeAsk(id)
	if p == nil {
		return nil
	}
	level := "info"
	if answer == AskExpired {
		level = "warn"
	}
	m.logAsk(p, answer, door, level) // before the waiter wakes, so a caller that sees the end finds the line
	p.out <- AskOutcome{Answer: answer}
	return p
}

// CancelAsk ends an ask whose caller went away. An id that is not pending is ignored.
func (m *Store) CancelAsk(id, status string) {
	if status == "" {
		status = AskCancelled
	}
	if p := m.takeAsk(id); p != nil {
		m.logAsk(p, status, "", "info")
	}
}

// AnswerAsk answers the ask with id. door names where the answer came from. An id that is not pending
// is protocol.CodeNotFound.
func (m *Store) AnswerAsk(id string, yes bool, door string) error {
	answer := AskNo
	if yes {
		answer = AskYes
		if m.isGrantAsk(id) {
			return errGrantNeedsSignature
		}
	}
	return m.finishAsk(id, answer, door)
}

func (m *Store) isGrantAsk(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.asks {
		if p.ID == id {
			return p.grantRepo != ""
		}
	}
	return false
}

func (m *Store) finishAsk(id, answer, door string) error {
	p := m.endAsk(id, answer, door)
	if p == nil {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "no pending ask " + id, Hint: "run: op owner approve"}
	}
	m.mu.Lock()
	hook := m.answerHook
	m.mu.Unlock()
	if hook != nil {
		hook(p.Ask, answer)
	}
	return nil
}

// Asks lists the pending asks, oldest first.
func (m *Store) Asks() []Ask {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Ask, len(m.asks))
	for i, p := range m.asks {
		out[i] = p.Ask
	}
	return out
}

func (m *Store) logAsk(p *pendingAsk, step, door, level string) {
	msg := fmt.Sprintf("ask %s %s: id %s, method %s, session %q", p.ID, step, p.ID, p.Method, p.Session)
	if door != "" {
		msg += ", door " + door
	}
	_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: level, Msg: msg, Op: "authz.ask", Status: step, Trace: p.trace, Session: p.Session})
}
