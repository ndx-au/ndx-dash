<!-- ndx-ste-mode: description -->
# Getting Started with NDX Dash

NDX Dash (`ndx-dash`) is a single static Go binary for Linux, macOS (`arm64`), OpenBSD 8.0, and FreeBSD.

It gives human operators one console for `ndx-ip`, **NDX Sentinel**, and Hermes human approvals.

<!-- ndx-ste-mode: procedure -->
## Build NDX Dash

1. Install Go 1.24 or newer on your host.
2. Clone the repository and open the project directory.
3. Build a static binary without CGO:

```bash
CGO_ENABLED=0 go build -o ndx-dash ./cmd/ndx-dash
```

4. Print the build version to make sure the binary runs:

```bash
./ndx-dash version
```

## Run Demo Mode

Demo Mode runs offline with zero network calls and zero local host probes.

1. Start the Terminal UI in Demo Mode:

```bash
./ndx-dash tui --demo
```

2. Or start the local Web console in Demo Mode:

```bash
./ndx-dash web --demo
```

3. Open `http://127.0.0.1:8787` in your browser to explore the mesh, **NDX Sentinel**, and C3 approvals.

<!-- ndx-ste-mode: description -->
## Mobile navigation

Use the web console on the go and the TUI for desktop work. The web layout stays centred on wider screens. The default loopback address is local to the host running Dash.

- **Overview** shows snapshot freshness, trust and directory contact separately. Open Mesh health details for evidence. Tap a metric to jump to its records. The approvals tile shows pending requests, “Off” for an unconfigured feed and a dash if the count is unavailable.
- **Topology** groups peers by site. Select a grant or choose Why to inspect the access decision. Close the detail view to return to the selected record.
- **Approvals** opens the human review workflow. Reading the count does not mark a request as reviewed.
- **More** opens DNS & Expiry, Sentinel, Bundle Inspector, Welcome, tutorials and hints.

Choose **Demo controls** to simulate a change. Use **Exit demo** to return to a configured target. A process started with `--demo` stays isolated until restarted without that flag.

## Hints Mode

Hints Mode helps new operators learn NDX concepts inside the console.

Every hint uses the same three-question structure:

- **What is this?**: A short explanation of the concept, state, or control.
- **Why does it matter?**: The operational or security effect on your infrastructure.
- **What can I do?**: The safe next action you can take in the console.

You can enable or disable Hints Mode in your operator preferences at any time.

## Guided Onboarding Tracks

NDX Dash includes three offline guided onboarding tracks for common operator workflows:

- **Track 1 · `ndx-ip` Sovereign Mesh**: Trace a directional grant from discovery to revocation, or inspect an offline `bundle-*.ndx` with `pin.json`.
- **Track 2 · NDX Sentinel Server Management**: Follow a durable `Customer Sync` run from kit and allowed origin to live logs and license status.
- **Track 3 · Yin-Yang Fleet**: Inspect `snlite` Companion, check a CRM-ready kit, and simulate a Hermes C3 approval without starting execution.
