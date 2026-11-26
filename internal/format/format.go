// Package format turns an Alertmanager webhook payload into a compact plain
// text chat message.
package format

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Alert is one alert in an Alertmanager version 4 webhook payload.
type Alert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
}

// Webhook is the Alertmanager version 4 webhook payload.
type Webhook struct {
	Version           string            `json:"version"`
	GroupKey          string            `json:"groupKey"`
	TruncatedAlerts   int               `json:"truncatedAlerts"`
	Status            string            `json:"status"`
	Receiver          string            `json:"receiver"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	Alerts            []Alert           `json:"alerts"`
}

const (
	timeLayout     = "2006-01-02 15:04 UTC"
	maxDescription = 300
)

// Message renders the webhook. At most maxAlerts alerts are listed in full;
// the rest are summarised as a count. The result never exceeds maxRunes
// characters.
func Message(w Webhook, maxAlerts, maxRunes int) string {
	if maxAlerts < 1 {
		maxAlerts = 10
	}
	status := strings.ToLower(w.Status)
	if status == "" {
		status = "firing"
	}

	count := 0
	for _, a := range w.Alerts {
		if strings.EqualFold(a.Status, status) {
			count++
		}
	}
	if count == 0 {
		count = len(w.Alerts)
	}

	icon := "🔥"
	if status == "resolved" {
		icon = "✅"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s [%s:%d] %s", icon, strings.ToUpper(status), count, title(w))

	shown := w.Alerts
	if len(shown) > maxAlerts {
		shown = shown[:maxAlerts]
	}
	for _, a := range shown {
		b.WriteString("\n\n")
		writeAlert(&b, a, status, w.GroupLabels)
	}
	if more := len(w.Alerts) - len(shown) + w.TruncatedAlerts; more > 0 {
		fmt.Fprintf(&b, "\n\n… and %d more", more)
	}
	if w.ExternalURL != "" {
		fmt.Fprintf(&b, "\n\nAlertmanager: %s", w.ExternalURL)
	}
	return truncate(b.String(), maxRunes)
}

func title(w Webhook) string {
	if s := labelString(w.GroupLabels, nil); s != "" {
		return s
	}
	if n := w.CommonLabels["alertname"]; n != "" {
		return "alertname=" + n
	}
	return "alerts"
}

func writeAlert(b *strings.Builder, a Alert, groupStatus string, group map[string]string) {
	name := a.Labels["alertname"]
	if name == "" {
		name = "alert"
	}
	b.WriteString("• ")
	if !strings.EqualFold(a.Status, groupStatus) && strings.EqualFold(a.Status, "resolved") {
		b.WriteString("✅ ")
	}
	b.WriteString(name)
	if sev := a.Labels["severity"]; sev != "" {
		fmt.Fprintf(b, " (%s)", sev)
	}

	for _, key := range []string{"summary", "description", "message"} {
		if t := oneLine(a.Annotations[key], maxDescription); t != "" {
			b.WriteString("\n  " + t)
			break
		}
	}

	skip := map[string]bool{"alertname": true, "severity": true}
	for k, v := range group {
		if a.Labels[k] == v {
			skip[k] = true
		}
	}
	if s := labelString(a.Labels, skip); s != "" {
		b.WriteString("\n  " + s)
	}

	switch {
	case strings.EqualFold(a.Status, "resolved") && a.EndsAt.Year() > 1:
		b.WriteString("\n  resolved " + a.EndsAt.UTC().Format(timeLayout))
	case !a.StartsAt.IsZero() && a.StartsAt.Year() > 1:
		b.WriteString("\n  since " + a.StartsAt.UTC().Format(timeLayout))
	}
	if u := a.Annotations["runbook_url"]; u != "" {
		b.WriteString("\n  runbook: " + u)
	}
}

// labelString renders labels as sorted "k=v" pairs, skipping the given keys
// and internal labels that start with "__".
func labelString(labels map[string]string, skip map[string]bool) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		if skip[k] || strings.HasPrefix(k, "__") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + labels[k]
	}
	return strings.Join(parts, " ")
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return truncate(s, max)
}

// truncate shortens s to at most max characters (runes), ending with an
// ellipsis when it had to cut. max <= 0 means no limit.
func truncate(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:max-1]), " \n") + "…"
}
