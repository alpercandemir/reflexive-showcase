# Reflexive Showcase — Agent Context Router

Use English for all code, identifiers, SQL, docs, tests, and commits.

## Start here

- Setup and commands: `README.md` and `Makefile`
- System map and module boundaries: `docs/architecture.md`
- Domain states, money rules, and invariants: `docs/domain.md` and `contracts/invariants.md`
- Code conventions: `docs/conventions.md`

## Module-local context (read before editing a module)

- Orders (`internal/orders/`): read `internal/orders/README.md`
- Payments (`internal/payments/`): read `internal/payments/README.md`
- Payment provider simulator (`internal/provider/`): read `internal/provider/README.md`
- API & cross-module schemas: read `contracts/` before editing producers or consumers

## Standard commands

- `make up` — Start disposable local PostgreSQL 17 with isolated DB roles
- `make verify` — Run build, vet, format check, architecture checks, unit, integration, and protected tests
- `make test` — Run Go unit and integration suites (`-race`)
- `make reset` — Wipe and recreate disposable local database state
- `make down` — Stop disposable local containers

## Hard boundaries (enforced mechanically)

- Never use `float32`/`float64` for monetary values; use `domain.Money` (`int64` minor units + currency).
- Never cross DB schemas (`orders_role` cannot write `payments.*`; `payments_role` cannot write `orders.orders`).
- Never import `internal/payments` or `internal/provider` from `internal/orders`, or `pgx` from `internal/httpapi`.
- Do not add external Go dependencies outside the allowlist in `tests/architecture/boundaries_test.go` without owner review.
- Do not weaken assertions, skip tests, or edit `tests/protected/`, `contracts/`, `.github/`, or `scripts/verify*` to make a failing check pass.
