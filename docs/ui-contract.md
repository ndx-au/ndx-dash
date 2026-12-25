# Mobile operator console

Operators use one centred column up to 440 CSS pixels. The Apple Fitness [Summary](https://mobbin.com/screens/2745a5a7-c443-46cf-80bb-a3e7b72ff8f7) inspired the dark cards and bottom bar. The mobile layout takes precedence over larger grids in the Stitch export. The TUI remains the preferred desktop experience.

- Open Overview on a configured target. Offer Welcome on first use without a target. Keep every existing fragment link. Overview, Topology, Approvals and More are always reachable outside modal details.
- Render freshness, trust and directory contact separately with text. Show signature and quorum evidence, source, viewer and snapshot age. Use the demo quorum in the simulator and the signature for offline files. Never count missing records as healthy. Link inventory to the corresponding records. Highlight revoked grants and expiry within a minute.
- Count only pending, unexpired requests from the active review provider. A summary read must never count as a tutorial review or authorise a decision. Keep explicit review, target validation, consent, denial and replay checks.
- More opens DNS & Expiry, Sentinel, Bundle Inspector, Welcome, hints and tutorial progress. Keep edition, instance, authority, per-record scope and read errors visible. Validate both public files before inspection. Preserve all three guided workflows and separate simulated progress from live evidence.
- Keep the source visible, including isolated demo restrictions. Allow exit only outside strict demo. Show feedback after actions. On a source change discard old details and counts.
- Keep touch targets at least 44 CSS pixels, labels legible and focus visible. Support keyboard closure and focus return without losing the selected grant. Test 320 through 1440 pixels, text enlargement, long identifiers, missing providers, stale and recovered data and all tutorial paths. Ship only embedded runtime assets.

## Browser regression check

Build the binary with `go build -o "$TMPDIR/ndx-dash" ./cmd/ndx-dash`. Install `playwright-core@1.66.1` in the temporary directory and point `CHROME` at a Chromium executable. Run `NODE_PATH="$TMPDIR/node_modules" node tests/mobile-web.cjs "$TMPDIR/ndx-dash"`. The test starts a loopback server with private temporary preferences and saves screenshots under the temporary directory. These tools are only used for development.
