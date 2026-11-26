// Package config loads and validates the bridge configuration.
//
// The JSON file never holds secrets. It names environment variables
// (token_env, webhook_url_env, auth_token_env) and the values are read from
// the environment at load time.
package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Receiver types.
const (
	TypeTelegram   = "telegram"
	TypeBale       = "bale"
	TypeRocketChat = "rocketchat"
)

// Default API base URLs for the bot-API receivers.
const (
	DefaultTelegramBase = "https://api.telegram.org"
	DefaultBaleBase     = "https://tapi.bale.ai"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Receiver is one chat destination, addressed as /alert/<name>.
type Receiver struct {
	Name    string
	Type    string
	ChatID  string // telegram, bale
	APIBase string // telegram, bale
	Channel string // rocketchat, optional

	// Secrets resolved from the environment.
	Token      string // telegram, bale
	WebhookURL string // rocketchat
}

// Config is the validated configuration.
type Config struct {
	Listen              string
	AuthToken           string // empty means authentication is disabled
	DedupeWindow        time.Duration
	RateLimitPerMinute  int // 0 means unlimited
	MaxAlertsPerMessage int
	Receivers           []Receiver // sorted by name
}

// flexString accepts a JSON string or number, so chat IDs can be written
// either way.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = flexString(v)
		return nil
	}
	*f = flexString(s)
	return nil
}

type rawReceiver struct {
	Type          string     `json:"type"`
	TokenEnv      string     `json:"token_env"`
	ChatID        flexString `json:"chat_id"`
	APIBase       string     `json:"api_base"`
	WebhookURLEnv string     `json:"webhook_url_env"`
	Channel       string     `json:"channel"`
}

type rawConfig struct {
	Listen              string                 `json:"listen"`
	AuthTokenEnv        string                 `json:"auth_token_env"`
	DedupeWindow        *string                `json:"dedupe_window"`
	RateLimitPerMinute  *int                   `json:"rate_limit_per_minute"`
	MaxAlertsPerMessage *int                   `json:"max_alerts_per_message"`
	Receivers           map[string]rawReceiver `json:"receivers"`
}

// Load reads JSON from r, applies defaults, resolves environment variables
// through getenv and validates everything. Unknown fields are an error so
// typos do not silently disable a setting.
func Load(r io.Reader, getenv func(string) string) (*Config, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var raw rawConfig
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}

	c := &Config{
		Listen:              raw.Listen,
		DedupeWindow:        time.Minute,
		RateLimitPerMinute:  30,
		MaxAlertsPerMessage: 10,
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:9094"
	}
	if raw.DedupeWindow != nil {
		d, err := time.ParseDuration(*raw.DedupeWindow)
		if err != nil || d < 0 {
			return nil, fmt.Errorf("config: dedupe_window %q is not a duration such as \"1m\" or \"0s\"", *raw.DedupeWindow)
		}
		c.DedupeWindow = d
	}
	if raw.RateLimitPerMinute != nil {
		if *raw.RateLimitPerMinute < 0 {
			return nil, fmt.Errorf("config: rate_limit_per_minute must be 0 (unlimited) or more")
		}
		c.RateLimitPerMinute = *raw.RateLimitPerMinute
	}
	if raw.MaxAlertsPerMessage != nil {
		if *raw.MaxAlertsPerMessage < 1 {
			return nil, fmt.Errorf("config: max_alerts_per_message must be at least 1")
		}
		c.MaxAlertsPerMessage = *raw.MaxAlertsPerMessage
	}
	if raw.AuthTokenEnv != "" {
		c.AuthToken = getenv(raw.AuthTokenEnv)
		if c.AuthToken == "" {
			return nil, fmt.Errorf("config: auth_token_env names %s, which is empty or unset (refusing to start without the authentication you asked for)", raw.AuthTokenEnv)
		}
	}

	if len(raw.Receivers) == 0 {
		return nil, fmt.Errorf("config: at least one receiver is required")
	}
	names := make([]string, 0, len(raw.Receivers))
	for n := range raw.Receivers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		rc, err := buildReceiver(name, raw.Receivers[name], getenv)
		if err != nil {
			return nil, err
		}
		c.Receivers = append(c.Receivers, rc)
	}
	return c, nil
}

func buildReceiver(name string, r rawReceiver, getenv func(string) string) (Receiver, error) {
	fail := func(format string, a ...any) (Receiver, error) {
		return Receiver{}, fmt.Errorf("config: receiver %q: %s", name, fmt.Sprintf(format, a...))
	}
	if !nameRE.MatchString(name) {
		return fail("name must be 1-64 characters of letters, digits, '-' or '_' (it becomes part of the URL)")
	}
	out := Receiver{Name: name, Type: r.Type}

	switch r.Type {
	case TypeTelegram, TypeBale:
		if r.WebhookURLEnv != "" || r.Channel != "" {
			return fail("webhook_url_env and channel only apply to type %q", TypeRocketChat)
		}
		if r.TokenEnv == "" {
			return fail("token_env is required")
		}
		if r.ChatID == "" {
			return fail("chat_id is required")
		}
		out.Token = getenv(r.TokenEnv)
		if out.Token == "" {
			return fail("environment variable %s (token_env) is empty or unset", r.TokenEnv)
		}
		out.ChatID = string(r.ChatID)
		out.APIBase = r.APIBase
		if out.APIBase == "" {
			out.APIBase = DefaultTelegramBase
			if r.Type == TypeBale {
				out.APIBase = DefaultBaleBase
			}
		}
		out.APIBase = strings.TrimRight(out.APIBase, "/")
		if err := checkURL(out.APIBase); err != nil {
			return fail("api_base: %v", err)
		}
	case TypeRocketChat:
		if r.TokenEnv != "" || r.ChatID != "" || r.APIBase != "" {
			return fail("token_env, chat_id and api_base only apply to types %q and %q", TypeTelegram, TypeBale)
		}
		if r.WebhookURLEnv == "" {
			return fail("webhook_url_env is required")
		}
		out.WebhookURL = getenv(r.WebhookURLEnv)
		if out.WebhookURL == "" {
			return fail("environment variable %s (webhook_url_env) is empty or unset", r.WebhookURLEnv)
		}
		if err := checkURL(out.WebhookURL); err != nil {
			return fail("%s: %v", r.WebhookURLEnv, err)
		}
		out.Channel = r.Channel
	case "":
		return fail("type is required (telegram, bale or rocketchat)")
	default:
		return fail("unknown type %q (use telegram, bale or rocketchat)", r.Type)
	}
	return out, nil
}

// checkURL never echoes the value back, because it may contain a secret.
func checkURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("must start with http:// or https://")
	}
	if u.Host == "" {
		return fmt.Errorf("has no host")
	}
	return nil
}
