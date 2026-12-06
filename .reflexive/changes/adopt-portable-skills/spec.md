---
change_id: adopt-portable-skills
title: Adopt portable Reflexive Engineering skills in reflexive-showcase
readiness: READY
risk_tier: Meta-change
approval_status: approved
approved_by: user (explicit follow-up execution authorization)
approved_at: 2026-12-06
base_revision: 31a32ad
owner: @alpercandemir
---

# Change Specification: Adopt portable Reflexive Engineering skills in reflexive-showcase

## Problem & Business Intent

`reflexive-showcase` demonstrates the Reflexive Engineering playbook on a live Go 1.24 + PostgreSQL 17 Order & Payment Lifecycle Service, but did not yet include the canonical portable skills (`reflexive-init` and `reflexive-execute`) from `alpercandemir/forge-relay`. Mirror the canonical skills, Claude Code adapters, Codex sidecars, change-spec template, validator, and automated tests into `reflexive-showcase` so live Go + PostgreSQL skill trials can run natively.

## Observable Outcomes

1. Canonical `.agents/skills/reflexive-{init,execute}/` skills, Codex sidecars, generated `.claude/skills/` adapters, and `CLAUDE.md` (`@AGENTS.md`) exist in `reflexive-showcase`.
2. `make verify-skills`, `make sync-skills`, and `make test-skills` validate skills, adapters, and change specs deterministically with zero external dependencies.
3. Existing Go build, vet, unit, architecture, and protected verification boundaries remain completely intact.

## Acceptance Criteria

1. `node scripts/validate-skills.mjs` and `node scripts/sync-skill-adapters.mjs --check` exit 0.
2. `node --test tests/skills.test.mjs` passes all 19 validator and adapter consistency tests.
3. `go build ./...`, `go vet ./...`, `go test -race -count=1 ./internal/...`, and all non-DB architecture checks (including `TestMarkdownLocalLinksAndAgentRoutesExist`) pass without weakening any protected rule.

## Domain Invariants

- Do not add Go dependencies to `go.mod` or weaken `tests/architecture/`, `tests/protected/`, `scripts/verify.sh`, or `.github/workflows/protected-verify.yml`.
- Protect `.agents/skills/`, `.claude/skills/`, `CLAUDE.md`, `scripts/sync-skill-adapters.mjs`, and `scripts/validate-skills.mjs` in `.github/CODEOWNERS` as Meta-changes.

## Scope & Non-Goals

### In Scope
- `.agents/skills/`, `.claude/skills/`, `CLAUDE.md`, `templates/change-spec-template.md`, `scripts/sync-skill-adapters.mjs`, `scripts/validate-skills.mjs`, `tests/skills.test.mjs`, `.reflexive/changes/adopt-portable-skills/`.
- Minimal updates to `AGENTS.md`, `README.md`, `Makefile`, `.gitignore`, and `.github/CODEOWNERS`.

### Non-Goals
- Do not modify Go application code (`cmd/`, `internal/`), database schemas (`db/`), contracts (`contracts/`), or protected CI workflows (`.github/workflows/protected-verify.yml`).

## Relevant Modules & Contracts

- `AGENTS.md` — Context router validated by `TestMarkdownLocalLinksAndAgentRoutesExist`.
- `.github/CODEOWNERS` — Meta-change protection surface.
- `Makefile` — Standard local command interface.

## Decisions & Assumptions

- **DEC-001:** Keep `scripts/verify.sh` and `.github/workflows/protected-verify.yml` untouched so the protected Go + PostgreSQL CI gate keeps zero Node.js coupling; expose skill validation via `make verify-skills` and `make test-skills`.

## Execution Boundaries

- **Authorized paths:** `.agents/skills/`, `.claude/skills/`, `CLAUDE.md`, `templates/`, `scripts/sync-skill-adapters.mjs`, `scripts/validate-skills.mjs`, `tests/skills.test.mjs`, `.reflexive/`, `AGENTS.md`, `README.md`, `Makefile`, `.gitignore`, `.github/CODEOWNERS`.
- **Protected paths (do not weaken):** `tests/protected/`, `tests/architecture/`, `contracts/`, `db/`, `scripts/verify.sh`, `.github/workflows/protected-verify.yml`.
- **Retry budget:** 3

## Implementation Plan

1. Mirror canonical `.agents/skills/`, sync `.claude/skills/`, and add `CLAUDE.md`, `templates/change-spec-template.md`, `scripts/{sync-skill-adapters,validate-skills}.mjs`, and `tests/skills.test.mjs`.
2. Update `AGENTS.md`, `README.md`, `Makefile`, `.gitignore`, and `.github/CODEOWNERS`.
3. Run skill validation, skill tests, Go build/vet/unit tests, and non-DB architecture tests.

## Verification Strategy

- **Local implementation checks:** `make verify-skills`, `make test-skills`, `go build ./...`, `go vet ./...`, `go test -race -count=1 ./internal/...`, non-DB `./tests/architecture/...` tests.
- **Protected verification:** `Verify PR` and `Verify against main baseline` CI jobs on PR (with PostgreSQL 17).
- **Independent evaluation:** Fresh-context read-only verifier pass against `spec.md` and raw diff.
- **Human approval:** Code Owner review by `@alpercandemir`.
- **Production validation:** Not applicable (reference showcase repository).

## Rollout & Recovery Considerations

Not applicable (additive static skills, templates, scripts, and docs; standard `git revert`).

## Gaps (Blockers, Warnings, Info)

| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| GAP-001 | INFO | OPEN | Local Docker daemon is not running in this environment. | Full `make verify` (PostgreSQL 17 integration, DB role 42501, and protected DB suites) cannot execute locally until Docker starts. | Run all non-DB Go tests (`build`, `vet`, `internal/`, non-DB `tests/architecture/`) plus full Node skill tests locally, and record Docker-dependent suites explicitly as untested local gaps. | `docker ps` returned socket unavailable |
