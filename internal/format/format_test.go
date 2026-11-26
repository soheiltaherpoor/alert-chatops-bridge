package format

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const sample = `{
  "version": "4",
  "groupKey": "{}:{alertname=\"DiskFull\"}",
  "truncatedAlerts": 0,
  "status": "firing",
  "receiver": "ops",
  "groupLabels": {"alertname": "DiskFull"},
  "commonLabels": {"alertname": "DiskFull", "severity": "critical"},
  "commonAnnotations": {},
  "externalURL": "http://alertmanager.example.com:9093",
  "alerts": [
    {
      "status": "firing",
      "labels": {"alertname": "DiskFull", "severity": "critical", "instance": "db1:9100", "job": "node", "__meta": "x"},
      "annotations": {"summary": "Disk /var is 95% full", "runbook_url": "https://wiki.example.com/disk"},
      "startsAt": "2026-11-26T08:03:00+03:30",
      "endsAt": "0001-01-01T00:00:00Z"
    },
    {
      "status": "firing",
      "labels": {"alertname": "DiskFull", "severity": "critical", "instance": "db2:9100", "job": "node"},
      "annotations": {"description": "multi\nline   description"},
      "startsAt": "2026-11-26T09:00:00Z",
      "endsAt": "0001-01-01T00:00:00Z"
    }
  ]
}`

func parse(t *testing.T, s string) Webhook {
	t.Helper()
	var w Webhook
	if err := json.Unmarshal([]byte(s), &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestFiringMessage(t *testing.T) {
	got := Message(parse(t, sample), 10, 3500)
	for _, want := range []string{
		"🔥 [FIRING:2] alertname=DiskFull",
		"• DiskFull (critical)",
		"Disk /var is 95% full",
		"instance=db1:9100 job=node",
		"since 2026-11-26 04:33 UTC", // +03:30 offset converted to UTC
		"runbook: https://wiki.example.com/disk",
		"multi line description", // newlines and runs of spaces collapsed
		"Alertmanager: http://alertmanager.example.com:9093",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"__meta", "alertname=DiskFull job", "severity="} {
		if strings.Contains(got, bad) {
			t.Errorf("must not contain %q in:\n%s", bad, got)
		}
	}
}

func TestResolvedMessage(t *testing.T) {
	w := parse(t, sample)
	w.Status = "resolved"
	for i := range w.Alerts {
		w.Alerts[i].Status = "resolved"
		w.Alerts[i].EndsAt = time.Date(2026, 11, 26, 10, 30, 0, 0, time.UTC)
	}
	got := Message(w, 10, 3500)
	if !strings.HasPrefix(got, "✅ [RESOLVED:2] alertname=DiskFull") || !strings.Contains(got, "resolved 2026-11-26 10:30 UTC") {
		t.Fatalf("got:\n%s", got)
	}
	if strings.Contains(got, "since ") {
		t.Errorf("resolved alerts must not say 'since':\n%s", got)
	}
}

func TestMixedGroup(t *testing.T) {
	w := parse(t, sample)
	w.Alerts[1].Status = "resolved"
	w.Alerts[1].EndsAt = time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	got := Message(w, 10, 3500)
	if !strings.Contains(got, "[FIRING:1]") || !strings.Contains(got, "• ✅ DiskFull") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestLimitsAndMore(t *testing.T) {
	w := parse(t, sample)
	w.TruncatedAlerts = 4
	got := Message(w, 1, 3500)
	if strings.Count(got, "• ") != 1 || !strings.Contains(got, "… and 5 more") {
		t.Fatalf("1 hidden + 4 truncated by Alertmanager = 5 more, got:\n%s", got)
	}
}

func TestTruncationKeepsValidUTF8(t *testing.T) {
	w := parse(t, sample)
	w.Alerts[0].Annotations["summary"] = strings.Repeat("دیسک پر شده است ", 200)
	got := Message(w, 10, 120)
	if n := utf8.RuneCountInString(got); n > 120 {
		t.Fatalf("got %d runes, limit 120", n)
	}
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncation broke the text: %q", got)
	}
}

func TestSparsePayloads(t *testing.T) {
	// No group labels, no annotations, no times, no status: must not panic and must still say something useful.
	w := Webhook{Alerts: []Alert{{Labels: map[string]string{"alertname": "X"}}}, CommonLabels: map[string]string{"alertname": "X"}}
	got := Message(w, 10, 3500)
	if !strings.Contains(got, "[FIRING:1] alertname=X") || !strings.Contains(got, "• X") {
		t.Fatalf("got:\n%s", got)
	}
	if got := Message(Webhook{Alerts: []Alert{{}}}, 10, 3500); !strings.Contains(got, "[FIRING:1] alerts") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestDescriptionIsCapped(t *testing.T) {
	w := parse(t, sample)
	w.Alerts[0].Annotations["summary"] = strings.Repeat("x", 1000)
	got := Message(w, 10, 0)
	if strings.Contains(got, strings.Repeat("x", maxDescription+1)) {
		t.Fatal("annotation text was not capped")
	}
}
