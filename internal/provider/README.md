# Payment Provider Simulator (`internal/provider`)

Deterministic, configurable external payment provider simulator for local development, integration tests, and operational fault experiments.

## Capabilities

- Authorization, capture, refund, and lookup operations with independent external ledger state.
- Controllable `domain.Clock` and configurable idempotency replay window (default 24h).
- Fault injection rules (keyed by operation or idempotency key):
  - Reject / decline
  - Commit externally then drop response (network timeout -> ambiguous outcome)
  - Temporary unavailability (503)
  - Delayed, duplicate, or out-of-order webhook delivery
  - Conflicting webhook amount anomaly

Never connects to a real payment processor or moves real money.
