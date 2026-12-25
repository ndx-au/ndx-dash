<!-- ndx-ste-mode: description -->
# NDX Dash

NDX Dash (`ndx-dash`) is a public Apache-2.0 Web and TUI operator console for `ndx-ip`, NDX Sentinel, and Hermes human approvals.

NDX-IP connects your infrastructure. NDX Sentinel executes your automation. Hermes lets agents propose and start work. NDX Dash lets humans understand, supervise, and authorize that work.

## Architecture

NDX Dash builds as one static Go binary (`CGO_ENABLED=0`) for Linux, macOS (`arm64`), OpenBSD 8.0, and FreeBSD.

The binary shares one Go core across three surfaces:

- Terminal UI: A Bubble Tea interface (`ndx-dash tui`) that opens zero listening TCP sockets.
- Command line: Scriptable commands (`status`, `peers`, `events --follow`, `why`, `inspect`) for automation and operator workflows.
- Web console: An embedded Go `net/http` backend with Server-Sent Events (SSE) that requires zero runtime Node.js and zero external CDN requests.

NDX Dash uses small capability-driven provider interfaces:

- `providers/ndxip`: Reads `ndx-ip` directory streams, dedicated read-only observer sockets, and offline public `bundle-*.ndx` files with independent `pin.json`.
- `providers/sentinel`: Connects to NDX Sentinel over Server HTTP (Ed25519 signed), local Companion sockets, or `ndx-ip` Mesh.
- `providers/hermes`: Connects to an authenticated out-of-band review contract for human Class 3 (C3) approvals.
- `providers/phc`: Reserves an extension point for future providers.

## Screenshots

Use the TUI for desktop operations. The web console is designed for quick checks and approvals on a phone. Wider browsers keep the same centred, 440-pixel column.

### Web Console

<img src="docs/assets/web-overview.png" alt="Demo mesh health, inventory and alerts" width="260"> <img src="docs/assets/web-topology.png" alt="Topology with a directional grant from laptop to CRM" width="260">

See [mobile navigation and tutorials](docs/getting-started.md#mobile-navigation).

### Terminal UI

![NDX Dash Terminal UI Overview with Hints](docs/assets/tui-overview.png)

## Key Capabilities

NDX Dash focuses on two primary operator capabilities:

- Explainable authorization (`:why`) and topology graph: Uses `ndx-ip/overlay/admission` directly in Go to show `Allowed`, `Denied`, `Revoked`, `Stale`, and `Unknown / Out of Scope` states.
- Unified C3 approval inbox: Shows pending Hermes and NDX Sentinel approval requests in the Web console and TUI, and records single-use intent-bound decisions without automatic dispatch.

## Security Boundaries

NDX Dash enforces strict default boundaries:

- Read-only default: Observer mode never mixes with high-assurance `ndx-ip` admin publication credentials.
- Dedicated observer socket: `providers/ndxip` reads `ndx-netd` through a read-only observer socket and never inherits `/broker/v1/call`.
- No private state files: Offline inspection reads public `bundle-*.ndx` and `pin.json` files and rejects private `state.json`.
- Local Web bind default: The Web backend binds to `127.0.0.1:8787` or a private Unix socket with strict `Host`, CSRF, CSP, and session rules.
- Server-side enforcement: NDX Sentinel enforces all license and C3 rules on the server, independent of any client changes.

## Project Documentation

Read these guides and repository documents to understand NDX Dash, its architecture, and its delivery workflow:

- [Getting Started](docs/getting-started.md): Build `ndx-dash`, run Demo Mode, use Hints Mode, and preview onboarding tracks.
- [C3 Approval Inbox](docs/c3-approval-inbox.md): Review pending Hermes Class 3 requests with single-use intent-bound decisions.
- [Architecture](docs/architecture.md): Four-layer NDX model, shared Go core, capability providers, and security boundaries.
- [FAQ](docs/faq.md): Three-question answers on modes, quorum, `RelayGrant`, C1/C2/C3, `:why`, `sn.secret.ref`, and `sentinel-dash` retirement.
- [GitHub Wiki](https://github.com/ndx-au/ndx-dash/wiki): Operator wiki home, architecture guide, and FAQ.
- [PRD.md](PRD.md): Authoritative product brief, architectural pillars, and `sentinel-dash` retirement criteria.
- [ROADMAP.md](ROADMAP.md): Phased delivery plan from `M0` (`P00`) through `M5` (`P08`).
- [AGENTS.md](AGENTS.md): Delivery workflow, verification gates, commit signing, and CI runner rules.
- [.progress/README.md](.progress/README.md): Append-only session history specification.

## Attribution

The bundled `dotProgress` specification and optional agent integration come from upstream revision `64c6d08`. Its MIT license covers those materials: [.progress/README.md](.progress/README.md) · [Upstream](https://github.com/ndx-au/dotProgress) · [.progress/LICENSE](.progress/LICENSE).
