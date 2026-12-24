# Roadmap

- **Authoritative PRD:** [PRD.md](PRD.md)
- **Plan revision:** v2 (2026-12-24 — folded in Hints Mode, 3-Track Guided Onboarding, and Isolated Demo Provider)
- **Execution state:** Tracked on GitHub issues per phase and reconciled into `ROADMAP.state.json` once `P00` workslices are composed.

---

## Milestones

| Milestone | User Outcome | Contributing Phases | Dependencies | Measurable Release Criteria |
| --- | --- | --- | --- | --- |
| **M0 — Foundation & Public Boundaries** | Contributors can build, test, and verify the pure-Go `ndx-dash` core across target OSes with enforced public-repo dependency/provenance guards, shared hints, preferences, onboarding engine, and isolated demo provider scaffolding. | `P00` | None | `CGO_ENABLED=0` builds pass on Linux, macOS (`arm64`), OpenBSD, and FreeBSD; dependency/provenance guard passes; shared `model` (`Observation[T]` + `Provenance`), `capabilities`, `profiles`, `hints`, `preferences`, `onboarding`, and zero-network `providers/demo` pass unit and isolation tests. |
| **M1 — `ndx-ip` Read-Only Collector, Mode 0 Inspector & Flagship TUI** | Operators can inspect live `ndx-ip` networks, offline public bundles, and offline synthetic demos from a zero-socket Bubble Tea TUI and scriptable CLI with `:why` explainable authorization and `H` Hints Mode. | `P01`, `P02` | `M0` | `providers/ndxip` `snapshot.Supervisor` verified stream, Mode 0 public `bundle.ndx` + `pin.json` inspector, and demo mesh scenarios pass; TUI (`H` Hints toggle, `?` glossary, `tui --demo`, `:why`) and CLI pass PTY/SSH qualification on Linux, macOS, and OpenBSD with zero listening sockets. |
| **M2 — Embedded `ndx-ip` Web Dashboard, Topology Graph & Onboarding Track 1** | Operators can inspect `ndx-ip` topology, capability flows, Raft quorum vs. reachability, DNS, trust/expiry, and public bundles in a zero-Node embedded Web UI with Hints Mode, Try Demo Mode, and Guided Onboarding Track 1. | `P03` | `M1` | Go BFF enforces loopback/Unix default, Host/CSRF/CSP/session checks, and SSE `Last-Event-ID` resume; zero runtime Node and zero external CDN requests; interactive capability-flow graph, accessible table, Web Hints toggle, Welcome screen, and Track 1 mesh tutorial pass offline and with source-switching isolation. |
| **M3 — NDX Sentinel Provider, Unified C3 Approval Inbox & Onboarding Tracks 2–3** | Operators can supervise **NDX Sentinel** instances (Server HTTP, Companion, Mesh), review/decide Hermes + **NDX Sentinel** C3 human approvals in Web and TUI, and complete all 3 guided onboarding tracks offline in <=180s. | `P04`, `P05` | `M2` | `providers/sentinel` passes Control v2 `/v2/*` and compatibility adapter tests plus Track 2; `providers/hermes` C3 Approval Inbox enforces single-use intent-bound approve/deny, never auto-dispatches, and passes Track 3 and combined <=180s offline + cross-source isolation qualification. |
| **M4 — High-Assurance `ndx-ip` Admin Publication & Multi-Cluster Ops** | Authorized admins can publish pre-authorized records, confirm revocations, and perform forward-only rollbacks using isolated admin credentials across multiple clusters. | `P06` | `M3` | Distinct admin SPKI enforced (`ndx-dash-admin` or gated admin mode); read-only observer credentials cannot invoke admin publication; multi-network switching and optional durable event history verified. |
| **M5 — Cutover Acceptance & `sentinel-dash` Retirement** | Operators migrate cleanly from legacy `sentinel-dash` to `ndx-dash`, and `sentinel-dash` is removed from `ndx-au/sentinel` without breaking `sentinel mcp --sign`. | `P07`, `P08` | `M4` | Profile migration, browser/API parity, forked-client DRM bypass negative test, and side-by-side operator acceptance pass (`P07`); `cmd/sentinel-dash`, `internal/dashboard`, and `dashboard/` deleted in `ndx-au/sentinel` while headless releases and `sentinel mcp --sign` pass (`P08`). |

---

## Phases

### P00 — Foundation, Public Boundaries, and Shared Core

- **Milestone and entry conditions** — Parent milestone: **M0**. Entry conditions: initialized `ndx-au/ndx-dash` repository with [PRD.md](PRD.md) and [ROADMAP.md](ROADMAP.md) committed.
- **Outcome and scope** — Establishes the root Apache-2.0 `LICENSE`, Go module (`go 1.27.1`, `CGO_ENABLED=0`), public dependency and provenance guard, cross-platform CI matrix (Linux, macOS `arm64`, OpenBSD, FreeBSD), shared normalized `internal/{app,model,capabilities,profiles,auth,events,hints,preferences,onboarding}` packages (including `Observation[T]` freshness/staleness + `model.Provenance` `SourceDemo`/`SourceOffline`/`SourceLive`), profile and credential isolation, curated 3-question `internal/hints` catalog, stateful 3-track `internal/onboarding` engine, and zero-network `internal/providers/demo` fixture framework. Covers PRD Pillars 1, 2, 3 (learning foundation), and 4 baseline. Excludes live provider network I/O and UI rendering.
- **Exit gates** —
  1. `CGO_ENABLED=0` build and `go test ./...` pass across the CI matrix (Linux, macOS, OpenBSD, FreeBSD).
  2. Dependency and provenance guard verifies zero private module imports, zero internal lab references, and zero Node runtime dependencies.
  3. Profile store isolates credentials per profile with strict file permissions (`0700`/`0600`, zero `os.environ` mutation) and passes synthetic fixture round-trip tests.
  4. `internal/hints` (3-question structure, stable IDs, copy-length/wrapping checks), `internal/preferences` (isolated from credentials/pins), `internal/onboarding` (3 tracks, server predicates, separate demo vs real completion), and `internal/providers/demo` (zero network/socket I/O, strict `SourceDemo` provenance isolation) pass unit and negative-control tests.
- **Known-bad controls** —
  1. Introduce a prohibited private import or forbidden dependency in a test fixture and confirm the dependency guard fails.
  2. Attempt to load a profile with world-readable credential permissions or cross-profile key leakage and confirm the loader rejects it.
  3. Attempt to apply a `SourceDemo` observation to a real trust pin or mutate real profile state from `providers/demo` and confirm hard rejection.
- **Workslice mappings** —
  - `P00-S01` -> [#2](https://github.com/ndx-au/ndx-dash/issues/2) (Root Apache-2.0 LICENSE, pure-Go module, public dependency guard, and cross-platform CI; deps: none)
  - `P00-S02` -> [#3](https://github.com/ndx-au/ndx-dash/issues/3) (Shared normalized core, `Observation[T]` with `Provenance`, and isolated profile store; deps: `P00-S01`)
  - `P00-S03` -> [#4](https://github.com/ndx-au/ndx-dash/issues/4) (Global Hints catalog, Preferences store, 3-track Onboarding engine, and zero-network Demo provider; deps: `P00-S02`)
  - `P00-S04` -> [#5](https://github.com/ndx-au/ndx-dash/issues/5) (Independent P00 phase verification, tri-OS qualification, and initial docs/wiki baseline; deps: `P00-S01`, `P00-S02`, `P00-S03`)

### P01 — `ndx-ip` Read-Only Collector and Mode 0 Public Bundle Inspector

- **Milestone and entry conditions** — Parent milestone: **M1**. Entry conditions: `P00` `PHASE_CLEAN`; pinned Wave 1 `ndx-ip` module and read-only observer socket contract available.
- **Outcome and scope** — Implements `providers/ndxip` with `snapshot.Supervisor` and `consensus.ReloadingTLS` for directory `/v3/diagnostics` and verified `/v3/stream`, durable collector pins, trust and expiry radar data, read-only `ndx-netd` and `ndx-relay` observer socket clients, Mode 0 offline inspection (`ndx-dash inspect`) for public `bundle-*.ndx` + independent `pin.json`, and `providers/demo` synthetic mesh topology, expiry, quorum, and revocation scenarios plus mesh hint entries. Covers PRD Pillars 2, 3, and 4. Excludes any write/admin mutation and excludes TUI/Web rendering.
- **Exit gates** —
  1. Collector maintains verified stream state with explicit `Stale` / `Unknown` observation states on disconnect or pin mismatch.
  2. Observer client operates strictly against `--observer-socket` with zero access to `/broker/v1/call`.
  3. `ndx-dash inspect` validates and summarizes public `bundle-*.ndx` against an independent `pin.json`.
  4. Demo mesh provider exercises verified, stale, unknown-quorum, relay-expiry, and revoked states deterministically with zero network I/O.
- **Known-bad controls** —
  1. Feed a private `state.json` file to `ndx-dash inspect` and confirm explicit rejection.
  2. Tamper with a bundle signature or mismatch `pin.json` and confirm verification fails closed.
  3. Point the observer client at a non-observer/broker socket or mismatched UID and confirm refusal.
- **Workslice mappings** —
  - `P01-S01` -> [#6](https://github.com/ndx-au/ndx-dash/issues/6) (`ndx-ip` verified stream collector, diagnostics, durable pins, and expiry radar; deps: `P00`)
  - `P01-S02` -> [#7](https://github.com/ndx-au/ndx-dash/issues/7) (Read-only `ndx-netd`/`ndx-relay` observer clients and Mode 0 public bundle inspector `ndx-dash inspect`; deps: `P01-S01`)
  - `P01-S03` -> [#8](https://github.com/ndx-au/ndx-dash/issues/8) (Shared Go `:why` admission evaluator and rich P01 demo mesh scenarios; deps: `P01-S01`, `P01-S02`)
  - `P01-S04` -> [#9](https://github.com/ndx-au/ndx-dash/issues/9) (Independent P01 verification gate, tri-OS checks, and Mode 0 / Mesh docs + wiki; deps: `P01-S01`, `P01-S02`, `P01-S03`)

### P02 — Flagship Bubble Tea TUI and Scriptable CLI (`:why`)

- **Milestone and entry conditions** — Parent milestone: **M1**. Entry conditions: `P01` `PHASE_CLEAN`; real PTY test harness available on Linux, macOS, and OpenBSD.
- **Outcome and scope** — Delivers `ndx-dash tui` (Bubble Tea + Lipgloss, including `--demo` isolated mode, `H` toggleable Hints Mode with compact contextual footer, and `?` built-in 3-question help/glossary panel) and scriptable CLI commands (`status`, `peers`, `events --follow`, `why`) powered by `ndx-ip/overlay/admission`. Implements `:why` explainable authorization (`Allowed`, `Denied`, `Revoked`, `Stale`, `Unknown / Out of Scope`), zero-flicker rendering, 80x24 and wide split-pane layouts, `NO_COLOR`/ASCII fallback, and zero listening TCP sockets. Covers PRD Pillars 1 and 3.
- **Exit gates** —
  1. `ndx-dash why` and TUI `:why` return identical admission verdicts to `ndx-ip/overlay/admission` across all five verdict classes.
  2. TUI renders cleanly at 80x24 and wide terminals with `H` Hints toggle (reclaiming space when OFF while keeping security warnings and `DEMO` badge visible), `?` glossary, `NO_COLOR=1`, and ASCII fallback, opening zero listening sockets.
  3. Real PTY and SSH qualification passes on Linux, macOS, and OpenBSD (including `ndx-dash tui --demo`).
- **Known-bad controls** —
  1. Run `:why` against a stale snapshot and a revoked peer; confirm the UI never reports `Allowed` and explicitly distinguishes `Stale` vs. `Revoked`.
  2. Verify via OS socket inspection that `ndx-dash tui` binds zero listening TCP/UDP ports, and disabling Hints (`H`) never hides mandatory `DEMO` or revocation warnings.
- **Workslice mappings** —
  - `P02-S01` -> [#10](https://github.com/ndx-au/ndx-dash/issues/10) (Scriptable CLI commands `status`, `peers`, `events --follow`, `why` with `--demo` and `--json`; deps: `P01`)
  - `P02-S02` -> [#11](https://github.com/ndx-au/ndx-dash/issues/11) (Flagship Bubble Tea TUI `ndx-dash tui` with `:why`, `H` Hints toggle, `?` glossary, and `--demo`; deps: `P02-S01`)
  - `P02-S03` -> [#12](https://github.com/ndx-au/ndx-dash/issues/12) (Independent P02 verification gate, tri-OS PTY qualification, and TUI/CLI docs + wiki; deps: `P02-S01`, `P02-S02`)

### P03 — Embedded `ndx-ip` Web Dashboard, Topology Graph, Hints & Onboarding Track 1

- **Milestone and entry conditions** — Parent milestone: **M2**. Entry conditions: `P02` `PHASE_CLEAN`.
- **Outcome and scope** — Delivers `ndx-dash web` (and `ndx-dash --demo` / `ndx-dash web --demo`): Go `net/http` BFF with SSE (`Last-Event-ID` resume), loopback (`127.0.0.1:8787`) or private Unix socket default, strict `Host`/CSRF/CSP/session protections, and embedded static UI assets (zero runtime Node, zero CDN calls). Includes Overview, interactive directional Capability-Flow Topology Graph (site grouping, edge grant drawer, accessible table), Raft quorum-vs-reachability timeline, DNS inspector, Trust & Expiry radar, Bundle Inspector, top-bar **Hints [ON]** toggle, persistent **`DEMO · Synthetic data · No real actions`** banner, Welcome screen + **Help -> Tutorials** collapsible checklist, source switching (**Use real target**), and **Guided Onboarding Track 1 (`ndx-ip` Sovereign Mesh)**. Covers PRD Pillars 1, 3, and 4.
- **Exit gates** —
  1. Web UI loads with zero external network/CDN requests and zero runtime Node.js processes.
  2. Interactive topology graph and edge grant drawer reflect server-side `ndx-ip/overlay/admission` verdicts without duplicating admission logic in JS.
  3. SSE reconnects cleanly with `Last-Event-ID` without dropping or duplicating state transitions, and rejects stale-generation/cross-source SSE events after source switching.
  4. Onboarding Track 1 (`mesh`) completes offline in Demo Mode with keyboard and accessible table navigation, and preserves demo vs. real verification separation on **Use real target**.
- **Known-bad controls** —
  1. Attempt wildcard bind (`0.0.0.0`) without explicit auth/TLS flags and confirm startup fails closed.
  2. Send a cross-origin/invalid `Host` or missing CSRF token request and confirm HTTP rejection.
  3. Inject a delayed `SourceDemo` SSE event after switching to a real target and confirm rejection; disable Hints and confirm mandatory security warnings and `DEMO` badges stay visible.
- **Workslice mappings** —
  - `P03-S01` -> [#13](https://github.com/ndx-au/ndx-dash/issues/13) (Embedded Go Web BFF `ndx-dash web`, strict security defaults, and SSE with `Last-Event-ID`; deps: `P02`)
  - `P03-S02` -> [#14](https://github.com/ndx-au/ndx-dash/issues/14) (Interactive Capability-Flow Topology Graph, `:why` drawer, Raft/DNS/Expiry, and Bundle Inspector views; deps: `P03-S01`)
  - `P03-S03` -> [#15](https://github.com/ndx-au/ndx-dash/issues/15) (Web Hints Mode toggle, Welcome screen, Try Demo Mode, source switching, and Guided Onboarding Track 1; deps: `P03-S02`)
  - `P03-S04` -> [#16](https://github.com/ndx-au/ndx-dash/issues/16) (Independent P03 verification gate, tri-OS checks, and Web + Track 1 docs + wiki; deps: `P03-S01`, `P03-S02`, `P03-S03`)

### P04 — NDX Sentinel Provider (`providers/sentinel`) & Onboarding Track 2

- **Milestone and entry conditions** — Parent milestone: **M3**. Entry conditions: `P03` `PHASE_CLEAN`; **NDX Sentinel** Control v2 `/v2/*` contract and test fixtures available.
- **Outcome and scope** — Implements `providers/sentinel` across three transports: Server HTTP (Ed25519 signed / bearer), Companion local (loopback or private Unix socket, never exposed remotely through the BFF), and Mesh (`/ops/v1/*` via `ndx-ip` broker, zero HTTP fallback). Supports Control v2 `/v2/*`, documented compatibility adapters (`/hl/kt`, `/fl`), sanitized read-only license status, live execution and log streaming, cross-principal supervision, plus synthetic Server/Companion fixtures and **Guided Onboarding Track 2 (`NDX Sentinel` Server Management)** in the Web UI. Covers PRD Pillars 2 and 3. Excludes retired `sentinel-dash` authoring features (editor, API Library, RAG, Docker, CMS).
- **Exit gates** —
  1. All three transports (Server HTTP, Companion local, Mesh) pass integration tests for kit/flow/trigger/store inspection and live log streaming.
  2. License status renders strictly read-only and sanitized without exposing secrets or client-side enforcement gates.
  3. Mesh transport fails closed when the `ndx-ip` broker is unavailable (zero HTTP fallback).
  4. Onboarding Track 2 (`sentinel`) completes offline in Demo Mode (scripted Customer Sync execution & logs + sanitized license status) and verifies against real supported **NDX Sentinel** profiles without mutating production flows.
- **Known-bad controls** —
  1. Attempt to access a Companion local socket via a remote BFF request and confirm rejection.
  2. Disable the `ndx-ip` broker for a Mesh profile and confirm no fallback HTTP request is issued.
  3. Tamper with an Ed25519 request signature and confirm server rejection.
- **Workslice mappings** —
  - `P04-S01` -> [#17](https://github.com/ndx-au/ndx-dash/issues/17) (NDX Sentinel provider: Server HTTP Ed25519/bearer, local Companion, and `ndx-ip` Mesh; deps: `P03`)
  - `P04-S02` -> [#18](https://github.com/ndx-au/ndx-dash/issues/18) (NDX Sentinel Web & TUI views, scripted demo execution/logs, and Guided Onboarding Track 2; deps: `P04-S01`)
  - `P04-S03` -> [#19](https://github.com/ndx-au/ndx-dash/issues/19) (Independent P04 verification gate, tri-OS checks, and NDX Sentinel + Track 2 docs + wiki; deps: `P04-S01`, `P04-S02`)

### P05 — Hermes Provider, Unified Human C3 Approval Inbox & Onboarding Track 3

- **Milestone and entry conditions** — Parent milestone: **M3**. Entry conditions: `P04` `PHASE_CLEAN`; authenticated Hermes out-of-band C3 review contract available.
- **Outcome and scope** — Implements `providers/hermes` and the unified Web + TUI **Human C3 Approval Inbox** across Hermes and **NDX Sentinel** targets. Displays requester, target, operation, consequence class, sanitized arguments, kit revision, intent digest, and expiry. Records single-use, intent-bound approve/deny decisions and **never auto-dispatches on approval**. Never reads Hermes or **NDX Sentinel** SQLite databases directly. Delivers synthetic Yin-Yang (`Hermes` + `snlite` CRM Companion) fixtures, replay-rejection demo flow, and **Guided Onboarding Track 3 (Yin-Yang Fleet)** plus combined 3-track offline qualification (`<= 180s` total). Covers PRD Pillars 3 and 4.
- **Exit gates** —
  1. Both Web UI and TUI display pending C3 requests with full required metadata and record single-use intent-bound approve/deny decisions.
  2. End-to-end messaging-originated C3 approval qualification passes without auto-dispatching execution from `ndx-dash`.
  3. Zero direct SQLite database access exists anywhere in `providers/hermes` or `providers/sentinel`.
  4. Onboarding Track 3 (`yinyang`) and combined 3-track offline Demo Mode complete smoothly (`<= 180s`) with zero network calls, zero auto-dispatch, and verified demo-vs-real approval isolation.
- **Known-bad controls** —
  1. Replay a previously decided approval token, submit an expired request, tamper with the intent digest, attempt cross-source (demo->real) replay, or submit against the wrong profile — confirm every case is rejected.
  2. Verify that approving a C3 request (both simulated and real) does not trigger automatic dispatch from `ndx-dash`.
- **Workslice mappings** —
  - `P05-S01` -> [#20](https://github.com/ndx-au/ndx-dash/issues/20) (Hermes out-of-band review provider and single-use intent-bound C3 decision contract; deps: `P04`)
  - `P05-S02` -> [#21](https://github.com/ndx-au/ndx-dash/issues/21) (Unified Web + TUI Human C3 Approval Inbox and Guided Onboarding Track 3 Yin-Yang Fleet; deps: `P05-S01`)
  - `P05-S03` -> [#22](https://github.com/ndx-au/ndx-dash/issues/22) (Independent P05 verification gate, live `snlitedev` integration, tri-OS checks, and M3 docs + wiki + screenshots; deps: `P05-S01`, `P05-S02`)

### P06 — High-Assurance `ndx-ip` Admin Publication and Multi-Cluster Operations

- **Milestone and entry conditions** — Parent milestone: **M4**. Entry conditions: `P05` `PHASE_CLEAN`.
- **Outcome and scope** — Adds an explicit, isolated admin publication workflow (`ndx-dash-admin` or gated admin mode requiring a distinct admin SPKI, never mixed with read-only observer credentials) for pre-authorized record publication, revocation confirmation, and forward-only rollback. Adds multi-network/cluster switching and optional durable event history. Covers PRD Pillar 4.
- **Exit gates** —
  1. Admin publication requires explicit admin mode and a distinct admin SPKI; pre-authorized record publication, revocation, and forward-only rollback pass integration tests.
  2. Multi-network switching isolates snapshots, pins, and event streams cleanly per profile.
- **Known-bad controls** —
  1. Attempt admin publication or revocation using read-only observer credentials and confirm hard rejection.
  2. Attempt a non-monotonic/backward rollback and confirm forward-only enforcement rejects it.
- **Workslice mappings** —
  - `P06-S01` -> [#23](https://github.com/ndx-au/ndx-dash/issues/23) (Isolated admin credential boundary and high-assurance `ndx-ip` publication/revocation/rollback; deps: `P05`)
  - `P06-S02` -> [#24](https://github.com/ndx-au/ndx-dash/issues/24) (Multi-network/cluster switching and optional durable local event history; deps: `P06-S01`)
  - `P06-S03` -> [#25](https://github.com/ndx-au/ndx-dash/issues/25) (Independent P06 verification gate, Astra 2nd-opinion security audit, tri-OS checks, and docs + wiki; deps: `P06-S01`, `P06-S02`)

### P07 — Cutover Acceptance, Profile Migration, and Commercial Invariant Qualification

- **Milestone and entry conditions** — Parent milestone: **M5**. Entry conditions: `P06` `PHASE_CLEAN`.
- **Outcome and scope** — Delivers profile and keypair migration from legacy `sentinel-dash`, browser and API regression parity verification, the forked-client DRM bypass negative test, and side-by-side operator acceptance qualification. Covers PRD Section 4 retirement criteria 1–4.
- **Exit gates** —
  1. Existing `sentinel-dash` profiles and Ed25519 keypairs migrate cleanly to `ndx-dash` without credential exposure.
  2. Browser and API parity suite passes against live **NDX Sentinel** targets.
  3. Forked-client negative test proves **NDX Sentinel** rejects unlicensed operations server-side even when all UI license checks are removed from `ndx-dash`.
  4. Side-by-side operator acceptance is signed off and recorded.
- **Known-bad controls** —
  1. Run a deliberately modified `ndx-dash` build with all UI license checks stripped against an unlicensed **NDX Sentinel** operation and confirm server-side rejection.
  2. Feed a malformed or partial legacy `sentinel-dash` profile to the migrator and confirm atomic failure with zero corruption of existing files.
- **Workslice mappings** —
  - `P07-S01` -> [#26](https://github.com/ndx-au/ndx-dash/issues/26) (Legacy `sentinel-dash` profile and Ed25519 keypair migrator `ndx-dash migrate`; deps: `P06`)
  - `P07-S02` -> [#27](https://github.com/ndx-au/ndx-dash/issues/27) (Browser/API parity suite and forked-client commercial invariant negative qualification; deps: `P07-S01`)
  - `P07-S03` -> [#28](https://github.com/ndx-au/ndx-dash/issues/28) (Independent P07 verification gate, tri-OS checks, and M5 cutover docs + wiki; deps: `P07-S01`, `P07-S02`)

### P08 — Legacy `sentinel-dash` Retirement in `ndx-au/sentinel`

- **Milestone and entry conditions** — Parent milestone: **M5**. Entry conditions: `P07` `PHASE_CLEAN` and operator acceptance recorded.
- **Outcome and scope** — Removes `cmd/sentinel-dash`, `internal/dashboard`, `dashboard/`, and legacy frontend CI/GoReleaser jobs from `ndx-au/sentinel`, while keeping headless **NDX Sentinel** releases and `sentinel mcp --sign` (`internal/dashstore`) independently functional. Covers PRD Section 4 retirement criterion 5.
- **Exit gates** —
  1. `cmd/sentinel-dash`, `internal/dashboard`, and `dashboard/` are removed from `ndx-au/sentinel` with passing CI and GoReleaser dry-run.
  2. `sentinel mcp --sign` and `internal/dashstore` pass full unit and integration tests after removal.
- **Known-bad controls** —
  1. Confirm no remaining build target or CI workflow in `ndx-au/sentinel` references `sentinel-dash` or npm/Tailwind assets.
  2. Run `sentinel mcp --sign` with an invalid key and confirm expected failure alongside the passing signed case.
- **Workslice mappings** — Roadmap-level until `P08` phase entry.
