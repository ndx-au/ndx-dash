# NDX Development Template

A language- and editor-agnostic repository template for taking a product brief through a phased roadmap, issue-backed workslices, independent phase-exit verification with known-bad controls, and append-only session history ([`dotProgress`](.progress/README.md)). It ships with a complete suite of agent workflow skills covering greenfield delivery, autonomous roadmap orchestration, post-run QA, and legacy repository modernization.

> **Using this template for a new project?** Replace this overview with your project's purpose, architecture, and contributor entry points once initialized—keep links to [AGENTS.md](AGENTS.md), [ROADMAP.md](ROADMAP.md), [.progress/README.md](.progress/README.md), and the `dotProgress` attribution notice at the bottom.

---

## Multiple roadmaps

Use one map per session. These examples assume the named directories contain a ROADMAP.md.

```text
$ndx-dev-full-auto map:sleepi
$ndx-dev-full-auto map:products/ops-mon from P03
$ndx-compose-workslices map:sleepi P03
$ndx-phase-exec map:sleepi P03
$ndx-verify-phase map:sleepi P03
$ndx-dev-qa map:sleepi
$ndx-dev-normalize map:sleepi
$ndx-dev-overhaul map:sleepi
$dotprogress map:sleepi
```

Paths are literal and relative to the target Git worktree, independent of the invoking directory. Omit the selector for the existing default workflow. Create the directory and roadmap before targeting a new map. There is no basename search. Pass the selector to every child and resume. Root and nested instructions apply together.

For two concurrent sessions use distinct branches in separate worktrees. Each owns one map, its product changes, state, decisions, progress, fix files, QA and exit report. Coordinate shared crates and lockfiles with a single integration writer. New issue titles begin with the exact selector and local ID, for example `[map:sleepi] [P03-S01]`. Use explicit repository and issue links for cross-map dependencies. Root and sibling issues cannot satisfy a local ID by coincidence.

The [resolver](.agents/skills/ndx-dev-full-auto/scripts/resolve_map.py) prints a JSON scope and remaining arguments from the target checkout. Run it with Python 3 and the invocation arguments. The same rules are embedded in each skill for standalone installs. It selects paths only. Writers must still validate destinations, ownership and issue identity. Run `python3 -m unittest discover -s tests` to check selection and skill consistency.

## Quick Start

### Start a new project from this template

1. Select **Use this template → Create a new repository** on GitHub, clone the new repository, and confirm `origin` points to it with **Issues** enabled.
2. Add your authoritative Product Requirements Document (e.g., `PRD.md`) and replace this README with your project's overview while keeping links to the workflow docs.
3. Fill in [ROADMAP.md](ROADMAP.md) using the hierarchy **Milestones (`M0`+) → Phases (`P00`+) → Workslices (`Pnn-Snn`)**. Each workslice is a GitHub issue linked back into the phase's mapping table and tracked via derived state in `ROADMAP.state.json`.
4. Run your first phase using the skills below (typically `$ndx-compose-workslices P00` → `$ndx-phase-exec P00` → `$ndx-verify-phase P00`). Continue the inherited `.progress/general/` counter for setup work and start `.progress/milestone/M000.001.*.md` for milestone work.

### Onboard or overhaul an existing repository

- Run **`$ndx-dev-normalize`** inside the target repository to migrate it onto this template and `dotProgress` while stripping conflicting agent/context frameworks and preserving genuine project facts.
- Run **`$ndx-dev-overhaul`** to normalize first, perform a candid technical and competitive build-vs-adopt viability audit (`docs/overhaul-audit.md`), and decide whether to generate/update a roadmap, adopt an external tool, or retire the repository.

---

## Workflow Skills

All seven NDX workflow skills live under [`.agents/skills/`](.agents/skills/) and resolve paths, git remotes, and GitHub destinations from the **active project repository**, so they work identically whether installed globally (e.g. `~/.agents/skills/`) or kept inside a repository.

| Skill | Invocation | Purpose | Key behavior & outputs |
| --- | --- | --- | --- |
| [`ndx-compose-workslices`](.agents/skills/ndx-compose-workslices/SKILL.md) | `$ndx-compose-workslices P00` | Plan & map a phase's workslices | Splits an existing roadmap phase into independently verifiable `Pnn-Snn` GitHub issues using the [workslice template](.github/ISSUE_TEMPLATE/workslice.md), assigns every deliverable and exit gate, maps URLs/dependencies into `ROADMAP.md`, and refreshes `ROADMAP.state.json`. |
| [`ndx-phase-exec`](.agents/skills/ndx-phase-exec/SKILL.md) | `$ndx-phase-exec P00` | Execute slices or fix phase findings | Enforces preflight guards (`ROADMAP.md`, exact phase ID, composed issues). Executes open slices in dependency order (or resolves `[ ] Fnn` items in `phase-fix-Pxx.md`), verifies through the real entry point with known-bad controls, records evidence on issues, refreshes `ROADMAP.state.json`, and logs `dotProgress`. Preserves reviewer independence by leaving gate-review slices for `ndx-verify-phase`. |
| [`ndx-verify-phase`](.agents/skills/ndx-verify-phase/SKILL.md) | `$ndx-verify-phase P00` | Independent phase-exit audit | Audits another agent's completed phase from scratch without silently patching production code. Reproduces builds, tests, acceptance criteria, and known-bad controls; creates/iterates `phase-fix-Pxx.md` and reopens defective issues on `NEEDS_FIXES`, or deletes `phase-fix-Pxx.md`, reconciles `ROADMAP.state.json`, and logs `dotProgress` on `PHASE_CLEAN`. |
| [`ndx-dev-full-auto`](.agents/skills/ndx-dev-full-auto/SKILL.md) | `$ndx-dev-full-auto` *(explicit only)* | Autonomous full-roadmap delivery | Enters Goal Mode and coordinates fresh subagents through `compose → exec → independent verify` across all roadmap phases. Caps `phase-fix-Pxx.md` repair loops at 2 fix passes per phase, advances around external/unmet blockers without weakening verification integrity, and writes `full-auto-exit.md` with all unresolvable blockers at exit. |
| [`ndx-dev-qa`](.agents/skills/ndx-dev-qa/SKILL.md) | `$ndx-dev-qa` | Audit the finished project across phases | Checks PRD outcomes, design decisions, blocker workarounds, test integrity and operational behavior. Writes `docs/qa-report.md` and a General `dotProgress` entry, then asks before roadmap changes. |
| [`ndx-dev-normalize`](.agents/skills/ndx-dev-normalize/SKILL.md) | `$ndx-dev-normalize` | Migrate a legacy repo to `ndx-dev` | Checks `ndx-au/ndx-dev-template` for upstream updates, strips competing context-engineering scaffolds while preserving real technical facts, installs `dotProgress` and template files, copies any missing skills not installed globally, and confirms zero-conflict agent adoption. |
| [`ndx-dev-overhaul`](.agents/skills/ndx-dev-overhaul/SKILL.md) | `$ndx-dev-overhaul` | Technical & viability overhaul audit | Runs `ndx-dev-normalize`, audits build/test/security/architecture health, researches external alternatives for an opinionated build-vs-adopt critique, writes `docs/overhaul-audit.md` + `dotProgress`, then stops to ask whether to generate/update `ROADMAP.md` or hold/adopt/archive. |

`dotProgress` guidance is also bundled under [`.claude/rules/dotprogress.md`](.claude/rules/dotprogress.md) and [`.claude/skills/dotprogress/SKILL.md`](.claude/skills/dotprogress/SKILL.md).

---

## Delivery Lifecycle

```mermaid
flowchart LR
    A["PRD + ROADMAP.md"] --> B["$ndx-compose-workslices Pxx"]
    B --> C["$ndx-phase-exec Pxx"]
    C --> D["$ndx-verify-phase Pxx"]
    D -- "NEEDS_FIXES (phase-fix-Pxx.md)" --> C
    D -- "PHASE_CLEAN (ledger deleted)" --> E["Next Phase (Pxx+1)"]
```

- **Legacy repos:** start with `$ndx-dev-normalize` (workflow adoption) or `$ndx-dev-overhaul` (normalize + viability audit before generating or updating `ROADMAP.md`).
- **End-to-end autonomous runs:** invoke `$ndx-dev-full-auto` explicitly (it sets `disable-model-invocation: true` so agents never trigger full-auto mode unprompted). That invocation authorizes the required subagents for the selected run without repeated prompts. At depth one the root launches each role directly. Access controls, independent review and deployment approvals still apply.
- **Post-run QA:** After `$ndx-dev-full-auto` finishes (including `PARTIAL_WITH_BLOCKERS`) or every phase has a documented terminal outcome, run `$ndx-dev-qa` with a fresh, higher-reasoning reviewer. Keep the report standalone or approve all or selected findings for new phases. Resume with `$ndx-compose-workslices Pxx` for the next eligible phase.

---

## Repository Structure

| Path | Role |
| --- | --- |
| [AGENTS.md](AGENTS.md) | Authoritative delivery workflow: planning, verification, known-bad controls, `ROADMAP.state.json` reconciliation, commit signing, `dotProgress`, and CI runner selection |
| [ROADMAP.md](ROADMAP.md) | Milestone (`M0`+) → Phase (`P00`+) → Workslice (`Pnn-Snn`) scaffold with exit gates and issue mappings |
| `ROADMAP.state.json` | Derived reconciliation snapshot generated once the first real workslice issue mappings exist |
| [.github/ISSUE_TEMPLATE/workslice.md](.github/ISSUE_TEMPLATE/workslice.md) | Standard GitHub issue template for workslices (Outcome, Scope & dependencies, Acceptance criteria, Verification) |
| [.github/workflows/ci.yml](.github/workflows/ci.yml) | Lightweight manual `workflow_dispatch` CI runner check (defaults to `ubuntu-latest`) |
| [.agents/skills/](.agents/skills/) | Seven NDX workflow skills (`ndx-compose-workslices`, `ndx-phase-exec`, `ndx-verify-phase`, `ndx-dev-full-auto`, `ndx-dev-qa`, `ndx-dev-normalize`, `ndx-dev-overhaul`) |
| [.progress/README.md](.progress/README.md) | Append-only session log specification (`milestone/`, `general/`, `fixes/`) |

---

## CI Runner Defaults

This template defaults [`.github/workflows/ci.yml`](.github/workflows/ci.yml) to ephemeral GitHub-hosted runners (`ubuntu-latest`) with minimal permissions so public repositories work safely out of the box. If you use this template to start a **private repository** that requires organisation-managed or self-hosted runners, configuring runner routing, access controls, and isolation is the responsibility of that repository's maintainers per internal operations policy (see [AGENTS.md](AGENTS.md#ci-runner-selection)).

---

## Attribution

The bundled dotProgress specification and optional agent integration come from upstream revision `64c6d08`. Its MIT notice covers those materials. [Progress specification](.progress/README.md) · [Upstream](https://github.com/ndx-au/dotProgress) · [License](.progress/LICENSE)
