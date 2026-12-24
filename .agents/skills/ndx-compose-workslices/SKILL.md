---
name: ndx-compose-workslices
description: Compose or reconcile GitHub workslice issues for an existing phase in a repository roadmap. Use when asked to compose workslices for a named phase and map them back to the roadmap.
---

# Compose workslices for a roadmap phase

## Select the roadmap before any other step

Accept one optional standalone `map:<path>` anywhere in the invocation. Remove it before parsing the remaining arguments. Without it preserve the original single-roadmap workflow. With it the following rules override all default paths and repository-wide actions below.

1. Resolve from the target Git worktree top level, even when invoked in a subdirectory or installed globally. `map:sleepi` selects `sleepi/ROADMAP.md`, `map:sub/folder` selects `sub/folder/ROADMAP.md`. Require an existing regular roadmap. Each slash-separated component must match `[A-Za-z0-9_-][A-Za-z0-9_.-]*` exactly, including case. Reject duplicates, conflicting explicit paths, symlinks, nested checkouts, missing maps and escapes before writes. Never search or fall back to root. Revalidate output paths and scope after switching worktrees or resuming.
2. Read root and applicable nested instructions. Keep Git, remotes, issue destination, shared templates and workspace tooling at repository scope. Resolve PRD, roadmap, state and its hash, decisions, .progress counters, fix ledgers, audits, QA, feedback and exit reports under the selected directory. Include the exact selector in reports, goals, handoffs and every child skill invocation, including retries and reviews. Stop if a child cannot honor it.
3. Scope traversal, eligibility, counts, evidence and issue mutations to that map. Use `[map:sleepi] [P00-S01]` style titles with the actual selector. Match the complete map and ID, never a bare phase or a substring. Root runs exclude tagged submap issues. Verify legacy mappings by explicit URL and ownership before adoption. Treat sibling dependencies as read-only links.
4. Give concurrent writers distinct worktrees and branches, one writer per map. Check active ownership before starting. Stage explicit owned paths only. Coordinate shared files separately. Never reset, stash or publish another session's changes. Run product checks from the appropriate workspace with explicit package targets.

Example invocation: `$ndx-compose-workslices P03 in docs/ROADMAP.md`. Resolve paths and the GitHub destination from the **project being planned**, even when this skill is installed globally.

## Confirm the planning inputs

1. Read the project instructions, the requested roadmap (default to the project's authoritative roadmap), and the definition of the requested phase. Match the exact phase ID at its definition. A mention in a dependency, an example, or a placeholder like `Pnn` is insufficient. If the file or phase is missing or ambiguous, identify the missing input before changing files or issues. Keep phase creation a separate task.
2. Identify the destination GitHub repository from project instructions and git remotes. Resolve fork/upstream ambiguity before publishing. Verify authenticated access, Issues availability, and any available issue-write permission information. Read access alone does not establish write access. Use the first intended issue mutation to confirm capability if the credential exposes no finer permission signal. A permission denial blocks further writes until access is restored.
3. Read the phase's product outcome, prerequisites, deliverables and exit gates. Consult the PRD, decisions, prior gate evidence and recent progress as relevant. Fetch mapped issues and comments, and search both open and closed issues for matching IDs, outcomes and regressions. Record unmet prerequisites as blockers. A completed, fully mapped phase needs no new issues unless the request identifies new work.

## Compose the phase

Split the phase into independently verifiable outcomes. Assign every in-scope deliverable and integrated gate to an owning slice. Preserve existing IDs, issue history and mappings. Allocate new stable IDs using the project's convention (for example, `P03-S01`). List actual prerequisites and check the dependency graph for cycles.

Use the repository's workslice issue template when present. Each issue should give the next writer enough information to verify delivery:

- **Outcome** — the observable change and its parent phase or requirement.
- **Scope and dependencies** — boundaries, inputs, prerequisite IDs and links, and who owns any external qualification.
- **Acceptance criteria** — observable behavior or thresholds through the normal user or system entry point.
- **Verification** — fixtures, environment, steps, expected results and evidence to retain. For integrated gates, specify independent verification and a plausible known-bad control for each decisive check. For measured claims, define the workload and measurement boundaries.

## Publish and reconcile

Create missing issues in dependency order, targeting the resolved repository explicitly. Reuse a matching issue and preserve existing evidence when refining it. Resolve conflicting mappings before assigning an ID. Use the URL returned by GitHub for each mapping. If a write times out, look up the exact ID and inspect the issue before retrying. If publication stops partway, report confirmed URLs and pending slices so a rerun can resume safely.

Map each slice ID, issue URL and dependencies into the existing phase section. Verify the published bodies, coverage of the exit gates, dependency links and absence of duplicate mappings. Follow the project's rules for derived state, progress entries and publication. Where a roadmap state snapshot is maintained, refresh it from a complete fetch of all mapped issues and relevant comments. Retain the last successful snapshot if the fetch is incomplete.

Report which issues were created, reused or blocked, where the roadmap was updated, and the earliest eligible slice with its rationale. Composition ends at that handoff. Implementation, closure and gate decisions require their own evidence.
