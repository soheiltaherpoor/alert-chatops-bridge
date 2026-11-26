package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/config"
)

type captured struct {
	path string
	ct   string
	body map[string]any
}

func fakeAPI(t *testing.T, status int, reply string) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.path = r.URL.Path
		c.ct = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &c.body)
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

func newNotifier(t *testing.T, r config.Receiver) Notifier {
	t.Helper()
	n, err := New(r, &http.Client{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTelegramAndBaleRequestShape(t *testing.T) {
	for _, typ := range []string{config.TypeTelegram, config.TypeBale} {
		t.Run(typ, func(t *testing.T) {
			srv, got := fakeAPI(t, 200, `{"ok":true,"result":{}}`)
			n := newNotifier(t, config.Receiver{Type: typ, APIBase: srv.URL, Token: "123:ABC", ChatID: "-100500"})
			if err := n.Send(context.Background(), "hello 🔥"); err != nil {
				t.Fatal(err)
			}
			if got.path != "/bot123:ABC/sendMessage" || got.ct != "application/json" {
				t.Errorf("path %q, content-type %q", got.path, got.ct)
			}
			if got.body["text"] != "hello 🔥" || got.body["disable_web_page_preview"] != true {
				t.Errorf("body: %v", got.body)
			}
			if id, ok := got.body["chat_id"].(float64); !ok || id != -100500 {
				t.Errorf("numeric chat IDs must be sent as numbers, got %#v", got.body["chat_id"])
			}
		})
	}
}

func TestChannelUsernameIsSentAsString(t *testing.T) {
	srv, got := fakeAPI(t, 200, `{"ok":true}`)
	n := newNotifier(t, config.Receiver{Type: config.TypeTelegram, APIBase: srv.URL, Token: "t", ChatID: "@mychannel"})
	if err := n.Send(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if got.body["chat_id"] != "@mychannel" {
		t.Fatalf("got %#v", got.body["chat_id"])
	}
}

func TestBotAPIErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		reply  string
		want   string
	}{
		{"http 400", 400, `{"ok":false,"description":"Bad Request: chat not found"}`, "HTTP 400"},
		{"http 429", 429, `{"ok":false,"description":"Too Many Requests: retry after 5"}`, "HTTP 429"},
		{"http 200 but not ok", 200, `{"ok":false,"description":"chat not found"}`, "API refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := fakeAPI(t, tc.status, tc.reply)
			n := newNotifier(t, config.Receiver{Type: config.TypeBale, APIBase: srv.URL, Token: "t", ChatID: "1"})
			err := n.Send(context.Background(), "x")
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "bale") {
				t.Fatalf("got %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestTokenNeverLeaksIntoErrors(t *testing.T) {
	const token = "987654:SECRET-TOKEN-VALUE"

	t.Run("connection refused", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		base := srv.URL
		srv.Close() // nothing listens any more
		n := newNotifier(t, config.Receiver{Type: config.TypeTelegram, APIBase: base, Token: token, ChatID: "1"})
		err := n.Send(context.Background(), "x")
		if err == nil || strings.Contains(err.Error(), "SECRET-TOKEN-VALUE") {
			t.Fatalf("error must exist and not contain the token: %v", err)
		}
	})

	t.Run("server echoes the token", func(t *testing.T) {
		srv, _ := fakeAPI(t, 500, `upstream said: bad token `+token)
		n := newNotifier(t, config.Receiver{Type: config.TypeTelegram, APIBase: srv.URL, Token: token, ChatID: "1"})
		err := n.Send(context.Background(), "x")
		if err == nil || strings.Contains(err.Error(), "SECRET-TOKEN-VALUE") || !strings.Contains(err.Error(), "***") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Drain the body first: the server only notices a client disconnect after that.
			io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}))
		defer srv.Close()
		n := newNotifier(t, config.Receiver{Type: config.TypeTelegram, APIBase: srv.URL, Token: token, ChatID: "1"})
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		err := n.Send(ctx, "x")
		if err == nil || strings.Contains(err.Error(), "SECRET-TOKEN-VALUE") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestRocketChat(t *testing.T) {
	srv, got := fakeAPI(t, 200, `{"success":true}`)
	hook := srv.URL + "/hooks/abc123/TOPSECRETTOKEN"
	n := newNotifier(t, config.Receiver{Type: config.TypeRocketChat, WebhookURL: hook, Channel: "#alerts"})
	if err := n.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if got.path != "/hooks/abc123/TOPSECRETTOKEN" || got.body["text"] != "hi" || got.body["channel"] != "#alerts" {
		t.Fatalf("path %q body %v", got.path, got.body)
	}

	// Without a channel the field must be absent so the webhook's own default applies.
	srv2, got2 := fakeAPI(t, 200, `{"success":true}`)
	n2 := newNotifier(t, config.Receiver{Type: config.TypeRocketChat, WebhookURL: srv2.URL + "/hooks/a/b"})
	if err := n2.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if _, has := got2.body["channel"]; has {
		t.Errorf("channel must be omitted: %v", got2.body)
	}
}

func TestRocketChatErrorsRedactWebhook(t *testing.T) {
	srv, _ := fakeAPI(t, 400, `{"success":false,"error":"invalid hook /hooks/abc123/TOPSECRETTOKEN"}`)
	n := newNotifier(t, config.Receiver{Type: config.TypeRocketChat, WebhookURL: srv.URL + "/hooks/abc123/TOPSECRETTOKEN"})
	err := n.Send(context.Background(), "x")
	if err == nil || strings.Contains(err.Error(), "TOPSECRETTOKEN") || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("got %v", err)
	}

	base := httptest.NewServer(http.NotFoundHandler())
	url := base.URL + "/hooks/abc123/TOPSECRETTOKEN"
	base.Close()
	n = newNotifier(t, config.Receiver{Type: config.TypeRocketChat, WebhookURL: url})
	if err := n.Send(context.Background(), "x"); err == nil || strings.Contains(err.Error(), "TOPSECRETTOKEN") {
		t.Fatalf("got %v", err)
	}
}

func TestRocketChatSuccessFalse(t *testing.T) {
	srv, _ := fakeAPI(t, 200, `{"success":false}`)
	n := newNotifier(t, config.Receiver{Type: config.TypeRocketChat, WebhookURL: srv.URL + "/hooks/a/b"})
	if err := n.Send(context.Background(), "x"); err == nil {
		t.Fatal("success:false must be an error")
	}
}

func TestUnknownType(t *testing.T) {
	if _, err := New(config.Receiver{Type: "slack"}, http.DefaultClient); err == nil {
		t.Fatal("expected error")
	}
}
