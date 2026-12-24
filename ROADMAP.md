# Roadmap

- **Authoritative PRD:** [PRD.md](PRD.md)
- **Plan revision:** v1 (2026-12-24)
- **Execution state:** Tracked on GitHub issues per phase and reconciled into `ROADMAP.state.json` once `P00` workslices are composed.

---

## Milestones

| Milestone | User Outcome | Contributing Phases | Dependencies | Measurable Release Criteria |
| --- | --- | --- | --- | --- |
| **M0 — Foundation & Public Boundaries** | Contributors can build, test, and verify the pure-Go `ndx-dash` core across target OSes with enforced public-repo dependency and provenance guards. | `P00` | None | `CGO_ENABLED=0` builds pass on Linux, macOS (`arm64`), OpenBSD, and FreeBSD; dependency/provenance guard passes; shared `model`/`Observation[T]`/`capabilities` and profile isolation pass unit tests with synthetic fixtures. |
| **M1 — `ndx-ip` Read-Only Collector, Mode 0 Inspector & Flagship TUI** | Operators can inspect live `ndx-ip` networks and offline public bundles from a zero-socket Bubble Tea TUI and scriptable CLI with `:why` explainable authorization. | `P01`, `P02` | `M0` | Upstream read-only observer sockets (`ndx-netd`, `ndx-relay`) integrated; `snapshot.Supervisor` verified stream passes; `ndx-dash inspect` reads public `bundle.ndx` + `pin.json` and rejects private `state.json`; TUI and CLI pass PTY/SSH qualification on Linux, macOS, and OpenBSD. |
| **M2 — Embedded `ndx-ip` Web Dashboard & Interactive Topology Graph** | Operators can inspect `ndx-ip` topology, capability flows, Raft quorum vs. reachability, DNS, trust/expiry, and public bundles in a zero-Node embedded Web UI. | `P03` | `M1` | Go BFF enforces loopback/Unix default, Host/CSRF/CSP/session checks, and SSE `Last-Event-ID` resume; zero runtime Node and zero external CDN requests; interactive directional capability-flow graph and accessible table match `ndx-ip/overlay/admission` decisions. |
| **M3 — NDX Sentinel Provider & Unified Human C3 Approval Inbox** | Operators can supervise **NDX Sentinel** instances (Server HTTP, Companion, Mesh) and review/decide Hermes + **NDX Sentinel** C3 human approvals in Web and TUI. | `P04`, `P05` | `M2` | `providers/sentinel` passes Control v2 `/v2/*` and compatibility adapter tests with live log streaming; `providers/hermes` C3 Approval Inbox enforces single-use intent-bound approve/deny, never auto-dispatches, and passes messaging-originated end-to-end qualification. |
| **M4 — High-Assurance `ndx-ip` Admin Publication & Multi-Cluster Ops** | Authorized admins can publish pre-authorized records, confirm revocations, and perform forward-only rollbacks using isolated admin credentials across multiple clusters. | `P06` | `M3` | Distinct admin SPKI enforced (`ndx-dash-admin` or gated admin mode); read-only observer credentials cannot invoke admin publication; multi-network switching and optional durable event history verified. |
| **M5 — Cutover Acceptance & `sentinel-dash` Retirement** | Operators migrate cleanly from legacy `sentinel-dash` to `ndx-dash`, and `sentinel-dash` is removed from `ndx-au/sentinel` without breaking `sentinel mcp --sign`. | `P07`, `P08` | `M4` | Profile migration, browser/API parity, forked-client DRM bypass negative test, and side-by-side operator acceptance pass (`P07`); `cmd/sentinel-dash`, `internal/dashboard`, and `dashboard/` deleted in `ndx-au/sentinel` while headless releases and `sentinel mcp --sign` pass (`P08`). |

---

## Phases

### P00 — Foundation, Public Boundaries, and Shared Core

- **Milestone and entry conditions** — Parent milestone: **M0**. Entry conditions: initialized `ndx-au/ndx-dash` repository with [PRD.md](PRD.md) and [ROADMAP.md](ROADMAP.md) committed.
- **Outcome and scope** — Establishes the Go module (`CGO_ENABLED=0`), public dependency and provenance guard, cross-platform CI matrix (Linux, macOS `arm64`, OpenBSD, FreeBSD), shared normalized `internal/{app,model,capabilities,profiles,auth,events}` packages (including `Observation[T]` freshness/staleness semantics), profile and credential isolation, and synthetic contract fixtures. Covers PRD Pillars 1, 2, and 4 baseline. Excludes live provider network I/O and UI rendering.
- **Exit gates** —
  1. `CGO_ENABLED=0` build and `go test ./...` pass across the CI matrix (Linux, macOS, OpenBSD, FreeBSD).
  2. Dependency and provenance guard verifies zero private module imports, zero internal lab references, and zero Node runtime dependencies.
  3. Profile store isolates credentials per profile with strict file permissions and passes synthetic fixture round-trip tests.
- **Known-bad controls** —
  1. Introduce a prohibited private import or forbidden dependency in a test branch/fixture and confirm the dependency guard fails.
  2. Attempt to load a profile with world-readable credential permissions or cross-profile key leakage and confirm the loader rejects it.
- **Workslice mappings** — Roadmap-level until `P00` phase entry (`$ndx-compose-workslices P00`).

### P01 — `ndx-ip` Read-Only Collector and Mode 0 Public Bundle Inspector

- **Milestone and entry conditions** — Parent milestone: **M1**. Entry conditions: `P00` `PHASE_CLEAN`; upstream `ndx-ip` read-only observer socket contract (`ndx-netd --observer-socket` / `--observer-uid` and opt-in `ndx-relay` aggregate observer) available or pinned.
- **Outcome and scope** — Implements `providers/ndxip` with `snapshot.Supervisor` and `consensus.ReloadingTLS` for directory `/v3/diagnostics` and verified `/v3/stream`, durable collector pins, trust and expiry radar data, read-only `ndx-netd` and `ndx-relay` observer socket clients, and Mode 0 offline inspection (`ndx-dash inspect`) for public `bundle-*.ndx` + independent `pin.json`. Covers PRD Pillars 2 and 4. Excludes any write/admin mutation and excludes TUI/Web rendering.
- **Exit gates** —
  1. Collector maintains verified stream state with explicit `Stale` / `Unknown` observation states on disconnect or pin mismatch.
  2. Observer client operates strictly against `--observer-socket` with zero access to `/broker/v1/call`.
  3. `ndx-dash inspect` validates and summarizes public `bundle-*.ndx` against an independent `pin.json`.
- **Known-bad controls** —
  1. Feed a private `state.json` file to `ndx-dash inspect` and confirm explicit rejection.
  2. Tamper with a bundle signature or mismatch `pin.json` and confirm verification fails closed.
  3. Point the observer client at a non-observer/broker socket or mismatched UID and confirm refusal.
- **Workslice mappings** — Roadmap-level until `P01` phase entry.

### P02 — Flagship Bubble Tea TUI and Scriptable CLI (`:why`)

- **Milestone and entry conditions** — Parent milestone: **M1**. Entry conditions: `P01` `PHASE_CLEAN`; real PTY test harness available on Linux, macOS, and OpenBSD.
- **Outcome and scope** — Delivers `ndx-dash tui` (Bubble Tea + Lipgloss) and scriptable CLI commands (`status`, `peers`, `events --follow`, `why`) powered by `ndx-ip/overlay/admission`. Implements `:why` explainable authorization (`Allowed`, `Denied`, `Revoked`, `Stale`, `Unknown / Out of Scope`), zero-flicker rendering, 80x24 and wide split-pane layouts, `NO_COLOR`/ASCII fallback, and zero listening TCP sockets. Covers PRD Pillars 1 and 3.
- **Exit gates** —
  1. `ndx-dash why` and TUI `:why` return identical admission verdicts to `ndx-ip/overlay/admission` across all five verdict classes.
  2. TUI renders cleanly at 80x24 and wide terminals with `NO_COLOR=1` and ASCII fallback, opening zero listening sockets.
  3. Real PTY and SSH qualification passes on Linux, macOS, and OpenBSD.
- **Known-bad controls** —
  1. Run `:why` against a stale snapshot and a revoked peer; confirm the UI never reports `Allowed` and explicitly distinguishes `Stale` vs. `Revoked`.
  2. Verify via OS socket inspection that `ndx-dash tui` binds zero listening TCP/UDP ports.
- **Workslice mappings** — Roadmap-level until `P02` phase entry.

### P03 — Embedded `ndx-ip` Web Dashboard and Interactive Topology Graph

- **Milestone and entry conditions** — Parent milestone: **M2**. Entry conditions: `P02` `PHASE_CLEAN`.
- **Outcome and scope** — Delivers `ndx-dash web`: Go `net/http` BFF with SSE (`Last-Event-ID` resume), loopback (`127.0.0.1:8787`) or private Unix socket default, strict `Host`/CSRF/CSP/session protections, and embedded static UI assets (zero runtime Node, zero CDN calls). Includes Overview, interactive directional Capability-Flow Topology Graph (site grouping, edge grant drawer, accessible table), Raft quorum-vs-reachability timeline, DNS inspector, Trust & Expiry radar, and Bundle Inspector. Covers PRD Pillars 1, 3, and 4.
- **Exit gates** —
  1. Web UI loads with zero external network/CDN requests and zero runtime Node.js processes.
  2. Interactive topology graph and edge grant drawer reflect server-side `ndx-ip/overlay/admission` verdicts without duplicating admission logic in JS.
  3. SSE reconnects cleanly with `Last-Event-ID` without dropping or duplicating state transitions.
- **Known-bad controls** —
  1. Attempt wildcard bind (`0.0.0.0`) without explicit auth/TLS flags and confirm startup fails closed.
  2. Send a cross-origin/invalid `Host` or missing CSRF token request and confirm HTTP rejection.
  3. Inspect network trace in headless browser and fail if any third-party/CDN URL is requested.
- **Workslice mappings** — Roadmap-level until `P03` phase entry.

### P04 — NDX Sentinel Provider (`providers/sentinel`)

- **Milestone and entry conditions** — Parent milestone: **M3**. Entry conditions: `P03` `PHASE_CLEAN`; **NDX Sentinel** Control v2 `/v2/*` contract and test fixtures available.
- **Outcome and scope** — Implements `providers/sentinel` across three transports: Server HTTP (Ed25519 signed / bearer), Companion local (loopback or private Unix socket, never exposed remotely through the BFF), and Mesh (`/ops/v1/*` via `ndx-ip` broker, zero HTTP fallback). Supports Control v2 `/v2/*`, documented compatibility adapters (`/hl/kt`, `/fl`), sanitized read-only license status, live execution and log streaming, and cross-principal supervision. Covers PRD Pillar 2. Excludes retired `sentinel-dash` authoring features (editor, API Library, RAG, Docker, CMS).
- **Exit gates** —
  1. All three transports (Server HTTP, Companion local, Mesh) pass integration tests for kit/flow/trigger/store inspection and live log streaming.
  2. License status renders strictly read-only and sanitized without exposing secrets or client-side enforcement gates.
  3. Mesh transport fails closed when the `ndx-ip` broker is unavailable (zero HTTP fallback).
- **Known-bad controls** —
  1. Attempt to access a Companion local socket via a remote BFF request and confirm rejection.
  2. Disable the `ndx-ip` broker for a Mesh profile and confirm no fallback HTTP request is issued.
  3. Tamper with an Ed25519 request signature and confirm server rejection.
- **Workslice mappings** — Roadmap-level until `P04` phase entry.

### P05 — Hermes Provider and Unified Human C3 Approval Inbox

- **Milestone and entry conditions** — Parent milestone: **M3**. Entry conditions: `P04` `PHASE_CLEAN`; authenticated Hermes out-of-band C3 review contract available.
- **Outcome and scope** — Implements `providers/hermes` and the unified Web + TUI **Human C3 Approval Inbox** across Hermes and **NDX Sentinel** targets. Displays requester, target, operation, consequence class, sanitized arguments, kit revision, intent digest, and expiry. Records single-use, intent-bound approve/deny decisions and **never auto-dispatches on approval**. Never reads Hermes or **NDX Sentinel** SQLite databases directly. Covers PRD Pillar 3 and 4.
- **Exit gates** —
  1. Both Web UI and TUI display pending C3 requests with full required metadata and record single-use intent-bound approve/deny decisions.
  2. End-to-end messaging-originated C3 approval qualification passes without auto-dispatching execution from `ndx-dash`.
  3. Zero direct SQLite database access exists anywhere in `providers/hermes` or `providers/sentinel`.
- **Known-bad controls** —
  1. Replay a previously decided approval token, submit an expired request, tamper with the intent digest, or submit against the wrong profile — confirm every case is rejected.
  2. Verify that approving a C3 request does not trigger automatic dispatch from `ndx-dash`.
- **Workslice mappings** — Roadmap-level until `P05` phase entry.

### P06 — High-Assurance `ndx-ip` Admin Publication and Multi-Cluster Operations

- **Milestone and entry conditions** — Parent milestone: **M4**. Entry conditions: `P05` `PHASE_CLEAN`.
- **Outcome and scope** — Adds an explicit, isolated admin publication workflow (`ndx-dash-admin` or gated admin mode requiring a distinct admin SPKI, never mixed with read-only observer credentials) for pre-authorized record publication, revocation confirmation, and forward-only rollback. Adds multi-network/cluster switching and optional durable event history. Covers PRD Pillar 4.
- **Exit gates** —
  1. Admin publication requires explicit admin mode and a distinct admin SPKI; pre-authorized record publication, revocation, and forward-only rollback pass integration tests.
  2. Multi-network switching isolates snapshots, pins, and event streams cleanly per profile.
- **Known-bad controls** —
  1. Attempt admin publication or revocation using read-only observer credentials and confirm hard rejection.
  2. Attempt a non-monotonic/backward rollback and confirm forward-only enforcement rejects it.
- **Workslice mappings** — Roadmap-level until `P06` phase entry.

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
- **Workslice mappings** — Roadmap-level until `P07` phase entry.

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
