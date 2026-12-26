package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/secret"
)

const (
	DefaultPushoverURL = "https://api.pushover.net/1/messages.json"

	pushoverTokenSecret = "pushover-token"
	pushoverUserSecret  = "pushover-user"
	pushoverTimeout     = 10 * time.Second
	pushoverMaxAnswer   = 64 << 10
	maxTitle            = 250
	maxPushMessage      = 1024
)

// ValidPushoverURL accepts https, or http to a loopback address: the POST body carries both secrets.
func ValidPushoverURL(raw string) error { return validURL("pushover_url", raw, DefaultPushoverURL) }

// validURL is the rule of the notifier URL keys: https, or http to this machine only.
func validURL(key, raw, example string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s %q is not a URL such as %s", key, raw, example)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if ip, err := netip.ParseAddr(u.Hostname()); (err == nil && ip.IsLoopback()) || u.Hostname() == "localhost" {
			return nil
		}
		return fmt.Errorf("%s %q would send the token in clear; use https unless the host is this machine", key, raw)
	}
	return fmt.Errorf("%s %q must use https", key, raw)
}

// pushover reads both secrets at each send, so op secret add --replace takes effect at the next one.
type pushover struct {
	url      string
	store    secret.Store
	pageBase func() string
	device   string
	client   *http.Client
}

func newPushover(cfg Config, store secret.Store, pageBase func() string) (Notifier, error) {
	target := cfg.PushoverURL
	if target == "" {
		target = DefaultPushoverURL
	}
	if err := ValidPushoverURL(target); err != nil {
		return nil, &BuildError{Message: err.Error(), Hint: "fix ~/.op/notify.json"}
	}
	list, err := store.List()
	if err != nil {
		return nil, &BuildError{Message: fmt.Sprintf("cannot read the secret store: %v", err), Hint: "check the permissions of ~/.op"}
	}
	have := map[string]bool{}
	for _, s := range list {
		have[s.Name] = true
	}
	for _, name := range []string{pushoverTokenSecret, pushoverUserSecret} {
		if !have[name] {
			return nil, &BuildError{Message: fmt.Sprintf("the pushover notifier needs the secret %q", name), Hint: "run: op secret add " + name}
		}
	}
	return &pushover{
		url:      target,
		store:    store,
		pageBase: pageBase,
		device:   cfg.Device,
		client: &http.Client{
			Timeout:       pushoverTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (*pushover) Kind() string { return KindPushover }

func (p *pushover) Send(ctx context.Context, n Notification) error {
	token, err := p.store.Get(pushoverTokenSecret)
	if err != nil {
		return secretReadError(pushoverTokenSecret, err)
	}
	user, err := p.store.Get(pushoverUserSecret)
	if err != nil {
		return secretReadError(pushoverUserSecret, err)
	}
	scrub := func(s string) string {
		vals := []string{token, user}
		if len(user) > len(token) {
			vals = []string{user, token}
		}
		for _, v := range vals {
			if v != "" {
				s = strings.ReplaceAll(s, v, "***")
			}
		}
		return s
	}
	form := url.Values{
		"token":     {token},
		"user":      {user},
		"title":     {truncRunes(pushTitle(n), maxTitle)},
		"message":   {pushBody(n)},
		"html":      {"1"},
		"timestamp": {strconv.FormatInt(n.Time.Unix(), 10)},
	}
	if p.device != "" {
		form.Set("device", p.device)
	}
	styleFor(n.Class, form)
	if link := pageLink(p.pageBase, n); link != "" {
		form.Set("url", link)
		form.Set("url_title", "Open")
		if n.Class == ClassQuestion {
			form.Set("url_title", "Answer")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, pushoverTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, strings.NewReader(form.Encode()))
	if err != nil {
		host := "an unparsable URL"
		if u, perr := url.Parse(p.url); perr == nil {
			host = u.Scheme + "://" + u.Host
		}
		return fmt.Errorf("cannot build the pushover request to %s", host)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return errors.New(scrub(fmt.Sprintf("pushover send failed: %v", err)))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, pushoverMaxAnswer))
	var answer struct {
		Status int      `json:"status"`
		Errors []string `json:"errors"`
	}
	_ = json.Unmarshal(body, &answer)
	if resp.StatusCode/100 == 2 && answer.Status == 1 {
		return nil
	}
	if len(answer.Errors) > 0 {
		return errors.New(scrub("pushover: " + strings.Join(answer.Errors, "; ")))
	}
	return fmt.Errorf("pushover answered HTTP %d without status 1", resp.StatusCode)
}

// styleFor sets priority, sound and ttl for a class. Priority 2 is never used: it needs retry,
// expire and a receipt cancel, and nothing here learns that the cause is gone.
func styleFor(class string, form url.Values) {
	switch class {
	case ClassQuestion:
		form.Set("priority", "1")
		form.Set("sound", "bugle")
	case ClassBroken:
		form.Set("priority", "1")
		form.Set("sound", "falling")
	case ClassEpic:
		form.Set("priority", "0")
		form.Set("sound", "cosmic")
		form.Set("ttl", "86400")
	case ClassMessage:
		form.Set("priority", "0")
		form.Set("ttl", "86400")
	case ClassAttention:
		form.Set("priority", "0")
	}
}

// pushTitle is "[<node>] <class>: <session>", "[<node>] <class>" when no session is involved, or
// "[<node>] test" for a test. The body carries the detail, so the title never repeats it.
func pushTitle(n Notification) string {
	node := n.Node
	if node == "" {
		node = "op"
	}
	switch {
	case n.State == StateTest:
		return "[" + node + "] test"
	case n.State == StateDown:
		return "[" + node + "] broken: node down"
	case n.Session == "":
		return "[" + node + "] " + n.Class
	}
	return "[" + node + "] " + n.Class + ": " + n.Session
}

// pushBody is the message, in Pushover's html subset (html=1). It leads with a bold line that says what
// happened and adds what the title lacks: the cause, the ask, or the next step. Free text is escaped and
// cut on whole characters, so a "<" in it is never read as a tag and an entity is never split.
func pushBody(n Notification) string {
	var head, rest string
	target := n.Node + "/" + n.Session + " "
	switch {
	case n.State == StateTest:
		head, rest = "Push works", "Sent by "+n.Node+"."
	case n.State == StateDown:
		head, rest = "Stopped answering", "Its sessions cannot reach you until it is back."
	case n.Class == ClassQuestion && n.State != StateMessage:
		head, rest = "Asks a question", "Answer in the session."
	case n.Class == ClassQuestion:
		head = "Asks to run"
		rest = strings.Replace(strings.TrimPrefix(n.Text, target+"asks to run "), ". ", "\n", 1)
	case n.Class == ClassAttention:
		head, rest = "Needs you", "Reply in the session."
	case n.Class == ClassBroken:
		head, rest = strings.TrimPrefix(n.Text, target), "Check the session."
	default:
		return htmlCut(n.Text, maxPushMessage)
	}
	if r, size := utf8.DecodeRuneInString(head); unicode.IsLower(r) {
		head = string(unicode.ToUpper(r)) + head[size:]
	}
	return "<b>" + htmlCut(head, 200) + "</b>\n" + htmlCut(rest, maxPushMessage-210)
}

// htmlEscaper escapes what the html subset reads as markup; quotes pass through, since Pushover may not decode numeric entities.
var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// htmlCut escapes s for html=1 and keeps whole characters within max runes of output.
func htmlCut(s string, max int) string {
	var b strings.Builder
	used := 0
	for _, r := range s {
		piece := htmlEscaper.Replace(string(r))
		if n := utf8.RuneCountInString(piece); used+n > max {
			break
		} else {
			used += n
		}
		b.WriteString(piece)
	}
	return b.String()
}

// truncRunes cuts s to at most max runes.
func truncRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// pageLink is the page's address for the notification, read at each send so op page link
// takes effect at the next one. It holds no key: the device's cookie signs in.
func pageLink(pageBase func() string, n Notification) string {
	if pageBase == nil {
		return ""
	}
	base := pageBase()
	if base == "" {
		return ""
	}
	if n.Session == "" {
		return base + "/"
	}
	return base + "/#s=" + url.PathEscape(n.Node) + "/" + url.PathEscape(n.Session)
}

func secretReadError(name string, err error) error {
	if errors.Is(err, secret.ErrNotFound) {
		return fmt.Errorf("the secret %q is gone; run: op secret add %s", name, name)
	}
	return fmt.Errorf("cannot read the secret %q from the store", name)
}
