# Engineering Conventions

Keep code simple, explicit, and easy to reason about locally.

## Go & SQL

- Format all Go files with `gofmt`.
- Use typed domain IDs (`domain.TenantID`, `domain.CustomerID`, `domain.OrderID`, `domain.PaymentID`) instead of raw strings in service and store signatures.
- Always pass `context.Context` as the first parameter of store, service, and provider calls.
- Write explicit parameterized SQL (`$1, $2, ...`); never interpolate user input into SQL strings.
- Use `domain.Clock` (never `time.Now()` directly) inside domain/payment/worker logic so time-dependent scenarios (timeouts, replay windows, SLAs) stay deterministic.

## HTTP API

- All `/v1/*` requests require `X-Tenant-ID` header (and `X-Customer-ID` where caller ownership applies).
- Propagate or generate `X-Correlation-ID` on every request and attach it to structured `slog` logs.
- Keep `internal/httpapi/` thin: parse inputs, map domain errors (`ErrNotFound -> 404`, `ErrForbidden -> 403`, `ErrInvalidTransition / ErrConflict -> 409`, `ErrProviderDeclined -> 422`, `ErrValidation -> 400`), return JSON. Never place business rules or SQL in handlers.

## Dependencies & Testing

- Prefer the Go standard library. Any new third-party module requires an ADR or explicit owner approval and an allowlist update in `tests/architecture/boundaries_test.go`.
- Never weaken tests in `tests/protected/` to pass a build.

## Local Troubleshooting

- If database tests fail to connect on `127.0.0.1:5439`, start disposable PostgreSQL via `make up` (or wipe and recreate roles/data via `make reset`).
