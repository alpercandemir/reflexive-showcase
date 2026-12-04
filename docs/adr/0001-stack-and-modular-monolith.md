# ADR 0001: Technology Stack and Modular Monolith Architecture

- **Status:** Accepted
- **Date:** 2026-12-04
- **Context:** Iteration A (Repository Foundation)

## Decision

Build the Order & Payment Lifecycle Service as a **Go 1.24 modular monolith** backed by **PostgreSQL 17** (`github.com/jackc/pgx/v5`), using Go's standard library (`net/http`, `log/slog`, `testing`) with Docker Compose for disposable local state and `Makefile` as the single development command interface.

## Evaluation of Candidates

| Criterion | Go 1.24 + PostgreSQL 17 (Selected) | Python 3.14 + PostgreSQL | Java 25 + PostgreSQL |
| --- | --- | --- | --- |
| Compile-time type safety (Escalation Ladder Rung 1) | Native (`domain.TenantID`, `domain.Money`, zero-cost build check) | Requires external type checker (`mypy`/`pyright`) as separate lint step | Native |
| Module boundary enforcement | Compiler-enforced `internal/` + zero-dep `go/parser` import tests | Runtime convention unless external import linter added | JPMS / ArchUnit |
| Concurrency & race testing | Native goroutines + built-in `-race` detector | Threading/asyncio + no built-in data-race detector | Strong concurrency, heavier test startup |
| Local verification latency | ~2–4s full build + vet + tests | ~3–6s (plus virtualenv/wheel management on 3.14) | ~10–25s (Gradle/Maven not installed locally) |
| External dependency surface | 1 direct dependency (`pgx/v5`) | FastAPI/Pydantic/psycopg/pytest/alembic chain | Spring/JUnit/Flyway/ArchUnit chain |

## Rationale

1. **Local reasoning and explicit boundaries:** Go's `internal/` packages and acyclic package graph enforce clean seams between `domain`, `orders`, `payments`, `provider`, and `httpapi`.
2. **Real PostgreSQL transactional & role enforcement:** Using `pgx/v5` directly (no ORM) keeps `SELECT ... FOR UPDATE`, transactional outbox writes, and separate DB roles (`orders_role` vs `payments_role`) explicit and auditable.
3. **Deterministic verification speed:** Fast inner-loop `make verify` cycles keep bounded agent iterations grounded in real PostgreSQL execution rather than mocks.
4. **Independence from optional tools:** Per showcase requirements, the stack was chosen strictly for application and verification quality rather than compatibility with Undertow (which is Python-specific). Undertow is evaluated separately in `docs/showcase/EVALUATION.md`.

## Consequences

- **Positive:** Minimal dependency allowlist (`pgx/v5` only), fast deterministic `-race` testing, zero framework magic, single binary deployment.
- **Trade-offs:** Slightly more explicit SQL and JSON boilerplate compared to ORM/framework stacks; Undertow's Python-native pytest replay cannot be invoked directly on Go source files (evaluated honestly later).
