## Brand & Style

This design system is built for mobile-first operational telemetry, designed for node operators, network engineers, and technical leads who need immediate situational awareness on the go. It evokes calm confidence and high-signal clarity—turning dense peer, service, grant, and approval metrics into scannable, glanceable summaries.

The visual language blends **Minimalism** and **Corporate / Modern** precision with targeted **Glassmorphism** for floating navigation. A true black canvas maximizes OLED contrast and reduces eye strain, while elevated charcoal cards, crisp geometric typography, and vibrant semantic accents direct attention to what requires action.

## Layout & Spacing

This design system uses a **fluid grid** tailored for mobile-first telemetry, ensuring summary cards and status rings scale cleanly across screen sizes.

- **Mobile (`< 640px`):** 4-column fluid grid with `1rem` (`16px`) outer margins and `1rem` (`16px`) gutters. Summary cards typically span 2 columns (side-by-side metric tiles) or 4 columns (full-width status lists).
- **Tablet (`640px – 1024px`):** 8-column fluid grid with `1.5rem` (`24px`) margins and `1rem` (`16px`) gutters.
- **Desktop (`> 1024px`):** 12-column fluid grid with `2rem` (`32px`) margins and `1.5rem` (`24px`) gutters.
- **Touch Targets & Rhythm:** All interactive elements (buttons, list rows, tab bar items, toggles) must maintain a minimum `44px × 44px` touch target. Use `space-md` (`1rem`) for standard card internal padding and `space-sm` (`0.5rem`) between tightly coupled labels and values.

## Elevation & Depth

Visual hierarchy is achieved primarily through **tonal layers** rather than heavy drop shadows, keeping the interface crisp on dark OLED screens.

- **Tonal Layering:** The `#000000` canvas sits at the base. Primary summary cards step up to `#1C1C1E`, and nested interactive elements, pills, or input fields step up to `#2C2C2E`.
- **Glassmorphism:** Floating navigation—specifically the bottom tab bar and transient action sheets—uses a translucent dark surface (`rgba(28, 28, 30, 0.78)`) paired with a `20px` backdrop blur (`backdrop-filter: blur(20px)`) and a subtle `1px` top/outer hairline border (`rgba(255, 255, 255, 0.08)`) to separate it from scrolling content underneath.

## Components

- **Summary Cards:** `#1C1C1E` background, `20px–24px` corner radius, `16px–20px` internal padding. Pair a `label-lg` uppercase or muted header (`#AEAEB2`) with a bold `display-lg-mobile` or `headline-lg` metric (`#FFFFFF`) and a semantic status indicator.
- **Buttons:** Minimum `44px` height, pill-shaped (`9999px` radius), `16px` horizontal padding. Primary actions use `#30D158` or `#FFFFFF` fills with `#000000` bold text; secondary actions use `#2C2C2E` fills with `#FFFFFF` text.
- **Status Chips:** Compact pill badges (`24px–28px` height) using a `15%` opacity tint of the semantic color (`#30D158`, `#64D2FF`, `#FF9F0A`, or `#FF453A`) with `100%` semantic color text and a `6px` leading status dot.
- **Lists:** Grouped inside `#1C1C1E` cards. Each row has a minimum `44px` height, `16px` horizontal padding, and a `1px` `#2C2C2E` divider inset by `16px` on the left.
- **Checkboxes & Radio Buttons:** `24px` visual control centered within a `44px × 44px` touch target. Active states fill with `#30D158` and a `#000000` checkmark; inactive states use a `2px` `#8E8E93` border.
- **Input Fields:** `#2C2C2E` background, `12px` corner radius, minimum `44px` height, `#FFFFFF` text, and `#8E8E93` placeholder text. Focus states add a `1.5px` `#64D2FF` outline.
- **Floating Bottom Tab Bar:** Positioned `16px` above the bottom safe area, centered with `16px` horizontal margins. Pill-shaped (`9999px` radius) with translucent dark glass (`rgba(28, 28, 30, 0.78)` + `blur(20px)`). Each tab item maintains a minimum `44px × 44px` hit area, using `#FFFFFF` (or `#30D158`) for active icons/labels and `#8E8E93` for inactive items.
