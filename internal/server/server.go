// Package server receives Alertmanager webhooks and forwards them to chat
// receivers.
package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/format"
	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/notify"
)

// Route binds a URL name to a notifier.
type Route struct {
	Name     string
	Notifier notify.Notifier
}

// Options tunes the server. Zero values disable the matching feature, except
// MaxAlerts and MaxRunes which fall back to defaults.
type Options struct {
	AuthToken     string
	MaxAlerts     int
	MaxRunes      int
	Dedupe        time.Duration
	RatePerMinute int
	SendTimeout   time.Duration
	Now           func() time.Time
	Log           *slog.Logger
}

type routeState struct {
	notifier notify.Notifier

	mu   sync.Mutex // serialises send; also guards seen and sent
	seen map[[32]byte]time.Time
	sent []time.Time
}

// Server is the HTTP handler set.
type Server struct {
	routes map[string]*routeState
	opts   Options
	m      *metrics
}

// New builds a Server.
func New(routes []Route, o Options) *Server {
	if o.MaxAlerts < 1 {
		o.MaxAlerts = 10
	}
	if o.MaxRunes < 1 {
		o.MaxRunes = 3500
	}
	if o.SendTimeout <= 0 {
		o.SendTimeout = 15 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{routes: map[string]*routeState{}, opts: o, m: newMetrics()}
	for _, r := range routes {
		s.routes[r.Name] = &routeState{notifier: r.Notifier, seen: map[[32]byte]time.Time{}}
	}
	return s
}

// Handler returns the routed handler: POST /alert/{receiver}, GET /healthz,
// GET /metrics.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /alert/{receiver}", s.alert)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		s.m.write(w)
	})
	return mux
}

func (s *Server) authorized(r *http.Request) bool {
	if s.opts.AuthToken == "" {
		return true
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.opts.AuthToken)) == 1
}

func (s *Server) alert(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("receiver")

	if !s.authorized(r) {
		s.m.inc("", "unauthorized", 1)
		w.Header().Set("WWW-Authenticate", `Bearer realm="alert-chatops-bridge"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	rt, ok := s.routes[name]
	if !ok {
		http.Error(w, "unknown receiver", http.StatusNotFound)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var wh format.Webhook
	if err := json.NewDecoder(r.Body).Decode(&wh); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.m.inc(name, "bad_request", 1)
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		s.m.inc(name, "bad_request", 1)
		http.Error(w, "body is not an Alertmanager webhook: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(wh.Alerts) == 0 {
		s.m.inc(name, "bad_request", 1)
		http.Error(w, "payload has no alerts", http.StatusBadRequest)
		return
	}
	s.m.inc(name, "alerts_received", len(wh.Alerts))

	text := format.Message(wh, s.opts.MaxAlerts, s.opts.MaxRunes)
	key := sha256.Sum256([]byte(text))

	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := s.opts.Now()

	if s.opts.Dedupe > 0 {
		for k, t := range rt.seen {
			if now.Sub(t) >= s.opts.Dedupe {
				delete(rt.seen, k)
			}
		}
		if _, dup := rt.seen[key]; dup {
			s.m.inc(name, "duplicate", 1)
			s.opts.Log.Info("duplicate suppressed", "receiver", name, "group", wh.GroupKey)
			fmt.Fprintln(w, "duplicate suppressed")
			return
		}
	}

	if s.opts.RatePerMinute > 0 {
		keep := rt.sent[:0]
		for _, t := range rt.sent {
			if now.Sub(t) < time.Minute {
				keep = append(keep, t)
			}
		}
		rt.sent = keep
		if len(rt.sent) >= s.opts.RatePerMinute {
			wait := rt.sent[0].Add(time.Minute).Sub(now)
			secs := int(wait/time.Second) + 1
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			s.m.inc(name, "rate_limited", 1)
			s.opts.Log.Warn("rate limited", "receiver", name, "limit_per_minute", s.opts.RatePerMinute)
			http.Error(w, "rate limit reached; Alertmanager will retry", http.StatusTooManyRequests)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.opts.SendTimeout)
	defer cancel()
	if err := rt.notifier.Send(ctx, text); err != nil {
		s.m.inc(name, "upstream_error", 1)
		s.opts.Log.Error("send failed", "receiver", name, "group", wh.GroupKey, "error", err.Error())
		http.Error(w, "could not deliver to "+name, http.StatusBadGateway)
		return
	}
	rt.sent = append(rt.sent, now)
	rt.seen[key] = now
	s.m.inc(name, "sent", 1)
	s.opts.Log.Info("sent", "receiver", name, "status", wh.Status, "alerts", len(wh.Alerts), "group", wh.GroupKey)
	fmt.Fprintln(w, "ok")
}

// metrics is a tiny counter set in Prometheus text format.
type metrics struct {
	mu sync.Mutex
	c  map[[2]string]uint64
}

func newMetrics() *metrics { return &metrics{c: map[[2]string]uint64{}} }

func (m *metrics) inc(receiver, what string, n int) {
	m.mu.Lock()
	m.c[[2]string{receiver, what}] += uint64(n)
	m.mu.Unlock()
}

func esc(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

func (m *metrics) write(w io.Writer) {
	m.mu.Lock()
	keys := make([][2]string, 0, len(m.c))
	for k := range m.c {
		keys = append(keys, k)
	}
	vals := make(map[[2]string]uint64, len(m.c))
	for k, v := range m.c {
		vals[k] = v
	}
	m.mu.Unlock()
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})

	fmt.Fprintln(w, "# HELP alert_bridge_requests_total Webhook requests by receiver and result.")
	fmt.Fprintln(w, "# TYPE alert_bridge_requests_total counter")
	for _, k := range keys {
		if k[1] != "alerts_received" && k[1] != "unauthorized" {
			fmt.Fprintf(w, "alert_bridge_requests_total{receiver=\"%s\",result=\"%s\"} %d\n", esc(k[0]), esc(k[1]), vals[k])
		}
	}
	fmt.Fprintln(w, "# HELP alert_bridge_alerts_received_total Individual alerts received, by receiver.")
	fmt.Fprintln(w, "# TYPE alert_bridge_alerts_received_total counter")
	for _, k := range keys {
		if k[1] == "alerts_received" {
			fmt.Fprintf(w, "alert_bridge_alerts_received_total{receiver=\"%s\"} %d\n", esc(k[0]), vals[k])
		}
	}
	fmt.Fprintln(w, "# HELP alert_bridge_unauthorized_total Requests rejected for a missing or wrong bearer token.")
	fmt.Fprintln(w, "# TYPE alert_bridge_unauthorized_total counter")
	fmt.Fprintf(w, "alert_bridge_unauthorized_total %d\n", vals[[2]string{"", "unauthorized"}])
}
