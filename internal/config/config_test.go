package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

const valid = `{
  "listen": ":9094",
  "auth_token_env": "AUTH",
  "dedupe_window": "2m",
  "rate_limit_per_minute": 10,
  "max_alerts_per_message": 5,
  "receivers": {
    "ops-bale": {"type": "bale", "token_env": "BALE", "chat_id": 123456},
    "ops-tg":   {"type": "telegram", "token_env": "TG", "chat_id": "-100123", "api_base": "https://tg.example.com/"},
    "ops-rc":   {"type": "rocketchat", "webhook_url_env": "RC", "channel": "#alerts"}
  }
}`

var fullEnv = map[string]string{
	"AUTH": "s3cret", "BALE": "bale-token", "TG": "tg-token", "RC": "https://chat.example.com/hooks/id/tok",
}

func TestLoadValid(t *testing.T) {
	c, err := Load(strings.NewReader(valid), env(fullEnv))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":9094" || c.AuthToken != "s3cret" || c.DedupeWindow != 2*time.Minute ||
		c.RateLimitPerMinute != 10 || c.MaxAlertsPerMessage != 5 {
		t.Fatalf("unexpected settings: %+v", c)
	}
	if len(c.Receivers) != 3 || c.Receivers[0].Name != "ops-bale" || c.Receivers[1].Name != "ops-rc" || c.Receivers[2].Name != "ops-tg" {
		t.Fatalf("receivers not sorted by name: %+v", c.Receivers)
	}
	bale, rc, tg := c.Receivers[0], c.Receivers[1], c.Receivers[2]
	if bale.ChatID != "123456" || bale.APIBase != DefaultBaleBase || bale.Token != "bale-token" {
		t.Errorf("bale: %+v", bale)
	}
	if tg.ChatID != "-100123" || tg.APIBase != "https://tg.example.com" {
		t.Errorf("telegram (trailing slash must be trimmed): %+v", tg)
	}
	if rc.WebhookURL != fullEnv["RC"] || rc.Channel != "#alerts" {
		t.Errorf("rocketchat: %+v", rc)
	}
}

func TestDefaults(t *testing.T) {
	in := `{"receivers":{"a":{"type":"telegram","token_env":"TG","chat_id":"1"}}}`
	c, err := Load(strings.NewReader(in), env(fullEnv))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:9094" {
		t.Errorf("default listener must be loopback, got %s", c.Listen)
	}
	if c.DedupeWindow != time.Minute || c.RateLimitPerMinute != 30 || c.MaxAlertsPerMessage != 10 || c.AuthToken != "" {
		t.Errorf("defaults: %+v", c)
	}
	if c.Receivers[0].APIBase != DefaultTelegramBase {
		t.Errorf("telegram base: %s", c.Receivers[0].APIBase)
	}
}

func TestExplicitZeroDisables(t *testing.T) {
	in := `{"dedupe_window":"0s","rate_limit_per_minute":0,"receivers":{"a":{"type":"telegram","token_env":"TG","chat_id":"1"}}}`
	c, err := Load(strings.NewReader(in), env(fullEnv))
	if err != nil {
		t.Fatal(err)
	}
	if c.DedupeWindow != 0 || c.RateLimitPerMinute != 0 {
		t.Fatalf("explicit zero must disable, got %+v", c)
	}
}

func TestLoadErrors(t *testing.T) {
	tg := `"type":"telegram","token_env":"TG","chat_id":"1"`
	cases := []struct {
		name, in, want string
		env            map[string]string
	}{
		{"unknown field", `{"listn":":1","receivers":{"a":{` + tg + `}}}`, "unknown field", fullEnv},
		{"no receivers", `{"receivers":{}}`, "at least one receiver", fullEnv},
		{"bad json", `{`, "config:", fullEnv},
		{"missing token env value", `{"receivers":{"a":{` + tg + `}}}`, "TG (token_env) is empty", map[string]string{}},
		{"auth env unset", `{"auth_token_env":"AUTH","receivers":{"a":{` + tg + `}}}`, "refusing to start", map[string]string{"TG": "x"}},
		{"bad receiver name", `{"receivers":{"a b":{` + tg + `}}}`, "name must be", fullEnv},
		{"slash in name", `{"receivers":{"a/b":{` + tg + `}}}`, "name must be", fullEnv},
		{"missing type", `{"receivers":{"a":{"token_env":"TG","chat_id":"1"}}}`, "type is required", fullEnv},
		{"unknown type", `{"receivers":{"a":{"type":"slack"}}}`, "unknown type", fullEnv},
		{"telegram without chat", `{"receivers":{"a":{"type":"telegram","token_env":"TG"}}}`, "chat_id is required", fullEnv},
		{"telegram with webhook field", `{"receivers":{"a":{` + tg + `,"channel":"#x"}}}`, "only apply to type", fullEnv},
		{"rocketchat with token", `{"receivers":{"a":{"type":"rocketchat","webhook_url_env":"RC","token_env":"TG"}}}`, "only apply to types", fullEnv},
		{"rocketchat bad url", `{"receivers":{"a":{"type":"rocketchat","webhook_url_env":"RC"}}}`, "must start with http", map[string]string{"RC": "ftp://x/hooks/secret"}},
		{"bad api base", `{"receivers":{"a":{` + tg + `,"api_base":"api.telegram.org"}}}`, "api_base", fullEnv},
		{"bad duration", `{"dedupe_window":"soon","receivers":{"a":{` + tg + `}}}`, "dedupe_window", fullEnv},
		{"negative rate", `{"rate_limit_per_minute":-1,"receivers":{"a":{` + tg + `}}}`, "rate_limit_per_minute", fullEnv},
		{"zero max alerts", `{"max_alerts_per_message":0,"receivers":{"a":{` + tg + `}}}`, "max_alerts_per_message", fullEnv},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(strings.NewReader(tc.in), env(tc.env))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestErrorsNeverEchoSecrets(t *testing.T) {
	in := `{"receivers":{"a":{"type":"rocketchat","webhook_url_env":"RC"}}}`
	_, err := Load(strings.NewReader(in), env(map[string]string{"RC": "ftp://chat.example.com/hooks/SUPERSECRET"}))
	if err == nil || strings.Contains(err.Error(), "SUPERSECRET") {
		t.Fatalf("error must not contain the secret: %v", err)
	}
}
