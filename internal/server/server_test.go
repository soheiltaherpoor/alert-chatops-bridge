package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeNotifier struct {
	mu    sync.Mutex
	texts []string
	err   error
}

func (f *fakeNotifier) Send(_ context.Context, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.texts = append(f.texts, text)
	return nil
}

func (f *fakeNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.texts)
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func payload(name string) string {
	return `{"version":"4","groupKey":"k","status":"firing","groupLabels":{"alertname":"` + name + `"},
	"commonLabels":{"alertname":"` + name + `"},
	"alerts":[{"status":"firing","labels":{"alertname":"` + name + `","severity":"critical"},
	"annotations":{"summary":"summary of ` + name + `"},"startsAt":"2026-11-26T08:00:00Z"}]}`
}

type env struct {
	srv  *Server
	n    *fakeNotifier
	clk  *clock
	hand http.Handler
}

func setup(o Options) env {
	n := &fakeNotifier{}
	clk := &clock{t: time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)}
	o.Now = clk.now
	s := New([]Route{{Name: "ops", Notifier: n}}, o)
	return env{srv: s, n: n, clk: clk, hand: s.Handler()}
}

func (e env) post(path, body string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.hand.ServeHTTP(rec, req)
	return rec
}

func TestDeliversFormattedMessage(t *testing.T) {
	e := setup(Options{})
	rec := e.post("/alert/ops", payload("DiskFull"))
	if rec.Code != 200 {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if e.n.count() != 1 || !strings.Contains(e.n.texts[0], "[FIRING:1] alertname=DiskFull") || !strings.Contains(e.n.texts[0], "summary of DiskFull") {
		t.Fatalf("texts: %q", e.n.texts)
	}
}

func TestAuth(t *testing.T) {
	e := setup(Options{AuthToken: "s3cret"})
	cases := []struct {
		name string
		hdr  []string
		want int
	}{
		{"missing", nil, 401},
		{"wrong", []string{"Authorization", "Bearer nope"}, 401},
		{"wrong scheme", []string{"Authorization", "Basic s3cret"}, 401},
		{"empty bearer", []string{"Authorization", "Bearer "}, 401},
		{"right", []string{"Authorization", "Bearer s3cret"}, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.clk.advance(time.Hour) // keep dedupe out of the way
			rec := e.post("/alert/ops", payload("A"+tc.name), tc.hdr...)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d", rec.Code, tc.want)
			}
		})
	}
	if e.n.count() != 1 {
		t.Fatalf("only the authorised request may reach the chat, got %d", e.n.count())
	}
	if rec := e.post("/alert/ops", payload("X")); rec.Header().Get("WWW-Authenticate") == "" {
		t.Error("401 must carry WWW-Authenticate")
	}
}

func TestAuthRunsBeforeReceiverLookup(t *testing.T) {
	e := setup(Options{AuthToken: "s3cret"})
	if rec := e.post("/alert/does-not-exist", payload("A")); rec.Code != 401 {
		t.Fatalf("unauthenticated callers must not learn which receivers exist, got %d", rec.Code)
	}
	if rec := e.post("/alert/does-not-exist", payload("A"), "Authorization", "Bearer s3cret"); rec.Code != 404 {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestBadRequests(t *testing.T) {
	e := setup(Options{})
	if rec := e.post("/alert/ops", `not json`); rec.Code != 400 {
		t.Errorf("bad json: %d", rec.Code)
	}
	if rec := e.post("/alert/ops", `{"alerts":[]}`); rec.Code != 400 {
		t.Errorf("no alerts: %d", rec.Code)
	}
	big := `{"alerts":[{"labels":{"alertname":"` + strings.Repeat("x", 2<<20) + `"}}]}`
	if rec := e.post("/alert/ops", big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: %d", rec.Code)
	}
	if e.n.count() != 0 {
		t.Errorf("nothing may be delivered for bad requests")
	}
}

func TestWrongMethodAndUnknownPath(t *testing.T) {
	e := setup(Options{})
	rec := httptest.NewRecorder()
	e.hand.ServeHTTP(rec, httptest.NewRequest("GET", "/alert/ops", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /alert: %d", rec.Code)
	}
	if rec := e.post("/alert/nope", payload("A")); rec.Code != 404 {
		t.Errorf("unknown receiver: %d", rec.Code)
	}
}

func TestDedupeWindow(t *testing.T) {
	e := setup(Options{Dedupe: time.Minute})
	if rec := e.post("/alert/ops", payload("A")); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	rec := e.post("/alert/ops", payload("A"))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "duplicate") || e.n.count() != 1 {
		t.Fatalf("retry inside the window must be suppressed: %d %q sent=%d", rec.Code, rec.Body, e.n.count())
	}
	e.post("/alert/ops", payload("B"))
	if e.n.count() != 2 {
		t.Fatal("a different alert must go through")
	}
	e.clk.advance(61 * time.Second)
	e.post("/alert/ops", payload("A"))
	if e.n.count() != 3 {
		t.Fatal("after the window the same alert must be delivered again (Alertmanager repeat_interval)")
	}
}

func TestDedupeDisabled(t *testing.T) {
	e := setup(Options{Dedupe: 0})
	e.post("/alert/ops", payload("A"))
	e.post("/alert/ops", payload("A"))
	if e.n.count() != 2 {
		t.Fatalf("got %d", e.n.count())
	}
}

func TestRateLimitReturns429AndRecovers(t *testing.T) {
	e := setup(Options{RatePerMinute: 2})
	for _, n := range []string{"A", "B"} {
		if rec := e.post("/alert/ops", payload(n)); rec.Code != 200 {
			t.Fatalf("%s: %d", n, rec.Code)
		}
	}
	e.clk.advance(10 * time.Second)
	rec := e.post("/alert/ops", payload("C"))
	if rec.Code != 429 {
		t.Fatalf("got %d, want 429 so Alertmanager retries instead of the alert being lost", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra != "51" {
		t.Errorf("Retry-After %q, want 51 (60s window minus 10s elapsed, rounded up)", ra)
	}
	if e.n.count() != 2 {
		t.Fatal("rate-limited alert must not be delivered")
	}
	e.clk.advance(51 * time.Second)
	if rec := e.post("/alert/ops", payload("C")); rec.Code != 200 || e.n.count() != 3 {
		t.Fatalf("after the window the retry must succeed: %d", rec.Code)
	}
}

func TestUpstreamFailureIs502AndRetryIsNotSuppressed(t *testing.T) {
	e := setup(Options{Dedupe: time.Minute})
	e.n.err = errors.New("bale: HTTP 500")
	rec := e.post("/alert/ops", payload("A"))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "HTTP 500") {
		t.Error("upstream error details must stay in the log, not the response")
	}
	e.n.err = nil
	if rec := e.post("/alert/ops", payload("A")); rec.Code != 200 || e.n.count() != 1 || strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("a failed delivery must not be recorded as sent: %d %q sent=%d", rec.Code, rec.Body, e.n.count())
	}
}

func TestMetrics(t *testing.T) {
	e := setup(Options{AuthToken: "t", Dedupe: time.Minute, RatePerMinute: 1})
	auth := []string{"Authorization", "Bearer t"}
	e.post("/alert/ops", payload("A"), auth...) // sent
	e.post("/alert/ops", payload("A"), auth...) // duplicate
	e.post("/alert/ops", payload("B"), auth...) // rate limited
	e.post("/alert/ops", `nope`, auth...)       // bad request
	e.post("/alert/ops", payload("A"))          // unauthorized
	e.n.err = errors.New("boom")
	e.clk.advance(2 * time.Minute)
	e.post("/alert/ops", payload("C"), auth...) // upstream error

	rec := httptest.NewRecorder()
	e.hand.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`alert_bridge_requests_total{receiver="ops",result="sent"} 1`,
		`alert_bridge_requests_total{receiver="ops",result="duplicate"} 1`,
		`alert_bridge_requests_total{receiver="ops",result="rate_limited"} 1`,
		`alert_bridge_requests_total{receiver="ops",result="bad_request"} 1`,
		`alert_bridge_requests_total{receiver="ops",result="upstream_error"} 1`,
		`alert_bridge_alerts_received_total{receiver="ops"} 4`,
		`alert_bridge_unauthorized_total 1`,
		"# TYPE alert_bridge_requests_total counter",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q\n%s", want, body)
		}
	}
}

func TestHealthzNeedsNoAuth(t *testing.T) {
	e := setup(Options{AuthToken: "t"})
	rec := httptest.NewRecorder()
	e.hand.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestConcurrentIdenticalRequestsSendOnce(t *testing.T) {
	e := setup(Options{Dedupe: time.Minute})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.post("/alert/ops", payload("A"))
		}()
	}
	wg.Wait()
	if e.n.count() != 1 {
		t.Fatalf("concurrent retries produced %d messages, want 1", e.n.count())
	}
}
