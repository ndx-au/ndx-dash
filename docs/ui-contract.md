# Responsive 4-Pillar Operator Console Contract

NDX Dash serves a single embedded, zero-CDN web operator console that adapts cleanly across both mobile phones (`320–440 CSS px`) and desktop workstations (`1280–1920 CSS px`).

## Navigation Architecture (4 Pillars)

Primary navigation (`<nav aria-label="Main">`) contains exactly four pillars:

1. **Mesh** (`#mesh`; aliases `#overview`, `#topology`, `#dns`, `#inspect`, `#learn`)
   - **Overview**: Snapshot freshness, trust/quorum, and directory contact reported independently with text labels and SVG rings; KPI links to Peers, Services, Grants, and Reviews; Data source provenance; Raft consensus history.
   - **Topology**: Peers grouped by site, visual directional grants, Services, and inventory tables with inline **Why** (`:why`) admission explanation.
   - **Infrastructure**: Per-directory `/v3/diagnostics` table separating TLS reachability (`Contact`) from credential authorization (`Access` HTTP `200` vs `403`) and noting explicitly that per-directory leader reports do not prove verified quorum; `ndx-relay` diagnostics table (`Serving` vs `Draining`, sessions, connections, trust revision, last reload); bounded `ndx-netd` node metrics.
   - **Trust**: Root-signed manifest security profile (`PQ_STRICT` / `STANDARD`) separated from unobserved peer runtime PQ readiness (`Not reported by node`), authority checkpoint continuity (`checkpoint_id`, `view_sequence`, generation), scoped DNS discovery, trust/expiry countdowns, and the public-only **Bundle Inspector** (`bundle-*.ndx` + `pin.json`, rejecting `state.json` and private keys).
2. **Fleet** (`#fleet`; alias `#sentinel`)
   - Edition filters (`All`, `Servers`, `Companions`) over a multi-instance Sentinel inventory table (`Sentinel Server Edition` and `Sentinel Companion Edition`, transport, coverage label, freshness, kit/run counts, optional license).
   - Selecting an instance opens **Summary** (grouped dotted capabilities, health/ready/durable ledger, optional non-blocking license), **Kits & Flows** (all kits including `load_error` rows and all exported flows), and **Executions** (paginated `blobs=0` ledger + bounded JSON log snapshot viewer).
   - Preserves read-only guided Sentinel supervision (`Tutorial 2`) and enforces local-only Companion access (`403` for non-loopback callers).
3. **Ops-Base** (`#opsbase`)
   - Yin-Yang Kit Lifecycle view with `All`, `Personal`, `Shared`, `Deployed`, and `Flagged` filters, kit inspector showing Demand, Readiness, and Risk alongside revision test status, and a **Flag for Server Migration** hook that records a draft-only candidate without mutating any server.
4. **Reviews** (`#reviews`; alias `#approvals`)
   - `Pending`, `Recovery`, and `History` sub-tabs.
   - Explains Consequence Class 3 (C3) at the point of decision and states explicitly that **Approval does not start execution**.
   - Badge count reads (`?count=1`) never count as review credit or authorize a decision. Preserves target generation validation (`409`), consent/denial, and replay checks.

## Top Bar Chrome & Orientation

- Displays brand, workspace/cluster selector, global mode badge (`DEMO`, `LIVE`, `OFFLINE`, or `No target`), explicit **Exit demo** control beside the badge (outside strict `--demo`), compact cross-pillar **Needs attention** popover linking directly to affected items, **Hints [ON/OFF]** toggle, **Tutorials** dialog trigger, and **Welcome** link.
- Opens `#welcome` on first launch when no target is configured; opens `#mesh` when a target is configured.

## Responsive Layout Rules

- **Mobile (`320–440 CSS px`)**:
  - Single centered column up to `440px`, zero horizontal overflow (`scrollWidth <= innerWidth`), fixed 4-item bottom navigation bar (`Mesh`, `Fleet`, `Ops-Base`, `Reviews`) that wraps cleanly to 2×2 at 200% text size.
  - All interactive controls maintain `>= 44×44 CSS px` touch targets and visible focus rings.
  - Contextual details (`:why`, peer details, Ops-Base kit inspector) open in a modal `<dialog id="drawer">` that restores scroll position and focused trigger on `Escape` or `Close`.
- **Desktop (`>= 1024 CSS px`, verified at `1280`, `1440`, `1920px`)**:
  - Full-width 3-zone dark operator workspace (`body.offsetWidth > 900`, no `440px` cap): persistent `220px` left navigation rail, fluid center canvas with true horizontal data tables, and contextual `380–410px` right inspector panel (`#inspector`).
  - Opening or closing `:why` or a kit inspector in the right panel preserves `window.scrollY`, highlights the selected row, restores focus on `Escape`/`Close`, and never splits short headings or button labels mid-word.

## Security & Runtime Assets

- Strict `Host` verification, CSRF token + `Origin` + `Sec-Fetch-Site` enforcement on mutations, `SameSite=Strict` `HttpOnly` session cookie, `Content-Security-Policy: default-src 'self'`, `X-Generation` conflict checks (`409`), loopback/Unix defaults, and local-only Companion guard (`403`).
- Zero external CDN requests, zero runtime Node.js; all HTML, CSS, and JS are embedded in the Go binary via `embed.FS`.

## Browser Regression Checks

Build the binary and run both Playwright verification suites (using Chromium and temporary `playwright-core` outside the repository):

```bash
go build -o "$TMPDIR/ndx-dash" ./cmd/ndx-dash
CHROME=/path/to/chrome NODE_PATH="$TMPDIR/pw/node_modules" node tests/mobile-web.cjs "$TMPDIR/ndx-dash"
CHROME=/path/to/chrome NODE_PATH="$TMPDIR/pw/node_modules" node tests/desktop-web.cjs "$TMPDIR/ndx-dash"
```
