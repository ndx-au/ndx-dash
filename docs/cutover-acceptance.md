<!-- ndx-ste-mode: procedure -->

# Operator Cutover Acceptance Checklist

Use this checklist before `P08` removes legacy `sentinel-dash` from `ndx-au/sentinel`.
Complete all five gates in order.
Record pass or fail evidence for each gate before you approve retirement.

## Gate 1: Migrate Profiles and Ed25519 Keypairs

1. Export legacy `sentinel-dash` profiles, keypairs, and certificate pins to a private JSON file with `0600` permissions.
2. Do not point `ndx-dash migrate` at a SQLite `.db` or `.sqlite` file.
3. Run the dry-run migration command first:

```bash
ndx-dash migrate --from-sentinel-dash /path/to/sentinel-dash-export.json --to /path/to/ndx-dash/profiles --dry-run --json
```

4. Make sure the dry-run output lists every expected profile and key fingerprint.
5. Make sure the output contains no raw private keys or bearer tokens.
6. Run the migration command without `--dry-run`:

```bash
ndx-dash migrate --from-sentinel-dash /path/to/sentinel-dash-export.json --to /path/to/ndx-dash/profiles --json
```

7. Make sure the destination directory has `0700` permissions and every profile file has `0600` permissions.
8. Make sure a corrupt or mismatched export fails atomically and leaves existing profile files unchanged.

## Gate 2: Run Browser and API Parity Qualification

1. Run the automated parity test suite:

```bash
CGO_ENABLED=0 go test -count=1 -v ./internal/qualify/...
```

2. Make sure each supported NDX Sentinel profile connects with isolated credentials.
3. Make sure the NDX Sentinel server accepts Ed25519 signed requests from migrated keys.
4. Make sure the Web UI shows kits, flows, triggers, stores, executions, and live logs.
5. Make sure the license view shows sanitized read-only status with no secrets.
6. Make sure the Web UI contains no code editor, API Library, RAG manager, Docker manager, or CMS authoring surface.
7. Make sure the Web UI loads no jQuery, npm runtime, or external CDN asset.

## Gate 3: Run Forked-Client License Enforcement Negative Test

1. Run the forked-client negative qualification test:

```bash
CGO_ENABLED=0 go test -count=1 -v -run TestForkedClientServerSideEnforcement ./internal/qualify/...
```

2. Make sure `ndx-dash` contains no client-side license enforcement gate.
3. Make sure a forked client with all UI license displays removed receives `402` (`LICENSE.REQUIRED`) on unlicensed operations.
4. Make sure a forked client receives `403` (`LICENSE.EXPIRED`) on expired operations.
5. Make sure forged client override headers do not bypass server-side license enforcement.
6. Make sure validly licensed and Ed25519 signed requests succeed.

## Gate 4: Record Side-by-Side Operator Acceptance

1. Operate `ndx-dash` side by side with legacy `sentinel-dash` against every target NDX Sentinel environment.
2. Inspect topology, NDX Sentinel executions, live logs, and Hermes C3 approvals in `ndx-dash`.
3. Make sure every required operator workflow completes in `ndx-dash` without fallback to `sentinel-dash`.
4. Record the operator sign-off table below in the release issue:

| Field | Value |
| --- | --- |
| Operator | `<name>` |
| Date (UTC) | `<YYYY-MM-DD>` |
| Tested revision | `<commit-sha>` |
| Profiles tested | `<profile-ids>` |
| Decision | `APPROVED` or `HOLD` |

## Gate 5: Keep `sentinel mcp --sign` Independent Before `P08`

1. In `ndx-au/sentinel`, run unit and integration tests for `internal/dashstore` and `sentinel mcp --sign`.
2. Make sure `sentinel mcp --sign` signs requests with a valid key and rejects an invalid key.
3. Make sure `internal/dashstore` has no dependency on `cmd/sentinel-dash`, `internal/dashboard`, or `dashboard/`.
4. Proceed to `P08` retirement only after Gates 1 through 5 pass.
