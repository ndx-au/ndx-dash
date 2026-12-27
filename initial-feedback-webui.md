# NDX Dash web UI — first impressions

**Fix legibility and orientation first.** By 06:49–07:05, the reviewer explicitly defers the TUI review until the web UI is usable. The immediate concern is being able to read the page, identify the system on screen and understand what an action did. Visual styling can wait.

These notes follow one 08:29 walkthrough at 1920 × 1080. Times refer to the recording. The follow-up checks below are proposed ways to verify improvements.

## Where the walkthrough broke down

### Welcome and demo mode · 00:09–00:34, 01:45–03:08, 04:30–05:00

“What tracks are these?” The welcome page assumes the visitor knows the numbered tracks are tutorials. **Try Demo** gets them into the app quickly, but leaves them wondering what they're looking at.

- Call the tracks guided tutorials and say what each teaches. On entering the demo, introduce the sample mesh and give the visitor one thing to try.
- Several demo buttons appeared to do nothing. Check each action against the underlying state. Show the result where the user clicked, even when the affected data lives on another page.
- Returning to Welcome left the demo controls in place. The reviewer looked for a way out twice before finding **Use real target** around 04:59. Make **Exit demo** visible beside the mode indicator and explain where it leads. Distinguish resetting sample data from leaving the demo.

### Mesh overview · 00:34–01:19

“Snapshot of what?” The reviewer understood **2 peers · 1 service** and **Demo · Synthetic data** immediately. Those labels give a useful model for the rest of the page.

| Current wording | Question the UI should answer |
| --- | --- |
| Directory reachable | Which directory did Dash contact, and what does it provide? |
| Verified quorum | Who agreed, what did they verify, and why does it matter? |
| Snapshot | What data was captured, and how current is it? |
| Source provenance / Inspect provenance | Where did this data come from? Consider **Data source** and **View source details**. |
| Raft status history | What does Raft coordinate here, and what should I look for in its history? |

### Sentinel and approvals · 03:09–04:49

Use the requested names **Sentinel Server Edition** and **Sentinel Companion Edition** consistently. The reviewer had to infer which simulated edition supplied the capabilities. Show the edition, instance and data source alongside the results.

The Sentinel output felt like a stream of text. Group capabilities by purpose and distinguish run details from execution logs. The reviewer reserved judgment on the logs until there was meaningful data to inspect.

In **Human C3 Approval Inbox**, explain C3 at the point of decision. **Inspect snlite Companion**, **Inspect CRM-ready kit** and **Open pending Hermes requests** introduce unfamiliar names without explaining which instance or scenario they belong to. Show who requested what, the affected target and whether the decision is simulated. Keep the warning that approval alone does not start execution.

### Topology and “Why” · 01:20–01:40, 05:00–06:40

The demo's **Office HQ**, **laptop** and **CRM** made the relationship understandable despite the layout. Switching to live data replaced those cues with repeated **default** labels and long IDs. The reviewer could no longer tell which peers were connected.

- Lead with recognisable peer and service names. Where names are missing, provide a distinct short identifier and access to the full value.
- **Why** showed a decision and technical fields without explaining the reason in plain English. Identify the source, target, service and the rule or condition that determined access. Keep the supporting details available for inspection.
- Opening **Why** from a grant lower down jumped to the top. Closing it jumped back. Keep the selected row in view, or use a separate detail page that restores the user's place on return.
- With the side panel open, even **Inspect** split across lines at 06:23. Keep short headings and button labels intact. Reduce padding or move whole controls onto another row before breaking words.

### DNS, trust and Bundle Inspector · 07:06–08:24

“What host?” The reviewer couldn't tell whether discovery and expiry records applied to a host or the whole network, or how quorum related to that scope. State the scope above the table, identify the subject of each record and show where to inspect the authority or key behind it.

The Bundle Inspector warns about private files, but the reviewer still needed to know what a public bundle is, what **pin.json** does and where to get each file. Put that guidance beside the file inputs. The open **Guided tutorials** panel didn't answer the question about this page.

## Checks for the next walkthrough

1. Ask a first-time visitor to choose a tutorial, enter the demo, revoke laptop access to CRM, describe the change and leave the demo without coaching.
2. On a live target, ask them to identify two peers and explain one access decision. Open and close **Why** on a lower row with tutorials expanded. Check scroll position and label wrapping at the recorded resolution.
3. Ask them to identify the Sentinel edition and instance behind a capability and describe what approving a request would do.
4. Ask whose DNS record they're reading, where its authority comes from and which two public files the inspector expects. Check whether they can answer using the page alone.
