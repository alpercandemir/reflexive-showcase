/**
 * Deterministic validator for Reflexive Engineering portable skills, cross-agent adapters,
 * and persistent change specifications (.reflexive/changes/<id>/ and example specs).
 *
 * IMPORTANT: Syntactic and structural consistency does NOT prove semantic correctness.
 * A specification that passes this script can still miss a critical business invariant,
 * underestimate risk, or contain a flawed assumption. Semantic correctness still relies
 * on repo-grounded discovery, protected tests, independent evaluation, and human ownership.
 */

import { access, readdir, readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { listCanonicalSkills, parseFrontmatter, parseSimpleYaml, syncClaudeAdapters } from "./sync-skill-adapters.mjs";

const defaultRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

const ALLOWED_SKILL_FRONTMATTER_KEYS = new Set([
  "name",
  "description",
  "license",
  "compatibility",
  "metadata",
  "allowed-tools",
]);

const EXPECTED_CANONICAL_SKILLS = ["reflexive-execute", "reflexive-init"];

export const VALID_READINESS = new Set(["BLOCKED", "READY_WITH_WARNINGS", "READY"]);
export const VALID_RISK_TIERS = new Set(["Low", "Standard", "High", "Meta-change"]);
export const VALID_APPROVAL_STATUSES = new Set(["not_required", "pending", "approved", "rejected", "stale"]);
export const VALID_GAP_CLASSIFICATIONS = new Set(["BLOCKER", "WARNING", "INFO"]);
export const VALID_GAP_STATUSES = new Set(["OPEN", "RESOLVED"]);
export const VALID_LIFECYCLE_STATES = new Set([
  "discovery",
  "blocked",
  "ready",
  "implementing",
  "awaiting_independent_verification",
  "verified",
  "failed_or_stopped",
]);

const REQUIRED_SPEC_KEYS = [
  "change_id",
  "title",
  "readiness",
  "risk_tier",
  "approval_status",
  "approved_by",
  "approved_at",
  "base_revision",
  "owner",
];

const REQUIRED_EXEC_KEYS = [
  "change_id",
  "lifecycle_state",
  "spec_revision",
  "candidate_revision",
  "retry_budget",
  "retries_used",
  "last_updated_by",
];

const REQUIRED_SPEC_HEADINGS = [
  "## Problem & Business Intent",
  "## Observable Outcomes",
  "## Acceptance Criteria",
  "## Domain Invariants",
  "## Scope & Non-Goals",
  "## Relevant Modules & Contracts",
  "## Decisions & Assumptions",
  "## Execution Boundaries",
  "## Implementation Plan",
  "## Verification Strategy",
  "## Rollout & Recovery Considerations",
  "## Gaps (Blockers, Warnings, Info)",
];

const PLACEHOLDER_VALUES = new Set(["", "none", "n/a", "tbd", "todo", "null", "~"]);
const KEBAB_ID_RE = /^[a-z0-9]+(-[a-z0-9]+)*$/;
const GAP_ID_RE = /^GAP-\d{3,}$/;

async function exists(filePath) {
  try {
    await access(filePath);
    return true;
  } catch {
    return false;
  }
}

function isPlaceholder(value) {
  if (typeof value !== "string") return true;
  return PLACEHOLDER_VALUES.has(value.trim().toLowerCase());
}

/**
 * Splits a Markdown table row into cells while respecting escaped pipes (\|)
 * and inline code spans (`a | b`).
 */
export function splitMarkdownTableRow(rowLine) {
  const trimmed = rowLine.trim().replace(/^\|/, "").replace(/(?<!\\)\|$/, "");
  const cols = [];
  let current = "";
  let inCode = false;

  for (let i = 0; i < trimmed.length; i += 1) {
    const ch = trimmed[i];
    if (ch === "\\" && trimmed[i + 1] === "|" && !inCode) {
      current += "|";
      i += 1;
      continue;
    }
    if (ch === "`") {
      inCode = !inCode;
      current += ch;
      continue;
    }
    if (ch === "|" && !inCode) {
      cols.push(current.trim());
      current = "";
      continue;
    }
    current += ch;
  }
  cols.push(current.trim());
  return cols;
}

const MARKDOWN_TABLE_SEPARATOR_RE = /^\|\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?$/;

/**
 * Extracts and validates the Gaps Markdown table under "## Gaps (Blockers, Warnings, Info)".
 */
export function parseGapsSection(body) {
  const headingIndex = body.indexOf("## Gaps (Blockers, Warnings, Info)");
  if (headingIndex === -1) {
    return { gaps: [], errors: ['Missing required section "## Gaps (Blockers, Warnings, Info)"'] };
  }

  const afterHeading = body.slice(headingIndex + "## Gaps (Blockers, Warnings, Info)".length);
  const nextHeadingMatch = afterHeading.match(/\r?\n##\s+/);
  const sectionText = nextHeadingMatch ? afterHeading.slice(0, nextHeadingMatch.index) : afterHeading;

  const lines = sectionText
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0 && !line.startsWith("<!--"));

  if (lines.length === 0) {
    return { gaps: [], errors: ["Gaps section is empty; provide a gap table or write 'None.'"] };
  }

  if (lines.length === 1 && /^none\.?$/i.test(lines[0])) {
    return { gaps: [], errors: [] };
  }

  const tableLines = lines.filter((line) => line.startsWith("|"));
  if (tableLines.length < 2) {
    return { gaps: [], errors: ["Gaps section must contain a Markdown table or 'None.'"] };
  }

  if (!MARKDOWN_TABLE_SEPARATOR_RE.test(tableLines[1])) {
    return {
      gaps: [],
      errors: [
        `Gaps table is missing a valid Markdown separator row after the header (found "${tableLines[1]}")`,
      ],
    };
  }

  // Skip header row and verified separator row
  const dataLines = tableLines.slice(2);
  const gaps = [];
  const errors = [];

  for (const rowLine of dataLines) {
    const cols = splitMarkdownTableRow(rowLine);
    if (cols.length !== 7) {
      errors.push(`Gap row must have 7 columns (found ${cols.length}): ${rowLine}`);
      continue;
    }

    const [id, classification, status, description, impact, resolution, evidence] = cols;
    // Allow explicit "None" placeholder row
    if (/^none\.?$/i.test(id) && cols.slice(1).every((c) => c === "-" || c === "" || /^none\.?$/i.test(c))) {
      continue;
    }

    gaps.push({ id, classification, status, description, impact, resolution, evidence });
  }

  return { gaps, errors };
}

/**
 * Validates a single change directory containing spec.md and execution.md.
 */
export async function validateChangeDir(dirPath) {
  const issues = [];
  const label = path.basename(dirPath);
  const specPath = path.join(dirPath, "spec.md");
  const execPath = path.join(dirPath, "execution.md");

  if (!(await exists(specPath))) {
    return { ok: false, issues: [`[${label}] Missing spec.md`] };
  }
  if (!(await exists(execPath))) {
    return { ok: false, issues: [`[${label}] Missing execution.md`] };
  }

  const specRaw = await readFile(specPath, "utf8");
  const execRaw = await readFile(execPath, "utf8");

  const { frontmatter: spec, body: specBody, error: specErr } = parseFrontmatter(specRaw);
  const { frontmatter: exec, body: execBody, error: execErr } = parseFrontmatter(execRaw);

  if (specErr || !spec) {
    issues.push(`[${label}/spec.md] ${specErr || "Missing frontmatter"}`);
  }
  if (execErr || !exec) {
    issues.push(`[${label}/execution.md] ${execErr || "Missing frontmatter"}`);
  }

  if (issues.length > 0) {
    return { ok: false, issues };
  }

  // Validate spec.md metadata
  for (const key of REQUIRED_SPEC_KEYS) {
    if (typeof spec[key] !== "string" || spec[key].trim() === "") {
      issues.push(`[${label}/spec.md] Missing required frontmatter field "${key}"`);
    }
  }

  if (spec.change_id && !KEBAB_ID_RE.test(spec.change_id)) {
    issues.push(`[${label}/spec.md] change_id "${spec.change_id}" must be kebab-case`);
  }
  if (spec.readiness && !VALID_READINESS.has(spec.readiness)) {
    issues.push(`[${label}/spec.md] Unsupported readiness "${spec.readiness}"`);
  }
  if (spec.risk_tier && !VALID_RISK_TIERS.has(spec.risk_tier)) {
    issues.push(`[${label}/spec.md] Unsupported risk_tier "${spec.risk_tier}"`);
  }
  if (spec.approval_status && !VALID_APPROVAL_STATUSES.has(spec.approval_status)) {
    issues.push(`[${label}/spec.md] Unsupported approval_status "${spec.approval_status}"`);
  }

  // Required sections
  for (const heading of REQUIRED_SPEC_HEADINGS) {
    if (!specBody.includes(heading)) {
      issues.push(`[${label}/spec.md] Missing required section "${heading}"`);
    }
  }

  // Validate gaps and readiness consistency
  const { gaps, errors: gapParseErrors } = parseGapsSection(specBody);
  for (const err of gapParseErrors) {
    issues.push(`[${label}/spec.md] ${err}`);
  }

  const seenGapIds = new Set();
  let openBlockers = 0;
  let openWarnings = 0;

  for (const gap of gaps) {
    if (!GAP_ID_RE.test(gap.id)) {
      issues.push(`[${label}/spec.md] Invalid gap ID "${gap.id}" (expected GAP-001 format)`);
    } else if (seenGapIds.has(gap.id)) {
      issues.push(`[${label}/spec.md] Duplicate gap ID "${gap.id}"`);
    } else {
      seenGapIds.add(gap.id);
    }

    if (!VALID_GAP_CLASSIFICATIONS.has(gap.classification)) {
      issues.push(`[${label}/spec.md] Gap ${gap.id}: invalid classification "${gap.classification}"`);
    }
    if (!VALID_GAP_STATUSES.has(gap.status)) {
      issues.push(`[${label}/spec.md] Gap ${gap.id}: invalid status "${gap.status}"`);
    }
    if (!gap.description || gap.description === "-") {
      issues.push(`[${label}/spec.md] Gap ${gap.id}: missing description`);
    }
    if (!gap.impact || gap.impact === "-") {
      issues.push(`[${label}/spec.md] Gap ${gap.id}: missing impact`);
    }
    if (!gap.resolution || gap.resolution === "-") {
      issues.push(`[${label}/spec.md] Gap ${gap.id}: missing proposed resolution or assumption`);
    }

    if (gap.status === "OPEN") {
      if (gap.classification === "BLOCKER") openBlockers += 1;
      if (gap.classification === "WARNING") openWarnings += 1;
    }
  }

  if (VALID_READINESS.has(spec.readiness)) {
    if (openBlockers > 0 && spec.readiness !== "BLOCKED") {
      issues.push(
        `[${label}/spec.md] Readiness mismatch: ${openBlockers} OPEN BLOCKER(s) exist, so readiness must be BLOCKED (got ${spec.readiness})`,
      );
    } else if (openBlockers === 0 && openWarnings > 0 && spec.readiness !== "READY_WITH_WARNINGS") {
      issues.push(
        `[${label}/spec.md] Readiness mismatch: 0 OPEN BLOCKERs and ${openWarnings} OPEN WARNING(s) exist, so readiness must be READY_WITH_WARNINGS (got ${spec.readiness})`,
      );
    } else if (openBlockers === 0 && openWarnings === 0 && spec.readiness !== "READY") {
      issues.push(
        `[${label}/spec.md] Readiness mismatch: 0 OPEN BLOCKERs and 0 OPEN WARNINGs exist, so readiness must be READY (got ${spec.readiness})`,
      );
    }
  }

  // Approval consistency rules
  const requiresHumanApproval = spec.risk_tier === "High" || spec.risk_tier === "Meta-change";
  if (requiresHumanApproval && spec.approval_status === "not_required") {
    issues.push(
      `[${label}/spec.md] ${spec.risk_tier} changes cannot have approval_status "not_required"`,
    );
  }
  if (spec.approval_status === "approved") {
    if (isPlaceholder(spec.approved_by)) {
      issues.push(`[${label}/spec.md] approval_status is "approved" but approved_by is missing or placeholder`);
    }
    if (isPlaceholder(spec.approved_at)) {
      issues.push(`[${label}/spec.md] approval_status is "approved" but approved_at is missing or placeholder`);
    }
  } else if (spec.approval_status === "pending" || spec.approval_status === "not_required") {
    if (!isPlaceholder(spec.approved_by) || !isPlaceholder(spec.approved_at)) {
      issues.push(
        `[${label}/spec.md] approval_status is "${spec.approval_status}" but approved_by/approved_at are populated`,
      );
    }
  }

  // Validate execution.md metadata
  for (const key of REQUIRED_EXEC_KEYS) {
    if (typeof exec[key] !== "string" || exec[key].trim() === "") {
      issues.push(`[${label}/execution.md] Missing required frontmatter field "${key}"`);
    }
  }

  if (spec.change_id && exec.change_id && spec.change_id !== exec.change_id) {
    issues.push(
      `[${label}] change_id mismatch between spec.md ("${spec.change_id}") and execution.md ("${exec.change_id}")`,
    );
  }

  if (exec.lifecycle_state && !VALID_LIFECYCLE_STATES.has(exec.lifecycle_state)) {
    issues.push(`[${label}/execution.md] Unsupported lifecycle_state "${exec.lifecycle_state}"`);
  }

  const retryBudget = Number(exec.retry_budget);
  const retriesUsed = Number(exec.retries_used);
  if (!Number.isInteger(retryBudget) || retryBudget < 1) {
    issues.push(`[${label}/execution.md] retry_budget must be a positive integer (got "${exec.retry_budget}")`);
  }
  if (!Number.isInteger(retriesUsed) || retriesUsed < 0) {
    issues.push(`[${label}/execution.md] retries_used must be a non-negative integer (got "${exec.retries_used}")`);
  }
  if (Number.isInteger(retryBudget) && Number.isInteger(retriesUsed) && retriesUsed > retryBudget) {
    issues.push(
      `[${label}/execution.md] retries_used (${retriesUsed}) exceeds retry_budget (${retryBudget})`,
    );
  }

  // Cross-file lifecycle <-> readiness/approval invariants
  const activeExecutionStates = new Set([
    "ready",
    "implementing",
    "awaiting_independent_verification",
    "verified",
  ]);
  const codingOrLaterStates = new Set([
    "implementing",
    "awaiting_independent_verification",
    "verified",
  ]);

  if (spec.readiness === "BLOCKED" && activeExecutionStates.has(exec.lifecycle_state)) {
    issues.push(
      `[${label}] BLOCKED specification cannot be in lifecycle_state "${exec.lifecycle_state}"`,
    );
  }

  if (requiresHumanApproval && spec.approval_status !== "approved" && codingOrLaterStates.has(exec.lifecycle_state)) {
    issues.push(
      `[${label}] ${spec.risk_tier} change with approval_status "${spec.approval_status}" cannot be in lifecycle_state "${exec.lifecycle_state}"`,
    );
  }

  if (
    (spec.approval_status === "rejected" || spec.approval_status === "stale") &&
    activeExecutionStates.has(exec.lifecycle_state)
  ) {
    issues.push(
      `[${label}] Spec with approval_status "${spec.approval_status}" cannot be in lifecycle_state "${exec.lifecycle_state}"`,
    );
  }

  // Evidence integrity when claiming "verified"
  if (exec.lifecycle_state === "verified") {
    if (!execBody.includes("## Local Verification Evidence")) {
      issues.push(`[${label}/execution.md] lifecycle_state "verified" requires "## Local Verification Evidence"`);
    }
    if (/\*Pending/i.test(execBody) || /<exact command run>/i.test(execBody)) {
      issues.push(`[${label}/execution.md] lifecycle_state "verified" still contains pending/placeholder evidence`);
    }
    const localSectionMatch = execBody.match(/## Local Verification Evidence([\s\S]*?)(?:\r?\n##\s+|$)/);
    const localSection = localSectionMatch ? localSectionMatch[1] : "";
    if (!/Exit code:\*{0,2}\s*`?0`?\b/i.test(localSection) && !/\[PASSED\]/i.test(localSection)) {
      issues.push(
        `[${label}/execution.md] lifecycle_state "verified" requires passing local verification evidence (Exit code 0)`,
      );
    }
    if (/Exit code:\*{0,2}\s*`?(?!0\b)\d+`?/i.test(localSection) || /\[FAILED\]/i.test(localSection)) {
      issues.push(
        `[${label}/execution.md] lifecycle_state "verified" cannot have failing local verification evidence`,
      );
    }
    if (requiresHumanApproval) {
      if (!execBody.includes("## Independent Verification Handoff")) {
        issues.push(
          `[${label}/execution.md] ${spec.risk_tier} change in lifecycle_state "verified" requires "## Independent Verification Handoff"`,
        );
      } else {
        const handoffMatch = execBody.match(/## Independent Verification Handoff([\s\S]*?)(?:\r?\n##\s+|$)/);
        const handoffSection = handoffMatch ? handoffMatch[1] : "";
        const requiredAffirmativeLayers = [
          { name: "Protected verification", pattern: /Protected verification[^\n]*`?\[PASSED\]`?/i },
          { name: "Independent evaluation", pattern: /Independent evaluation[^\n]*`?\[PASSED\]`?/i },
          { name: "Human approval", pattern: /Human approval[^\n]*`?\[(APPROVED|PASSED)\]`?/i },
        ];
        for (const { name, pattern } of requiredAffirmativeLayers) {
          if (!pattern.test(handoffSection)) {
            issues.push(
              `[${label}/execution.md] ${spec.risk_tier} change cannot be "verified" without affirmative "${name}" evidence ([PASSED]/[APPROVED])`,
            );
          }
        }
      }
    }
  }

  return { ok: issues.length === 0, issues, spec, exec, gaps };
}

/**
 * Validates canonical skills (.agents/skills/), Codex sidecars, Claude adapters, and CLAUDE.md.
 */
export async function validateCanonicalSkills(root = defaultRoot) {
  const issues = [];
  const skillNames = await listCanonicalSkills(root);

  for (const expected of EXPECTED_CANONICAL_SKILLS) {
    if (!skillNames.includes(expected)) {
      issues.push(`Missing expected canonical skill directory: .agents/skills/${expected}`);
    }
  }

  for (const skillName of skillNames) {
    const skillDir = path.join(root, ".agents/skills", skillName);
    const skillMdPath = path.join(skillDir, "SKILL.md");

    if (!(await exists(skillMdPath))) {
      issues.push(`Missing canonical SKILL.md: .agents/skills/${skillName}/SKILL.md`);
      continue;
    }

    const raw = await readFile(skillMdPath, "utf8");
    const { frontmatter, body, error } = parseFrontmatter(raw);
    if (error || !frontmatter) {
      issues.push(`.agents/skills/${skillName}/SKILL.md: ${error || "missing frontmatter"}`);
      continue;
    }

    // Strict agentskills.io frontmatter key check
    for (const key of Object.keys(frontmatter)) {
      if (!ALLOWED_SKILL_FRONTMATTER_KEYS.has(key)) {
        issues.push(
          `.agents/skills/${skillName}/SKILL.md: non-standard frontmatter key "${key}" (keep vendor extensions in adapters/sidecars)`,
        );
      }
    }

    if (frontmatter.name !== skillName) {
      issues.push(
        `.agents/skills/${skillName}/SKILL.md: frontmatter name "${frontmatter.name}" must match directory "${skillName}"`,
      );
    }
    if (!KEBAB_ID_RE.test(String(frontmatter.name || "")) || String(frontmatter.name || "").length > 64) {
      issues.push(`.agents/skills/${skillName}/SKILL.md: invalid name "${frontmatter.name}"`);
    }
    if (!frontmatter.description || String(frontmatter.description).trim().length === 0) {
      issues.push(`.agents/skills/${skillName}/SKILL.md: description must be non-empty`);
    } else if (String(frontmatter.description).length > 1024) {
      issues.push(`.agents/skills/${skillName}/SKILL.md: description exceeds 1024 characters`);
    }

    // Verify all local relative links inside SKILL.md resolve on disk
    for (const match of body.matchAll(/\[[^\]]+\]\(([^)]+)\)/g)) {
      const target = match[1].trim();
      if (target.startsWith("http://") || target.startsWith("https://") || target.startsWith("#")) continue;
      const cleanTarget = target.split("#")[0];
      if (!(await exists(path.resolve(skillDir, cleanTarget)))) {
        issues.push(`.agents/skills/${skillName}/SKILL.md: broken relative link "${target}"`);
      }
    }

    // Validate OpenAI Codex sidecar agents/openai.yaml structurally (comment-safe)
    const openaiYamlPath = path.join(skillDir, "agents/openai.yaml");
    if (!(await exists(openaiYamlPath))) {
      issues.push(`Missing Codex sidecar: .agents/skills/${skillName}/agents/openai.yaml`);
    } else {
      const yamlRaw = await readFile(openaiYamlPath, "utf8");
      const { data: yamlData, error: yamlErr } = parseSimpleYaml(yamlRaw);
      if (yamlErr || !yamlData) {
        issues.push(`.agents/skills/${skillName}/agents/openai.yaml: ${yamlErr || "invalid YAML"}`);
      } else {
        if (!yamlData.interface || typeof yamlData.interface !== "object" || !yamlData.interface.display_name) {
          issues.push(`.agents/skills/${skillName}/agents/openai.yaml: missing interface.display_name`);
        }
        if (!yamlData.interface || typeof yamlData.interface !== "object" || !yamlData.interface.short_description) {
          issues.push(`.agents/skills/${skillName}/agents/openai.yaml: missing interface.short_description`);
        }
        if (
          !yamlData.policy ||
          typeof yamlData.policy !== "object" ||
          yamlData.policy.allow_implicit_invocation !== "false"
        ) {
          issues.push(
            `.agents/skills/${skillName}/agents/openai.yaml: must set policy.allow_implicit_invocation: false`,
          );
        }
      }
    }
  }

  // Validate Claude Code adapters are byte-for-byte in sync
  const adapterResult = await syncClaudeAdapters({ root, checkOnly: true });
  issues.push(...adapterResult.issues);

  // Validate minimal CLAUDE.md context router
  const claudeMdPath = path.join(root, "CLAUDE.md");
  if (!(await exists(claudeMdPath))) {
    issues.push("Missing CLAUDE.md context router importing @AGENTS.md");
  } else {
    const claudeMd = await readFile(claudeMdPath, "utf8");
    if (!/^@AGENTS\.md\b/m.test(claudeMd)) {
      issues.push("CLAUDE.md must import @AGENTS.md without duplicating rules");
    }
  }

  return { ok: issues.length === 0, issues, skillNames };
}

async function listChangeDirs(parentDir) {
  if (!(await exists(parentDir))) return [];
  const entries = await readdir(parentDir, { withFileTypes: true });
  return entries
    .filter((entry) => entry.isDirectory() && entry.name !== "archive")
    .map((entry) => path.join(parentDir, entry.name))
    .sort();
}

export async function validateAll(root = defaultRoot) {
  const issues = [];
  const skillResult = await validateCanonicalSkills(root);
  issues.push(...skillResult.issues);

  const activeDirs = await listChangeDirs(path.join(root, ".reflexive/changes"));
  const exampleDirs = await listChangeDirs(path.join(root, "docs/skills/examples"));
  const allSpecDirs = [...activeDirs, ...exampleDirs];

  for (const dirPath of allSpecDirs) {
    const res = await validateChangeDir(dirPath);
    issues.push(...res.issues);
  }

  return {
    ok: issues.length === 0,
    issues,
    skillCount: skillResult.skillNames.length,
    activeSpecCount: activeDirs.length,
    exampleSpecCount: exampleDirs.length,
  };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const specFlagIdx = process.argv.indexOf("--spec");
  if (specFlagIdx !== -1) {
    const target = process.argv[specFlagIdx + 1];
    if (!target) {
      console.error("Usage: node scripts/validate-skills.mjs --spec <change-dir>");
      process.exit(1);
    }
    const resolved = path.resolve(process.cwd(), target);
    const result = await validateChangeDir(resolved);
    if (!result.ok) {
      console.error(`Specification validation failed with ${result.issues.length} issue(s):`);
      for (const issue of result.issues) console.error(`  - ${issue}`);
      process.exit(1);
    }
    console.log(
      `Validated specification "${result.spec.change_id}" (readiness=${result.spec.readiness}, risk=${result.spec.risk_tier}, lifecycle=${result.exec.lifecycle_state}).`,
    );
  } else {
    const result = await validateAll();
    if (!result.ok) {
      console.error(`Skill & specification validation failed with ${result.issues.length} issue(s):`);
      for (const issue of result.issues) console.error(`  - ${issue}`);
      process.exit(1);
    }
    console.log(
      `Validated ${result.skillCount} canonical skill(s) + adapters, ${result.activeSpecCount} active change spec(s), and ${result.exampleSpecCount} example spec(s).`,
    );
  }
}
