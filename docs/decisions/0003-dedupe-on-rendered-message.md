# 3. De-duplicate on the rendered message, with a short window

Status: accepted

## Context

Alertmanager retries and HA pairs can send the same notification more than once. Chat channels are noisy enough already.

## Decision

The bridge hashes the final message text per receiver and suppresses an identical message inside `dedupe_window` (default 1 minute, `0s` disables). A per-receiver lock makes concurrent identical requests send once.

The window is deliberately short. Alertmanager's own `repeat_interval` re-sends a still-firing alert every few hours and that reminder must get through.

## Consequences

- Two different alerts that render to the same text inside the window are treated as one. Alerts carry their start time and labels in the text, so this needs identical content.
- The state is in memory. A restart forgets it, which at worst produces one duplicate message.
