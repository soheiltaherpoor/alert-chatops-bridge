# alert-chatops-bridge

[![CI](https://github.com/soheiltaherpoor/alert-chatops-bridge/actions/workflows/ci.yml/badge.svg)](https://github.com/soheiltaherpoor/alert-chatops-bridge/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Send Prometheus Alertmanager alerts to **Bale**, **Telegram** or **Rocket.Chat**. One static Go binary, standard library only, one JSON config file.

## Why

Alertmanager has no Bale integration and its Telegram support offers no de-duplication, no rate limiting and no way to keep tokens out of the config. Teams that live in Bale or Rocket.Chat end up with a hand-written script that drops alerts when the chat API hiccups. This bridge is that script done properly:

- **Never silently loses an alert.** If the chat API fails the bridge answers `502`, if it is rate-limiting you it answers `429` with `Retry-After`, and Alertmanager retries. See [ADR 2](docs/decisions/0002-fail-visibly-so-alertmanager-retries.md).
- **No secrets in the config.** Tokens come from environment variables and are redacted from logs and errors.
- **One readable message per group**, firing and resolved, with severity, summary, start time and runbook link.
- **Safe defaults.** Listens on loopback, optional bearer auth, request size limit, per-receiver rate limit, de-duplication of retried notifications.

## Quick start

```sh
go install github.com/soheiltaherpoor/alert-chatops-bridge/cmd/alert-chatops-bridge@latest

curl -O https://raw.githubusercontent.com/soheiltaherpoor/alert-chatops-bridge/main/examples/config.example.json
export BRIDGE_AUTH_TOKEN=$(head -c 24 /dev/urandom | base64)
export BALE_BOT_TOKEN='123456:your-bot-token'

alert-chatops-bridge check-config -config config.example.json   # validates, prints nothing secret
alert-chatops-bridge test -config config.example.json -receiver ops-bale   # sends a test message
alert-chatops-bridge serve -config config.example.json
```

Then point Alertmanager at it, see [`examples/alertmanager.yml`](examples/alertmanager.yml):

```yaml
receivers:
  - name: ops-bale
    webhook_configs:
      - url: http://alert-chatops-bridge:9094/alert/ops-bale   # last part = receiver name in the config
        send_resolved: true
        http_config:
          authorization: {type: Bearer, credentials_file: /etc/alertmanager/bridge-token}
```

A message looks like this:

```text
🔥 [FIRING:2] alertname=DiskFull

• DiskFull (critical)
  Disk /var is 95% full
  instance=db1:9100 job=node
  since 2026-11-26 04:33 UTC
  runbook: https://wiki.example.com/disk

• DiskFull (critical)
  ...

Alertmanager: http://alertmanager.example.com:9093
```

## Configuration

```json
{
  "listen": "127.0.0.1:9094",
  "auth_token_env": "BRIDGE_AUTH_TOKEN",
  "dedupe_window": "1m",
  "rate_limit_per_minute": 30,
  "max_alerts_per_message": 10,
  "receivers": {
    "ops-bale":   {"type": "bale",       "token_env": "BALE_BOT_TOKEN", "chat_id": "123456789"},
    "ops-tg":     {"type": "telegram",   "token_env": "TELEGRAM_BOT_TOKEN", "chat_id": "-1001234567890"},
    "ops-rc":     {"type": "rocketchat", "webhook_url_env": "ROCKETCHAT_WEBHOOK_URL", "channel": "#alerts"}
  }
}
```

| Key | Default | Notes |
|---|---|---|
| `listen` | `127.0.0.1:9094` | Loopback by default. In a container set `":9094"` and keep the port on a private network. |
| `auth_token_env` | unset (auth off) | Name of the env var holding the bearer token. If you set it and the variable is empty the bridge refuses to start. |
| `dedupe_window` | `1m` | Identical message to the same receiver inside the window is suppressed. `0s` disables. |
| `rate_limit_per_minute` | `30` | Per receiver. `0` means unlimited. Above it the bridge returns 429 instead of dropping. |
| `max_alerts_per_message` | `10` | Extra alerts become "… and N more". |
| `receivers.<name>` | | Name: letters, digits, `_`, `-`, up to 64. It becomes the URL path. |

Receiver types:

- `bale` / `telegram`: `token_env`, `chat_id` (number, or `@channelname` for Telegram), optional `api_base` (for example a proxy; defaults are `https://tapi.bale.ai` and `https://api.telegram.org`).
- `rocketchat`: `webhook_url_env` (an incoming-webhook URL, which contains its own secret), optional `channel` to override the webhook's default.

Unknown JSON keys are rejected, so a typo cannot silently disable a setting.

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /alert/{receiver}` | Alertmanager webhook (v4 payload). |
| `GET /healthz` | Liveness, no auth. |
| `GET /metrics` | `alert_bridge_requests_total{receiver,result}` (`sent`, `duplicate`, `rate_limited`, `bad_request`, `upstream_error`), `alert_bridge_alerts_received_total{receiver}`, `alert_bridge_unauthorized_total`. No auth. |

[`examples/alerts.yml`](examples/alerts.yml) has rules that alert on delivery failures, rate limiting and unauthorised requests.

## Docker

```sh
make docker
docker run --rm -v $PWD/config.json:/config.json:ro \
  -e BRIDGE_AUTH_TOKEN -e BALE_BOT_TOKEN alert-chatops-bridge
```

`scratch` image with only CA certificates, runs as UID 65534. Set `"listen": ":9094"` in the config. See [`examples/docker-compose.yml`](examples/docker-compose.yml).

## Behaviour worth knowing

- **Delivery is at-least-once.** A failed send is retried by Alertmanager; after a restart the de-duplication memory is empty, so at worst one repeat.
- **Rate limiting delays, it does not drop.** During a storm Alertmanager retries after `Retry-After` and grouping keeps the volume down.
- **Plain text only.** No Markdown or HTML, so alert content can never break the chat API's parser. See [ADR 4](docs/decisions/0004-standard-library-only.md).
- **Telegram and Bale messages are capped at 3500 characters** (the API limit is 4096) with a trailing "…".

## Limitations

- One-way notifications. Despite the name there are no inbound chat commands (silence, acknowledge); that would be a separate component.
- No TLS on the listener. Put it behind your reverse proxy or keep it on a private network.
- Delivery is verified with a local fake API in the tests. It has not been run against live Bale, Telegram or Rocket.Chat servers by the author's CI, so use `alert-chatops-bridge test` once against your own chat before relying on it.

## Development

```sh
make test     # gofmt check, go vet, go test -race
make build    # bin/alert-chatops-bridge
```

Design decisions are in [`docs/decisions`](docs/decisions).

## License

MIT, see [LICENSE](LICENSE).
