# Reflexive Showcase — Order & Payment Lifecycle Service

A living reference implementation and critical evaluation of the [Reflexive Engineering playbook](https://alpercandemir.github.io/forge-relay/) (evaluated against `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`).

## Quick Start

Prerequisites: Go 1.24+, Docker (with Compose), `make`.

```bash
make bootstrap   # Download Go dependencies and start disposable PostgreSQL 17
make verify      # Run formatting, build, vet, architecture/DB role checks, unit, integration, and protected suites
make demo        # Run the baseline lifecycle and ambiguous-payment reconciliation demo
make down        # Tear down disposable containers
```

## Key Locations

- [AGENTS.md](AGENTS.md) — Concise context router for human contributors and coding agents.
- [docs/architecture.md](docs/architecture.md) — System boundaries, module seams, and PostgreSQL role isolation.
- [docs/domain.md](docs/domain.md) — Order/payment lifecycles, integer minor-unit money model, and invariants.
- [docs/adr/0001-stack-and-modular-monolith.md](docs/adr/0001-stack-and-modular-monolith.md) — Technology stack decision.
- [contracts/](contracts/invariants.md) — Protected contracts and hard business invariants.
- [docs/showcase/PROGRESS.md](docs/showcase/PROGRESS.md) — Current implementation progress record.
- [docs/showcase/PRACTICE_COVERAGE_MAP.md](docs/showcase/PRACTICE_COVERAGE_MAP.md) — Playbook practice coverage map.
