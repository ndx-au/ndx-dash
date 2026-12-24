<!-- ndx-ste-mode: description -->
# C3 Approval Inbox

The Human Class 3 (C3) Approval Inbox lets operators review pending high-impact actions in the Web console and TUI.

It connects to an authenticated Hermes out-of-band review provider (`providers/hermes`).

## Review Metadata

Every pending C3 request shows explicit review fields before an operator decides:

- **Requester**: The agent or caller that proposed the action.
- **Target**: The destination service or Companion host.
- **Operation**: The specific state change that requires human review.
- **Sanitized arguments**: Opaque references such as `sn.secret.ref:demo-crm` instead of raw secret values.
- **Kit and allowed origin**: The **NDX Sentinel** kit identifier and its allowlisted origin.
- **Intent digest**: The cryptographic digest bound to the exact proposed operation.
- **Source provenance**: The profile, instance, and generation that produced the request.
- **Expiration**: The timestamp and remaining review window.

## Single-Use Intent-Bound Decisions

Operators can approve or deny each pending request one time.

Every decision binds to the request intent digest under the `NDX-SENTINEL-CONTROL-V2\x00` domain separator.

The review provider rejects duplicate or replayed decisions for the same request.

## Security Boundaries

The C3 Approval Inbox enforces four strict boundaries:

- **Zero automatic dispatch**: Recording an approval does not start execution. The operator sees an explicit notice that execution has not started.
- **Zero direct SQLite reads**: NDX Dash never opens Hermes or **NDX Sentinel** SQLite databases. It reads only the authenticated review API.
- **Opaque credential references**: NDX Dash displays `sn.secret.ref` handles and never reveals secret values.
- **Cross-source isolation**: Demo Mode and live review targets stay isolated. Demo decisions never contact a real review provider.
