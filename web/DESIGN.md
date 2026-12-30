# CSGClaw frontend design guide

[中文](DESIGN.zh.md) · [Development](../docs/tech/web/development.md) · [Component contracts](../docs/tech/web/ui-components.md) · [Interaction rules](../docs/tech/web/interaction-design.md)

Use this guide for every new or existing page, desktop web surface, shared view, overlay and standalone entry. The linked guides own detailed rules. Public types and theme definitions own available options and values.

## 1. Start with the task

Name the user's primary action and the states that change it. Identify every affected entry, including overlays and consumers of shared controls. Check [business compositions](packages/app/src/components/business) and [public exports](packages/csgclaw-ui/src/index.ts) before building. Keep one clear primary action per task.

## 2. Choose tokens by meaning

| Role | [App tokens](packages/app/src/shared/styles/tokens.css) | [Library theme](packages/csgclaw-ui/src/theme.css) |
| --- | --- | --- |
| Body text | `--text` | `--csgclaw-ui-text` |
| Secondary text | `--muted` | `--csgclaw-ui-muted` |
| Panel | `--panel` | `--csgclaw-ui-panel` |
| Divider | `--line` | `--csgclaw-ui-line` |
| Accent | `--primary` | `--csgclaw-ui-primary` |
| 8px gap | `--space-2` | `--csgclaw-ui-space-2` |
| 8px radius | `--radius-md` | `--csgclaw-ui-radius-md` |
| Body size and line height | `--type-body`, `--type-body-line-height` | `--csgclaw-ui-type-body`, `--csgclaw-ui-type-body-line-height` |
| Input focus | `--input-shadow-focus` | `--csgclaw-ui-input-shadow-focus` |
| Small shadow | `--shadow-sm` | `--csgclaw-ui-shadow-sm` |

For a secondary group count use `color: var(--muted)`. A fixed gray may match only one theme. Choose the role before comparing values. Use app roles in pages and namespaced roles inside the package. In isolated HTML, reuse local roles if the app theme is unavailable. Limit changes to host UI around user content.

## 3. Pick a control

Import through `@/components/ui` in the app. See [working examples](packages/app/tests/components/DesignGuide.test.tsx). Explore states with `pnpm --dir web/packages/app ui:lab`.

| Task | Public control | Decision |
| --- | --- | --- |
| Execute | `Button` | Default md and secondaryGray. Use primary for the main action, sm for compact rows, loading during submission. |
| Icon action | `IconButton` | Pass icon and localized label. Add a hint on focus and hover if ambiguous. |
| Navigate | `LinkButton` | Use href for button-style links. Preserve native links and section navigation semantics. |
| Edit text | `Field`, `TextInput`, `TextArea` | One labeled control per field. Use multiline for long content and sm for compact single-line fields. |
| Choose | `Select`, `Combobox` | Use options for fixed choices. Use a searchable picker with localized searchPlaceholder and emptyLabel for longer lists. |
| Toggle | `Switch` | Default md, sm in dense lists. Provide an accessible name, checked and onCheckedChange. |
| Modal | `DialogRoot`, `DialogTrigger`, `DialogContent`, `DialogHeader`, `DialogTitle`, `DialogCloseButton`, `DialogBody`, `DialogFooter` | Name the dialog. Use scrollBody for long forms. Verify Escape and return focus. |
| Feedback | `StatusBadge`, `InlineError`, `EmptyState` | Describe status with text. Distinguish no results from failed loading. Offer recovery. |

## 4. Layout

Use utilities for simple layout and local CSS Modules for stable presentation. Place spacing on wrappers. Let controls own typography, focus, hover and disabled styles. Keep titles and actions reachable at intermediate and narrow widths. Use `--z-modal` and `--z-tooltip` for shared layers. Local stacking may use small integers.

## 5. Interaction

Exercise hover, keyboard focus, selection, disabled, pending, invalid, empty, failure and retry as applicable. Keep input on failure, prevent duplicate submission, and check IME confirmation. Verify long names and translated labels. For a dense settings row, test that saving one switch leaves adjacent rows stable.

## 6. Missing capabilities and exceptions

1. Check public variants and sizes. Compose existing controls with a local layout.
2. Keep one-off behavior with its page. Promote a repeated product pattern to business components.
3. For a reusable primitive or missing semantic role, document consumers and the missing state, agree on semantics with design and frontend, then update the public API or themes, examples and tests together.
4. Preserve justified native behavior. A hidden file input can back a shared upload button. A failed request needs an error message. The badge has no error tone, so do not label a failure as a warning.

Record the location, rule, reason, affected states and follow-up issue for temporary exceptions. Avoid directory-wide exemptions.

## 7. Before review

For guide changes, verify the examples with `pnpm --dir web/packages/app exec vitest run tests/components/DesignGuide.test.tsx`.

- From the repository root run `pnpm --dir web/packages/app check`. If the app declares the design:check script, run `pnpm --dir web/packages/app design:check` against the review target. Record skipped or failed checks separately.
- In a browser verify the real task, cancel and retry, Tab and Escape, light and dark themes, Chinese and English, long content, narrow and intermediate widths. Check affected consumers as well as UI Lab for shared changes.
- In Scion report revision, task, reused controls and roles, exceptions, browser, locale, theme, viewport and zoom. For applicable LAY, TXT, LOC, FORM and FLOW rules record pass, fail, not applicable or unverified with reasons. Attach before and after evidence for visible fixes.

### Review evidence

Compare the same route, data, viewport, zoom, theme and language in both builds. Use [UI Lab](packages/app/ui-lab.html) to compare production typography and controls with the labeled reference samples. Run `design:test`, `design:registry` and `design:check --all --summary` in the app. Use the [review procedure](../docs/tech/web/design-check.md) for new findings. Record browser results by task in the [coverage register](../docs/tech/web/design-coverage.md). A completed scan leaves manual checks open.
