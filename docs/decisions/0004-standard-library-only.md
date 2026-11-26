# 4. Use only the Go standard library

Status: accepted

## Context

This runs next to the monitoring stack and should stay boring for years. The Bot API and Rocket.Chat webhook calls are a single JSON POST each.

## Decision

No third-party modules: `net/http` (Go 1.22 method+path routing), `log/slog`, `encoding/json`, and a hand-written Prometheus text exposition for three counters.

## Consequences

- No `go.sum`, static binary, `scratch` image with only CA certificates.
- Adding another chat backend means implementing one `Send(ctx, text) error` method.
- Messages are plain text, not Markdown/HTML, so alert content can never break the chat API's parser. Richer formatting would need per-backend escaping first.
