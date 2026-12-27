<!-- ndx-ste-mode: description -->
# C3 Approval Inbox & Native P23 Operator Reviews

The **Reviews** pillar lets human operators inspect and decide high-impact Class 3 (C3) authoring and execution proposals in Desktop Web, Mobile Web, and TUI.

In v3, **NDX Sentinel Companion P23 native operator review** over the local private Unix socket (`.sentinel/operator.sock`) is the primary review path (`providers/sentinel/operator`). Legacy Hermes `/v1/approvals` feeds are quarantined behind an explicit opt-in adapter.

## Native P23 Operator Socket Workflow

Sentinel Companion exposes a dedicated local Unix domain socket at `<project>/.sentinel/operator.sock` (`0700`/`0600`) completely separate from client agent tokens on `control.sock`.

1. **List & inspect proposals**: `ndx-dash` fetches `GET /v2/operator/proposals` and `GET /v2/operator/proposals/{id}` over `.sentinel/operator.sock` with `X-Operator-Channel: operator_ui` (or `operator_cli`). Client `Authorization`, `Proxy-Authorization`, and spoofed `X-Approver` headers are strictly stripped and rejected by Companion (`403`).
2. **Review multi-file diffs and declared effects**: Every proposal displays:
   - **Identity & scope**: `proposal_id`, `principal`, `harness`, `operation_id`, `operation`, `kit`, `revision`, and `consequence` (`C3`).
   - **Multi-file diff**: All proposed file changes (`files[]` and `diff_text`).
   - **Declared effects**: Deterministically sorted allowlisted origins (`outbound.origins`) and opaque credential handles (`sn.secret.ref`) — never raw secret values.
   - **Intent digest & expiry**: Cryptographic `intent_digest` bound to the exact proposed operation and its expiration timestamp.
3. **Two-step challenge + passphrase decision**:
   - Step 1 (`POST /v2/operator/proposals/{id}/challenge`): Companion issues a single-use `challenge_id` bound to `(proposal_id, action, intent_digest, expires_unix)`.
   - Step 2 (`POST /v2/operator/proposals/{id}/approve` or `/deny`): The operator enters their Argon2id operator passphrase and optional reason. `ndx-dash` submits `{challenge_id, intent_digest, passphrase, reason}` once, clears the passphrase payload buffer immediately, and **never caches, stores, or logs the passphrase**.
   - Wrong `intent_digest`, wrong passphrase, or replaying a burned `challenge_id` fails closed (`403`). Requesting a challenge on an already-decided proposal fails closed (`409`).

## `Approval != Dispatch`

Recording an operator approval satisfies the human authorization gate only:

- Approved proposals return `status: "approved"` with an empty `execution_id` (`""`).
- Approved files are **not** written to disk and flows are **not** executed by `ndx-dash`.
- The proposing agent or client must separately call `/apply` against Sentinel Companion after approval.
- `providers/sentinel/operator` explicitly fails closed (`ErrUnexpectedDispatch`) if an approval response ever reports unexpected execution dispatch.

## `unknown_outcome` Recovery & `>=100` Truncation Awareness

- **`unknown_outcome` recovery**: If Companion reports `status: "unknown_outcome"` (for example, an interrupted apply), `ndx-dash` highlights the proposal with an explicit recovery banner warning the operator to inspect target state and ledger history before retrying — preventing blind resubmission of side-effecting operations.
- **`>=100` truncation awareness**: Sentinel Companion's list endpoint caps raw array responses at 100 items (`MaxOperatorListWindow = 100`). Whenever a list response hits 100 items without complete pagination (or reports `next_cursor`/`truncated: true`), `ndx-dash` raises an explicit truncation warning so older pending C3 proposals are never silently hidden.

## Quarantined Legacy Hermes Opt-In Adapter

For environments still migrating from an out-of-band Hermes `/v1/approvals` service, `providers/hermes/legacy.go` provides a quarantined `LegacyAdapter`:

- **Disabled by default**: Calling `LegacyAdapter` without `OptIn: true` fails closed with `ErrLegacyDisabled`. It never silently substitutes for Sentinel Companion P23 native review.
- **Explicit authority label**: Legacy items render with `Authority: "Hermes (Legacy Opt-In)"` (`LegacyHermes: true`), clearly distinguished from `Authority: "Sentinel Companion Edition"`.
- **Single-use intent-bound decisions**: Preserves `NDX-SENTINEL-CONTROL-V2\x00` domain-separated digests, replay rejection (`ErrReplay`), and zero auto-dispatch.

## Security Boundaries

- **Zero direct SQLite reads**: NDX Dash never opens Sentinel `control.db` or Hermes SQLite databases.
- **Zero passphrase persistence**: Operator passphrases exist only for the single HTTP-over-Unix request to `.sentinel/operator.sock`.
- **Opaque credential handles**: Only `sn.secret.ref` identifiers are displayed; raw secret values are never rendered or logged.
- **Cross-source isolation**: Demo Mode reviews (`SourceDemo`) never touch a real `.sentinel/operator.sock` or legacy Hermes endpoint.
