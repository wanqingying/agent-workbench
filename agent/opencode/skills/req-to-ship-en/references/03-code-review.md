# Verify against acceptance cases

Inspect staged, unstaged, new files and relevant commits. Use `code-review` for substantial or risky changes. Check three dimensions:

1. Behavior: connect each acceptance case to an entry point and observable assertion. Include relevant failures, empty values, permissions, concurrency, duplicate actions and cancellation.
2. Design: ownership, dependency direction, error propagation and recovery. External failures should be diagnosable without logging secrets or sensitive content.
3. Impact: callers, existing data, caches, resource use, rollout order and rollback compatibility. Confirm tests distinguish the old behavior from the new one.

Verify findings with concrete inputs. Fix and retest within implementation scope. For review-only work, report locations, evidence, effects and remedies. Flag unresolved user-visible decisions. On re-review, check previous findings and new regressions.
