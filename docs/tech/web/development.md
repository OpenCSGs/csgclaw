# Frontend Development Guide

These rules apply to the Vite web app in `web/packages/app`.

Chinese companion: `development.zh.md`. This English document is the agent-facing source of truth.

Start with the [design guide](../../../web/DESIGN.md) for task-specific component and token choices.

## When To Use This Guide

- Read this guide before changing the Vite app's source, tests, package/config files, public assets, or generated web asset pipeline.
- Common triggers include React pages, components, hooks, shared models, route helpers, API clients, CSS/Tailwind/tokens, i18n text, Vite/Vitest/TypeScript config, dependency changes, public asset URLs, and `web/static-dist` handling.
- When changing UI primitives, Radix wrappers, form controls, overlays, or component-library exports, also follow `docs/tech/web/ui-components.md`.
- For user-visible changes, also follow [Interaction Design Rules](interaction-design.md) for layout adaptation, icons/copy, localization, fields, feedback, and browser verification.

## Tooling

The `web/` pnpm workspace contains the private app at `web/packages/app` and the publishable UI library at `web/packages/csgclaw-ui`. The app links the library through `workspace:*` and Vite loads its source directly. Install with the shared `web/pnpm-lock.yaml`.

- Use Node.js 22.13.x or newer, up to but not including Node.js 25, for frontend development.
- The repository root has an `.nvmrc`; with `nvm`, run `nvm use` from the `csgclaw` root.
- `web/packages/app/package.json` declares the required Node.js range in `engines.node`.
- Use `pnpm` for package management. `web/packages/app/package.json` declares supported pnpm versions through `engines.pnpm` and keeps `packageManager` pinned for Corepack users.
- Project Make targets run package commands through `scripts/web-pnpm.sh`, which reads `.nvmrc` only as the default nvm version, accepts any supported current Node.js version, and uses an existing compatible pnpm before falling back to Corepack.
- Prefer these project-level commands for normal development:

```bash
make web-install
make web-dev
make build-web
```

- If you run package commands manually, use a supported Node.js and pnpm version. If `pnpm` is not available after switching Node.js versions, install the preferred version with Corepack:

```bash
corepack enable
corepack prepare pnpm@11.1.3 --activate
pnpm --dir web install --frozen-lockfile
```

## Scope

- Keep frontend source in `web/packages/app/src`.
- Treat `web/static-dist` as generated output for Go embedding.
- Prefer local conventions already present in `web/packages/app` before adding new patterns or dependencies.

## TypeScript Type Checking

- `pnpm --dir web/packages/app typecheck` is the strict TypeScript gate and must stay passing for normal frontend changes.
- Treat missing type declarations, unresolved modules, implicit `any`, and other TypeScript errors as part of the change. Add or refine local types, package types, runtime guards, or typed adapters until type checking passes.
- When strict type errors appear, prioritize the touched code and shared foundations first: `src/models`, `src/shared`, controller hooks, API boundary helpers, and reusable UI primitives.
- Prefer precise input/output types, runtime guards at external boundaries, and small null handling fixes over broad assertions or `any`.
- Do not change user-visible behavior just to satisfy TypeScript. If a type fix needs behavior changes, cover the affected path with a focused test.

## Static Assets And Deployment Paths

- Reference `web/packages/app/public` assets with deployment-relative paths, for example `brand/logo.svg` or `icons/users.svg`.
- Do not use root-absolute public asset URLs such as `/brand/...`, `/icons/...`, or `/favicon.ico`; cloud deployments may serve the Web UI from a subpath.
- For bundled `src` assets, use ESM imports or `new URL("./asset.svg", import.meta.url)`.
- After changing asset paths, run the temporary Vite build and check that no new root-absolute public asset URL was introduced.

## Top-Level Structure

- `src/api/`: HTTP request wrappers and API boundary code.
- `src/bootstrap/`: app bootstrapping, providers, root assembly, error boundaries, and app-level wiring.
- `src/components/`: shared components used outside a single page.
- `src/models/`: pure data normalization, formatting, routing, and domain helpers.
- `src/pages/`: route-level pages and page-private modules.
- `src/shared/`: cross-cutting constants, i18n, storage keys, realtime utilities, theme, styles, and generic helpers.

Do not create new top-level directories unless a module is clearly cross-cutting and does not fit the existing structure.

## Source Directory Details

Use this map when creating, moving, or reorganizing files under `web/packages/app/src`.

| Path                               | Owns                                                                                                                                        | Avoid                                                                    |
| ---------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| `src/main.tsx`                     | React entrypoint only.                                                                                                                      | App logic, routing rules, or provider setup details.                     |
| `src/bootstrap/`                   | App startup, providers, root app assembly, error boundaries, and shared clients.                                                            | Page-private behavior, feature-specific helpers, or catch-all constants. |
| `src/routes/`                      | Route declarations and route-to-page wiring.                                                                                                | Page implementation details.                                             |
| `src/api/`                         | HTTP clients, request wrappers, endpoint types, and transport boundary code.                                                                | Rendering logic, page state, or reusable data normalization.             |
| `src/models/`                      | Pure data shaping, formatting, parsing, routing helpers, and domain helpers that are shared or independently testable.                      | React hooks, browser storage, fetch calls, or UI state.                  |
| `src/hooks/`                       | Reusable React hooks that compose shared app data or controller state.                                                                      | Hooks owned by one page only; keep those beside that page.               |
| `src/components/ui/`               | A forwarding entrypoint for `csgclaw-ui`.                                                              | Component implementations or stylesheets.                  |
| `src/components/business/`         | Cross-page app-aware components that combine UI primitives with business labels, state, actions, or API data.                               | Components used by only one page.                                        |
| `src/pages/<PageName>/`            | Route screens and modules owned by one page.                                                                                                | Cross-page abstractions before real reuse exists.                        |
| `src/pages/<PageName>/components/` | Components private to that page.                                                                                                            | Imports from another page's private modules.                             |
| `src/shared/constants/`            | Small, named constant modules for stable cross-cutting contracts such as API endpoints, agent defaults, or structured message type strings. | A single catch-all constants file, page-private values, or domain logic. |
| `src/shared/i18n/`                 | Message catalogs, locale selection, and translation helpers.                                                                                | One-off text that belongs to a single untranslated path.                 |
| `src/shared/storage/`              | Storage keys and local/session storage wrappers.                                                                                            | Page-specific persistence policy.                                        |
| `src/shared/realtime/`             | Event bus, SSE/shared worker plumbing, realtime event parsing, and subscription helpers.                                                    | Page rendering or component-owned effects.                               |
| `src/shared/theme/`                | Theme selection and theme-related shared logic.                                                                                             | Component CSS or page-specific visual rules.                             |
| `src/shared/styles/`               | Global CSS, reset rules, design tokens, and app-wide CSS variables.                                                                         | Component-owned or page-owned styles.                                    |
| `src/shared/lib/`                  | Small generic helpers with no React, API, storage, or page dependency.                                                                      | Domain helpers that belong in `src/models/`.                             |

Default to placing code near its owner. Promote code to `src/components`, `src/models`, `src/hooks`, or `src/shared` only after there is real cross-page reuse or a clear shared boundary.

If a subdirectory later needs its own rules, add a short README in that subdirectory and link it from this guide.

## Constants And Shared Contracts

- Page-private constants belong next to the page, component, hook, or helper that owns them.
- Pure domain constants used by model helpers belong in the owning `src/models/<domain>.ts` module. Routing constants, pane types, route segment aliases, and path builders should stay together in `src/models/routing.ts`.
- Stable cross-cutting contracts that are imported by multiple distant modules belong in focused files under `src/shared/constants/`, for example `api.ts`, `agents.ts`, `messages.ts`, or `workspace.ts`.
- For grouped string values, prefer enum-like `as const` objects plus derived union types over many flat exports. Use flat `export const` values only for isolated one-off constants or external protocol strings.
- Avoid TypeScript `enum` unless a runtime enum object is explicitly required by an external API; `as const` objects keep emitted JavaScript simpler and make aliases easier to model.

## Page Modules

- Put route-level screens under `src/pages/<PageName>/`.
- Put page-private components under `src/pages/<PageName>/components/`.
- Put page-private hooks, helpers, constants, and types next to the page that owns them.
- Move page-private code to `src/components`, `src/models`, or `src/shared` only after it has real cross-page reuse.
- Import page-private components through the page-local entrypoint, for example `./components`.

## Shared Components

- Build reusable UI in `web/packages/csgclaw-ui/src/components/`. The app's `src/components/ui/index.ts` only re-exports the package.
- Use `src/components/business/` for cross-page compositions that still depend on app state, business rules, product presentation, or assets. App icons belong in `src/components/business/Icons/`. Keep page-only components with their page.
- Review business components as they are changed. Move a component or its reusable parts into `csgclaw-ui` once they work through props and package theme tokens, independently of app APIs, hooks, routes, translations, and assets. Keep the app-specific composition with its owning feature.
- Check the UI package and existing business components before adding base button, form, select, overlay, or tooltip interactions.
- If shared components do not fit, prefer a page- or feature-private component near the owner before introducing new shared surface area. Promote it later only after reuse or a stable interaction contract is clear.
- Follow `docs/tech/web/ui-components.md` when adding or changing UI primitives, Radix wrappers, form controls, overlay layers, or component-library exports. Also read it when deciding whether to use an existing component, wrap a Radix primitive, or extract a new local component.

## Component Naming

- Exported component packages use PascalCase directories.
- The primary implementation file uses the same PascalCase name as the component.
- Each exported component package has an `index.ts` entrypoint.
- `index.ts` files re-export public symbols. Implementations import their own CSS Modules; barrels do not inject component styles.
- Avoid kebab-case component directories such as `message-content` and vague grouping names such as `workspace-views`.

Example:

```text
src/pages/WorkspacePage/components/
  AgentDetailPane/
    AgentDetailPane.tsx
    AgentDetailPane.module.css
    index.ts
```

## Component Granularity

- Public components in `src/components/**` must be folder packages.
- Exported page components in `src/pages/<PageName>/components/**` should be folder packages.
- Tiny private subcomponents may stay inside the parent `.tsx` file when they are not exported and have no separate CSS, tests, types, or helpers.
- Promote a component to a folder package when it has CSS, tests, `types.ts`, `utils.ts`, constants, child components, two or more importers, or grows beyond about 150-200 lines.

## Imports

- Use the `@/` alias for shared app modules.
- Use relative imports for files inside the same feature or page package.
- Import shared components from package entrypoints, for example `@/components/ui` or `@/components/business/ProfileControls`.
- Do not add compatibility re-export folders for old paths after moving a component; update callers instead.
- Avoid importing page-private modules from another page. Promote truly shared code first.

## Styling

- Component-owned styles default to CSS Modules beside the implementation, such as `AgentDetailPane.module.css`, imported by that implementation.
- Use CSS Modules and package theme tokens for component styles in `csgclaw-ui`. Keep class names and animation names local.
- The legacy workspace stylesheet entrypoints retain ordered imports for existing business styles. Keep their order stable while migrating a specific owner; do not add another component skin to these files.
- Global styles and design tokens stay in `src/shared/styles/`.
- New UI work should follow a progressive styling order: first compose existing global or feature-local components; if no component fits, implement the smallest local component needed.
- For new styles, prefer existing CSS variables and tokens before introducing new color, spacing, radius, shadow, or layer values.
- If a style is ordinary layout or a small common detail and does not need a new semantic selector, prefer Tailwind CSS utility classes.
- Use CSS Modules for stable component presentation, complex selectors, generated markup such as rendered Markdown, or states that are awkward to express with utilities. Scope third-party DOM adaptations beneath a local content root.
- Keep CSS class names tied to component or feature semantics. Existing public layout hooks remain during the workspace migration; do not use them to override another control's skin or state.
- Legacy native-input and disabled-button skins exclude `data-csg-control` elements. A library control owns its own variant, focus, invalid, loading and disabled styling; preserve this boundary when editing legacy CSS.
- Do not put page-specific styles in `src/shared/styles/`.
- Cross-component overlay layers must use the z-index tokens in `src/shared/styles/tokens.css`; see `docs/tech/web/ui-components.md` for the modal, popover, portal, and tooltip layering model.
- These styling rules are progressive for new files and new component work. Existing files that do not yet follow this order do not need churn-only rewrites; when a single file is already being functionally refactored, it is reasonable to move that file's touched styles toward this order.

## State And Data

- Keep API request code in `src/api/`.
- Keep data shaping, normalization, formatting, and route parsing in `src/models/` when it is shared or large enough to test independently.
- Keep transient UI state inside the owning page or component.
- Add shared state only when state must be read or updated by multiple distant modules.
- Do not mix fetch calls, normalization, and rendering logic in one large component when the logic can be cleanly separated.

## Workspace Routing Maintenance

- Use the URL as the user-facing contract for workspace navigation. Each addressable pane needs a canonical route so deep links and browser back/forward keep working.
- Read the current pane from `paneFromLocation(useLocation().pathname)` and derive the visible workspace tab with `workspaceTabForPane`.
- When a user selects a conversation, agent, computer, hub, or workspace tab, build the destination with `pathForPane` and navigate through React Router.
- Keep route parsing and path building in `src/models/routing.ts`. Keep route declarations in `src/routes/`, and keep page behavior near `WorkspacePage`.
- Use Zustand only for supporting UI state that is not part of the URL, such as preferences, collapsed groups, hub selection, composer state, and transient UI flags.
- Route-change effects should stay explicit and limited to supporting state, such as updating `activeConversationId`, closing transient tools, or replacing route aliases with canonical paths.
- When adding or renaming a workspace pane, update route declarations, `src/models/routing.ts`, tab derivation, sidebar selection behavior, routing tests, and the architecture diagram together.

## Data Flow

- Treat `src/api/` as the transport boundary. API modules should own endpoint paths, request payloads, response types, low-level error mapping, and OpenAPI/server shape compatibility. They should not own React state, rendering decisions, or page-specific defaults.
- Return localizable API failures as `{"error":{"code":"stable_snake_case","message":"human-readable diagnostics"}}`. Treat `error.code` as the stable machine contract and `error.message` as diagnostic context; do not branch or translate by matching message text.
- Preserve structured API errors through the controller layer and localize them with `localizeAPIError`; do not discard `error.code` before localization.
- Convert raw API responses into app-facing shapes before they reach broad UI code when the conversion is reused, non-trivial, or needs regression coverage. Put those pure helpers in `src/models/<domain>.ts` or a focused model module.
- Route pages or page-owned hooks should compose data loading, mutations, loading/error/empty state, and page-specific defaults. Keep this orchestration near the route until another page needs the same behavior.
- Shared components should receive already-shaped props or focused callbacks. They may display business state, but they should not fetch directly unless they are intentionally app-aware components in `src/components/business/` with a documented cross-page use.
- UI primitives in `csgclaw-ui` receive data through props. Their dependencies stay inside the package and its declared libraries.
- Realtime events, polling, and shared subscriptions belong in `src/shared/realtime/` or in a page-owned hook when only one page consumes them. Normalize realtime payloads through the same model helpers used by HTTP data when possible.
- Keep mutation flows explicit: call the API at the page/controller layer, update local or shared state in one place, and surface loading, disabled, and error states through props. Use optimistic updates only when rollback behavior is clear.
- Introduce app-wide stores or context only for state that is genuinely shared across distant routes or layout areas. Prefer page-local hooks and derived props for data that has one visible owner.
- Test the pure parts of the flow first: API shape adapters, model normalizers, serializers, routing helpers, and state-transition helpers. Add component tests only for the user-visible wiring around those helpers.

### Workspace Controller Layering

- Keep `src/hooks/workspace/useWorkspaceController.ts` as the composition layer for `WorkspacePage`. It should gather shared data, call focused controller hooks, and assemble the props consumed by sidebar, route views, and overlays.
- Do not add large business flows directly to `useWorkspaceController.ts`. Put workspace behavior into focused hooks under `src/hooks/workspace/`:
  - `useConversationController`: rooms, invites, selected conversation state, IM realtime events, message composer, mentions, message list scrolling, and conversation modal props.
  - `useAgentController`: agent list/page state, create/edit modal state, manager profile setup, manager rebuild, provider auth, agent actions, agent direct messages, and template publishing.
  - `useUpgradeController`: upgrade modal state, apply-upgrade mutation, upgrade status updates, and reconnect polling.
  - `useProfilePreviewController`: participant/agent preview popover state, outside-click handling, and preview actions.
- Keep small supporting composition hooks separate when they have clear ownership, such as shell preferences/localStorage wiring or Hub selection refresh state.
- `workspaceControllerContract.ts` defines the public ready/loading union; Context consumes this contract rather than inferring it from the root controller. Shared sidebar contracts live in `hooks/workspace/contracts/`.
- Use `hooks/workspace/bindings/` for focused view adapters and `useModelProviderCreation` for the model-provider creation lifecycle. Keep new business flows out of the root composition hook.
- Route pages adapt controller props to shared views. AppsPage and HubPage both compose HubDetailPane; AppsPage owns its connector-specific adaptation. AgentDetails, TeamDetailPane and ConversationWorkspace are shared business views, while AgentActivityPanel and AgentList remain AgentPage-private.
- Controllers and business components must not import page-owned modules. Pages may compose another page through its package entrypoint or named route component; its helpers and private components stay with their owner. This convention needs no per-page exception list.
- Keep URL navigation focused in `useWorkspaceNavigation`; it should navigate panes and synchronize route-derived state, not own feature UI state such as member menus or channel tools.
- Controller hooks may call API functions and update query/local state, but pure parsing, normalization, serialization, and route helpers should stay in `src/models/` or `src/shared/`.
- When adding a new workspace feature, first decide which controller owns the user-visible workflow. Add a new controller only when the feature has a distinct lifecycle or state surface that would otherwise bloat an existing one.

## Application Theme

`workspaceUiStore.theme` owns the user's preference. `bootstrap/AppThemeSynchronizer` applies the resolved DOM theme, persists the preference, watches system changes, updates Mermaid and synchronizes the desktop bridge. Page and shell controllers consume the preference without installing their own theme effects.

`shared/theme/theme.ts` owns runtime parsing and resolution. This refactor preserves the existing inline bootstrap in `index.html`: it applies saved light/dark values before React mounts and falls back to dark for `system`. AppThemeSynchronizer resolves the system preference after React starts, so a brief dark first paint on a light system remains possible. Future changes to the inline script require updating `documentBootstrapCSPHash` in `internal/server/desktop_security.go`; the server regression test verifies the source hash. Runtime storage failures and missing system-theme APIs must not prevent theme synchronization.

## i18n And Text

- Keep user-facing strings in the existing i18n message structure when the text is translated.
- Error translation keys must match stable API error codes. Use whitespace-free machine-readable keys, normally `snake_case`, while preserving externally defined codes verbatim; never use a full error sentence as a key.
- Use translator functions passed into page-private components when that is the surrounding pattern.
- Do not hardcode new bilingual UI strings in components unless the existing code path is already untranslated.
- Keep internal code comments and developer docs in English unless a Chinese companion document is explicitly being maintained.

## Accessibility

- Use native buttons and form controls for interactive elements whenever possible.
- Icon-only buttons need `aria-label` and usually `title`.
- Preserve keyboard access for clickable non-button elements, or convert them to buttons.
- Keep visible focus states intact.
- Make loading, disabled, and error states explicit in the UI when actions can fail.

## Tests And Verification

- Run `pnpm --dir web/packages/app typecheck` after frontend TypeScript, import-path, package, or config changes, and fix missing type declarations or type errors before handing off the change.
- Run `pnpm --dir web/packages/app lint` after frontend source changes.
- Run `pnpm --dir web/packages/app format:check` before sharing changes, or `pnpm --dir web/packages/app format` to apply Prettier formatting.
- Run `pnpm --dir web/packages/app test` for the frontend Vitest suite.
- Run `pnpm --dir web/packages/app check` for the standard frontend verification bundle. `lint` runs ESLint; `test` and `check` include the Vitest ownership tests in `tests/components/UiBoundaries.test.ts`.
- The ownership tests use `tests/helpers/sourceDependencies.ts` to inspect direct imports, re-exports and literal dynamic imports. They check directory boundaries: UI primitives do not depend on APIs, controllers, pages or application storage/realtime/platform code; shared business components and hooks do not depend on pages; cross-page composition uses public page entrypoints. Pure model helpers remain available, and no component-name allowlist is required.
- Keep interaction and field-state tests beside the owning component when practical. Shared test utilities belong in `tests/helpers/`. Review color/token ownership in component styles and verify CSS cascade, theme colors and viewport behavior in a real browser rather than imposing a per-component list of forbidden CSS strings.
- Run the standalone UI Lab from `web/packages/app` with `corepack pnpm ui:lab` (or `pnpm ui:lab` using the pinned package manager). It opens `ui-lab.html`, renders real production components without API/login/controller setup, and is excluded from production build inputs. Use it for light/dark, validation, long-list and nested-dialog checks; use a real browser for portal clipping, viewport collisions and focus behavior.
- Run `pnpm --dir web/packages/app exec vite build --outDir /private/tmp/csgclaw-web-build --emptyOutDir` when validating bundling without touching `web/static-dist`.
- Run `pnpm --dir web/packages/app build` only when the generated `web/static-dist` output is intended.
- Add or update pure unit tests for data shaping, routing, formatting, parser, serializer, and state-transition helpers. Good targets include `src/models/**`, `src/shared/lib/**`, and logic-only helpers inside component packages.
- Put pure unit tests under `tests/models`, `tests/shared`, or a matching focused folder, and keep them small: table-test edge cases, invalid input, defaults, and regression cases without rendering React when a function call is enough.
- Use React Testing Library with jsdom for component behavior: render the public component, query by role/label/text, drive interactions with `userEvent.setup()`, and assert user-visible output, disabled/loading/error states, or emitted callbacks.
- Do not replace unit tests with component tests when logic is already extracted. Test pure helpers directly, then add one or two component tests for the wiring that a user can observe.

## Generated Output

- Do not manually edit `web/static-dist`.
- Use the app build pipeline to regenerate embedded assets.
- If a verification build writes to `web/static-dist` accidentally, call that out and clean it only with explicit approval or a clearly safe generated-output workflow.
