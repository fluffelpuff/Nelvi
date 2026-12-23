**English** · [Deutsch](DESKTOP-UX.de.md) · [简体中文](DESKTOP-UX.zh-CN.md)

# Nelvi 1.0.0 — Desktop UX Contract (binding for desktop applications)

**Status:** binding desktop authoring contract for Nelvi-managed applications. **Basis:** reviewed UX-Labor 0.1.23 source and the existing shared Nexa/Window runtime. **Scope:** desktop/workspace application UI; apply a pattern only when its function exists. This is a design and interaction contract, **not** a claim that the current Admin Center already conforms.

## Authority and boundaries

1. Reuse existing Window Chrome, Nexa components, program state and commands, dialog host, standard navigation and established macOS-style **desktop interaction patterns**. No web dashboard redesign, second shell, app-specific CSS, arbitrary HTML, DOM access or parallel navigation/dialog frameworks.
2. General behavior belongs in the shared components, their variants or existing design tokens. Do not introduce global app-ID-specific selectors or require each app to recreate a shared component.
3. Never infer back-end permissions from the UI. Installation, account and quota changes use canonical Nelvi services and server-side authorization when migrated to production. UX-Labor demo actions **must remain simulated**.
4. The rules below describe intended presentation and workflow. NDK validation cannot establish visual correctness or successful live Core behavior. Review significant changes in a running Nelvi workspace and execute functional/permission tests for real actions. Do not add visual/UI-style regression tests as mandatory build gates without separate owner approval.

## Universal desktop layout rules

| ID | Applicability | Binding rule |
| --- | --- | --- |
| UX-01 | Any managed desktop app | Existing Window Chrome, titlebar and window controls remain intact. No replacement topbar or custom browser-style frame. |
| UX-02 | When a sidebar is present | Sidebar spans top to bottom; shared status bar begins at the content column, never beneath the sidebar. On collapsed/absent sidebar, the standard full-width status bar applies. The shared split-view is the sole geometry source. |
| UX-03 | Sidebar navigation | Put navigation and optional contextual search in the sidebar. Keep parent selection, search context and standard back/forward history when showing a subpage. No duplicate search in the content toolbar for the same scope. |
| UX-04 | Content toolbar | Navigation group and page title on the left; relevant actions and small mutually exclusive view filters on the right. Do not place the same navigation destination both in the sidebar and as a redundant primary button. |
| UX-05 | Filters | Use one horizontal `stack direction="row" variant="segmented"` with `command-button presentation="segment"`; no stacked `presentation="nav"` buttons or dropdowns masquerading as segments. Maintain exactly one active selection in a single-choice filter. |
| UX-06 | Object and property groups | `list variant="grouped"` and `property-list variant="rows"` share **one** rounded outer surface with a visible subtle 1px border. Interior rows are separated subtly. Never remove the group outline, round each row or nest extra card outlines around it. |
| UX-07 | Sections and tables | One section label, outside the group, if needed. A genuine multicolumn data table may have one column-header row; no stacked section-card header + action row + table header for an object list. |
| UX-08 | Interactivity | A row is clickable only for a **row-specific** detail or domain action. Static information has no chevron, pointer affordance or fake identical inspector dialog. One section-wide editing operation uses one clearly labeled toolbar action. |
| UX-09 | Dialogs and subpages | Use a compact native dialog for a bounded edit/confirmation; put final actions in the existing `dialog-actions` footer. Use a subpage for a complex domain object with multiple coherent sections/actions, keeping parent sidebar selection and standard history. |
| UX-10 | Setup and installation | Use a non-fullscreen native wizard: Select → Validate → Components & permissions → Review/confirm. Back/Next/Cancel/Finish share the dialog footer. Do not represent demo file selection, trust or OAuth checks as real checks. |
| UX-11 | Resize and motion | Layout adapts immediately and calmly. No bouncing, large item-flight animations, hiding layout jumps with gratuitous fades or post-resize motion. Respect `prefers-reduced-motion` and platform focus/keyboard rules. |
| UX-12 | Commands | Every command registered with `nelvi::SetCommand` needs a handler for its `CommandInvoked` event. Put dialog buttons into the `actions` slot; do not mix form-submit and footer-action modes. NDK packaging is necessary but not sufficient. |
| UX-13 | Toolbar actions | Show **only operations the current view can actually perform**. Names identify the real task (e.g., “Add domain…”, “Assign quota…”, “Edit…”); do not render a generic “Add…” on read-only status/audit/usage screens. Clear previous page actions when changing views. |
| UX-14 | Shared data | Multiple management perspectives must view/edit the same underlying entities and authorizations. Avoid a second package, group, quota or permission store created only for presentation. Draft edits use Save/Discard; server decides actual authority. |

## Domain-specific application of the universal rules

These are **conditional patterns**, not reasons to add unnecessary pages to unrelated apps.

- **Packages / catalog / repositories:** Installed Apps, Bundles, Services and Add-ons are managed together under **Packages**, filtered by horizontal segments. **Catalog** is a separate page *in the same administrative app*, not a second Store app. **Repositories** manage sources. “Install from file…” belongs in the Packages or Catalog toolbar, not the sidebar. Details show relevant origin, version, permissions, dependencies and genuinely supported management operations. Installation is a wizard.
- **Access grants:** Offer *Users / Apps / Groups* perspectives over the **same authorization model**. Each selected entity opens a contextual management subpage. Distinguish direct grants from group-inherited and general access; do not let a direct toggle claim to revoke inherited rights. Saving and discarding are explicit and server-enforced.
- **Organizations:** Organization detail uses *Overview / Users / Groups* subpages, preserving its selected context, search and navigation history. Present membership data as static rows until a row-specific action really exists; keep one contextual Edit button on the overview.
- **Storage:** Storage sources, storage groups and assignments get coherent detail subpages when needed. **Quotas** (create/edit limits by user, group or organization) and **Usage** (read-only measured consumption) are separate navigation goals. No duplicate quotas for the same recipient/scope; do not conflate simulated and measured values.
- **Static settings / status:** Branding and settings can have a single “Edit…” for their grouped fields. System status, logs, usage and audit are not invented editing surfaces; only actions backed by real capabilities appear.

## Canonical Nexa sketch (not a complete app)

```text
<splitView sidebarWidth="244px" variant="desktop">
	<pane role="sidebar" variant="navigation" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<searchField value={query} placeholder="Search" variant="sidebar" on:change={setQuery} />
		<section title="Management" description="" icon="" variant="sidebar">
			<button label="Packages" icon="" tone="" presentation="sidebar" active={view == "packages"} disabled={false} busy={false} on:click={showPackages} />
		</section>
	</pane>
	<pane role="content" variant="desktop" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<toolbar align="between" variant="desktop">
			<button label="Back" icon="chevronLeft" tone="" presentation="icon" active={false} disabled={!canBack} busy={false} on:click={goBack} />
		</toolbar>
		<list variant="grouped">
			<for each={rows} as="row" key={row.id}>
				<listRow primary={row.name} secondary={row.detail} status="" icon={row.icon} variant="" clickable={false} />
			</for>
		</list>
	</pane>
</splitView>
```

Implement every handler and supply actual state. The rendering/split geometry and status bar remain the shared host's responsibility. The exact properties of each tag are in `sdk/nexa/nelvi-ui.nxsh`; the compiler rejects others.

## Definition of done — adoption on any app

- [ ] Identify the view's actual domain jobs and distinguish read-only, single-edit and detailed-object tasks.
- [ ] Reuse existing Nexa components, application services and server permissions; no parallel shell, modal host, CSS or data store.
- [ ] Review sidebar, search, current selection, navigation stack, toolbar and status-bar boundaries with and without a sidebar.
- [ ] Review visible grouped exterior borders, corner clipping, separators, section headers and genuine data-table headers in both themes.
- [ ] Check every clickable row performs a distinct object operation; strip fake chevrons/actions from static rows.
- [ ] Check segmented filters are horizontal and mutually exclusive; controls are keyboard/focus accessible.
- [ ] Confirm that context actions only appear on relevant pages; dialogs have correct footer action semantics and wizards have cancel/back/next/confirm.
- [ ] For real changes, test success, authorization denied, validation errors, retry, rollback, data consistency and audit where applicable.
- [ ] Run the NDK checks and review the app **in a running Nelvi workspace**. Do not claim that a package build proves live UX.

**Migration rule:** Applying this contract to an existing app is a **separate, scoped change**. Do not bulk-replace its business logic, existing services, shell or permissions. Record deviations and explicitly validate each migrated view. If a shared capability is missing, extend a shared component rather than inventing an app-only workaround.
