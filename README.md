<!-- ndx-ste-mode: description -->
# NDX Dash

NDX Dash (`ndx-dash`) is a public Apache-2.0 Four-Pillar Web and TUI operator console for `ndx-ip`, **NDX Sentinel** (Server and Companion), Corporate Ops-Base & Pulse, and human Class 3 (C3) approvals.

NDX-IP connects your infrastructure. NDX Sentinel executes your automation. Agents propose work. NDX Dash lets humans inspect, correlate, supervise, and authorize that work across Desktop Web, Mobile Web, Terminal UI, and CLI.

## Four-Pillar Operator Console

NDX Dash organizes infrastructure and automation into four pillars shared across responsive Desktop Web (`1280–1920px` left rail + contextual inspector), Mobile Web (`320–440px` bottom bar + dedicated detail views), and Multi-Source Bubble Tea TUI (`1`–`4` tabs + `:` commands):

- **Mesh**: Live `ndx-ip` (post-P13) directory diagnostics, Raft quorum vs. reachability, `PQ_STRICT` posture, `ndx-relay` diagnostics and draining state, allowlisted Prometheus metrics, `:why` admission verdicts, and offline Mode 0 `bundle-*.ndx` + `pin.json` inspection.
- **Fleet**: Multi-instance **NDX Sentinel** Server and Companion inventory over Control v2 (`/v2/*`) and edition catalogs (`/hl/kt`, `/fl`), paginated execution history (`?blobs=0`), redacted logs, and explicit `ndx-ip` Mesh ops routes.
- **Ops-Base**: Yin-Yang kit lifecycle tracking across Stage 1 (Companion pulses), Stage 2 (Git Corporate Ops-Base), and Stage 3 (deployed Sentinel Servers) with independent Demand/Readiness/Risk assessments, read-only graduation preflight, and explicit migration nominations.
- **Reviews**: Native **NDX Sentinel** Companion P23 operator review over `.sentinel/operator.sock` (multi-file diffs, declared effects, challenge + passphrase, `unknown_outcome` recovery, `>=100` truncation alerts, strict `Approval != Dispatch`) plus an opt-in quarantined legacy Hermes adapter.

## Architecture

NDX Dash builds as one static pure-Go binary (`CGO_ENABLED=0`) for Linux, macOS (`arm64`), OpenBSD 8.0, and FreeBSD with **zero SQLite dependencies**, **zero runtime Node.js**, and **zero external CDN calls**.

The binary shares one Go core across four operator surfaces:

- **Web console (`ndx-dash web`)**: Responsive Desktop + Mobile embedded Go `net/http` backend with Server-Sent Events (SSE). Supports `--operator-socket`, `--opsbase-repo`, `--pulse-data-dir`, `--nominations-dir`, `--streams`, `--sentinel-profile`, `--sentinel-mesh-socket` + `--sentinel-mesh-target`, and `--demo`.
- **Terminal UI (`ndx-dash tui`)**: Multi-source Bubble Tea interface (`1`–`4` pillars, `:` commands, `H` Hints Mode) that opens zero listening TCP sockets.
- **Pulse & Ops-Base CLI (`ndx-dash pulse`)**: Headless `publish` (`--dry-run` preview + outbound push), `inbox` (Git Ops-Base nomination polling), and `serve` (isolated Pulse Receiver listener).
- **Scriptable CLI**: `status`, `peers`, `events --follow`, `why`, `inspect`, `migrate`, and high-assurance `admin` commands.

NDX Dash uses small capability-driven providers and a bounded concurrent collection manager (`internal/collector`):

- `providers/ndxip`: Reads `ndx-ip` directory `/v3/diagnostics`, `/v3/metrics`, and verified `/v3/stream` (compacted checkpoints + `PQ_STRICT`), `ndx-relay` `/diagnostics` & `/metrics`, dedicated read-only `--observer-socket`, and Mode 0 public `bundle-*.ndx` + `pin.json`.
- `providers/sentinel/{control,catalog,mesh,operator}`: Wire-exact clients for Sentinel Control v2, `/hl/kt` & `/fl` catalogs, explicit Mesh routes (`/ops/v1/*`), and private P23 `.sentinel/operator.sock`.
- `pulse` & `providers/opsbase`: Isolated Pulse Receiver (`POST /pulse/v1/kit-observations`) backed by atomic JSON snapshots (zero SQLite, zero inbound ports on `snlite`), headless outbound publisher, Git Ops-Base scanner, correlation engine, and read-only preflight.
- `providers/hermes`: Quarantined opt-in legacy adapter for `/v1/approvals` (never silently substitutes for P23 native review).
- `providers/demo`: Producer-grounded isolated in-memory provider with zero network sockets or host probes.
- `providers/phc`: Reserved extension point for future providers.

## Screenshots

Use Desktop Web, Mobile Web, or the zero-socket TUI depending on your environment.

### Web Console

<img src="docs/assets/web-overview.png" alt="Demo mesh health, inventory and alerts" width="260"> <img src="docs/assets/web-topology.png" alt="Topology with a directional grant from laptop to CRM" width="260">

See [getting started and navigation](docs/getting-started.md).

### Terminal UI

![NDX Dash Terminal UI Overview with Hints](docs/assets/tui-overview.png)

## Security Invariants

NDX Dash enforces strict default boundaries:

- **Read-only default**: Observer mode never mixes with high-assurance `ndx-ip` admin publication credentials.
- **Dedicated observer socket**: `providers/ndxip` reads `ndx-netd` through a read-only `--observer-socket` and never inherits `/broker/v1/call`.
- **No private state files**: Offline inspection reads public `bundle-*.ndx` and `pin.json` files and rejects private `state.json`.
- **Zero SQLite & zero inbound Companion ports**: NDX Dash never imports SQLite or reads `control.db`/`dashboard.db` directly. Companion Pulse is strictly outbound push; `snlite` opens zero inbound network ports.
- **Native P23 `Approval != Dispatch`**: Operator decisions on `.sentinel/operator.sock` forward the passphrase for that single request only (never cached or logged) and never auto-dispatch execution.
- **Local Web bind default**: The Web backend binds to `127.0.0.1:8787` or a private Unix socket with strict `Host`, CSRF, CSP, and session rules.
- **Server-side commercial enforcement**: NDX Sentinel enforces all license and C3 rules on the server, independent of any client changes.

## Project Documentation

Read these guides and repository documents to understand NDX Dash, its architecture, and its delivery workflow:

- [Getting Started](docs/getting-started.md): Build `ndx-dash`, run Desktop/Mobile Web and Multi-Source TUI, use `ndx-dash pulse`, and connect `--operator-socket`.
- [C3 Approval Inbox](docs/c3-approval-inbox.md): Sentinel Companion P23 native `.sentinel/operator.sock` workflow, `unknown_outcome` recovery, truncation alerts, and quarantined legacy Hermes adapter.
- [Architecture](docs/architecture.md): Four-layer NDX model, four-pillar console, multi-target collector, wire-exact Sentinel subpackages, Design X Pulse + Git Ops-Base boundary, and 5 anti-drift demo rules.
- [Cutover Acceptance Checklist](docs/cutover-acceptance.md): `P13` live producer compatibility matrix, commercial enforcement negative test, and `P08` legacy `sentinel-dash` retirement gates.
- [FAQ](docs/faq.md): Three-question answers on modes, quorum, `RelayGrant`, C1/C2/C3, `:why`, `sn.secret.ref`, and `sentinel-dash` retirement.
- [PRD.md](PRD.md): Authoritative product brief, architectural pillars, and `sentinel-dash` retirement criteria.
- [ROADMAP.md](ROADMAP.md): Phased delivery plan from `M0` (`P00`) through `M8` (`P13` & `P08`).
- [AGENTS.md](AGENTS.md): Delivery workflow, verification gates, commit signing, and CI runner rules.
- [.progress/README.md](.progress/README.md): Append-only session history specification.

## Attribution

The bundled `dotProgress` specification and optional agent integration come from upstream revision `64c6d08`. Its MIT license covers those materials: [.progress/README.md](.progress/README.md) · [Upstream](https://github.com/ndx-au/dotProgress) · [.progress/LICENSE](.progress/LICENSE).
