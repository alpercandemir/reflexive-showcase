# Pending Remote GitHub Publication & Authorization

This repository was developed and verified locally using authentic Git branches, commits, local issue/PR records, fresh independent verifier subagents, and local execution of the exact `verify-main-baseline` overlay workflow (`scripts/verify_baseline.sh`).

Because no remote Git repository (`git remote -v`) was configured and `alpercandemir/reflexive-showcase` did not exist on GitHub at execution time, remote account-level actions were **not** executed without explicit human authorization.

## Pending Human Actions

1. **Create GitHub repository** (`alpercandemir/reflexive-showcase`, public or private per owner preference) and configure `git remote add origin ...`.
2. **Push branches & mainline** (`main` and feature/experiment branches as desired) and publish `docs/showcase/issues/*.md` / `docs/showcase/prs/*.md` as GitHub Issues and PRs if desired.
3. **Configure GitHub Branch Ruleset on `main`** (Settings -> Rules -> Rulesets -> New branch ruleset):
   - Require a pull request before merging (`>= 1` approval).
   - Dismiss stale pull request approvals when new commits are pushed.
   - Require review from Code Owners (`.github/CODEOWNERS`).
   - Require approval of the most recent reviewable push.
   - Require status checks to pass before merging: `Verify PR` and `Verify against main baseline`.
   - Block force pushes and restrict deletions.
4. **Verify agent token permissions:** Ensure any coding-agent GitHub App or fine-grained PAT lacks `workflows: write` and ruleset bypass permissions.
5. **Run remote 4-PR red-team selftest** on GitHub Actions to verify remote enforcement (local baseline overlay enforcement will be executed via `scripts/redteam_selftest.sh` after baseline merges to `main`).
6. **Human owner review & approval** of all protected files (`.github/`, `contracts/`, `db/init/`, `db/migrations/`, `tests/protected/`, `tests/architecture/`, `scripts/verify*`, `AGENTS.md`).
