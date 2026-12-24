<!-- ndx-ste-mode: description -->
# NDX Dash Architecture

NDX Dash is the human supervision layer of the NDX stack.

## Four-Layer NDX Model

The NDX stack separates networking, automation, agent proposals, and human control into four layers:

1. **`ndx-ip`**: Connects your infrastructure through a sovereign overlay mesh and admission control.
2. **NDX Sentinel**: Executes your server automation, policy checks, and managed workflows.
3. **Hermes**: Lets agents propose and start work under explicit review contracts.
4. **`ndx-dash`**: Lets humans understand, supervise, and authorize that work.

## Single Static Pure-Go Binary

NDX Dash compiles with `CGO_ENABLED=0` into one static Go binary.

The binary serves three surfaces from one shared Go core:

- **Terminal UI**: A Bubble Tea interface (`ndx-dash tui`) that opens zero listening TCP sockets.
- **Command line**: Scriptable commands for status, peers, events, authorization explanation, and offline inspection.
- **Web console**: An embedded Go `net/http` backend with Server-Sent Events (SSE).

## Shared Core Packages

All three surfaces call the same internal Go packages:

- **`model.Provenance` and `Observation[T]`**: Attach source identity, freshness timestamps, and trust state to every observed value.
- **`capabilities`**: Advertise what each connected provider supports so the UI renders only valid actions.
- **`profiles`**: Manage named operator workspaces and connection targets.
- **`events`**: Stream normalized operational events across CLI, TUI, and Web SSE clients.
- **`hints`**: Deliver contextual help in the three-question format (What, Why, What can I do).
- **`preferences`**: Store local operator display choices such as Hints Mode and layout density.
- **`onboarding`**: Guide operators through `ndx-ip`, **NDX Sentinel**, and Yin-Yang Fleet setup tracks.

## Capability-Driven Providers

Providers implement small capability interfaces instead of one monolithic client:

- **`providers/ndxip`**: Reads `ndx-ip` directory streams, dedicated read-only observer sockets, and offline public `bundle-*.ndx` files with `pin.json`.
- **`providers/sentinel`**: Connects to **NDX Sentinel** over signed Server HTTP, local Companion sockets, or `ndx-ip` Mesh.
- **`providers/hermes`**: Connects to an authenticated out-of-band review contract for human Class 3 (C3) approvals.
- **`providers/demo`**: Runs a strictly isolated in-memory provider with zero network sockets, zero external calls, and zero host probes.
- **`providers/phc`**: Reserves an extension point for future providers.

## Security Boundaries

NDX Dash enforces strict security boundaries by default:

- **Server-side enforcement**: **NDX Sentinel** enforces all license and C3 approval rules on the server, independent of any client changes.
- **Zero Node.js and zero external CDN**: The Web console serves only embedded assets from Go and makes zero third-party CDN requests.
- **No private `state.json`**: Offline inspection reads only public `bundle-*.ndx` and `pin.json` files and rejects private `state.json` files.
- **No auto-dispatch on C3 approval**: Approving a C3 request records a single-use intent-bound decision and never auto-dispatches execution.
- **Read-only observer isolation**: `providers/ndxip` uses a dedicated read-only observer socket and never mixes with high-assurance admin credentials.
