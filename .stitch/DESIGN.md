## Brand & Style

NDX Dash is an operator console for a Sovereign Mesh network, designed for network engineers, security operators, and infrastructure administrators who monitor distributed nodes, access policies, and encrypted tunnels for extended periods.

The interface should evoke **calm authority, operational clarity, and low-fatigue precision**. Operators need to scan dense telemetry, node statuses, and policy states without visual noise or harsh contrast spikes.

The design system blends **Corporate / Modern** structure with **Minimalism**:
- **Soft-neutral light-first canvas:** Reduces glare and eye strain during long shifts while maintaining strict WCAG AA+ contrast for all text and status indicators.
- **Crisp 1px structural borders:** Clearly delineates panels, tables, and inspector drawers without heavy drop shadows.
- **Semantic restraint:** Color is reserved primarily for network health, policy enforcement states, and interactive focus—never decorative flourishes.

## Layout & Spacing

The console uses a **12-column fluid grid** with `1rem` (`16px`) gutters and `1.5rem` (`24px`) outer canvas margins, paired with a persistent left navigation rail (`240px` expanded, `64px` collapsed) on desktop.

- **Desktop (`>= 1024px`):** Full 12-column fluid grid. Summary KPI cards span 3 or 4 columns; primary node tables and topology views span 8 to 12 columns; detail inspector drawers slide in at `400px`–`480px` width.
- **Tablet (`768px` – `1023px`):** 8-column fluid grid with `1rem` gutters. Navigation rail collapses to icon-only by default.
- **Mobile (`< 768px`):** 4-column fluid grid with `1rem` outer margins. Tables reflow into stacked summary cards, and inspector drawers open as full-screen sheets.

## Elevation & Depth

Hierarchy is communicated through **low-contrast 1px borders** and **subtle ambient elevation** rather than heavy drop shadows:

- **Base Canvas (`#F8FAFC`):** Ground level for the application shell.
- **Flat Panels & Cards (`#FFFFFF`):** Separated from the canvas by a crisp `1px solid #E2E8F0` border and zero shadow, keeping dense dashboards calm and scannable.
- **Interactive & Floating Surfaces (Dropdowns, Popovers, Inspector Drawers):** Use a `1px solid #CBD5E1` border paired with a subtle, diffused ambient shadow (`0 4px 12px -2px rgba(15, 23, 42, 0.06), 0 2px 4px -1px rgba(15, 23, 42, 0.04)`).
- **Focus Rings:** All interactive elements use a high-contrast `2px` `#0F766E` outer ring with a `2px` offset for keyboard accessibility.

## Components

- **Buttons:** Primary buttons use `#0F766E` fill with `#FFFFFF` text; secondary buttons use `#FFFFFF` fill with `1px solid #CBD5E1` border and `#334155` text; destructive actions (e.g., Revoke Node) use `#BE123C` fill or subtle rose tint. Minimum height `36px` (`32px` in compact table toolbars).
- **Status Chips & Badges:** Compact `24px` height, `1px` semantic border, subtle semantic background tint, and `label-sm` text paired with a `6px` status dot (Allowed emerald, Warning amber, Revoked rose, Neutral slate).
- **Data Tables & Lists:** `44px`–`48px` row height with `1px solid #E2E8F0` horizontal dividers, `#F1F5F9` sticky headers, and `#F8FAFC` row hover states. Monospace columns (`JetBrains Mono`) are left-aligned for IDs/protocols and right-aligned for ports/timestamps.
- **Input Fields:** `#FFFFFF` background, `1px solid #CBD5E1` border, `0.25rem` radius, `36px` height. Focus state shifts border to `#0F766E` with a `2px` teal focus ring.
- **Checkboxes & Radio Buttons:** `16px` size, `1px solid #94A3B8` border, `#0F766E` fill when checked.
- **Cards:** `#FFFFFF` surface, `1px solid #E2E8F0` border, `0.5rem` radius, and `1.5rem` (`space-lg`) internal padding.
- **Inspector Drawer:** Slide-over right panel (`440px` width) with a `1px solid #E2E8F0` left border, displaying full node telemetry, certificate expiry countdowns, and quick-copy monospace fields.