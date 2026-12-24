# Post-run QA field guide

## Read-only collection

Use the approved repository identity (NDX Agent where configured). Record destination, identity scope, retrieval UTC and evidence revision. Keep raw logs and comments outside the execution environment. Redact excerpts and never request secret values.

For GitHub, substitute a verified owner/repository and full commit SHA. Repeat for each distinct revision. Follow all pages and use equivalent read-only APIs for other providers.

```sh
gh api --paginate "repos/$repo/commits/$sha/check-runs?filter=all&per_page=100"
gh api --paginate "repos/$repo/commits/$sha/statuses?per_page=100"
gh api --paginate "repos/$repo/actions/runs?head_sha=$sha&per_page=100"
gh api --paginate "repos/$repo/actions/runs/$run/attempts/$attempt/jobs?per_page=100"
gh run view --repo "$repo" --job "$job" --log-failed
gh api "repos/$repo/issues/$number"
gh api --paginate "repos/$repo/issues/$number/comments?per_page=100"
```

- Verify returned head SHA, event, workflow, job, attempt, step and conclusion. Check required contexts and reruns. Separate cancelled, filtered, skipped, pending, unavailable and failed checks. A passing branch tip cannot explain an earlier red run. Record absent CI explicitly.
- Compare individual failure stages. For example, if hosted fixture creation exits 128 and local setup lacks Git identity, report both observations. Hosted cause remains unknown without corroborating stderr. A green local subset cannot clear a failed required check.
- Compare repository, roadmap hash, issue state, reason, update time and evidence links. A 404 establishes visibility only for the collecting identity. Report inaccessible dependencies, stale evidence and review sampling explicitly.

## Execution preflight

Classify suites as safe in available isolation, requiring a disposable privileged guest, or unavailable. Trace discovery imports, package scripts, Git writes, account and ownership changes, absolute paths, backend initialization and teardown before invoking even a test listing command. If a helper disables signing or clears required identity, exclude affected cases even inside a guest. Use a reviewed pre-signed fixture if available.

Use a disposable guest or sandbox with a writable scratch area, isolated home and caches, no host write access, inherited credentials, agent sockets, live backend or production network. A temporary home alone is insufficient. Mount reviewed dependencies read-only and record provenance warnings. Prefer a disposable clone with verified submodules and LFS content where required. A source archive omits Git metadata and may omit required content.

Preflight the interpreter, tools and versions, subprocess PATH, build backend, dependency sources, editable paths, scratch directories and Git requirements. Check logs for the actual validator invocation and exit. Give each skipped validator its own row and rerun safely where possible. Record missing tool → approved input restored → same stage rerun at unchanged SHA, including any remaining setup failures.

### Linux example

For a reviewed Python tree requiring only the standard library, run from the target root with a pinned full SHA. Use only where Bubblewrap and the listed read-only system paths are approved. Check the export for required content. Adapt the command to the actual project.

```sh
set -eu
scratch=$(mktemp -d)
git archive --format=tar "$sha" > "$scratch/source.tar"
mkdir "$scratch/src"
tar -xf "$scratch/source.tar" -C "$scratch/src"
isolated() {
  env -i PATH=/usr/bin:/bin bwrap --unshare-all --die-with-parent \
    --ro-bind /usr /usr --ro-bind /lib /lib --ro-bind /lib64 /lib64 \
    --proc /proc --dev /dev --tmpfs /tmp --setenv HOME /tmp \
    --bind "$scratch/src" /work --chdir /work "$@"
}
isolated python3 -I --version
isolated python3 -B -m unittest discover
```

Inspect discovery first. If isolation or preflight fails, stop execution until safe. Remove only your own scratch after capturing redacted results. Never mount a developer home to satisfy missing dependencies.

## Coverage check

Maintain the registers in memory and summarize them in the report. Keep the two-output limit.

1. Partition mapped IDs into open, closed and unknown. Check unique IDs, page boundaries and comment totals. Missing pages stay unknown. For each closure read the body and full thread, retaining earlier substantive links through trailing acknowledgements. Flag later retractions even if the state remains closed.
2. Partition closed IDs into fully reviewed, partially sampled and untouched. Require all three counts to sum to known closures with no overlap. Full review requires a judgment on every criterion and applicability at HEAD. Explicitly flag absent or invalid proof. A hash, pass marker or latest excerpt alone never qualifies. Missing proof and missing review are distinct.
3. Count independently reproduced claims separately from reviewed criteria. Match every decisive gate to its required layer, positive evidence and adverse observation. Partition gates into exercised at required layer with both cases, lower-level substitutes only, partial and unexercised. Check unique IDs against the roadmap. List gaps in compact ranges. Never sum experiment references as unique executions.
4. Continue feasible work. Surface remaining gaps, causes and verdict impact in the summary. A known defect can settle the product verdict early. Missing material internal proof prevents a pass. An external-only verdict still requires affirmative evidence for every external constraint.

## Controls and interpretation

| Exercise in disposable inputs | Check at the real decision point |
| --- | --- |
| Success then damaged input at the same path | A stale receipt cannot certify the failed attempt. Verify exit status and consumer behavior separately. |
| Restore succeeds then fails for the same resource | Last successful reference and current attempt status remain distinct. |
| Controller fixture then clean separate target | Deployment supplies required files without shared paths. |
| Cached developer setup then clean runner | No personal identity or cache prerequisite. |
| Dependency absent then restored | Fallback stays isolated and relinquishes control when real service returns. |

Trace actor, tenant, clock, budget, destination and permissions from registration to consumer. Note what fixtures injected and which hooks were bypassed. Challenge a constant success response with an independent observer. For example:

- Put the only match immediately beyond a full first page. Compare the operator result and truncation indicator with a known inventory and request log.
- For races, overlap independent writers and inspect durable effects. Sequential reopen tests support persistence only. Check actual event order and clock bounds before drawing timing conclusions.
- Observe the receiver, rendered content, operating system or independent usage counter. A model reporting zero activity establishes only its own output.
- Supply a valid simulated prerequisite through normal registration, then withdraw it. Keep production guards intact. Separate a missing positive branch from unavailable live acceptance. Missing owner evidence stays unverified.

Count an adverse case as exercised only when the relevant input or state actually changed and the decision point was observed. Distinguish a rerun of an existing control from one authored during QA. For each control record the defect it should catch, expected and observed failure, and whether the assertion ran. Preserve independent operator requirements. Give workload, environment, measurement boundaries and thresholds for quantitative claims.

## Report template

Replace placeholders. Use one row per phase, one per blocker or deferred item and one per decisive gate. Use `None` for empty sections. Count unique open findings separately from affected gates.

```markdown
# QA Report — <project>

- **Audited UTC** <timestamp> · **Revision** <full SHA> (<branch>)
- **full-auto-exit.md outcome** <verbatim or absent> · **Scope** <eligibility, start..end, subsequent changes, exclusions>
- **Audit coverage** <complete within declared scope / partial with listed gaps / override> · **Prior involvement** <role and independent challenge>
- **QA verdict** <verdict> · **Open** <Critical / Major / Minor / Improvement counts>

## Executive summary
<Verdict, coverage, sampled and untouched IDs, substitute or missing gates, live limits, user impact and decision.>

## Coverage
<Collection UTC, destinations, snapshot freshness and exceptions by ID. For issues and comments separately give fetched, compared and reviewed counts with denominators or unknown.>

- Mapped <total> = <open> + <closed> + <unknown>. Closed <total> = <fully reviewed> + <sampled> + <untouched>.
- Gates <total> = <both cases at required layer> + <substitute only> + <partial at required layer> + <unexercised>.
- Independently reproduced claims <count / total>. Unique experiments <existing reruns> + <new probes>.

| Closure ID, state, updated UTC, comment count | Criterion → tested SHA, observation and evidence link | Changes through HEAD and applicability | Review status, rerun and observer or gap |
| --- | --- | --- | --- |

| Phase and outcome | Entry point | Strongest positive evidence | Control | Blind spot and issue | QA assessment |
| --- | --- | --- | --- | --- | --- |

## Findings by severity
### Critical
- **QA-01 — <title>** · <lens and status> · <grade, layer, citation and experiment ID> · <supported expectation, observation, impact> · <remedy and regression check>
### Major
### Minor
### Improvement

## Blocker and workaround audit
| IDs and affected gates | Constraint and owner | Basis, last observed UTC, confidence | Workaround safety | Feasible internal work | Next owner, environment and measurable recheck |
| --- | --- | --- | --- | --- | --- |

## Experiment index
- E01 · <claim, SHA, layer, actual entry point and bypasses> · <existing rerun or new probe> · <dependencies, fixture recipe and scale, exact commands or steps> · <positive and changed input, expected vs actual> · <observer, grade and limits>

## Verification and test integrity
- Hosted <SHA, event, workflow, job, attempt, step, result, URL and redacted diagnostic>
- Local <isolation, tools, command, inputs, exit status, warnings, skipped IDs and reasons>
- Comparison <test IDs, setup vs assertion, divergence, misleading coverage and limits on causal claims>

| Gate and required layer | Positive result and E ID | Known-bad input and E ID | Expected vs observed | Grade, actual layer and gap |
| --- | --- | --- | --- | --- |

## Recommended remediation and improvement themes
1. <phase outcome and workslice groups> — <QA IDs, impact, effort, dependencies and acceptance>

## Finding history
<QA ID and previous claim, audited and fixing SHAs, positive and adverse reruns, applicability at HEAD and recurrence>
```

Write each Major/Critical recipe so a second reviewer can recreate the inputs without the conversation, private logs or scratch paths. Use synthetic values and specify working directory, versions and expected observable effect. Label layers such as static, unit, fixture, process, installed host, hosted CI or live. Grade a downstream inference separately from a reproduced adapter behavior.

For grouped findings, assign QA-03a, QA-03b and so on with distinct resolution tests. Count parents once by severity and report remaining children separately. Keep the parent open until every child is reverified. A plan or issue closure cannot resolve a finding by itself.

Repeat the finding format under each severity. Critical means severe harm, Major a broken outcome or invariant, Minor a limited defect and Improvement an optional gain. State which supported contract is affected.

- **Reproduced** — QA exercised the path and recorded expected and observed results.
- **Observed upstream** — linked job or operator evidence at a named revision. Preserve observation time separately from collection time.
- **Inferred** — source implies a risk under stated conditions. Name the confirming experiment.
- **Unverified** — missing environment or evidence. Name the next admissible check.

Use **Confirmed External**, **Potentially Solvable** or **Unverified** for the constraint. Independently record **Workaround Needs Hardening**, isolated, absent or unverified. An upstream dependency can coexist with an internal defect. Request prerequisite confirmation from its owner, never vault contents. Recheck from the affected environment.

## Verdict examples

- Green subset with an unverified decisive privileged suite or inaccessible internal evidence → NEEDS_REMEDIATION. Record the evidence gap without claiming a product failure.
- External runtime absent and fixture reachable in deployment → NEEDS_REMEDIATION. Keep the external owner and the internal fix separate.
- Only live qualification remains, a documented external owner controls access and all internal checks pass → BLOCKED_ON_EXTERNAL_ONLY.
- A later active run supersedes an exit → repeat eligibility before using any earlier verdict.
