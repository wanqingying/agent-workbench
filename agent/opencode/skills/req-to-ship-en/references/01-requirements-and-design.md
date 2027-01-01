# Scope and design

Trace the user entry point to readers, writers, dependencies and tests. Check the issue against the current code and recent feature decisions. Verify any indexed results against working files.

Define a success case and a likely failure. Identify actors, inputs, outputs, exclusions, empty states, permissions and retry semantics. Ask only about unresolved choices that materially affect behavior, data or cost. Present options and a recommendation with consequences. Resolve uncertain scope before detailed design.

For a design, explain goals, baseline, integration points, alternatives and version evidence for key dependencies. Cover contracts, data flow, migration order, compatibility and recovery. Pair significant risks with tests, observable signals and diagnostic steps. For risky releases define cohorts, stop thresholds, rollback actions and data restoration requirements. Recheck callers against the goal.
