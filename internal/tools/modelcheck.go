package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	ModelsOpenAI    = "openai"
	ModelsAnthropic = "anthropic"

	// AnthropicBase is the base of Anthropic's API when a models source names none.
	AnthropicBase = "https://api.anthropic.com/v1"
	// AnthropicKeyEnv is the variable a configuration binds the key to for the anthropic list.
	AnthropicKeyEnv = "ANTHROPIC_API_KEY"

	modelCheckTimeout = 5 * time.Second
	modelListPages    = 20
	modelListMaxBytes = 4 << 20
)

// ErrInsecureModelsURL is the refusal of an anthropic list URL that would send the key in clear text.
var ErrInsecureModelsURL = errors.New("the anthropic models list needs https unless the host is loopback")

// CheckModelsURL applies the rule for a list URL that carries a key: https, or http only to a loopback host
// (127.0.0.1, ::1, localhost). An openai list sends no key, so it keeps plain http.
func CheckModelsURL(kind, base string) error {
	if kind != ModelsAnthropic || base == "" {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil {
		return ErrInsecureModelsURL
	}
	switch host := u.Hostname(); {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && (host == "127.0.0.1" || host == "::1" || host == "localhost"):
		return nil
	}
	return ErrInsecureModelsURL
}

// ModelListURL is the base URL the provider's list is read from: the source's own, else Anthropic's.
func ModelListURL(kind, base string) string {
	if base == "" && kind == ModelsAnthropic {
		return AnthropicBase
	}
	return strings.TrimRight(base, "/")
}

// ModelListed reports whether model is in the provider's list. A model matches as given, or with its first
// "/" segment removed. The error means the list could not be read; its text never holds the key, which goes
// only in the x-api-key header of the request.
func ModelListed(ctx context.Context, kind, base, key, model string) (bool, error) {
	if err := CheckModelsURL(kind, base); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, modelCheckTimeout)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	want := map[string]bool{model: true}
	if _, rest, ok := strings.Cut(model, "/"); ok && rest != "" {
		want[rest] = true
	}
	root := ModelListURL(kind, base)
	after := ""
	for page := 0; page < modelListPages; page++ {
		listURL := root + "/models"
		if kind == ModelsAnthropic {
			q := url.Values{"limit": {"1000"}}
			if after != "" {
				q.Set("after_id", after)
			}
			listURL += "?" + q.Encode()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return false, errors.New("the models URL is not valid")
		}
		if kind == ModelsAnthropic {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		resp, err := client.Do(req)
		if err != nil {
			var uerr *url.Error
			if errors.As(err, &uerr) {
				err = uerr.Err
			}
			return false, err
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, modelListMaxBytes))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Errorf("the list answered status %d", resp.StatusCode)
		}
		if rerr != nil {
			return false, rerr
		}
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return false, errors.New("the list is not a models list")
		}
		for _, m := range list.Data {
			if want[m.ID] {
				return true, nil
			}
		}
		if kind != ModelsAnthropic || !list.HasMore || list.LastID == "" {
			return false, nil
		}
		after = list.LastID
	}
	return false, nil
}
