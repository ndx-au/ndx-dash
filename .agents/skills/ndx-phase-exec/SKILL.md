---
name: ndx-phase-exec
description: Execute composed GitHub workslices for a named roadmap phase (first run after composition, or fix pass against phase-fix-Pxx.md), verifying each slice, recording GitHub issue evidence, reconciling ROADMAP.state.json, and logging dotProgress. Use when asked to execute or run workslices for a specific phase ID.
---

# Execute workslices for a roadmap phase

## Select the roadmap before any other step

Accept one optional standalone `map:<path>` anywhere in the invocation. Remove it before parsing the remaining arguments. Without it preserve the original single-roadmap workflow. With it the following rules override all default paths and repository-wide actions below.

1. Resolve from the target Git worktree top level, even when invoked in a subdirectory or installed globally. `map:sleepi` selects `sleepi/ROADMAP.md`, `map:sub/folder` selects `sub/folder/ROADMAP.md`. Require an existing regular roadmap. Each slash-separated component must match `[A-Za-z0-9_-][A-Za-z0-9_.-]*` exactly, including case. Reject duplicates, conflicting explicit paths, symlinks, nested checkouts, missing maps and escapes before writes. Never search or fall back to root. Revalidate output paths and scope after switching worktrees or resuming.
2. Read root and applicable nested instructions. Keep Git, remotes, issue destination, shared templates and workspace tooling at repository scope. Resolve PRD, roadmap, state and its hash, decisions, .progress counters, fix ledgers, audits, QA, feedback and exit reports under the selected directory. Include the exact selector in reports, goals, handoffs and every child skill invocation, including retries and reviews. Stop if a child cannot honor it.
3. Scope traversal, eligibility, counts, evidence and issue mutations to that map. Use `[map:sleepi] [P00-S01]` style titles with the actual selector. Match the complete map and ID, never a bare phase or a substring. Root runs exclude tagged submap issues. Verify legacy mappings by explicit URL and ownership before adoption. Treat sibling dependencies as read-only links.
4. Give concurrent writers distinct worktrees and branches, one writer per map. Check active ownership before starting. Stage explicit owned paths only. Coordinate shared files separately. Never reset, stash or publish another session's changes. Run product checks from the appropriate workspace with explicit package targets.

Example invocation: `$ndx-phase-exec P00` or `$ndx-phase-exec P02`. Resolve paths, git state, and the GitHub destination from the **project being executed**, even when this skill is installed globally.

## 1. Mandatory preflight guards (stop on failure)

Check these in order before modifying files, branches, or issues:

1. **Project-root roadmap check:** Verify `ROADMAP.md` exists at the selected workflow root (repository root by default). If `ROADMAP.md` is missing from the selected workflow root, **stop immediately** and report that no roadmap was found. Do not invent or search elsewhere for a substitute unless the user explicitly provides one.
2. **Phase ID check:** Require an explicit phase ID argument (for example `P00`, `P02`). Match the exact phase ID at its phase definition heading in `ROADMAP.md` (a mention in a dependency, table, example, or placeholder like `Pnn` does not qualify). If no phase ID was given or the phase definition is not found in `ROADMAP.md`, **stop immediately** and report the missing or unknown phase ID.
3. **Built workslices check:** Inspect `<PHASE>`'s `Workslice mappings` section in `ROADMAP.md` and live GitHub issues in the resolved destination repository for mapped `<PHASE>-Snn` workslices:
   - If **no built/mapped workslices** exist for `<PHASE>`:
     - For a delegation from an explicit `ndx-dev-full-auto` run (including a fix pass), stop before writes and return `COMPOSITION_REQUIRED` with the phase and exact selector to the root coordinator. Do not prompt or spawn a nested composer.
     - For standalone execution, **stop execution** and ask the user whether they want you to invoke `ndx-compose-workslices` for `<PHASE>` in `ROADMAP.md`.
     - If the user approves, run `ndx-compose-workslices` for `<PHASE>` and **then stop** so the composed issues and mappings can be reviewed before execution begins.
     - If the user declines (or does not respond), stop without creating issues or modifying code.

## 2. Load context and select execution mode

Once all three guards pass:

1. Read the project's `AGENTS.md`, authoritative PRD, `ROADMAP.md`, relevant `docs/decisions/` ADRs, recent `.progress/` entries, and `ROADMAP.state.json` (if present).
2. Confirm repository git state, branch/PR policy, effective NDX Agent author/committer identity and SSH signing (`agents@ndx.video`), and GitHub CLI identity (`ndx-agent` where configured; never fall back to a personal account). Check the effective shell `GIT_AUTHOR_*`/`GIT_COMMITTER_*` and signing configuration, not just `git config user.*`: shell overrides can make the configured personal identity misleading.
3. Perform a complete live fetch of all mapped `<PHASE>-Snn` issues (state, state reason, body, comments, dependencies). Check whether predecessor phase gates are satisfied; if unmet prerequisites block specific slices, record the blocker clearly rather than ignoring it.
4. Detect execution mode:
   - **First run (default — no `phase-fix-<PHASE>.md` at the selected workflow root):** Execute open `<PHASE>-Snn` workslices in topological dependency order starting from the earliest eligible slice.
   - **Fix pass (`phase-fix-<PHASE>.md` present at the selected workflow root):** Prioritize resolving every open `[ ] Fnn` finding in `phase-fix-<PHASE>.md` on the affected slice(s). Reproduce each finding first, fix the root cause, re-run affected tests and known-bad controls, and post resolution evidence on the open/reopened issue. Do **not** delete `phase-fix-<PHASE>.md` — `ndx-verify-phase` independently verifies fixes and handles deletion.

## 3. Execute and verify workslices

For each eligible open `<PHASE>-Snn` slice (processing in dependency order; use separate branches/worktrees only for explicitly concurrent independent slices, keeping one writer per slice):

1. **Preserve reviewer independence:** If a slice exists solely to perform **independent phase-exit verification** (such as an explicit independent gate-review slice required by `AGENTS.md` §"Verify phase gates"), do **not** self-approve or close it inside `ndx-phase-exec`. Complete all implementation and evidence slices, note readiness on the gate-review issue, and leave it for an independent `ndx-verify-phase` run.
2. **Implement to spec:** Follow the issue's outcome, scope, exclusions, acceptance criteria, and `AGENTS.md` engineering standards. Preserve unrelated edits. Record consequential architecture decisions under `docs/decisions/`.
3. **Verify through the real entry point:** At the final commit revision, run the project's formatter, linter, build, and test suites, then exercise every acceptance criterion including failure, recovery, and regression paths. For any slice owning a phase exit gate, execute and record the specified **known-bad control** (expected vs observed failure alongside the passing check) and exact workload/measurement boundaries for quantitative claims. For external inventory gates, obtain dated authoritative exports, a separately approved summary, an accountable owner, and private item-level reconciliation before comparing redacted aggregates. Run the repository comparator with both inputs and a deliberate mismatch control; its equality check cannot authenticate sources or prove completeness. Treat missing values as unknown, never zero, and keep customer-level data out of issues and agent trackers. Ask the commercial owner to explicitly confirm or supersede provisional ADR assumptions; a passing synthetic test or an agent's summary is not human approval.
4. **Publish and record evidence:**
   - Verify git author, committer, and SSH signature before pushing per repository branch/PR policy; confirm remote revision.
   - Post a verification comment on the GitHub issue with tested commit SHA, environment, inputs, exact commands/steps, expected vs observed results per criterion and known-bad control, and artifact links.
   - Close the issue as `completed` **only** when every acceptance criterion passes with recorded evidence and zero in-scope defects remain.
   - Refresh `ROADMAP.state.json` from a complete live fetch after issue transitions. Where the project maintains an external-gate manual and wiki, update the manual, run its documentation lint, sync the wiki, and read back the published revision. Keep release PRs held until all live and human gates pass.
5. **Handle blockers cleanly:** If a slice hits an unresolvable blocker (missing external access, hardware/OS runner unavailable, upstream defect, or failing check that cannot be resolved safely), keep the issue **open**, leave a handover comment (branch/worktree, base & tested revisions, reproduction, blocker, exact next action), refresh `ROADMAP.state.json`, and continue with any other unblocked slices in `<PHASE>` that do not depend on the blocked slice.

## 4. Wrap up and hand off

1. Refresh `ROADMAP.state.json` from a complete live fetch of all mapped issues (retain the prior snapshot if fetch is incomplete and report staleness).
2. Append **one** `.progress/` entry per `.progress/README.md` (`milestone/M###.###.<descriptor>.md` for roadmap milestone work) linking commits, closed/updated issues, decisions, and remaining blockers.
3. Publish tracked state and progress per repository policy, then report:
   - Executed slices (closed with commits & issue URLs), skipped/deferred gate-review slices, and any blocked slices with rationale.
   - Updated `ROADMAP.state.json` and `.progress/` entry paths.
   - Next step: invoke `$ndx-verify-phase <PHASE>` with an independent reviewer agent once implementation slices are ready (or the exact action needed to unblock remaining slices).
