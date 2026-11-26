// Package notify delivers a text message to a chat service.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/config"
)

// Notifier sends one text message.
type Notifier interface {
	Send(ctx context.Context, text string) error
}

// New builds the notifier for a receiver.
func New(r config.Receiver, client *http.Client) (Notifier, error) {
	switch r.Type {
	case config.TypeTelegram, config.TypeBale:
		return &botAPI{
			client:   client,
			name:     r.Type,
			endpoint: r.APIBase + "/bot" + r.Token + "/sendMessage",
			chatID:   chatID(r.ChatID),
			secrets:  []string{r.Token},
		}, nil
	case config.TypeRocketChat:
		secrets := []string{r.WebhookURL}
		if u, err := url.Parse(r.WebhookURL); err == nil && len(u.Path) > 1 {
			secrets = append(secrets, u.Path, strings.TrimPrefix(u.Path, "/hooks/"))
		}
		return &rocketChat{client: client, url: r.WebhookURL, channel: r.Channel, secrets: secrets}, nil
	default:
		return nil, fmt.Errorf("unknown receiver type %q", r.Type)
	}
}

// chatID returns a number when the ID is numeric and a string otherwise
// (for example "@channelname").
func chatID(s string) any {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	return s
}

// post sends a JSON body and returns the status and the first 4 KiB of the
// response. Errors never contain the request URL, which holds the secret.
func post(ctx context.Context, c *http.Client, target string, body any, secrets []string) (int, []byte, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(buf))
	if err != nil {
		return 0, nil, errors.New(redact(err.Error(), secrets))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, nil, errors.New(redact(err.Error(), secrets))
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, data, nil
}

func redact(s string, secrets []string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

func snippet(b []byte, secrets []string) string {
	s := redact(strings.Join(strings.Fields(string(b)), " "), secrets)
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// botAPI speaks the Telegram-style sendMessage method, which Bale also
// implements.
type botAPI struct {
	client   *http.Client
	name     string
	endpoint string
	chatID   any
	secrets  []string
}

func (b *botAPI) Send(ctx context.Context, text string) error {
	status, data, err := post(ctx, b.client, b.endpoint, map[string]any{
		"chat_id":                  b.chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	}, b.secrets)
	if err != nil {
		return fmt.Errorf("%s: %w", b.name, err)
	}
	if status < 200 || status > 299 {
		return fmt.Errorf("%s: HTTP %d: %s", b.name, status, snippet(data, b.secrets))
	}
	var reply struct {
		OK          *bool  `json:"ok"`
		Description string `json:"description"`
	}
	if json.Unmarshal(data, &reply) == nil && reply.OK != nil && !*reply.OK {
		return fmt.Errorf("%s: API refused the message: %s", b.name, snippet([]byte(reply.Description), b.secrets))
	}
	return nil
}

type rocketChat struct {
	client  *http.Client
	url     string
	channel string
	secrets []string
}

func (r *rocketChat) Send(ctx context.Context, text string) error {
	body := map[string]any{"text": text}
	if r.channel != "" {
		body["channel"] = r.channel
	}
	status, data, err := post(ctx, r.client, r.url, body, r.secrets)
	if err != nil {
		return fmt.Errorf("rocketchat: %w", err)
	}
	if status < 200 || status > 299 {
		return fmt.Errorf("rocketchat: HTTP %d: %s", status, snippet(data, r.secrets))
	}
	var reply struct {
		Success *bool `json:"success"`
	}
	if json.Unmarshal(data, &reply) == nil && reply.Success != nil && !*reply.Success {
		return fmt.Errorf("rocketchat: webhook reported failure: %s", snippet(data, r.secrets))
	}
	return nil
}
