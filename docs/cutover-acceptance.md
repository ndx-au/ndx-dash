<!-- ndx-ste-mode: procedure -->

# Operator Cutover Acceptance Checklist (P13 -> P08)

Use this checklist to verify `P13` replacement acceptance before `P08` removes legacy `sentinel-dash` (`cmd/sentinel-dash`, `internal/dashboard`, `dashboard/`) from `ndx-au/sentinel`.
`P08` was re-gated behind `P13` after real wire-contract verification against `ndx-ip@842faee` and `sentinel@7dfb59f`.
Complete all five gates in order and record operator sign-off before authorizing `P08`.

## Gate 1: Migrate Profiles and Ed25519 Keypairs

1. Export legacy `sentinel-dash` profiles, keypairs, and certificate pins to a private `0600` JSON file (never point `ndx-dash migrate` at a SQLite `.db` or `.sqlite` file).
2. Run dry-run migration and verify all profiles/fingerprints appear with zero raw private keys or bearer tokens:

```bash
ndx-dash migrate --from-sentinel-dash /path/to/sentinel-dash-export.json --to /path/to/ndx-dash/profiles --dry-run --json
```

3. Run live migration and verify `0700` directory and `0600` file permissions:

```bash
ndx-dash migrate --from-sentinel-dash /path/to/sentinel-dash-export.json --to /path/to/ndx-dash/profiles --json
```

## Gate 2: Real Producer Wire Parity & Live Compatibility Matrix (`P13`)

Verify wire-exact compatibility against real `ndx-ip@842faee` and `sentinel@7dfb59f` binaries (`snlitedev`, `sndev`, `ndx-ipd`, `ndx-relay`):

```bash
NDX_LIVE_BIN_DIR=/path/to/disposable-bins CGO_ENABLED=0 go test -v -count=1 ./internal/qualify/... ./internal/contracts/...
```

Confirm every subtest passes:

1. **`live-snlitedev-full-yinyang`**:
   - Real `control.Client` (`/v2/identity`, dotted `/v2/capabilities`, `/v2/health/ready`, `/v2/diagnostics`, `/v2/executions?blobs=0`).
   - Real `catalog.Client` (`/hl/kt`, `/fl`).
   - Real `operator.Client` P23 multi-file C3 proposal review over `.sentinel/operator.sock` (known-bad 403 wrong passphrase, positive approve, and verified `Approval != Dispatch` with target files absent on disk).
   - Real closed-loop Design X Pulse (`pulse.Publisher` -> isolated `pulse.Receiver` -> `pulse.Store` -> `opsbase.Correlate` -> `opsbase.NominationStore.Flag` -> `opsbase.PublishToGitRepo` -> `pulse.PollInbox`) with unconsented kits excluded and `UsageKnown=false` never fabricated.
2. **`live-sndev-server-http`**:
   - Real Sentinel Server Edition over loopback HTTP with auth enforced (`debug_mode: false`), verifying `control.Client` (`/v2/identity`, dotted `/v2/capabilities`, `/v2/health/ready`, `/v2/diagnostics`, `/v2/executions?blobs=0`), `catalog.Client` (`/hl/kt`, `/fl`), and known-bad wrong-bearer rejection.
3. **`live-ndxip-dir-and-relay`**:
   - Real `ndx-ipd` (`ProbeDirectory` 200 authorized + 403 unauthorized control, `MetricsClient` `/v3/metrics` scrape).
   - Real `ndx-relay` (`RelayClient` `/diagnostics` 200 authorized + 403 `ErrRelayUnauthorized` control, `MetricsClient` `/metrics` scrape).
4. **Retired surfaces absent (`TestRetiredSurfacesAbsent`)**:
   - Confirm zero retired authoring/editor/RAG/Docker/CMS routes, zero jQuery, zero runtime Node.js, and zero external CDN requests.

## Gate 3: Responsive Web, TUI PTY, Quad-OS Builds & Public Boundaries

1. **Public-repo boundary & zero-SQLite guard**:

```bash
CGO_ENABLED=0 go test -v -count=1 -run TestP13PublicBoundaryAndZeroSQLite ./internal/qualify/...
CGO_ENABLED=0 go test -v -count=1 ./internal/boundaries/...
```

   Confirm `boundaries.Check` passes across the repository and `go.mod` contains zero SQLite dependencies and zero private engine imports.

2. **Quad-OS static `CGO_ENABLED=0` builds**:

```bash
for pair in linux/amd64 darwin/arm64 openbsd/amd64 freebsd/amd64; do
  GOOS=${pair%/*} GOARCH=${pair#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/ndx-dash
done
```

3. **Desktop + Mobile Playwright & TUI PTY verification**:
   - Verify Desktop (`1280–1920px`) left rail + contextual inspector and Mobile (`320–440px`) bottom bar + restored detail navigation across all four pillars (`Mesh`, `Fleet`, `Ops-Base`, `Reviews`) with zero console/page errors and zero external requests.
   - Verify Bubble Tea TUI PTY interaction across tabs `1`–`4`, `:` commands, and `H` Hints Mode with zero listening TCP sockets.

## Gate 4: Modified-Client Server-Side Commercial Enforcement Negative Test

Run the negative commercial enforcement tests:

```bash
CGO_ENABLED=0 go test -v -count=1 -run 'TestP13ModifiedClientCommercialEnforcementNegative|TestForkedClientServerSideEnforcement' ./internal/qualify/...
```

Confirm all four invariants hold:

1. `ndx-dash` provider packages (`control`, `catalog`, `mesh`, `operator`, `web`) contain zero client-side `LICENSE.REQUIRED` or `LICENSE.EXPIRED` enforcement gates.
2. A modified/forked client that strips every UI/client check and sends raw Ed25519-signed requests (including forged override headers) still fails closed server-side with `402` (`LICENSE.REQUIRED`) when unlicensed and `403` (`LICENSE.EXPIRED`) when expired.
3. `control.Client` and `catalog.Client` surface `402`/`403` rejections cleanly as typed `*control.APIError` without bypassing or fabricating empty healthy responses.
4. Validly licensed, properly signed requests succeed.

## Gate 5: Operator Sign-Off & Staged `P08` Retirement in `ndx-au/sentinel`

1. Operate `ndx-dash` side by side with legacy `sentinel-dash` against target **NDX Sentinel** environments across Mesh, Fleet, Ops-Base, and P23 Reviews without fallback to `sentinel-dash`.
2. In `ndx-au/sentinel`, confirm `internal/dashstore` and `sentinel mcp --sign` remain completely independent of `cmd/sentinel-dash`, `internal/dashboard`, and `dashboard/`.
3. Record explicit operator sign-off before authorizing the destructive `P08` removal PR in `ndx-au/sentinel`:

| Field | Value |
| --- | --- |
| Operator | `<name>` |
| Date (UTC) | `<YYYY-MM-DD>` |
| `ndx-dash` tested revision | `<commit-sha>` |
| `ndx-ip` / `sentinel` verified refs | `842faee` / `7dfb59f` |
| Environments & profiles tested | `<profile-ids>` |
| Decision for `P08` retirement | `APPROVED` or `HOLD` |
