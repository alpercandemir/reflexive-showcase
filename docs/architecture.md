# Architecture

This service is a **Go modular monolith** backed by **PostgreSQL 17**, built for local reasoning and mechanically enforced module seams.

## System Overview

```mermaid
flowchart LR
    Client["HTTP Caller"] --> API["internal/httpapi<br/>(REST + correlation IDs)"]
    API --> Orders["internal/orders<br/>(orders_role)"]
    API --> Payments["internal/payments<br/>(payments_role)"]
    Orders --> DBOrders[("PostgreSQL<br/>schema: orders")]
    Payments --> DBPayments[("PostgreSQL<br/>schema: payments")]
    Payments --> Sim["internal/provider<br/>(Deterministic Simulator)"]
    Sim -. "Webhooks" .-> API
```

## Module Boundaries & Ownership

| Module | Path | DB Role / Schema Access | Forbidden Imports |
| --- | --- | --- | --- |
| Domain primitives | `internal/domain/` | None (pure types) | Any other `internal/*`, `pgx`, `net/http` |
| Platform | `internal/platform/` | Pool bootstrap, migrations, flags, metrics, logs | `internal/orders`, `internal/payments`, `internal/provider`, `internal/httpapi` |
| Orders | `internal/orders/` | `orders_role` -> `orders.*` only | `internal/payments`, `internal/provider`, `internal/httpapi` |
| Payments | `internal/payments/` | `payments_role` -> `payments.*` + narrow handoff read/status update on `orders.refund_instructions` (DENIED on `orders.orders`) | `internal/orders`, `internal/httpapi` |
| Provider Simulator | `internal/provider/` | In-memory deterministic state | `internal/orders`, `internal/payments`, `internal/httpapi`, `pgx` |
| HTTP Transport | `internal/httpapi/` | None directly (calls services) | `pgx` |

## Database Role Isolation

PostgreSQL enforces module ownership at runtime (initialized in `db/init/00_roles.sql`):

- `migrator_role`: owns schemas and runs DDL migrations in `db/migrations/`.
- `orders_role`: `SELECT, INSERT, UPDATE` on `orders.*`; **DENIED** on `payments.*`.
- `payments_role`: `SELECT, INSERT, UPDATE` on `payments.*`; **DENIED** on `orders.orders`.

Both import boundaries and database role denials are verified mechanically in `tests/architecture/boundaries_test.go`.

## Key Decisions

- [ADR 0001: Stack and Modular Monolith](adr/0001-stack-and-modular-monolith.md)
