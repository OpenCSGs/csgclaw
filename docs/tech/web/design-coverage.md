# Frontend design coverage

[Design guide](../../../web/DESIGN.md) · [Epic 26](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/issues/26) · [Router](../../../web/packages/app/src/routes/AppRouter.tsx)

## Manual verification register

### 2026-12-31 · Scion chat availability

Compared the local `c1a9c54d167e` build with the updated Web build in Chromium 143 at 100% zoom. Used the same direct chat and varied only the registry response in the browser.

| Scenario | Result |
| --- | --- |
| Explain why sending is unavailable · LAY-02, TXT-02, LOC-02, FORM-04, FLOW-02–03 | At 1440 × 920 in Chinese light mode and 1100 × 920 in English dark mode the previous composer showed offline for every unavailable state. The updated composer identified busy, paused and offline separately. The editor was disabled in all three states and became editable when a slot opened. No horizontal scrolling. The new task tests cover blocked submission and the direct chat tests cover recovery. |

### 2026-12-31 · Scion group mentions

Compared the local production build at `c1d8c697b8ab` with the updated build in Chromium 143 at 100% zoom. Opened a Scion collaboration room with a remote member using read-only requests.

| Task | Browser result |
| --- | --- |
| Check remote member access · LAY-02, TXT-02, LOC-02, FORM-03, FLOW-04 | At 1440 × 920 in Chinese light mode the badge beside the agent's name changed from 暂无 Scion 仓库权限 to 仓库派工不可用. At 1100 × 920 in English dark mode it showed Repo dispatch unavailable. Both labels fit on one line. The conversation and composer remained accessible. |

### 2026-12-31 · [Scion direct chat](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/577)

Compared production builds from `c143d9d0c630` before and after the change in Chromium 143 at 100% zoom. Used a local test server with simulated agent, room and message responses.

| Task | Browser result |
| --- | --- |
| Start and continue a Scion chat · LAY-02, TXT-02, LOC-02, FORM-03, FLOW-02–04 | At 1440 × 920 in Chinese light mode and 1100 × 920 in English dark mode, the new task and conversation pages showed the agent and the send button without a directory picker or attachment menu. The first message and a follow-up after reloading sent without a dialog. Both replies appeared in the same direct chat. New task opened a fresh draft for the same agent. The room request contained no directory or repository. |

### 2026-12-31 · [Agent Plaza and Scion workspace](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/577)

Compared the production Web build from `c1b94c52ddd8` before and after the fix in Chromium 143 at 100% zoom. Used a local CSGClaw test server with sample catalog and favorite responses, and the Scion room in UI Lab.

| Task | Browser result |
| --- | --- |
| Agent Plaza · LAY-02, TXT-02, LOC-02, FORM-03, FLOW-02–04 | At 1440 × 920 in Chinese dark mode and 1100 × 920 in English light mode, only the hovered or focused card showed its actions. Escape closed the profile. Adding a Scion agent displayed the Added badge on return. Removal cleared it. A failed request kept the error below the buttons and allowed retry. At 960 and 390 px with touch emulation the buttons stayed visible and the tags wrapped as a group. |
| My agents · LAY-02 | A long name truncated with an ellipsis. The Scion badge went from 66 px across three lines to 26 px on one line at 1440 × 920. |
| My agents · LAY-02 follow-up on `c1a2420d124f` | In Chromium 143 at 1440 × 920, the Manager and Scion badges shrank from 26 to 18 px to match Team. All three rows measured 63 px in Chinese light and English dark mode. Long names showed an ellipsis, both blue badges stayed on one line, and the Manager availability dot stayed visible. |
| Scion workspace · LAY-01, FORM-03, FLOW-04 | Opened Activity and Browser, then Files. The tabs previously extended 18 px into the file area. The header now contains both rows. Switched between Issues, Files and Reviews, maximized and restored the panel, then switched tabs by keyboard in both languages. |

### 2026-12-30 · [Default models, Scion comments and group messages](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/415)

Compared production builds from `b89b48c6` before and after the CSS change in Chrome 159 at 100% zoom with local demo data.

| Task | Browser result |
| --- | --- |
| Settings → Model services · LAY-02, LOC-02, FORM-03 | At 1440 × 920 the model and provider centers were 16.5 px apart vertically before the fix. They now align in all four 32 px controls. Checked Chinese light and English dark layouts across 320–1440 px, including long names, quota and recommendation labels. The open menu keeps two lines. Escape returns focus to the trigger. |
| Scion issues and code reviews · TXT-02, FORM-04 | At 1440 × 960 the enabled Post comment button used the shared blue primary colors in both dialogs. Text contrast was 7.73∶1 in dark mode and 6.96∶1 in light mode, rising to 8.93∶1 and 9.75∶1 on hover. No test comment was sent. |
| Read a Scion group conversation · FLOW-04 | At 1440 × 920 the entire agent response, including its last line, appeared without a toggle. The long human message expanded and collapsed. No chat code changed. |

### 2026-12-30 · [Review 108](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/reviews/108) follow-up

Compared `140eab94` with local fixes in Chrome 159 at 100% zoom using Demo fixtures. Reproduced the seven reports in English dark mode and checked the fixes in English dark and Chinese light modes.

| Task | Browser result |
| --- | --- |
| Start a task · LAY-01, FORM-04 | With the sidebar collapsed, choose an agent with run mode and recording, then type a draft. At 390 × 844 with touch emulation the start button moved from x=423–455 to x=314–358. All toolbar targets measured 44 × 44. Checked control hit points at 320, 360, 480, 768 and 960 px and cleared the draft. |
| Drive · LAY-01, LAY-04, FLOW-04 | At 390 × 760 tapping the file menu level with the launcher opened chat before the fix. It now opens the file menu and Escape closes it. Mouse checks also passed at 390, 540, 820 and 960 px. |
| Read messages · LAY-02, TXT-04, LOC-02, FORM-03 | At 1260 × 800 the first line of a 100-line message stayed at y=198 on expansion. Tab revealed the line 75 link in the direct chat and in a 1440 × 900 group thread. Eight lines fit at 192 px. Nine short lines showed the full localized button. Run `/tests/browser/long-message.html` on the app dev server for the boundary check. |
| Sidebar · LAY-02, FORM-03 | At 1280 × 760 the title retained its 75 px width. The version truncated with an ellipsis and keyboard focus revealed the complete build identifier. |

These checks cover local layout and navigation. No physical touch device, screen reader or live task submission was tested.

### 2026-12-30 · UI scope review

The [current checklist](../../ux/csgclaw-ui-v1.2-checklist.zh.md) supersedes the earlier behavior checks and pixel counts below. The application retains the original flat conversation list, task examples, team selection and notification route. Chrome 159 checks of the same 15 entries at all three sizes found no document overflow or violations of the sampled accessibility rules. Some contrast checks require manual review. The notification entry showed the empty state with these fixtures.

#### Follow-up verification on `c2d32e01` with local UI changes

| Scope | Observed result |
| --- | --- |
| LAY / TXT / LOC | Chrome 159 at 100% with mock data. All 15 entries passed the width check in Chinese light mode at 1440 × 900 and English dark mode at 960 × 760 and 390 × 844. At 390 px the toolbar wraps and the full 90 px English collaboration label fits. |
| FORM | Connector field borders measured about 4.12∶1 in light mode and 4.27∶1 in dark mode. UI Lab preserved edits during theme changes. The file tabs and two model pickers passed the sampled axe checks when open. Escape restored focus to both picker triggers. |
| FLOW | With no stored preference, the app starts dark. An explicit system choice resolves after React mounts. Electron 43.2.0 passed focus return, resize, maximize and reopen checks. A delayed mock share disabled Cancel until failure and sent one request. |
| Open checks | No real screen sharing, physical touch or screen reader test. Timestamp and resize handle hit areas require manual verification. The 45 entry checks cover 26 axe rules. Other states, gradients and other native platforms remain outside this pass. |

### 2026-12-29 · v1.2 batch 10.4 (historical)

Revision `c2d32e01` plus local changes. [Batch records](../../ux/csgclaw-ui-v1.2-checklist.zh.md#batch-10) contain the task checks and exceptions. No published review is attached. Chrome 159 on macOS, default mock user, 100% zoom. The app used local Demo fixtures. Writes and session stream responses were simulated.

The inventory found 15 page directories, 4 HTML entries, 64 business and 22 library component directories, and 1,227 file records. The 15 rows below cover 14 live page owners and one unused wrapper. The team detail was exercised through AgentOverviewPage. The workspace and its start view share a route. Settings is an overlay. Aliases do not increase the count.

**LAY-01 route checks.** Checked the desktop entry in Chinese light at 1440 × 900 and the English dark entry at 960 × 760 and 390 × 844. No document-level horizontal overflow was observed. RGB counts below compare the desktop viewport to Demo, including changing data and text. The last two counts show changed RGB pixels against Demo and against the same local build before 10.4. A change in the version label accounts for 177 pixels on multiple pages. The result column describes the specific observation. Earlier batch numbers refer to task evidence, including failure and recovery tests. Whole-site approval remains open.

| Directory | Entry and task | Browser result and exceptions | vs Demo | vs before | Follow-up |
| --- | --- | --- | ---: | ---: | --- |
| WorkspacePage | /new, collapse and expand navigation | Passed. Sidebar returned to the expanded state. See 04. | 0 | 0 | #36 |
| StartTaskPage | /new, check prompt and working directory | Passed. Composer and project actions visible. See 07.1 for simulated submission. | 177 | 177 | #36 |
| ConversationPage | /dms/room-dm-dev, history and composer | The two room tools now have distinct keys. No duplicate key in the repeat run. The stream cursor follows the final line. History, timing and actions still differ. See 05–06. | 47,638 | 157,030 | #36 |
| TasksPage | /scheduled-tasks, inspect selected task and runs | Passed entry check. Header and actions differ. See 07.2. | 3,735 | 178 | #36 |
| SessionDemoPage | /session-demo?session=session-test, reuse, new, send and retry | Passed with mocked SSE. Placeholder and glyph differences remain. See 10.1. | 1,405 | 0 | #36 |
| AgentOverviewPage | /agents, list, filters and detail area | Passed entry check. Tab and record counts differ. See 07.4. | 737 | 177 | #37 |
| AgentPage | /notifications, selected bot | Actual records shown. Demo showed an empty state for this entry. See 08.5. | 510,467 | 177 | #37 |
| HumanPage | /humans/user-admin, profile and channel information | Passed entry check. See 08.3 for cancel and retry. | 560 | 177 | #37 |
| TeamPage | /teams/team-product, inspect members | No direct route. AgentOverviewPage renders TeamDetailPane. Save as template is retained. The description has a larger hit area. See 08.4. | 24,158 | 177 | #37 |
| AppsPage | /connectors, application and tool connectors | Search, filtering and Escape passed. Icon and text have 8 px clearance. Demo overlaps the label and offers additional Feishu setup. See 09.1. | 100,971 | 3,362 | #38 |
| HubPage | /resources, template market | Passed entry check. See 09.1–03 for search, resource details, updates and publishing. | 406 | 177 | #38 |
| DrivePage | /drive?dir=报告, folder and file list | Rendered. Selection, checkboxes and sorting targets checked. Mount and transfer controls retained. See 09.4. | 23,137 | 552 | #38 |
| SettingsPage | /settings, account and cancel | Opened /?dialog=settings. Tab stayed in the dialog and Escape dismissed it. See 08.1. | 3,480 | 703 | #39 |
| ModelProviderPage | /models/opencsg, defaults and providers | Passed entry check. Long provider names truncate in narrow lists. See 08.2. | 5,212 | 177 | #39 |
| ComputerPage | /computer, machine and runtime status | Overview rendered. The runtime installation prompt is retained. Device access and installation were not exercised. See 09.5. | 24,471 | 177 | #39 |

### Standalone and shared surfaces · #40

| Surface | Evidence | Open scope |
| --- | --- | --- |
| index.html and bootstrap | Both themes loaded. Document bootstrap CSP hash test passed. | Error-boundary fault injection was outside this walkthrough. |
| public/onboarding-guide/guide.html | All ten steps and cover checked at 960 × 760. Embedded Home, End, arrow keys and Escape passed. The original cover matched Demo. The final version darkens low-contrast text and constrains the first illustration to the available width. | The guide keeps its fixed paper palette. Narrow navigation uses a scrollable step rail. |
| public/html-preview.html | Custom text color survived sandbox rendering. The frame refresh and delivery tests passed. | Only the host owns layout around the document. |
| ui-lab.html and shared controls | Verified real focus, disabled and invalid input, theme and language switching, pending action, long switch label and production typography. | The interactive fields use production sizes. Historical Figma references differ. |
| Desktop shell | macOS Electron 43.2.0. The built WindowManager, preload and IPC used an isolated profile and a mock web server. Checked 1440 × 920, 980 × 680, maximize and restore, hide and reopen, light and dark, Tab and settings dismissal. Escape restored the task input. All 226 desktop tests passed. | No live sidecar, update, native permission prompt, signed installer or Windows/Linux GUI run. |

### Accessibility and regression evidence

- Chrome 159 with axe-core 4.10.3. The 15 entries in each of the three viewport runs had no page errors, no document width overflow and no reported violations in 26 selected rules. These cover accessible names, roles, relationships, contrast, keyboard scrolling, target spacing and document metadata. The standalone guide and UI Lab were checked separately. This sample excludes hidden controls and is not a WCAG certification.
- The hit test sampled visible enabled controls, checked the center and probed the extended hit area of smaller targets. No misses at 24 px with a mouse or 44 px with coarse pointer emulation in the final entry samples. The check does not guarantee every control in every scroll position. A physical touchscreen and a screen reader were not exercised.
- Tab was sampled four times at each entry. On the human profile the sequence reached the browser after the launcher and returned on the next Tab. Fourteen successive Tabs stayed inside settings at each width. In direct messages the timeline moved from 1 to 7 with Home and End. ArrowRight scrolled an overflowing code block by 40 px. A unit test covers removing the tab stop after resize.
- Axe left some text over gradients, pseudo-elements and overlays for manual review. Focus guards and the inactive page under settings were checked by tabbing. Contrast checks on version, connection and drive selection text now pass. The connector input is initially unfocused. Its single focus shadow clears after Tab. With increased contrast the light and dark border ratios are 6.43 and 7.97. The default Demo border is about 1.40 and 1.52 against its field. The follow-up above supersedes these field measurements.
- The 10.4 edits affect presentation, React element identity, ARIA and keyboard access. The earlier changes to event delivery, room grouping, draft and read state, runtime installation and the server bootstrap hash were reverted. The focused desktop security tests passed. See the [checklist](../../ux/csgclaw-ui-v1.2-checklist.zh.md#batch-10) for test failures and limitations.

### Review status · #41

The reproducible scan found 968 advisory candidates across 1,227 file records. There were 282 color, 223 native control, 308 font-size and 155 radius findings. The standalone guide accounted for 463. No private-import, Radix or switch findings were reported. The registry found 65 public controls, including six with checked metadata examples. The 59 remaining entries are discoverable without examples.

All 15 page directories have an entry result. The inventory emits `manual: "unverified"` for newly discovered files and does not import this register. No file was bulk-approved. The [requirements review](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/486) still needs disposition of visual differences, native coverage, contrast and target sizes. Scanner status stays independent of browser evidence. The issue numbers in the tables above refer to the existing Epic 26 tracking plan. These references do not imply that a reviewer has accepted an exception.

## Reproduce the inventory

Run from the repository root with Node.js 22.13 or later.

```sh
node web/packages/app/scripts/design/inventory.mjs > /tmp/design-inventory.json
node --test web/packages/app/scripts/design/inventory.checks.mjs
```

Record the checkout revision and any local changes with the report. Compare the page and HTML lists against the table and inspect the router for aliases, redirects and overlays. File records include business and library component directories, UI Lab and theme definitions. Tests, fixtures, declarations and generated bundles are excluded.

The [initial report and standalone scanner](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/issues/27) include 39 route records, 60 business and 21 library component directories, and 1,120 files. The prototype reported 629 color and 198 native control candidates. These are historical findings for manual review. The inventory command only discovers files. [Issue 29](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/issues/29) tracks the separate rule engine and its updated counts.
