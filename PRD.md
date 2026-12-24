# Product Requirements Document: NDX Dash (`ndx-dash`)

- **Product:** NDX Dash (`ndx-au/ndx-dash`)
- **License:** Apache-2.0 (public repository)
- **Status:** Draft v2 (includes Hints Mode, 3-Track Guided Onboarding, and Isolated Demo Provider)
- **Related documents:** [ROADMAP.md](ROADMAP.md), [AGENTS.md](AGENTS.md), [README.md](README.md)

---

## 1. Product Brief

NDX Dash (`ndx-dash`) is the public, Apache-2.0 Web and TUI operator console for `ndx-ip`, **NDX Sentinel**, and Hermes human approvals.

> **NDX-IP** connects your infrastructure.
> **NDX Sentinel** executes your automation.
> **Hermes** lets agents propose and initiate work.
> **NDX Dash** lets humans understand, supervise, and authorize it.

Operators need one calm, trustworthy console to inspect overlay topology and authorization, observe live **NDX Sentinel** automation, and review high-consequence human approvals without running a Node.js runtime, exposing private state files, or weakening server-side security boundaries.

---

## 2. Target Users and Primary Workflows

- **Network and infrastructure operators (`ndx-ip`):** Inspect cluster health, Raft quorum versus endpoint reachability, DNS records, trust and certificate expiry, offline public bundles, and explainable authorization decisions (`:why`).
- **Automation operators (NDX Sentinel):** Attach to one or more **NDX Sentinel** instances (Server HTTP, local Companion, or `ndx-ip` Mesh), inspect kits, flows, triggers, stores, and read-only license status, and stream live execution logs.
- **Human approvers (Hermes + NDX Sentinel):** Review pending Class 3 (C3) human approval requests out of band in either the Web UI or TUI, inspect requester, target, operation, consequence class, sanitized arguments, kit revision, intent digest, and expiry, and record a single-use intent-bound approve or deny decision.

---

## 3. Four Architectural Pillars

### Pillar 1: Single Pure-Go `CGO_ENABLED=0` Binary

- One static `ndx-dash` binary (`CGO_ENABLED=0`) targeting Linux, macOS (`arm64`), OpenBSD 8.0, and FreeBSD.
- One shared pure-Go core (`internal/{app,model,capabilities,profiles,auth,events,hints,preferences,onboarding}`) consumed directly by:
  - **Bubble Tea TUI (`ndx-dash tui`)** and scriptable CLI subcommands (`status`, `peers`, `events --follow`, `why`, `inspect`), with zero listening TCP sockets.
  - **Embedded Web UI and Go BFF (`ndx-dash web`)** served via `net/http` + Server-Sent Events (SSE) with embedded static assets, **zero runtime Node.js**, and **zero external CDN calls**.
  - **Isolated Demo Mode (`ndx-dash --demo`, `ndx-dash tui --demo`, `ndx-dash web --demo`, and Web "Try Demo Mode")** backed by `internal/providers/demo` exercising the exact same UI, SSE, admission, and approval components over deterministic synthetic fixtures.

### Pillar 2: Capability-Driven Providers

Small, explicit provider interfaces (`TopologyReader`, `ExecutionReader`, `LogStreamer`, `ApprovalReviewer`, `LicenseStatusReader`) decouple the UI from backend transports and allow graceful degradation when a capability is unavailable:

- **`providers/ndxip`:** Connects to `ndx-ip` directory `/v3/diagnostics` and verified `/v3/stream` via `snapshot.Supervisor` and `consensus.ReloadingTLS`; reads dedicated read-only `ndx-netd` observer sockets (`--observer-socket` / `--observer-uid`) and opt-in `ndx-relay` aggregate observer sockets; supports Mode 0 offline inspection of public `bundle-*.ndx` and independent `pin.json`.
- **`providers/sentinel`:** Supports Server HTTP (Ed25519 signed or bearer token), Companion local (loopback or private Unix socket — never exposed remotely through the BFF), and Mesh (`/ops/v1/*` via `ndx-ip` broker with zero HTTP fallback). Targets Control v2 `/v2/*` with documented compatibility adapters where required.
- **`providers/hermes`:** Consumes an authenticated out-of-band review and human C3 approval/denial contract. Never reads Hermes or **NDX Sentinel** SQLite databases directly.
- **`providers/demo`:** Implements the exact same capability interfaces over deterministic in-memory fixtures and controllable synthetic time, performing zero outbound network or Unix socket I/O and carrying `model.SourceDemo` provenance throughout.
- **`providers/phc`:** Reserved extension point for future providers.

### Pillar 3: Two Flagship Features

1. **`:why` Explainable Authorization & Interactive Capability-Flow Graph**
   - Powered directly by `ndx-ip/overlay/admission` in Go — authorization logic is never duplicated in JavaScript.
   - Explicitly distinguishes `Allowed`, `Denied`, `Revoked`, `Stale`, and `Unknown / Out of Scope`.
   - Separates verified Raft quorum reads from live endpoint reachability, and separates DNS discovery from active authorization.
   - Exposed in the CLI (`ndx-dash why`), the Bubble Tea TUI (`:why`), and the embedded Web UI (interactive directional capability-flow topology graph with site grouping, edge grant drawer, and accessible table view).

2. **Unified Web + TUI Human C3 Approval Inbox**
   - Aggregates pending C3 approval requests across Hermes and **NDX Sentinel** targets.
   - Displays requester, target, operation, consequence class, sanitized arguments, kit revision, intent digest, and expiry.
   - Records single-use, intent-bound approve or deny decisions.
   - **Never auto-dispatches on approval:** recording human approval satisfies the authorization gate without implicitly executing side effects from the dashboard process.

3. **Human-First Learning: Global Hints Mode & 3-Track Guided Onboarding**
   - **Toggleable Hints Mode:** Enabled on first launch and toggled via top-bar `Hints [ON]` in the Web UI or `H` in the TUI (persisted per user/principal in `internal/preferences`, strictly separate from credentials and trust pins). When disabled, hints disappear cleanly and reclaim layout space while mandatory security warnings, `DEMO` badges, trust indicators, and approval consequences remain visible.
   - **Consistent 3-question help structure:** Every curated entry in `internal/hints`, FAQs, tutorials, and empty states answers *What is this? / Why does it matter? / What can I do?* Compiled as boring Go literals (zero runtime AI, zero external docs fetch, zero duplicated JS catalog).
   - **Guided Web Onboarding (3 Tracks) & Isolated Demo Mode:** Accessible from the Welcome screen and **Help -> Tutorials**, using the real dashboard views with a collapsible checklist driven by server-evaluated completion predicates:
     - **Track 1 (`mesh`):** `ndx-ip` Sovereign Mesh (source provenance -> directional topology & grant drawer -> `:why` verdict -> expiry & revocation).
     - **Track 2 (`sentinel`):** **NDX Sentinel** Server Management (`/v2/capabilities` -> Customer Sync kit & flow -> durable execution & live logs -> sanitized license status).
     - **Track 3 (`yinyang`):** Yin-Yang Fleet (`snlite` Companion capabilities -> CRM-ready kit with allowlisted origins & opaque `sn.secret.ref` -> pending Hermes C3 review -> single-use approve/deny & replay rejection without auto-dispatch).
   - **Real-target switching without contamination:** Every step offers **Use real target**, tracking demo practice separately from real verification. Real revocations and real C3 approvals are never required to finish a tutorial.
   - **Strict source provenance (`model.Provenance`):** `SourceDemo`, `SourceOffline`, and `SourceLive` propagate across `Observation[T]`, SSE events, tutorial results, and caches. `--demo` initializes zero real providers; every demo screen, drawer, approval dialog, and export carries the persistent `DEMO · Synthetic data · No real actions` indicator.

### Pillar 4: Strict Security & Public-Repo Commercial Boundaries

- **Read-only by default:** The default `ndx-dash` operator mode is strictly read-only for `ndx-ip` and inspection views. High-assurance `ndx-ip` admin publication (revocations and forward-only rollback) uses a separate explicit workflow (`ndx-dash-admin` or gated admin mode) with a distinct admin SPKI, never mixed with read-only observer credentials.
- **Dedicated observer socket isolation:** `providers/ndxip` reads `ndx-netd` through a dedicated read-only `--observer-socket` and never inherits `/broker/v1/call`.
- **No private state ingestion:** Mode 0 offline inspection accepts only public `bundle-*.ndx` files and an independent `pin.json`. It **never** ingests private `state.json`.
- **Loopback or private Unix socket by default:** The Web BFF binds to `127.0.0.1:8787` or a private Unix socket by default, enforcing strict `Host`, CSRF, CSP, and session protections. Wildcard binds are forbidden without explicit authentication and TLS.
- **Public-repo commercial invariant:** `ndx-au/ndx-dash` is a public Apache-2.0 repository. It contains zero private control-plane internals, zero DRM secrets, and zero private **NDX Sentinel** engine packages.
  - *Invariant:* If someone forks `ndx-dash` and deletes every UI license check, **NDX Sentinel** still rejects every unlicensed operation server-side, and C3 enforcement remains strictly server-side.

---

## 4. Staged Retirement of Legacy `sentinel-dash`

Legacy `sentinel-dash` inside `ndx-au/sentinel` is frozen to maintenance-only while `ndx-dash` reaches operator parity.

### Capabilities Preserved in `ndx-dash`

- Multi-profile attachment and isolated credential storage.
- Ed25519 BFF request signing.
- Live execution and log streaming.
- Kit, flow, trigger, and store inspection.
- Sanitized, read-only license status display.

### Capabilities Intentionally Retired

- Embedded code/text editor.
- API Library UI.
- RAG management UI.
- Docker stack manager.
- CMS collections and forms authoring.
- jQuery and the npm/Tailwind frontend build chain.
- Generic proxy and arbitrary filesystem access.

### Retirement Gate Criteria

Legacy `cmd/sentinel-dash`, `internal/dashboard`, and `dashboard/` in `ndx-au/sentinel` may be deleted **only after**:

1. Profile and keypair migration from `sentinel-dash` to `ndx-dash` is verified.
2. Browser and API regression parity passes across supported **NDX Sentinel** profiles.
3. A negative test confirms that a forked/modified `ndx-dash` client with UI license checks removed still has unlicensed operations rejected server-side by **NDX Sentinel**.
4. Side-by-side operator acceptance is recorded.
5. `sentinel mcp --sign` (and its shared `internal/dashstore` dependency) is confirmed to remain independently functional in `ndx-au/sentinel` after `sentinel-dash` removal.

---

## 5. Non-Goals

- Running a Node.js runtime or fetching external CDN assets at runtime.
- Embedding private **NDX Sentinel** engine packages, private license/DRM secrets, or internal infrastructure topology.
- Direct SQLite database reads against Hermes or **NDX Sentinel** storage.
- Authoring CMS content, editing files remotely, or managing Docker stacks.
