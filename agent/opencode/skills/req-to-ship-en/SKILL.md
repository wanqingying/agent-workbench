---
name: req-to-ship-en
description: Implement a feature or issue requested in English through the authorized delivery stage. For Chinese use req-to-ship, for discussion only use req-grill. Skip copy edits, one-line fixes and pure refactors.
---

# Feature delivery

Identify the user-visible outcome and the requested endpoint. Default to local implementation and verification. Follow project conventions for branches and documentation. Creating a worktree, committing, pushing, opening a PR, merging and deploying each require coverage by the request. If the user asked for design only, deliver that and stop.

Scale verification to the actual change. Reassess as dependencies surface:

- **L2, local**: existing contract, narrow impact. Inspect the entry point, implement, run focused checks and review the diff.
- **L1, bounded feature**: cover the main flow, failures and affected callers. Use at least this level for access controls, customer billing or writes that can damage data.
- **L0, core or difficult to reverse**: cross-service contracts, migrations, engines or broad changes. Require compatibility, staged rollout and recovery plans, core unit tests and end-to-end checks. State blocked checks and remaining risk.

Consult the relevant detail as needed: [design](references/01-requirements-and-design.md), [implementation](references/02-code-changes.md), [review](references/03-code-review.md), [delivery](references/04-test-and-delivery.md). Fix and retest at the layer where the problem arose. Resolve ordinary choices independently. Group decisions that need the user and pause only work that depends on them.

Keep evidence in the reply or authorized PR. Put enduring constraints and diagnostics in existing guides. For substantial changes that need an iteration record, follow the repository layout or use `docs/<feature>/iterations/NN-<slug>/design.md` for requirements and design, plus `README.md` for decisions, review, status and follow-ups. Link from the feature overview. Leave change history to Git.
