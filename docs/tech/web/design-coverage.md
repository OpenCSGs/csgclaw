# Frontend design coverage

[Design guide](../../../web/DESIGN.md) · [Epic 26](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/issues/26) · [Router](../../../web/packages/app/src/routes/AppRouter.tsx)

## Manual verification register

Initial source inventory at Git `6169716b`. All rows start **unverified**. Record results and evidence in the indicated Scion issue for the revision under review. Count a page once after its applicable scenarios pass. A wrapper without a live route needs a documented ownership decision. A route alias alone never proves coverage.

| Page directory | Representative entry and task | Issue |
| --- | --- | --- |
| WorkspacePage | Workspace shell, navigation groups, overlays, collapse sidebar | #36 |
| ConversationPage | /rooms/:conversationId, /dms/:conversationId, /channels/:conversationId → compose and open thread | #36 |
| StartTaskPage | /new → configure and start | #36 |
| TasksPage | /scheduled-tasks and /tasks/:taskId → list and detail | #36 |
| SessionDemoPage | /session-demo → session controls and results | #36 |
| AgentOverviewPage | /agents and /agents/:agentId → filter and inspect details | #37 |
| AgentPage | /notifications → check empty and selected states | #37 |
| HumanPage | /humans/:humanId → profile actions | #37 |
| TeamPage | Inspect wrapper separately. /teams/:teamId uses TeamDetailPane through AgentOverviewPage | #37 |
| AppsPage | /connectors/:resourceId → manage a connector | #38 |
| HubPage | /hub, /templates/:templateId, /skills/:skillName, /mcp-servers/:mcpName, /knowledge-bases → inspect HubDetailPane | #38 |
| DrivePage | /drive → browse, upload and preview | #38 |
| SettingsPage | /settings redirects to workspace settings overlay → edit and cancel | #39 |
| ModelProviderPage | /models/:providerId → validation and connection feedback | #39 |
| ComputerPage | /computer → status and actions | #39 |

Track bootstrap and error boundaries, global styles, desktop web shell, `index.html`, `public/onboarding-guide/guide.html`, `public/html-preview.html` and `ui-lab.html` under #40. Audit only host-owned UI in previews. Check shared components in UI Lab and each affected consumer. Reconcile the register with the router, overlays, new entries and current scan at #41.

For each scenario record revision, entry, action, browser and role, viewport/zoom, language and theme, expected/actual result, applicable interaction rule IDs, evidence, exceptions and retest. Distinguish pass, fail, not applicable with reason and unverified. Report the verified page count over the current directory count separately from standalone and shared surfaces.

## Reproduce the inventory

Run from the repository root with Node.js 22.13 or later.

```sh
node web/packages/app/scripts/design/inventory.mjs > /tmp/design-inventory.json
node --test web/packages/app/scripts/design/inventory.checks.mjs
```

Record the checkout revision and any local changes with the report. Compare the page and HTML lists against the table and inspect the router for aliases, redirects and overlays. File records include business and library component directories, UI Lab and theme definitions. Tests, fixtures, declarations and generated bundles are excluded.

The [initial report and standalone scanner](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/issues/27) include 39 route records, 60 business and 21 library component directories, and 1,120 files. The prototype reported 629 color and 198 native control candidates. These are historical findings for manual review. The inventory command only discovers files. [Issue 29](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/issues/29) tracks the separate rule engine and its updated counts.
