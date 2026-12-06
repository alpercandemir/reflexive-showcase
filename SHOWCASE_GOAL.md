# Goal: Build a Living Reference Implementation of Reflexive Engineering

## 1. Mission

Build a realistic, production-oriented reference implementation of the Reflexive Engineering playbook in a dedicated repository named `reflexive-showcase`.

The primary objective is not simply to build an order and payment application. It is to demonstrate, evaluate, and validate how humans and AI coding agents can develop, verify, release, and evolve a non-trivial software system by applying the playbook's engineering practices.

The resulting repository should be a credible, standalone, publicly shareable engineering reference containing:

- Working software.
- Meaningful business requirements.
- Explicit architectural boundaries.
- Executable engineering safeguards.
- Authentic Git history.
- Real issues and pull requests.
- Reproducible verification evidence.
- Controlled operational experiments.
- Durable repository knowledge.
- An honest assessment of the playbook's effectiveness.

A software engineer visiting the repository should understand both what was built and how it was built.

The project must demonstrate engineering substance rather than merely presenting a polished application surrounded by generated documentation.

## 2. Source of Truth

Study the following resources before making implementation decisions:

- Reflexive Engineering playbook: https://alpercandemir.github.io/reflexive-engineering/
- Playbook source repository: https://github.com/alpercandemir/reflexive-engineering

Read the entire playbook, including:

- Overview and underlying principles.
- Quick start and seven engineering habits.
- Human and agent responsibilities.
- All five lifecycle stages.
- All three feedback loops.
- End-to-end walkthrough.
- Adoption guidance.
- Anti-patterns.
- Starter kit and templates.
- Detailed examples and supplementary guidance.

Treat the current playbook as the primary source of truth. Record the source revision against which the implementation is evaluated.

Create a lightweight, continuously updated practice coverage map containing:

- Practice or principle.
- Relevant playbook reference.
- Implementation location.
- Enforcement mechanism, where applicable.
- Reproduction instructions or supporting evidence.
- Current implementation status.
- Limitations or deviations.

Use explicit statuses such as:

- Implemented.
- Mechanically enforced.
- Demonstrated.
- Simulated.
- Pending human action.
- Blocked.
- Not applicable.

Do not silently omit applicable practices.

If a recommendation is ambiguous, impractical, contradictory, or unnecessarily expensive, investigate it and document the conclusion.

The showcase must remain faithful to the playbook without treating it as unquestionable doctrine.

## 3. Repository Strategy

Use `reflexive-showcase` as the dedicated repository.

Keep it independently maintained and understandable without requiring knowledge of the original playbook repository or other projects.

Do not modify the original Forge Relay repository, Undertow repository, or any unrelated repository.

Prepare a companion case study that can later be incorporated into the Reflexive Engineering website, but do not publish changes to the original website without authorization.

The reference implementation must not depend on proprietary agent orchestration tools, a particular AI model, or a specific coding assistant.

Codex is the implementation agent for this project, not a runtime dependency.

## 4. Application Domain

Build an Order & Payment Lifecycle Service.

Use the paid order cancellation and asynchronous refund scenario from the playbook as the central development narrative.

Create a realistic application around that scenario, with enough business complexity to expose meaningful engineering challenges.

The application should incrementally support:

### Order management

- Order creation.
- Order lifecycle and explicit state transitions.
- Customer and tenant ownership.
- Order retrieval and filtering.
- Dispatch and fulfillment.
- Cancellation eligibility.
- Cancellation before dispatch.

### Payment management

- Payment authorization.
- Payment capture.
- Payment status tracking.
- Idempotent payment requests.
- Ambiguous payment outcomes.
- Payment provider callbacks.
- Payment reconciliation.

### Refund management

- Asynchronous full refunds.
- Partial refunds.
- Stable refund identities.
- Refund deduplication.
- Retry and reconciliation workflows.
- Refund lifecycle tracking.
- Protection against refunding more than the captured amount.

### Reliable processing

- Transactional outbox or an equivalent justified mechanism.
- Reliable background processing.
- Retry and backoff.
- Timeout handling.
- Duplicate and out-of-order event handling.
- Worker crash recovery.
- Audit trails.

### Operational capabilities

- Structured logs.
- Correlation identifiers.
- Business-level metrics.
- Feature flags.
- Controlled rollout.
- Operational failure scenarios.
- Reconciliation and recovery commands.

Use realistic monetary representations. Avoid floating-point arithmetic for money.

Explicitly model important business invariants and distinguish internal state from external payment provider state.

Do not turn the project into a complete e-commerce platform.

Shopping carts, product catalogs, complex user interfaces, logistics networks, and unrelated capabilities are outside the primary scope.

## 5. Payment Provider Simulator

Implement a deterministic, configurable payment provider simulator.

The simulator must behave like a meaningful external dependency rather than a collection of trivial success-only mocks.

Support scenarios including:

- Successful authorization and capture.
- Rejected payments.
- Successful provider operations followed by network timeouts.
- Duplicate webhook delivery.
- Delayed webhook delivery.
- Out-of-order events.
- Temporary provider unavailability.
- Worker crashes and restarts.
- Provider idempotency window expiration.
- Ambiguous payment and refund outcomes.

Where useful, introduce controllable clocks and deterministic scheduling to make difficult failure scenarios reproducible.

The system must demonstrate the difference between:

- Retrying a safe operation.
- Retrying an operation with a stable idempotency identity.
- Reconciling an ambiguous external outcome.
- Escalating an unresolved financial inconsistency.

Never connect to a real payment provider, process real customer data, or move real money.

## 6. Technical Direction

Choose a pragmatic and maintainable technology stack based on the requirements of the application.

Prefer a mature ecosystem such as Java, Go, or Python.

Evaluate the available development environment and choose one stack that provides:

- Strong domain modeling.
- Reliable database transactions.
- Explicit architecture boundaries.
- Straightforward integration testing.
- Deterministic verification.
- Good local development ergonomics.
- Mature observability and tooling.

Prefer:

- PostgreSQL.
- REST APIs with explicit contracts.
- A modular monolith.
- A small number of well-defined background workers.
- Docker Compose or an equivalent reproducible local environment.
- GitHub Actions.
- One consistent development command interface.

Do not select the language or architecture based on compatibility with Undertow or any optional verification tool.

Record the technology decision and its trade-offs in a concise architecture decision record.

Avoid unnecessary:

- Microservices.
- Kubernetes.
- Distributed infrastructure.
- Message brokers.
- Framework abstractions.
- Agent orchestration platforms.
- Custom workflow engines.
- Premature generalization.

Introduce complexity only when it solves a real application or verification problem.

The application should feel like a credible backend that a small engineering team could actually maintain.

## 7. Apply the Complete Reflexive Engineering Lifecycle

Apply the playbook during development, not retrospectively.

Do not build the entire application first and then generate documentation claiming that the playbook was followed.

Each meaningful iteration must use the repository foundation, intent, execution boundaries, verification mechanisms, and applicable operational feedback available at that point in time.

### Stage 01: Foundation & Harness

Establish a lightweight, agent-ready repository before implementing the main business capabilities.

Demonstrate:

- A concise and discoverable `AGENTS.md`.
- Context routing into relevant module-level documentation.
- Cohesive modules that support local reasoning.
- Explicit architecture and dependency boundaries.
- Domain invariants.
- API and event contracts.
- Mechanically enforced architecture constraints.
- Clear ownership of critical contracts and verification assets.
- Reproducible local development.
- Disposable test state.
- Deterministic fixtures.
- One repeatable local verification command.
- Appropriate capability and permission boundaries.

Provide simple commands for:

- Bootstrap.
- Development.
- Build.
- Lint.
- Test.
- Verification.
- Environment reset.
- Scenario execution.
- Reconciliation.

A newly started coding agent must be able to understand the repository without access to previous chat conversations.

Keep root-level agent instructions concise.

Route agents to relevant context instead of loading every engineering rule into every session.

Prefer executable constraints over prose wherever appropriate.

Avoid creating large documentation hierarchies before they provide a concrete benefit.

### Stage 02: Intent & Specification

Define observable intent before implementing each meaningful change.

Use the playbook's risk-based approach rather than applying an identical specification process to every task.

Demonstrate different treatment for:

- Low-risk changes.
- Standard-risk changes.
- High-risk changes.
- Changes affecting protected verification or engineering policy.

For routine work, prefer a short issue or PR description.

For high-risk changes, explicitly define:

- Business objective.
- Observable acceptance criteria.
- State transitions.
- Critical invariants.
- Relevant edge cases.
- Concurrency scenarios.
- Failure modes.
- Non-goals.
- Ownership.
- Initial risk classification.
- Verification strategy.
- Rollout and pause criteria.

State what evidence would demonstrate that the proposed implementation is wrong.

Keep temporary, task-specific context in issues and pull requests.

Promote knowledge into repository documentation or executable contracts only when it has lasting relevance.

Do not create redundant specification files solely to demonstrate process compliance.

### Stage 03: Bounded Execution

Demonstrate how a coding agent implements changes within explicit boundaries.

Apply:

- Task-specific implementation scope.
- Allowed and protected paths.
- Least-privilege capabilities.
- Small, reviewable changes.
- Local implementation and verification loops.
- Explicit retry budgets.
- Escalation conditions.
- Clean reset or alternative implementation strategies.

When an implementation repeatedly fails, investigate the underlying assumptions instead of accumulating brittle workarounds.

Do not:

- Weaken assertions.
- Skip required tests.
- Change expected outcomes to match incorrect implementations.
- Introduce misleading mocks.
- Disable verification mechanisms.
- Expand scope without justification.
- Change protected policies to make a candidate pass.

Preserve meaningful evidence of failed attempts, discovered problems, and corrective decisions.

Do not retain unnecessary agent transcripts, temporary reasoning, or noisy execution logs.

The implementation process should demonstrate the difference between productive autonomous execution and uncontrolled agent iteration.

### Stage 04: Verification & Risk

Make verification one of the strongest aspects of the showcase.

Implement and demonstrate the playbook's applicable verification practices, including:

- Conventional CI.
- Independent verification against original intent.
- Protected tests and business contracts.
- Base-revision verification assets.
- Architecture and dependency checks.
- Protected-path change detection.
- Risk-based review requirements.
- CODEOWNERS and ownership policies.
- Branch protection or repository rulesets.
- Verification evidence bound to the candidate commit SHA.
- Approval invalidation when relevant candidate changes occur.
- Explicit untested gaps.
- Separation of merge and release decisions.

The protected verification mechanism should account for the entire execution boundary, including relevant:

- Test assertions.
- Test runners.
- Dependency configuration.
- Workflow definitions.
- Test discovery configuration.
- Fixtures.
- Environment setup.
- Policy scripts.

Follow the playbook's applicable guidance for protected verification and adversarial self-testing.

Demonstrate that attempts to weaken checks cannot silently bypass the intended verification policy.

Include controlled experiments involving:

- Weakened assertions.
- Skipped tests.
- Misleading mocks.
- Modified verification configuration.
- Protected workflow changes.
- Candidate modifications after verification or approval.

Never merge deliberately defective or adversarial candidates into the normal application history.

Use isolated branches, worktrees, or dedicated reproducible test scenarios.

Use fresh verifier sessions or appropriately isolated agents where supported.

Independent verification must not inherit the builder's assumptions unnecessarily.

Do not claim independence when the same implementation context simply reviews its own output.

If genuine independent AI or human verification is unavailable, use protected deterministic verification and clearly identify the remaining limitation.

Do not claim that GitHub permissions, branch protections, approval requirements, or security boundaries are enforced unless they have actually been configured and tested.

Distinguish between proposed policy, local enforcement, CI enforcement, and remotely enforced authorization.

### Stage 05: Production & Evolution

Demonstrate the operational feedback loop using a reproducible, isolated production-like environment.

Implement:

- Feature flags for high-risk behavior.
- Controlled pilot cohorts.
- Business-level success metrics.
- Explicit rollout expansion criteria.
- Explicit pause conditions.
- Operational monitoring.
- Failure detection.
- Safe reconciliation.
- Recovery procedures.
- Incident or learning records.

Demonstrate that successful HTTP requests, healthy infrastructure, and green CI do not necessarily imply correct business outcomes.

Execute realistic failure scenarios using the provider simulator.

For example, introduce delayed refund confirmations during a cancellation pilot and observe whether refund completion violates the expected business objective.

Respond to operational evidence by:

- Pausing rollout expansion.
- Investigating the failure.
- Reconciling ambiguous external operations.
- Correcting the implementation where necessary.
- Updating protected regression checks.
- Improving domain contracts or fixtures.
- Updating relevant repository context.
- Repeating the operational experiment.

Use the playbook's applicable learning escalation, recurring-friction, and documentation pruning guidance.

Demonstrate how operational findings become durable engineering safeguards.

Clearly distinguish simulated operational outcomes from actual production evidence.

Never invent real customer incidents, deployment results, or operational metrics.

## 8. Demonstrate All Three Feedback Loops

The project must demonstrate the playbook as a connected engineering lifecycle rather than five independent documentation sections.

### Inner loop

Demonstrate:

Intent → bounded implementation → local verification → correction or reset.

### Verification loop

Demonstrate:

Candidate implementation → independent evaluation → failed or successful verification → implementation correction or intent clarification.

### Outer loop

Demonstrate:

Controlled release → observed business outcomes → learning → durable repository improvement → safer subsequent changes.

Provide concrete evidence for every loop.

At least one example must show how a lesson from an earlier iteration protects a later, independently started implementation.

## 9. Incremental Development Narrative

Do not implement the complete application in one commit or one pull request.

Establish a minimal, working baseline and progressively evolve it through genuine engineering iterations.

Use the following narrative as a starting point. Adjust the sequence when justified by actual implementation needs, while preserving the intended demonstrations.

### Iteration A: Repository foundation and working baseline

Establish:

- Technology decisions.
- Repository context.
- Architecture boundaries.
- Development harness.
- Initial CI.
- A minimal working order and payment lifecycle.
- Persistent state.
- Basic payment provider simulation.
- Initial verification mechanisms.

The baseline must be runnable and independently verifiable.

### Iteration B: Low-risk change

Introduce a small change such as:

- Correcting documentation.
- Improving a developer-facing message.
- Improving an internal diagnostic.

Demonstrate how low-risk changes can move quickly without unnecessary specification and review overhead.

### Iteration C: Standard-risk change

Introduce a bounded business capability such as:

- Order filtering.
- Improved order status reporting.
- A bounded payment recovery improvement.

Demonstrate focused intent, implementation scope, and proportionate verification.

Avoid artificially increasing the risk classification to justify heavier process.

### Iteration D: High-risk paid order cancellation

Allow customers to cancel paid orders before dispatch is committed.

Cover:

- Cancellation eligibility.
- Customer and tenant authorization.
- Concurrent cancellation and dispatch.
- Duplicate cancellation requests.
- Exactly one refund instruction per accepted cancellation.
- Stable refund identity across retries.
- Worker crash recovery.
- Delayed and duplicate provider events.
- Ambiguous provider outcomes.
- Provider idempotency expiration.
- Safe reconciliation instead of unsafe resubmission.

Demonstrate how conventional green CI can miss a meaningful business invariant.

Where possible, identify a genuine implementation defect through independent verification.

If no natural example arises, construct an explicitly labeled controlled defective candidate.

Demonstrate that:

1. Conventional checks pass.
2. The business invariant is violated.
3. Additional verification detects the problem.
4. The candidate is rejected.
5. The implementation is corrected.
6. The new candidate is verified against the original intent.

Do not manipulate test results or artificially weaken the established baseline to manufacture success.

### Iteration E: Controlled rollout and operational learning

Execute a cancellation pilot against the simulator.

Introduce realistic failure conditions, including delayed refund confirmations.

Measure actual business outcomes.

Demonstrate:

- Feature flag activation.
- Pilot cohort selection.
- Business-level monitoring.
- Pause criteria being evaluated.
- Reconciliation of ambiguous or pending refunds.
- Corrective changes.
- Durable verification improvements.
- A subsequent pilot.

Compare actual observed outcomes between experiments.

### Iteration F: Inherited repository memory

Introduce a subsequent capability, such as partial refunds initiated for a different business reason.

Use a fresh coding session where supported.

The new implementation should rely on repository context, contracts, fixtures, and verification mechanisms rather than previous conversations.

Demonstrate whether safeguards introduced during earlier iterations protect this new change.

Where appropriate, execute a controlled regression experiment against the inherited checks.

Show the concrete value of persistent repository knowledge.

### Additional iterations

Introduce further meaningful changes if required to demonstrate important playbook practices that remain uncovered.

Do not add unrelated features merely to increase repository size or the number of pull requests.

Every additional iteration should have a clear engineering purpose.

## 10. Optional Behavioral Verification with Undertow

Undertow is an optional candidate for behavioral verification, not a required component.

Repository: https://github.com/alpercandemir/undertow

Do not design the application, architecture, technology stack, or development workflow around Undertow.

First establish a realistic application, conventional verification mechanisms, and an authentic development history.

During subsequent engineering iterations, evaluate whether Undertow can provide meaningful additional evidence for a specific change.

Potential opportunities include:

- Refund deduplication changes.
- Payment retry behavior.
- Changes in cancellation eligibility.
- Differences in observable order state.
- Two distinct refunds with identical amounts.
- Unintended behavioral changes during refactoring.

Study Undertow's actual current capabilities before attempting integration.

If a suitable opportunity arises:

- Identify a meaningful caller-visible behavior.
- Define a focused and deterministic probe.
- Independently review the probe where possible.
- Replay the behavior against base and candidate revisions.
- Evaluate whether the observed difference is intentional or a regression.
- Export and retain a regression test where supported.
- Demonstrate that the retained test works independently of Undertow.
- Compare the additional value and effort against conventional verification approaches.

Prefer naturally occurring use cases over artificially constructed scenarios designed to justify the tool.

If Undertow does not provide meaningful additional value, document that conclusion and continue without it.

Do not:

- Make Undertow a runtime dependency.
- Make Undertow a mandatory CI gate.
- Modify Undertow.
- Introduce unnecessary application features to accommodate it.
- Treat Undertow as a substitute for independent verification.
- Overstate its detection capabilities.

Using Undertow is not a completion requirement.

The objective is to evaluate engineering practices, not to promote a particular verification tool.

## 11. GitHub Workflow and Authentic Evidence

Use real Git commits, branches, issues, and pull requests wherever the available environment and permissions permit.

Before implementing each meaningful iteration:

- Record the original intent.
- Establish acceptance criteria.
- Determine the appropriate risk classification.
- Identify applicable verification and approval requirements.
- Create a dedicated branch.

Create actual GitHub issues and draft or review-ready pull requests when repository access permits.

Each meaningful pull request should communicate:

- Original intent or issue reference.
- Risk classification.
- Observable business changes.
- Important implementation decisions.
- Verification results.
- Candidate commit SHA.
- Independent findings where required.
- Untested gaps.
- Applicable rollout considerations.

Keep low-risk pull requests proportionately lightweight.

Preserve meaningful corrections through inspectable commit history, review comments, and actual CI evidence.

Do not create an entire repository history retrospectively after implementation is complete.

Do not fabricate:

- Human review comments.
- Approvals.
- Independent agent findings.
- GitHub issues or PR URLs.
- Commit SHAs.
- CI results.
- Test output.
- Deployment results.
- Incident metrics.
- Human decisions.

Do not approve your own work.

Do not bypass branch protection or repository rules.

When an authorized human decision is required, leave it explicitly pending.

Use local experiment branches or clearly identified sandbox integration branches to continue independent work when appropriate, without representing them as approved or protected mainline changes.

Do not silently bypass a blocked approval boundary by changing the repository policy.

If GitHub access is unavailable, prepare the equivalent local branches, commits, issue descriptions, and PR bodies.

Mark remote publication and verification as pending rather than pretending they occurred.

## 12. Autonomous Execution and Progress Persistence

Operate as a long-running implementation goal.

Do not stop after producing a plan, initial scaffold, documentation structure, or partially implemented application.

Continue through implementation, testing, verification, experimentation, documentation, and final assessment until the completion criteria are satisfied or a genuine blocker prevents further progress.

Maintain a small, inspectable progress record in the repository, separate from durable architecture and agent guidance.

The progress record should contain:

- Original goal reference.
- Current iteration.
- Completed milestones.
- Remaining requirements.
- Latest verified state.
- Relevant commit SHAs.
- Important decisions.
- Open issues.
- Blockers.
- Next actionable step.

Keep it concise and update it after meaningful milestones.

Use it to recover context after interruptions, context compaction, or session restarts.

At the beginning of each continuation:

1. Inspect the repository's actual current state.
2. Read relevant repository instructions.
3. Review the progress record and coverage map.
4. Identify the highest-value unfinished requirement.
5. Continue from the latest verified state.

Do not repeat completed work unnecessarily.

Use separate worktrees or isolated sessions where helpful and supported.

Avoid multiple agents concurrently modifying the same files or verification assets.

Make routine, reversible technical decisions autonomously.

Do not ask for approval for every implementation choice.

Request human input only when:

- A required capability or permission is unavailable.
- A genuine authorization boundary is reached.
- An irreversible or externally significant action requires approval.
- A product or architecture decision cannot reasonably be inferred.
- Further progress would violate an established constraint.

If one requirement is blocked, continue other independent work where possible.

If no valid path remains, stop with an evidence-backed blocker report explaining:

- What has been completed.
- What was attempted.
- What remains blocked.
- Why it is blocked.
- What specific input or authorization would allow continuation.

Never treat reaching a usage, time, or token budget as successful completion.

## 13. Repository Structure and Developer Experience

Design the repository around discoverability, local reasoning, and practical ownership.

The structure should make it easy to locate:

- Application modules.
- Domain contracts.
- Module-level context.
- Architecture constraints.
- Database migrations.
- Unit tests.
- Integration tests.
- Protected verification assets.
- Provider simulator.
- Operational scenarios.
- Rollout and reconciliation tools.
- Architecture decisions.
- Durable engineering knowledge.
- GitHub workflow definitions.
- Showcase walkthrough.

Do not create empty directories or generic templates simply to appear comprehensive.

Every significant artifact should have a purpose.

Provide a predictable command interface equivalent to:

- `make bootstrap`
- `make up`
- `make verify`
- `make test`
- `make demo`
- `make reset`
- `make down`

The exact command names and implementation may vary.

A new contributor should be able to clone the repository, start the local environment, run verification, and reproduce the core scenarios without manual configuration beyond documented prerequisites.

Keep secrets out of the repository.

Use disposable local credentials and synthetic test data.

## 14. Public-Facing Documentation

Create a concise, high-quality README.

The README should explain:

- What the application does.
- Why the showcase exists.
- How it relates to Reflexive Engineering.
- How to run the application.
- How to run verification.
- How to reproduce interesting failure scenarios.
- How to follow the development history.
- Where important engineering safeguards live.
- What is enforced mechanically.
- What still requires human participation.
- Known limitations.

Make the application understandable without requiring readers to study the entire playbook first.

Provide useful diagrams where they materially improve understanding, including:

- System architecture.
- Module boundaries.
- Order and payment state transitions.
- Cancellation and refund flows.
- Verification trust boundaries.
- Feedback loops.

Use maintainable diagram formats that can be updated alongside the code.

Avoid decorative diagrams, generic AI-generated illustrations, and excessive documentation.

Create a curated end-to-end walkthrough using actual repository evidence.

The walkthrough should let readers explore:

1. The original business requirement.
2. The relevant repository foundation.
3. The implementation branch.
4. The pull request.
5. Conventional CI results.
6. Independent verification.
7. A meaningful failure or discovered defect.
8. The corrective implementation.
9. Controlled operational outcomes.
10. Durable repository improvements.
11. A later change protected by those improvements.

Link directly to real issues, commits, pull requests, tests, CI results, and reproducible experiments when available.

Do not invent links or claim that unpublished artifacts are publicly available.

## 15. Prepare a Companion Case Study for the Playbook

Prepare a standalone case study suitable for later publication on the original Reflexive Engineering website.

Suggested title:

**Reflexive Engineering in Practice: From Intent to Production**

The case study should explain:

- The business problem.
- The application and architecture.
- Why the scenario is technically meaningful.
- How the five stages were applied.
- How the three feedback loops operated.
- How review depth changed according to risk.
- Where conventional CI was insufficient.
- How operational findings improved the repository.
- How later changes inherited those improvements.
- What worked.
- What did not work.
- What remains unproven.

Prefer concrete evidence, short code examples, diagrams, and direct links over repeating theoretical playbook content.

Keep terminology and presentation consistent with the original playbook.

Prepare the case study and a proposed integration into the original website, but keep all implementation changes within `reflexive-showcase`.

Do not modify the original playbook repository automatically.

## 16. Critically Evaluate Reflexive Engineering

Treat this project as an engineering experiment, not a marketing exercise.

Evaluate the playbook objectively.

Identify:

- Practices that demonstrably improve engineering outcomes.
- Practices that prevent meaningful defects.
- Practices that reduce repeated agent mistakes.
- Practices that add unnecessary friction.
- Recommendations that are difficult to enforce.
- Ambiguous or contradictory guidance.
- Missing technical details.
- Practices that are disproportionate for small teams.
- Practices that become more valuable as risk or team size increases.
- Opportunities for simplification.

Where practical, compare conventional engineering verification with additional playbook mechanisms using the same candidate changes.

Collect actual evidence such as:

- Test results.
- Defects detected.
- Verification execution time.
- Additional implementation effort.
- Rework required.
- False-positive findings.
- Reproduction success.
- Review overhead.
- Repeated mistakes prevented by inherited checks.

Only report measurements that were actually collected.

Do not invent productivity gains, percentages, cost savings, or defect prevention statistics.

Do not generalize from a single controlled experiment to all software development environments.

Distinguish between:

- Confirmed findings.
- Controlled experimental findings.
- Observations.
- Hypotheses.
- Unverified claims.
- Environment limitations.

Produce an honest final assessment with actionable recommendations for improving the original playbook.

Do not alter the original playbook merely to make the showcase appear successful.

## 17. Scope and Quality Constraints

Throughout the project:

- Prefer engineering substance over presentation.
- Prefer working mechanisms over aspirational documentation.
- Prefer executable contracts over unenforced prose.
- Prefer simple architecture over unnecessary abstraction.
- Prefer meaningful iterations over large generated deliverables.
- Prefer authentic evidence over polished narratives.
- Prefer proportionate verification over uniform process.
- Prefer durable repository knowledge over conversational memory.
- Prefer deterministic experiments over unverifiable claims.

Do not introduce complexity solely to demonstrate a practice.

Do not implement every advanced pattern merely because it exists in the playbook.

The comprehensive coverage requirement means every applicable practice must be evaluated and accounted for, not that every possible mechanism must be installed regardless of cost or relevance.

Avoid process theater.

Avoid documentation theater.

Avoid AI-generated filler.

When a simpler approach provides equivalent assurance, use the simpler approach and explain the decision where it matters.

## 18. Definition of Done

The goal is complete only when the following conditions are supported by inspectable evidence.

### Application

- The application is functional and sufficiently realistic.
- The core order, payment, cancellation, and refund lifecycles work.
- Critical financial and state-transition invariants are tested.
- External failure scenarios are reproducible.
- A clean local environment can be bootstrapped using documented commands.
- The documented verification suite passes for the final intended candidate.

### Playbook coverage

- Every applicable playbook practice is traceable to an implementation, demonstration, or explicit limitation.
- All five lifecycle stages are demonstrated.
- All three feedback loops are demonstrated.
- Different risk classifications receive proportionate treatment.
- Repository context supports a fresh agent session.
- Important architecture and business constraints are mechanically enforced where practical.

### Verification

- At least one reproducible experiment demonstrates a meaningful defect that conventional green CI does not detect.
- The additional verification mechanism detects the defect.
- A corrected candidate passes the appropriate checks.
- Protected verification mechanisms are evaluated against relevant bypass attempts.
- Verification evidence is associated with actual candidate revisions.
- Independent verification limitations are explicitly disclosed.

### Operational evolution

- At least one controlled rollout experiment has been executed.
- At least one operational failure leads to reconciliation or corrective action.
- At least one operational or recurring engineering lesson becomes a durable repository safeguard.
- A subsequent change demonstrates the value of inherited repository knowledge.

### Engineering history

- Development occurred incrementally.
- Git history contains meaningful implementation and correction steps.
- Real issues and pull requests exist wherever authorized GitHub access permits.
- At least one high-risk change has an inspectable end-to-end engineering record.
- Required human approvals are genuine or explicitly pending.
- No evidence has been fabricated.

### Public reference

- The README is concise, accurate, and useful.
- Core scenarios can be reproduced by another engineer.
- A curated walkthrough connects practices to concrete evidence.
- The companion case study is ready for review.
- The practice coverage map reflects the actual repository state.
- The final assessment identifies benefits, limitations, and recommendations.

Undertow integration is optional and is not part of the completion criteria.

If required human approvals, remote repository settings, or external access remain unavailable, distinguish between completed local deliverables and blocked remote requirements.

Do not mark blocked requirements as completed.

## 19. Final Verification and Completion Audit

Before declaring the goal complete:

- Inspect the final repository state.
- Run the complete verification suite.
- Reproduce the principal demonstration scenarios.
- Validate the documented setup instructions.
- Check architecture and contract enforcement.
- Audit the practice coverage map against the original playbook.
- Validate issue, commit, PR, and evidence references.
- Check for fabricated, outdated, or unsupported claims.
- Identify remaining security and authorization limitations.
- Review documentation for unnecessary complexity.
- Confirm that temporary experiments have not weakened the normal application or verification workflow.

Produce a final completion report containing:

- What was implemented.
- Selected technology stack and major decisions.
- Actual verification results.
- Completed engineering iterations.
- Links to inspectable evidence.
- Playbook practices demonstrated.
- Practices not demonstrated and why.
- Operational experiment results.
- Observed strengths and weaknesses of the playbook.
- Outstanding human decisions.
- Remaining limitations.
- Recommended next steps.

Clearly distinguish verified results from intentions, proposals, simulations, and pending actions.

Do not declare success based solely on the existence of files or documentation.

## 20. Start Execution

Begin by studying the complete playbook and inspecting the available workspace.

Establish a concise implementation roadmap, a practice coverage map, and an appropriate technology decision.

Then create the repository foundation and begin the first bounded implementation iteration.

Continue autonomously through the remaining iterations, verification experiments, operational feedback loops, documentation, and final assessment.

Use the progress record to preserve continuity across interruptions.

Do not stop at planning.

Do not stop at scaffolding.

Do not stop merely because the application works.

The final deliverable must be a living, evidence-backed engineering reference that demonstrates how Reflexive Engineering works in practice and honestly evaluates where it does not.

The objective is not to prove the playbook right.

The objective is to find out whether it works.