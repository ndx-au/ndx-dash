<!-- ndx-ste-mode: description -->
# Getting Started with NDX Dash

NDX Dash (`ndx-dash`) is a single static pure-Go binary (`CGO_ENABLED=0`) for Linux, macOS (`arm64`), OpenBSD 8.0, and FreeBSD.

It provides one Four-Pillar operator console (`Mesh`, `Fleet`, `Ops-Base`, `Reviews`) across Desktop Web, Mobile Web, Bubble Tea TUI, and scriptable CLI.

<!-- ndx-ste-mode: procedure -->
## Build NDX Dash

1. Install Go 1.24 or newer on your host.
2. Clone the repository and open the project directory.
3. Build a static binary without CGO:

```bash
CGO_ENABLED=0 go build -o ndx-dash ./cmd/ndx-dash
```

4. Verify the binary runs:

```bash
./ndx-dash version
```

## Run Demo Mode

Demo Mode runs completely offline with zero network calls, zero Unix sockets, and zero local host probes, decoding producer-grounded fixtures through the production wire decoders.

1. Start the Multi-Source Terminal UI in Demo Mode:

```bash
./ndx-dash tui --demo
```

2. Or start the responsive Web console in Demo Mode:

```bash
./ndx-dash web --demo
```

3. Open `http://127.0.0.1:8787` in your browser to explore `Mesh`, `Fleet`, `Ops-Base`, and `Reviews`.

<!-- ndx-ste-mode: description -->
## Desktop & Mobile Web Console

The embedded Web console adapts cleanly to both desktop monitors and phones with zero runtime Node.js and zero external CDN assets:

- **Desktop (`1280–1920px`)**: Left navigation rail for the four pillars (`Mesh`, `Fleet`, `Ops-Base`, `Reviews`), dense sortable tables, and a persistent contextual right-hand inspector drawer.
- **Mobile (`320–440px`)**: Compact bottom navigation bar across the four pillars with dedicated detail views that preserve your selected row and scroll position when returning.
- **Mesh**: Snapshot freshness, trust/quorum vs. reachability, `PQ_STRICT` posture, directory & relay diagnostics, topology graph, `:why` admission verdicts, and offline bundle inspector.
- **Fleet**: Multi-instance **NDX Sentinel** servers and local Companions, dotted capabilities, kit/flow catalogs, paginated executions, and redacted logs.
- **Ops-Base**: Stage 1 (Companion pulses), Stage 2 (Git Ops-Base), and Stage 3 (deployed Servers) with independent Demand/Readiness/Risk axes, read-only graduation preflight, and **Flag for Server Migration**.
- **Reviews**: Pending C3 proposals (multi-file diffs, declared effects, `unknown_outcome` recovery, `>=100` truncation alerts) with single-use approve/deny (`Approval != Dispatch`).

## Multi-Source Terminal UI (`ndx-dash tui`)

The Bubble Tea TUI opens zero listening TCP sockets and supports combining Mesh, Fleet, Ops-Base, and Reviews in one session:

- **Pillar tabs**: Press `1` (`Mesh`), `2` (`Fleet`), `3` (`Ops-Base`), `4` (`Reviews`), or `Tab` to switch pillars.
- **Sub-views**: Use `[` / `]` or Left / Right arrows to move between sub-views (for example Mesh `Overview`, `Directories`, `Relays`, `DNS`, or Fleet `Servers`, `Kits`, `Runs`).
- **Filter & Inspect**: Press `/` to filter rows, `Up` / `Down` to navigate, `Enter` to open the detail inspector, and `Esc` to close.
- **Command bar (`:`)**: Press `:` (or `w` for `:why`) and run quick navigation commands:
  - `:mesh` / `:network` / `:peers`, `:directories`, `:relays`, `:dns`
  - `:servers` / `:fleet`, `:kits`, `:runs` / `:executions`
  - `:opsbase` / `:candidates`, `:reviews` / `:approvals`, `:why`
- **Learning controls**: Press `H` to toggle Hints Mode and `?` to open the contextual glossary.

<!-- ndx-ste-mode: procedure -->
## Connect `--operator-socket`, Ops-Base, and Pulse

Connect the Web console directly to a local **NDX Sentinel** Companion P23 operator socket, a Corporate Ops-Base Git checkout, and a Pulse Receiver data directory:

```bash
./ndx-dash web \
  --operator-socket /path/to/sre/.sentinel/operator.sock \
  --opsbase-repo /path/to/corporate-ops-base \
  --pulse-data-dir /path/to/pulse-data \
  --nominations-dir /path/to/private-nominations
```

- `--operator-socket` connects exclusively to the local Companion private Unix socket (`0700`/`0600`) for native P23 C3 reviews. Passphrases are never cached or stored.
- `--opsbase-repo` statically scans your local Git Ops-Base repository (Stage 2 Shared kits and `.ops-base/nominations/MC-*.json`).
- `--pulse-data-dir` reads active Stage 1 observations from the Pulse Receiver's atomic JSON store (zero SQLite).
- `--nominations-dir` stores private `0600` local migration nomination drafts before explicit Git publication.

## Use Design X Pulse CLI (`ndx-dash pulse`)

`ndx-dash pulse` lets personal Companion workstations publish opted-in kit metadata outbound without opening any inbound ports on `snlite`:

1. Preview what would be published without sending network traffic or advancing sequence counters:

```bash
./ndx-dash pulse publish --profile /path/to/publisher.json --dry-run
```

2. Publish opted-in observations to your team's Pulse Receiver:

```bash
./ndx-dash pulse publish --profile /path/to/publisher.json
```

3. Poll outbound migration nominations addressed to your workstation in the Corporate Ops-Base Git repository:

```bash
./ndx-dash pulse inbox --repo /path/to/corporate-ops-base --publisher workstation-alice
```

4. Run the isolated Pulse Receiver listener (loopback for local testing, or with `--tls-cert` and `--tls-key` for non-loopback addresses):

```bash
./ndx-dash pulse serve \
  --pulse-listen 127.0.0.1:8443 \
  --data-dir /path/to/pulse-data
```

<!-- ndx-ste-mode: description -->
## Hints Mode and Guided Onboarding

Hints Mode is enabled on first launch and uses a consistent three-question structure (*What is this? / Why does it matter? / What can I do?*). Toggle it at any time in the Web top bar or with `H` in the TUI.

Three offline guided onboarding tracks walk through real console workflows without touching live infrastructure:

- **Track 1 · `ndx-ip` Sovereign Mesh**: Inspect `PQ_STRICT` posture, trace a directional grant, check `:why`, and observe expiry/revocation.
- **Track 2 · NDX Sentinel Fleet**: Inspect dotted `/v2/capabilities`, kits/flows, durable executions, redacted logs, and sanitized license status.
- **Track 3 · Yin-Yang Ops-Base & P23 Reviews**: Correlate Companion pulses with Ops-Base kits, run read-only graduation preflight, and review a multi-file C3 proposal without dispatching execution.
