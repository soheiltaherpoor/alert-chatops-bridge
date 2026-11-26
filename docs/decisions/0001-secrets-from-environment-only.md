# 1. Secrets come from environment variables only

Status: accepted

## Context

The config file is the part people commit to git, paste into tickets and mount into containers. Bot tokens and Rocket.Chat webhook URLs are bearer credentials: whoever has them can post to the chat.

## Decision

The JSON config never contains a secret. It names the environment variable (`token_env`, `webhook_url_env`, `auth_token_env`) and the value is read at start-up. A named variable that is unset or empty is a start-up error, including `auth_token_env`: if you asked for auth and the secret is missing, the bridge refuses to start instead of silently running open.

Secrets are also redacted from every error and log line. The standard library puts the full request URL, and therefore the Telegram/Bale token, into `*url.Error`; the notifier unwraps it and replaces any secret with `***`.

## Consequences

- The config is safe to commit and diff.
- Rotating a token means restarting the process.
- Unknown JSON fields are rejected, so a typo such as `"token": "..."` fails loudly instead of being ignored.
