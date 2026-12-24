<!-- ndx-ste-mode: description -->
# Frequently Asked Questions

Each answer follows the NDX Dash three-question format: What is it, Why does it matter, and What can I do.

## Mode 0, Mode 1, and Mode 2

- **What is it?**: Mode 0 is offline inspection. Mode 1 is read-only live observation. Mode 2 adds authenticated C3 approval actions.
- **Why does it matter?**: Separating modes keeps routine monitoring read-only and prevents accidental state changes.
- **What can I do?**: Stay in Mode 0 or Mode 1 for daily monitoring, and switch to Mode 2 only when you review C3 requests.

## Directory Reachability vs Verified Raft Quorum

- **What is it?**: Directory reachability shows that a node answers HTTP requests. Verified Raft quorum proves that the consensus cluster agrees on authoritative state.
- **Why does it matter?**: A reachable directory node can serve stale data if it loses Raft quorum.
- **What can I do?**: Inspect the `Observation[T]` provenance badge in NDX Dash to make sure state comes from a healthy quorum.

## RelayGrant Lifetime

- **What is it?**: A `RelayGrant` is a short-lived authorization token for relayed mesh traffic with a maximum lifetime of 60 seconds.
- **Why does it matter?**: Short lifetimes limit exposure if a relay path changes or an operator revokes a peer.
- **What can I do?**: Allow `ndx-ip` to renew grants automatically, or revoke the peer to end access within 60 seconds.

## C1, C2, and C3 Consequence Classes

- **What is it?**: C1 covers read-only or reversible low-impact actions. C2 covers bounded operational changes. C3 covers high-impact actions that require explicit human approval.
- **Why does it matter?**: Consequence classes stop autonomous agents from running high-risk changes without human review.
- **What can I do?**: Review pending C3 requests in the approval inbox and record an explicit approve or deny decision.

## Explainable Authorization (`:why`)

- **What is it?**: The `:why` command evaluates `ndx-ip/overlay/admission` in Go and returns `Allowed`, `Denied`, `Revoked`, `Stale`, or `Unknown / Out of Scope`.
- **Why does it matter?**: Operators see the exact admission rule and provenance behind every access decision.
- **What can I do?**: Run `:why` in the TUI or CLI whenever a peer cannot reach a service.

## Secret References (`sn.secret.ref`)

- **What is it?**: `sn.secret.ref` is a symbolic reference that points **NDX Sentinel** to a secret stored in an authorized secret backend.
- **Why does it matter?**: Secret references keep raw credentials out of console views, logs, and Git repositories.
- **What can I do?**: Reference secrets by `sn.secret.ref` name in **NDX Sentinel** workflows and never paste raw secret values into configuration files.

## Demo Mode Isolation

- **What is it?**: Demo Mode (`ndx-dash --demo`) uses `providers/demo`, an in-memory provider with zero network sockets and zero host probes.
- **Why does it matter?**: You can test workflows, Hints Mode, and C3 approvals without touching live infrastructure.
- **What can I do?**: Run `ndx-dash --demo` to train new operators or preview console features offline.

## Retirement of Legacy `sentinel-dash`

- **What is it?**: NDX retires legacy `sentinel-dash` as NDX Dash reaches full parity across `ndx-ip`, **NDX Sentinel**, and Hermes workflows.
- **Why does it matter?**: One static Go console replaces fragmented dashboards, removes runtime Node.js dependencies, and enforces unified security boundaries.
- **What can I do?**: Adopt `ndx-dash` for new deployments and track retirement milestones in [PRD.md](../PRD.md) and [ROADMAP.md](../ROADMAP.md).
