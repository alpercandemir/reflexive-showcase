import assert from "node:assert/strict";
import { cp, mkdtemp, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { describe, it } from "node:test";
import { fileURLToPath } from "node:url";
import { syncClaudeAdapters } from "../scripts/sync-skill-adapters.mjs";
import { validateAll, validateCanonicalSkills, validateChangeDir } from "../scripts/validate-skills.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function buildSpec({
  changeId = "sample-change",
  title = "Sample Change",
  readiness = "READY",
  riskTier = "Standard",
  approvalStatus = "not_required",
  approvedBy = "none",
  approvedAt = "none",
  gapsTable = "None.",
} = {}) {
  return `---
change_id: ${changeId}
title: ${title}
readiness: ${readiness}
risk_tier: ${riskTier}
approval_status: ${approvalStatus}
approved_by: ${approvedBy}
approved_at: ${approvedAt}
base_revision: 3837d5c
owner: @maintainer
---

# Change Specification: ${title}

## Problem & Business Intent
Sample problem statement.

## Observable Outcomes
1. Sample outcome.

## Acceptance Criteria
1. Happy path works.
2. Error path fails safely.

## Domain Invariants
- Invariant holds.

## Scope & Non-Goals
### In Scope
- Sample module.

### Non-Goals
- Unrelated modules.

## Relevant Modules & Contracts
- \`orders/\` — sample module.

## Decisions & Assumptions
- **DEC-001:** Sample decision.

## Execution Boundaries
- **Authorized paths:** \`orders/\`
- **Protected paths:** \`tests/protected/\`
- **Retry budget:** 3

## Implementation Plan
1. Implement behavior.

## Verification Strategy
- **Local implementation checks:** \`make verify\`

## Rollout & Recovery Considerations
Not applicable.

## Gaps (Blockers, Warnings, Info)

${gapsTable}
`;
}

function buildExec({
  changeId = "sample-change",
  lifecycleState = "ready",
  retryBudget = 3,
  retriesUsed = 0,
  bodyExtra = "",
} = {}) {
  return `---
change_id: ${changeId}
lifecycle_state: ${lifecycleState}
spec_revision: 3837d5c
candidate_revision: working-tree
retry_budget: ${retryBudget}
retries_used: ${retriesUsed}
last_updated_by: test-runner
---

# Execution Record: ${changeId}

## Current Status
- **Lifecycle state:** \`${lifecycleState}\`

## Local Verification Evidence
- **Command:** \`make verify\`
- **Exit code:** \`0\`

## Independent Verification Handoff
${bodyExtra || "- **Local implementation checks:** [PASSED]"}
`;
}

async function withTempChange(specContent, execContent, fn) {
  const dir = await mkdtemp(path.join(os.tmpdir(), "reflexive-spec-test-"));
  try {
    await writeFile(path.join(dir, "spec.md"), specContent, "utf8");
    await writeFile(path.join(dir, "execution.md"), execContent, "utf8");
    return await fn(dir);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
}

describe("Canonical skills and cross-agent adapters", () => {
  it("validates canonical .agents/skills, Codex sidecars, Claude adapters, and CLAUDE.md", async () => {
    const res = await validateCanonicalSkills(repoRoot);
    assert.equal(res.ok, true, `Unexpected validation issues:\n${res.issues.join("\n")}`);
    assert.deepEqual(res.skillNames, ["reflexive-execute", "reflexive-init"]);
  });

  it("detects out-of-sync Claude Code adapters", async () => {
    const tmpRoot = await mkdtemp(path.join(os.tmpdir(), "reflexive-adapter-test-"));
    try {
      await cp(path.join(repoRoot, ".agents"), path.join(tmpRoot, ".agents"), { recursive: true });
      await cp(path.join(repoRoot, ".claude"), path.join(tmpRoot, ".claude"), { recursive: true });
      await cp(path.join(repoRoot, "CLAUDE.md"), path.join(tmpRoot, "CLAUDE.md"));

      // Tamper with one adapter
      await writeFile(
        path.join(tmpRoot, ".claude/skills/reflexive-execute/SKILL.md"),
        "---\nname: reflexive-execute\ndescription: tampered\n---\n",
        "utf8",
      );

      const syncCheck = await syncClaudeAdapters({ root: tmpRoot, checkOnly: true });
      assert.ok(
        syncCheck.issues.some((msg) => msg.includes("Out-of-sync Claude adapter")),
        `Expected out-of-sync error, got: ${syncCheck.issues.join("; ")}`,
      );
    } finally {
      await rm(tmpRoot, { recursive: true, force: true });
    }
  });

  it("rejects vendor-specific frontmatter keys inside canonical .agents/skills/SKILL.md", async () => {
    const tmpRoot = await mkdtemp(path.join(os.tmpdir(), "reflexive-frontmatter-test-"));
    try {
      await cp(path.join(repoRoot, ".agents"), path.join(tmpRoot, ".agents"), { recursive: true });
      await cp(path.join(repoRoot, ".claude"), path.join(tmpRoot, ".claude"), { recursive: true });
      await cp(path.join(repoRoot, "CLAUDE.md"), path.join(tmpRoot, "CLAUDE.md"));

      const badSkillPath = path.join(tmpRoot, ".agents/skills/reflexive-init/SKILL.md");
      await writeFile(
        badSkillPath,
        "---\nname: reflexive-init\ndescription: test\ndisable-model-invocation: true\n---\n\n# Body\n",
        "utf8",
      );

      const res = await validateCanonicalSkills(tmpRoot);
      assert.equal(res.ok, false);
      assert.ok(res.issues.some((msg) => msg.includes('non-standard frontmatter key "disable-model-invocation"')));
    } finally {
      await rm(tmpRoot, { recursive: true, force: true });
    }
  });
});

describe("Change specification deterministic invariants", () => {
  it("accepts a clean READY Standard specification", async () => {
    await withTempChange(buildSpec(), buildExec(), async (dir) => {
      const res = await validateChangeDir(dir);
      assert.equal(res.ok, true, res.issues.join("\n"));
    });
  });

  it("rejects READY when an OPEN BLOCKER exists", async () => {
    const gaps = [
      "| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |",
      "| --- | --- | --- | --- | --- | --- | --- |",
      "| GAP-001 | BLOCKER | OPEN | Missing fee rule | Could miscalculate refund | Ask finance owner | contracts/refund.json |",
    ].join("\n");

    await withTempChange(buildSpec({ readiness: "READY", gapsTable: gaps }), buildExec(), async (dir) => {
      const res = await validateChangeDir(dir);
      assert.equal(res.ok, false);
      assert.ok(res.issues.some((msg) => msg.includes("OPEN BLOCKER")));
    });
  });

  it("rejects READY when an OPEN WARNING exists (must be READY_WITH_WARNINGS)", async () => {
    const gaps = [
      "| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |",
      "| --- | --- | --- | --- | --- | --- | --- |",
      "| GAP-001 | WARNING | OPEN | Default page size unspecified | Minor UX pagination default | Default to 50 rows, reversible | httpapi/orders.go |",
    ].join("\n");

    await withTempChange(buildSpec({ readiness: "READY", gapsTable: gaps }), buildExec(), async (dir) => {
      const res = await validateChangeDir(dir);
      assert.equal(res.ok, false);
      assert.ok(res.issues.some((msg) => msg.includes("READY_WITH_WARNINGS")));
    });
  });

  it("rejects duplicate gap IDs", async () => {
    const gaps = [
      "| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |",
      "| --- | --- | --- | --- | --- | --- | --- |",
      "| GAP-001 | WARNING | OPEN | First warning | Minor | Assume A | fileA |",
      "| GAP-001 | INFO | OPEN | Second observation | None | Note B | fileB |",
    ].join("\n");

    await withTempChange(
      buildSpec({ readiness: "READY_WITH_WARNINGS", gapsTable: gaps }),
      buildExec(),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes('Duplicate gap ID "GAP-001"')));
      },
    );
  });

  it("rejects High-risk change with approval_status not_required", async () => {
    await withTempChange(
      buildSpec({ riskTier: "High", approvalStatus: "not_required" }),
      buildExec({ lifecycleState: "discovery" }),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes('High changes cannot have approval_status "not_required"')));
      },
    );
  });

  it("rejects approved status with missing approver metadata", async () => {
    await withTempChange(
      buildSpec({ riskTier: "High", approvalStatus: "approved", approvedBy: "none", approvedAt: "none" }),
      buildExec({ lifecycleState: "ready" }),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes("approved_by is missing")));
        assert.ok(res.issues.some((msg) => msg.includes("approved_at is missing")));
      },
    );
  });

  it("rejects High-risk execution while approval is still pending", async () => {
    await withTempChange(
      buildSpec({ riskTier: "High", approvalStatus: "pending" }),
      buildExec({ lifecycleState: "implementing" }),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes('approval_status "pending" cannot be in lifecycle_state "implementing"')));
      },
    );
  });

  it("rejects BLOCKED spec in implementing state", async () => {
    const gaps = [
      "| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |",
      "| --- | --- | --- | --- | --- | --- | --- |",
      "| GAP-001 | BLOCKER | OPEN | Unresolved rule | Blocks coding | Escalate | docs/domain.md |",
    ].join("\n");

    await withTempChange(
      buildSpec({ readiness: "BLOCKED", gapsTable: gaps }),
      buildExec({ lifecycleState: "implementing" }),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes('BLOCKED specification cannot be in lifecycle_state "implementing"')));
      },
    );
  });

  it("rejects retries_used exceeding retry_budget", async () => {
    await withTempChange(
      buildSpec(),
      buildExec({ lifecycleState: "implementing", retryBudget: 3, retriesUsed: 4 }),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes("exceeds retry_budget")));
      },
    );
  });

  it("rejects High-risk verified claim while independent verification is PENDING", async () => {
    await withTempChange(
      buildSpec({ riskTier: "High", approvalStatus: "approved", approvedBy: "@payments-lead", approvedAt: "2026-12-06" }),
      buildExec({
        lifecycleState: "verified",
        bodyExtra: [
          "- **Protected verification:** [PASSED]",
          "- **Independent evaluation:** [PENDING]",
          "- **Human approval:** [APPROVED]",
        ].join("\n"),
      }),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes('"Independent evaluation"')));
      },
    );
  });

  it("rejects empty YAML frontmatter scalars (no {} coercion bypass)", async () => {
    const emptyFieldsSpec = buildSpec({
      riskTier: "High",
      approvalStatus: "approved",
      approvedBy: "",
      approvedAt: "",
    });
    await withTempChange(emptyFieldsSpec, buildExec({ lifecycleState: "ready" }), async (dir) => {
      const res = await validateChangeDir(dir);
      assert.equal(res.ok, false);
      assert.ok(res.issues.some((msg) => msg.includes('Missing required frontmatter field "approved_by"')));
      assert.ok(res.issues.some((msg) => msg.includes('Missing required frontmatter field "approved_at"')));
    });
  });

  it("rejects High-risk verified claim when handoff layers are [N/A] or local exit code is non-zero", async () => {
    const failedLocalExec = buildExec({
      lifecycleState: "verified",
      bodyExtra: [
        "- **Protected verification:** [N/A]",
        "- **Independent evaluation:** [N/A]",
        "- **Human approval:** [N/A]",
      ].join("\n"),
    }).replace("- **Exit code:** `0`", "- **Exit code:** `1`");

    await withTempChange(
      buildSpec({ riskTier: "High", approvalStatus: "approved", approvedBy: "@payments-lead", approvedAt: "2026-12-06" }),
      failedLocalExec,
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes("passing local verification evidence")));
        assert.ok(res.issues.some((msg) => msg.includes('"Protected verification"')));
        assert.ok(res.issues.some((msg) => msg.includes('"Independent evaluation"')));
        assert.ok(res.issues.some((msg) => msg.includes('"Human approval"')));
      },
    );
  });

  it("rejects Gaps table missing separator row so BLOCKER rows cannot be silently dropped", async () => {
    const malformedGaps = [
      "| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |",
      "| GAP-001 | BLOCKER | OPEN | Missing rule | Breaks invariant | Escalate | docs/domain.md |",
    ].join("\n");

    await withTempChange(
      buildSpec({ readiness: "READY", gapsTable: malformedGaps }),
      buildExec(),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, false);
        assert.ok(res.issues.some((msg) => msg.includes("missing a valid Markdown separator row")));
      },
    );
  });

  it("handles escaped pipes and inline code pipes inside Gaps table cells", async () => {
    const pipedGaps = [
      "| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |",
      "| --- | --- | --- | --- | --- | --- | --- |",
      "| GAP-001 | WARNING | OPEN | Format supports `a | b` and x \\| y | Minor formatting choice | Default to `a | b` | docs/api.md |",
    ].join("\n");

    await withTempChange(
      buildSpec({ readiness: "READY_WITH_WARNINGS", gapsTable: pipedGaps }),
      buildExec(),
      async (dir) => {
        const res = await validateChangeDir(dir);
        assert.equal(res.ok, true, res.issues.join("\n"));
      },
    );
  });

  it("rejects commented-out allow_implicit_invocation: false in Codex openai.yaml", async () => {
    const tmpRoot = await mkdtemp(path.join(os.tmpdir(), "reflexive-codex-yaml-test-"));
    try {
      await cp(path.join(repoRoot, ".agents"), path.join(tmpRoot, ".agents"), { recursive: true });
      await cp(path.join(repoRoot, ".claude"), path.join(tmpRoot, ".claude"), { recursive: true });
      await cp(path.join(repoRoot, "CLAUDE.md"), path.join(tmpRoot, "CLAUDE.md"));

      await writeFile(
        path.join(tmpRoot, ".agents/skills/reflexive-execute/agents/openai.yaml"),
        [
          "interface:",
          '  display_name: "Reflexive Execute"',
          '  short_description: "Test"',
          "policy:",
          "  # allow_implicit_invocation: false",
          "  allow_implicit_invocation: true",
          "",
        ].join("\n"),
        "utf8",
      );

      const res = await validateCanonicalSkills(tmpRoot);
      assert.equal(res.ok, false);
      assert.ok(res.issues.some((msg) => msg.includes("allow_implicit_invocation: false")));
    } finally {
      await rm(tmpRoot, { recursive: true, force: true });
    }
  });
});

describe("Repository active specs and worked examples", () => {
  it("validates all active specs and worked examples in the repository", async () => {
    const res = await validateAll(repoRoot);
    assert.equal(res.ok, true, `Validation failed:\n${res.issues.join("\n")}`);
    assert.ok(res.activeSpecCount >= 1, "Expected at least one active change spec");
  });
});
