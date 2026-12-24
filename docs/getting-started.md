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

1. Start NDX Dash in Demo Mode:

```bash
./ndx-dash --demo
```

2. Explore the simulated mesh, **NDX Sentinel** nodes, and pending C3 approvals safely.

<!-- ndx-ste-mode: description -->
## Hints Mode

Hints Mode helps new operators learn NDX concepts inside the console.

Every hint uses the same three-question structure:

- **What is this?**: A short explanation of the concept, state, or control.
- **Why does it matter?**: The operational or security effect on your infrastructure.
- **What can I do?**: The safe next action you can take in the console.

You can enable or disable Hints Mode in your operator preferences at any time.

## Guided Onboarding Tracks

NDX Dash includes three guided onboarding tracks for common operator workflows:

- **`ndx-ip` Sovereign Mesh**: Connect to a read-only `ndx-ip` observer socket or inspect an offline `bundle-*.ndx` with `pin.json`.
- **NDX Sentinel Server Management**: Connect to **NDX Sentinel** over Server HTTP (Ed25519 signed), local Companion sockets, or `ndx-ip` Mesh.
- **Yin-Yang Fleet**: Combine `ndx-ip` mesh visibility, **NDX Sentinel** automation status, and Hermes C3 approvals in one workspace.
