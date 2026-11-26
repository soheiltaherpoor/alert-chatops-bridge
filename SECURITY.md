# Security policy

If you find a vulnerability in alert-chatops-bridge, please report it privately through GitHub's "Report a vulnerability" button on the Security tab of this repository, rather than in a public issue.

The bridge holds chat-bot tokens and accepts alert webhooks, so:

- Keep it on a private network and set `auth_token_env` so only Alertmanager can post to it. Without it, anyone who can reach the port can send messages to your chats; the service logs a warning at start-up when auth is off.
- Secrets are read from environment variables only and are redacted from logs and error messages. Do not put them in the JSON config.
- `/metrics` and `/healthz` are unauthenticated by design; do not expose the port to the internet.
