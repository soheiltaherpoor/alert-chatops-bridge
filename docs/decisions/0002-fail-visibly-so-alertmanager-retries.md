# 2. Fail visibly so Alertmanager retries

Status: accepted

## Context

Alertmanager retries a webhook when it gets a non-2xx response, and gives up quietly on 2xx. A bridge that answers 200 after dropping an alert turns a chat outage into a missed incident.

## Decision

- Upstream (chat API) failure returns `502`.
- Over the rate limit returns `429` with `Retry-After`; alerts are never dropped to stay under the limit.
- Bad input returns `400`/`413`, wrong credentials `401`, unknown receiver `404`.
- A message counts as "sent" for de-duplication only after the chat API accepted it, so the retry that follows a `502` is delivered, not suppressed.

## Consequences

- During a long chat outage Alertmanager keeps retrying and the bridge keeps returning 502. This is intended; the `upstream_error` counter makes it alertable.
- A 4xx from the chat API (for example a wrong `chat_id`) is also a `502`, because to Alertmanager it is the same thing: not delivered. The reason is in the bridge log.
