<!-- ndx-ste-mode: description -->
# NDX Dash Architecture

NDX Dash is the human supervision layer of the NDX stack.

## Four-Layer NDX Model

The NDX stack separates networking, automation, agent proposals, and human control into four layers:

1. **`ndx-ip`**: Connects infrastructure through a sovereign overlay mesh, verified authority checkpoints, and admission control.
2. **NDX Sentinel (Server & Companion)**: Executes automation kits, durable ledgers, policy checks, and local Companion authoring workspaces.
3. **Agent Proposals (Native P23 + Legacy Hermes)**: Agents propose Class 3 (C3) changes under explicit single-use review contracts without bypassing human authorization.
4. **`ndx-dash`**: Gives humans one supervision console to inspect, correlate, and authorize work across all layers.

## Four-Pillar Information Architecture

One shared Go core serves four operator pillars across responsive Desktop Web (`1280–1920px` left rail + persistent contextual inspector), Mobile Web (`320–440px` bottom bar + dedicated detail views), Bubble Tea TUI (`1`–`4` tabs + `:` commands), and scriptable CLI:

1. **Mesh**: `ndx-ip` topology, `:why` admission verdicts, Raft quorum vs. directory reachability, `PQ_STRICT` profile posture, relay diagnostics, allowlisted metrics, and offline Mode 0 bundle inspection.
2. **Fleet**: Multi-target **NDX Sentinel** Server and Companion health, dotted capabilities, kit/flow catalogs, paginated executions (`blobs=0`), redacted logs, explicit Mesh ops views, per-endpoint observation signal states (`ok`, `not_configured`, `unavailable`, `policy_denied`, `auth_failed`, `unreachable`, `decode_error`, `stale`, `unsupported_over_fabric`, `error`), and an optional fabric-gated read-only mode for Sentinel Server over the `ndx-ip` overlay (`--sentinel-mesh-socket` / `--sentinel-mesh-target`).
3. **Ops-Base**: Yin-Yang kit lifecycle across Stage 1 (Companion pulses), Stage 2 (Git Corporate Ops-Base), and Stage 3 (deployed Sentinel Servers) with independent Demand/Readiness/Risk axes, read-only preflight, and migration nominations.
4. **Reviews**: Native **NDX Sentinel** Companion P23 C3 proposal inbox over `.sentinel/operator.sock` plus an explicitly opted-in quarantined legacy Hermes adapter.

## Single Static Pure-Go Binary

NDX Dash compiles with `CGO_ENABLED=0` into one static Go binary targeting Linux, macOS (`arm64`), OpenBSD 8.0, and FreeBSD, with **zero SQLite dependencies**, **zero runtime Node.js**, and **zero external CDN calls**.

All surfaces share the same core internal packages:

- **`internal/model`**: `Provenance`, `Observation[T]`, `ObservationVersion`, `Target`, `Fleet`, `OpsBaseKit`, `MigrationCandidate`, `ProposalItem`, and `:why` `AdmissionExplain`.
- **`internal/collector`**: Bounded concurrent multi-target collection manager (`Manager`) enforcing strict `SourceDemo` vs. `SourceLive` isolation, concurrency caps, per-target exponential backoff, and last-known-good stale retention.
- **`internal/capabilities`**: Capability discovery and feature gating driven directly by backend-reported flags so the UI never offers unsupported operations.
- **`internal/profiles` & `internal/privatefile`**: Private `0700`/`0600` symlink-safe storage for profiles, pins, preferences, and local nomination drafts.
- **`internal/events`, `internal/hints`, `internal/preferences`, `internal/onboarding`**: Provenance-tagged event bus (SSE `Last-Event-ID` resume), compiled 3-question Hints Mode, local display preferences, and 3-track guided onboarding.

## Wire-Exact Providers

### `providers/ndxip`

- Connects to post-P13 `ndx-ip` (`842faee`+) directory `/v3/diagnostics` (distinguishing HTTP 200 authorized vs. 403 unauthorized), `/v3/metrics`, and verified `/v3/stream` via `snapshot.Supervisor` (compacted `AuthorityCheckpoint` cold sync, same-generation `ViewSequence` updates, and fail-closed `PQ_STRICT` downgrade protection).
- Observes authenticated `ndx-relay` `/diagnostics` (with `/v1/diagnostics` fallback on 404 only) and `/metrics`, plus optional loopback `ndx-netd` `/metrics` and fail-closed dedicated `--observer-socket`.
- Enforces strict allowlists, bounded payload reads, and non-negative counter reset handling in `MetricsClient`.
- Performs Mode 0 offline verification on public `bundle-*.ndx` + independent `pin.json` while rejecting private `state.json`.

### `providers/sentinel/{control,catalog,mesh,operator}`

- **`control/`**: Wire-exact read-only Sentinel Control v2 client (`/v2/identity`, flat dotted `/v2/capabilities`, `/v2/health/live`, `/v2/health/ready`, `/v2/diagnostics`, cursor-paginated `/v2/executions?blobs=0`, JSON `/v2/executions/{id}/logs` with secret redaction, `/v2/proposals`). Supports Server HTTP (Ed25519 `X-Sn-Sig` v2 signing or bearer) and local Companion Unix/loopback transport. Credential scopes are explicit: a `fleet_observer` credential is unscoped/privileged for global observation, while a `kit_scoped` credential is refused client-side on global `/v2` observation and legacy `/hl` `/fl` `/src` `/ex` `/lg` `/git` `/fs` endpoints with no fallback to a broader credential or legacy adapter.
- **`catalog/`**: Edition kit and flow catalog adapter (`/hl/kt`, `/fl`) preserving Server load-error rows and deterministic sorting.
- **`mesh/`**: Explicit Sentinel-over-`ndx-ip` Mesh routes (`/ops/v1/health`, `/ops/v1/inventory`, `/ops/v1/flows`, `/ops/v1/executions/{id}`) over an `ndx-netd` broker Unix socket with zero silent fallback to HTTP. Uses the exact Sentinel service refs (`health-read`, `inventory-read`, `flow-list`, `execution-read`; read/Class 1/proto 6) and parses canonical broker wire errors (`DENIED`, `SCOPE`, `REVOKED`, `TRUST`, `POLICY`, `EQUIVOCATION`, `REPLAY` → policy denied; `STALE` → stale; `UNAVAILABLE`/`LIMIT`/502 → unavailable) separately from upstream Sentinel HTTP statuses. Fabric grant controls reachability only; the fabric read surface is limited, so `health_ready`, `capabilities`, `diagnostics`, and broad `executions` history report `unsupported_over_fabric` rather than assumed parity (execution-read is owner-scoped).
- **`operator/`**: Private Sentinel Companion P23 review client talking exclusively to `.sentinel/operator.sock` (`/v2/operator/proposals*`, single-use `BeginChallenge` + `Decide`, `Approval != Dispatch`, `>=100` truncation flag, `unknown_outcome` detection).

### Design X Pulse (`internal/pulse`) & Git Ops-Base (`internal/providers/opsbase`)

Design X enforces a strict privacy and network boundary between personal Companion workstations and team operations:

- **Zero inbound ports on `snlite`**: Workstations never open an inbound port for team polling. Headless `ndx-dash pulse publish` reads only opted-in kits from local Companion over `.sentinel/control.sock` or loopback HTTP and pushes privacy-minimized `ndx.kit-pulse.v1` observations outbound over TLS (omitting `usage` rather than fabricating counts when unavailable).
- **Isolated Pulse Receiver & zero SQLite**: `ndx-dash pulse serve` mounts `POST /pulse/v1/kit-observations` on its own isolated HTTP mux (requiring TLS on any non-loopback address), validates enrolled publisher tokens, enforces monotonic sequences (409 on replay or expired resurrection), rejects forbidden secrets/paths/Lua code (400) and >32 KiB payloads (413), and persists bounded atomic JSON snapshots (`0700`/`0600`) with **zero SQLite dependency**.
- **Git Corporate Ops-Base & 3-axis correlation**: `providers/opsbase` statically scans local Corporate Ops-Base Git repositories (rejecting symlinks and never executing Lua), strictly distinguishing Stage 1 (Companion Pulse), Stage 2 (Git Ops-Base — never falsely marked Deployed), and Stage 3 (deployed Sentinel Server). Correlation scores `Demand`, `Readiness` (requiring revision-bound `TestsMatchRevision`), and `Risk` independently, detects cross-publisher overlaps, and runs read-only destination capability + `ndx-ip` `:why` grant preflight.
- **Separate local draft vs. Git publication**: "Flag for Server Migration" saves a private `0600` local draft (`DraftOnly: true`) without touching Git. Explicit publication writes `.ops-base/nominations/MC-*.json` (privacy-checked, no workstation paths), which workstations poll outbound via `ndx-dash pulse inbox`.

### `providers/hermes` (Quarantined Legacy Adapter)

- Wraps legacy Hermes `/v1/approvals` behind `LegacyAdapter` with explicit `OptIn: true` (`ErrLegacyDisabled` by default).
- Clearly marks items `Hermes (Legacy Opt-In)` and never silently substitutes for Sentinel Companion P23 review.

### `providers/demo` — Five Anti-Drift Rules

Demo Mode (`--demo` or Web "Try Demo Mode") obeys five strict anti-drift rules so demo behavior cannot silently diverge from live production contracts:

1. **Producer-grounded fixtures**: Demo payloads live under `internal/contracts/testdata/` (`ndxip/842faee`, `sentinel/7dfb59f`, `pulse/v1`) and decode through the exact same production wire decoders (`ndxip`, `control`, `catalog`, `operator`, `pulse`).
2. **Zero demo-only DTO fields**: Demo and live adapters populate identical `internal/model` types and render through identical Web BFF, SSE, and TUI code paths.
3. **Zero network or host I/O**: `providers/demo` runs strictly in memory with zero TCP/Unix sockets, zero external HTTP calls, and zero local host/filesystem probes.
4. **Explicit `SourceDemo` provenance**: Every observation, SSE event, export, and screen carries `model.SourceDemo` and the persistent `DEMO · Synthetic data · No real actions` indicator.
5. **Strict cross-source isolation**: Demo actions (approvals, revocations, migration flags, tutorial progress) never contact real credentials, real targets, or Git repositories, and never leak into live caches.

## Security Boundaries

- **Server-side commercial enforcement**: NDX Dash contains zero client-side license gates; **NDX Sentinel** enforces license and C3 rules authoritatively on the server regardless of client modifications.
- **Dedicated observer socket isolation**: `providers/ndxip` reads `ndx-netd` via `--observer-socket` and never inherits `/broker/v1/call`.
- **No private `state.json` or direct SQLite access**: Offline inspection rejects `state.json`; no package imports SQLite or reads Sentinel/Hermes databases directly.
- **No auto-dispatch on C3 approval**: Approving a proposal records a single-use intent-bound decision (`execution_id == ""`) and never auto-dispatches execution.
- **Loopback/Unix default Web bind**: Enforces `Host`, CSRF, strict `default-src 'self'` CSP, and session checks; non-loopback binds require explicit TLS and auth.
