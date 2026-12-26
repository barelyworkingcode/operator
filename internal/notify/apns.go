package notify

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/secret"
)

const (
	apnsKeySecret   = "apns-key"
	apnsTopic       = "com.barelyworkingcode.operator"
	apnsTimeout     = 10 * time.Second
	apnsMaxAnswer   = 64 << 10
	apnsMaxTitle    = 80
	apnsMaxBody     = 500
	apnsTokenMaxAge = 50 * time.Minute // Apple refuses a new provider token more often than every 20 minutes
	apnsProduction  = "https://api.push.apple.com"
	apnsSandbox     = "https://api.sandbox.push.apple.com"
)

var apnsID = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// validAPNs checks the apns_ keys: the two ids go together, and the URL follows the pushover_url rule.
func (c Config) validAPNs() error {
	if c.ApnsKeyID == "" && c.ApnsTeamID == "" && c.ApnsURL == "" {
		return nil
	}
	if c.ApnsKeyID == "" || c.ApnsTeamID == "" {
		return errors.New("apns_key_id and apns_team_id go together; set both to turn APNs on")
	}
	for k, v := range map[string]string{"apns_key_id": c.ApnsKeyID, "apns_team_id": c.ApnsTeamID} {
		if !apnsID.MatchString(v) {
			return fmt.Errorf("%s %q is not 10 characters of A-Z and 0-9", k, v)
		}
	}
	if c.ApnsURL != "" {
		return validURL("apns_url", c.ApnsURL, apnsProduction)
	}
	return nil
}

// withAPNs wraps base so every notification also goes to each registered iPhone.
func withAPNs(base Notifier, cfg Config, store secret.Store, pushes func() ([]owner.AppPush, error), prune func(owner.AppPush, string)) (Notifier, error) {
	a := &apns{cfg: cfg, store: store, pushes: pushes, prune: prune, now: time.Now, client: &http.Client{
		Timeout:       apnsTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if _, err := a.signingKey(); err != nil {
		return nil, err
	}
	return a.wrap(base), nil
}

type apns struct {
	cfg    Config
	store  secret.Store
	pushes func() ([]owner.AppPush, error)
	prune  func(owner.AppPush, string)
	now    func() time.Time
	client *http.Client

	mu    sync.Mutex
	jwt   string
	jwtAt time.Time
}

type apnsNotifier struct {
	base Notifier
	a    *apns
}

func (a *apns) wrap(base Notifier) Notifier { return apnsNotifier{base: base, a: a} }

func (n apnsNotifier) Kind() string { return n.base.Kind() + "+apns" }

func (n apnsNotifier) Send(ctx context.Context, note Notification) error {
	_, err := n.SendCount(ctx, note)
	return err
}

// SendCount is Send that also returns how many registrations Apple answered 200.
func (n apnsNotifier) SendCount(ctx context.Context, note Notification) (int, error) {
	errs := []error{n.base.Send(ctx, note)}
	if n.a.pushes == nil {
		return 0, errors.Join(errs...)
	}
	regs, err := n.a.pushes()
	if err != nil {
		return 0, errors.Join(append(errs, fmt.Errorf("apns: cannot read the registrations: %v", err))...)
	}
	accepted := 0
	for _, r := range regs {
		err := n.a.send(ctx, r, note)
		var g apnsGone
		if errors.As(err, &g) && n.a.prune != nil {
			n.a.prune(r, string(g))
		} else if err != nil {
			errs = append(errs, fmt.Errorf("push %s (%s): %w", r.ID, r.Label, err))
		} else {
			accepted++
		}
	}
	return accepted, errors.Join(errs...)
}

// apnsGone is Apple's reason for a token it will never accept again.
type apnsGone string

func (g apnsGone) Error() string { return "apns: " + string(g) + " (token retired)" }

// signingKey reads and parses the apns-key secret.
func (a *apns) signingKey() (*ecdsa.PrivateKey, error) {
	text, err := a.store.Get(apnsKeySecret)
	if errors.Is(err, secret.ErrNotFound) {
		return nil, &BuildError{Message: `the apns notifier needs the secret "apns-key"`, Hint: "run: op secret add apns-key"}
	}
	if err != nil {
		return nil, &BuildError{Message: "cannot read the secret store", Hint: "check the permissions of ~/.op"}
	}
	bad := &BuildError{Message: "apns-key is not an Apple .p8 key (PKCS#8 P-256)", Hint: "run: op secret add apns-key --replace < AuthKey_<KEYID>.p8"}
	block, _ := pem.Decode([]byte(text))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, bad
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	ec, ok := k.(*ecdsa.PrivateKey)
	if err != nil || !ok || ec.Curve.Params().Name != "P-256" {
		return nil, bad
	}
	return ec, nil
}

// token is the provider token, re-signed after apnsTokenMaxAge.
func (a *apns) token() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.jwt != "" && now.Sub(a.jwtAt) < apnsTokenMaxAge {
		return a.jwt, nil
	}
	key, err := a.signingKey()
	if err != nil {
		return "", errors.New("apns: " + err.Error() + "; " + err.(*BuildError).Hint)
	}
	enc := base64.RawURLEncoding
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": a.cfg.ApnsKeyID})
	claims, _ := json.Marshal(map[string]any{"iss": a.cfg.ApnsTeamID, "iat": now.Unix()})
	signing := enc.EncodeToString(head) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", errors.New("apns: cannot sign the provider token")
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	a.jwt, a.jwtAt = signing+"."+enc.EncodeToString(sig), now
	return a.jwt, nil
}

// apnsPhrase is the fallback body when a notification carries no text.
func apnsPhrase(class string) string {
	switch class {
	case ClassQuestion:
		return "A question waits for you"
	case ClassAttention:
		return "A session needs you"
	case ClassBroken:
		return "Something stopped"
	}
	return "New message from op"
}

func (a *apns) endpoint(env string) string {
	switch {
	case a.cfg.ApnsURL != "":
		return a.cfg.ApnsURL
	case env == "sandbox":
		return apnsSandbox
	}
	return apnsProduction
}

// deviceURL appends the device path to the endpoint's own path, so a base path stays and a query or fragment cannot swallow it.
func (a *apns) deviceURL(r owner.AppPush) string {
	u, err := url.Parse(a.endpoint(r.Env))
	if err != nil {
		return a.endpoint(r.Env)
	}
	u.Fragment = ""
	return u.JoinPath("3", "device", r.Token).String()
}

func (a *apns) send(ctx context.Context, r owner.AppPush, n Notification) error {
	jwt, err := a.token()
	if err != nil {
		return err
	}
	title := truncRunes(pushTitle(n), apnsMaxTitle)
	alertBody := truncRunes(strings.TrimSpace(n.Text), apnsMaxBody)
	if alertBody == "" {
		alertBody = apnsPhrase(n.Class)
	}
	body, _ := json.Marshal(map[string]any{"aps": map[string]any{
		"alert": map[string]string{"title": title, "body": alertBody},
		"sound": "default",
	}})
	ctx, cancel := context.WithTimeout(ctx, apnsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.deviceURL(r), strings.NewReader(string(body)))
	if err != nil {
		return errors.New("apns: cannot build the request")
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", apnsTopic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("content-type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("apns: send failed: %v", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, apnsMaxAnswer))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var why struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(answer, &why)
	if why.Reason == "" {
		why.Reason = "refused"
	}
	if resp.StatusCode == http.StatusGone || why.Reason == "BadDeviceToken" {
		return apnsGone(why.Reason)
	}
	return fmt.Errorf("apns: %s (HTTP %d)", why.Reason, resp.StatusCode)
}
