# CSGClaw 前端改造与验收清单 v1.2

适用于 [#415](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/415) 聊天体验与界面治理和 [#472](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/472) 全站前端设计规范落地。共 10 批、48 项任务。文件路径以本地版本 `516e8f2c` 为基准。本文用于拆分任务和记录验收，所有复选框初始均为待验证。

设计依据为 [v1.2 设计系统与体验规范](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw-demo/blob/main/docs/ui-ux/CSGClaw设计系统与体验规范-v1.2.md) 和 [样式改造与落地清单](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw-demo/blob/main/docs/ui-ux/CSGClaw设计系统与体验规范-v1.2-样式改造与落地清单.md)。实施前阅读 [web/DESIGN.md](../../web/DESIGN.md)、[development.md](../tech/web/development.md)、[interaction-design.md](../tech/web/interaction-design.md) 和 [ui-components.md](../tech/web/ui-components.md)。具体组件接口以正式仓公开导出为准。

## 2026-12-30 · #415 范围复核

以 `c2d32e01` 的行为为准。已重读议题正文、11 条评论及两份 v1.2 规范。Demo 用于对照样式与交互。下面各批次中的截图差异、测试数量和操作记录是当时的结果，涉及已撤回实现的结论以本节为准。复选框留空表示原验收条件仍需复测或超出本次范围。

| 范围 | 当前约束与复测 |
| --- | --- |
| 工作区与任务 | 使用原有会话列表、查询、分页、草稿、仓库和目录选择逻辑。任务示例默认可见。没有新建项目、项目分组、已读存储或额外任务状态。Chrome 验证侧栏筛选、键盘打开行菜单和 Esc 关闭，路由保持不变。 |
| 消息与执行 | 恢复原始命令解析、发送、队列、工作状态和事件流。保留排版、长消息折叠与进度文案。中文与英文逗号后输入 @ 均出现候选，邮箱不触发。原始斜杠命令替换用例仍失败。 |
| 成员与资源 | 恢复团队成员选择、通知路由、简介保存、运行时安装、技能上传、附件解析和电脑窗口选择。原始通知入口在本次模拟数据下为空态。 |
| 主题与控件 | 按原版本默认深色。仅手选跟随系统时在 React 挂载后读取系统主题。首屏脚本和服务端 CSP 哈希均与基线相同。连接器搜索框初始无焦点，聚焦时仅显示一层阴影，Tab 移出后恢复。 |
| 浏览器与桌面 | Chrome 159，100% 缩放，中文浅色 1440 × 900、英文深色 960 × 760 和 390 × 844 触屏模拟。15 个入口共 45 组，未见整页横向溢出、未捕获的页面异常或抽检的 26 条 axe 规则违规。Electron 43.2.0 使用独立配置和模拟服务，默认深色、设置 Esc 返回输入区、窗口缩放、最大化和隐藏重开通过。 |
| 自动检查 | 本次前端定向 16 个文件 359 项通过，全量 4,254 项通过、1 项失败。应用和组件库类型检查、临时生产构建、设计工具 18 项、注册表及服务端首屏脚本哈希与安全头专项通过。设计扫描列出 955 项供人工复核。 |
| 原版同样失败 | `tests/models/composer.test.ts:338` 中光标在命令标签后时无法替换，已在干净的 `c2d32e01` 上复现。应用 `pnpm check` 有 3 条已有警告，在 12 个未修改文件的格式检查处中断。历史 Go 全量测试中两项失败见第十批记录，本轮仅复测相关服务端专项。 |

### 本轮 UI 修复验收

以下结果覆盖同名历史记录。未新增业务入口，未调整发送、授权、共享请求、队列、文件传输或保存流程。

- [x] **共享弹窗**　[组件测试](../../web/packages/app/tests/components/ComputerUseDialog.test.tsx)用延迟响应验证，提交期间「取消」禁用，点击不关窗，失败后可关闭。只发出一次共享请求。关闭弹窗不会撤销已发出的请求。
- [x] **协作标题**　[标题组件](../../web/packages/app/src/components/business/ConversationPane/ConversationHeader.tsx)恢复可见模式和实验标识。组件测试覆盖自主和按需协作。浏览器中 390 px 宽的英文主持模式文字从被挤到 0 px 恢复为完整的 90 px。窄窗工具栏换行，常规宽度保留单行标题。
- [x] **主题与边框**　浅色系统上实测无偏好、异常值均进入深色，手选浅色、深色与跟随系统均生效。连接器搜索框默认边框对比度从浅色约 1.40∶1、深色约 1.52∶1 提高至约 4.12∶1、4.27∶1。UI Lab 切换明暗保留输入，聚焦阴影分别为 2 px、1 px。
- [x] **弹层与侧栏**　文件侧栏标签与关闭按钮的辅助语义分开。智能体模型下拉框及任务模型搜索框复测未再报 `aria-required-children`、`aria-hidden-focus` 和 `scrollable-region-focusable`，Esc 后焦点返回原触发器。
- [x] **样式清理**　删除智能体模型分组、管理者徽标、模型余额、任务详情与用户菜单中无引用的样式，保留实际渲染的控件和选项。
- [ ] **未签收范围**　未操作真实桌面共享权限，未覆盖实体触屏、读屏器和其他系统安装包。自动检查不能证明整站所有状态达标。文件面板 10 px 拖拽区、时间提示热区与复杂背景对比度仍需人工核验。

## 使用方法

1. 按编号认领任务。每项列出主要改动位置和需要检查的使用方，按实际差异选改。标有「回归」的项目先复测，已有行为符合标准即可登记通过。
2. 先走通「新建任务 → 输入并发送 → 阅读回复 → 查看进度 → 打开文件」这条路径。[#415](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/415) 的首批范围建议为 01–06，07–09 按业务域推进。批次 10 的工具和文档随各批更新，最后汇总验收。
3. [#472](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/472) 要求 [#478](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/478) 公共组件方案与 [#481](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/481) 检查规则校准均通过后，才启动 [#482](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/482) 至 [#486](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/486) 的全量页面整改。此前可盘点、验证样例并跟进 [#415](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/415) 已有缺陷。批次为建议顺序，不改变已有议题的依赖和排期。
4. 按本项标准和文末适用的通用要求验收，在批次下记录本地验证结果后勾选。未验证或未通过的项目保留空框。提交 Review 时，将验证范围、证据和遗留问题同步到对应议题。

| 优先级 | 批次 | 范围 | 主要依赖 |
| --- | --- | --- | --- |
| P0 | [01](#batch-01) | 主题、字体、全局样式 | 核对设计值和旧变量使用方 |
| P1 | [02](#batch-02) | 基础控件 | 01 |
| P1 | [03](#batch-03) | 弹层、反馈 | 01、02 |
| P1 | [04](#batch-04) | 工作区与侧栏 | 02、03 |
| P1 | [05](#batch-05) | 消息与 Markdown | 01、04 |
| P1 | [06](#batch-06) | 输入框、执行过程、队列 | 02、03、05 |
| P2 | [07](#batch-07) | 新建任务、任务管理、智能体 | 04、06 |
| P2 | [08](#batch-08) | 设置、模型、成员、团队与通知 | 03、07 |
| P2 | [09](#batch-09) | 资源中心、连接器、云盘与电脑 | 03、04，可与 08 并行 |
| P3 | [10](#batch-10) | 独立入口、规范与全站复测 | 01 起同步维护，09 后汇总 |

<a id="batch-01"></a>

## P0 · 01 全局设计变量与主题

对应 DS-BRAND、DS-COLOR、DS-TYPE、DS-SPACE、DS-RAD、DS-THEME、DS-MOTION。先保留旧语义别名，再分批迁移消费者。统一数据源是建议方案，也可以先用自动检查验证两套变量的映射。

- [x] **01.1 对齐应用和组件库的明暗主题**
  - 文件　[tokens.css](../../web/packages/app/src/shared/styles/tokens.css)、[theme.css](../../web/packages/csgclaw-ui/src/theme.css)、[ColorFoundations.tsx](../../web/packages/app/src/bootstrap/UiLab/ColorFoundations/ColorFoundations.tsx)
  - 验收　按 [评审 #108 的配色意见](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/reviews/108#comment-5950) 恢复蓝色品牌色阶，`--brand-500` 为 `#4D6AD6`。浅色主按钮用 `#3250BD` 配白字，深色用 `#99AFFF` 配 `#0E1B4E`。保留 Logo 和成功、在线状态的原有颜色。深色应用底为 `#0E1011`。同一控件在 UI Lab 与业务页的背景、文字、焦点和状态色一致。
  - [x] Chrome 159，100% 缩放，1260 × 800，使用 Demo 数据。本人消息气泡中 `@提及` 和 `/命令` 共用 `--message-own-token-text`，浅色对比度 7.89∶1，深色 6.76∶1。定时任务主按钮文字分别为 6.96∶1 和 7.73∶1。
- [x] **01.2 修正首次启动和主题切换**
  - 文件　[app/index.html](../../web/packages/app/index.html)、[theme.ts](../../web/packages/app/src/shared/theme/theme.ts)、[AppThemeSynchronizer.tsx](../../web/packages/app/src/bootstrap/AppThemeSynchronizer.tsx)、[AppearanceSection.tsx](../../web/packages/app/src/pages/SettingsPage/sections/AppearanceSection.tsx)
  - 验收　清空主题偏好后，无论系统明暗，默认深色启动。偏好值无效或存储受限时回退到深色。选择跟随系统时实时切换，手选主题刷新后仍保留。存储异常时页面可以启动。
- [x] **01.3 引入本地字体并收敛字阶**
  - 文件　[globals.css](../../web/packages/app/src/shared/styles/globals.css)、[tokens.css](../../web/packages/app/src/shared/styles/tokens.css)、[theme.css](../../web/packages/csgclaw-ui/src/theme.css)
  - 验收　通过 [fonts.css](../../web/packages/app/src/shared/styles/fonts.css) 和 [faces.css](../../web/packages/app/public/fonts/faces.css) 引用本地 Inter、Noto Sans SC、JetBrains Mono，WOFF2 和[对应许可](../../web/packages/app/public/fonts/NOTICE.md)随应用分发。离线打开中英混排与代码块，无字体请求失败或缺字。字号按 11、12、13、14、15、18、22、28 px 分级，字重 400、500、600。
- [x] **01.4 统一间距、圆角、焦点与动效**
  - 文件　[tokens.css](../../web/packages/app/src/shared/styles/tokens.css)、[theme.css](../../web/packages/csgclaw-ui/src/theme.css)、[globals.css](../../web/packages/app/src/shared/styles/globals.css)、[LayoutFoundations.tsx](../../web/packages/app/src/bootstrap/UiLab/LayoutFoundations/LayoutFoundations.tsx)
  - 验收　常用间距 4、8、12、16、24、32、48 px，紧凑区按 DS-SPACE-01 例外处理。圆角统一为 6、8、12、16、999 px。Tab 焦点清晰，普通交互使用中性色，错误仍有明确提示。开启减少动态效果后动画不超过 100 ms。

**需确认的口径**　DS-TYPE-03 的禁用列表示例与字阶表中 15、18 px 有冲突。建议按字阶表保留对应标题角色，业务样式禁止直接写裸字号。消息正文先按 14/22 px 试排，在 05 用真实长回复确认，调整需记录设计结论。

**回归入口**　[theme.test.ts](../../web/packages/app/src/shared/theme/theme.test.ts)、[AppThemeSynchronizer.test.tsx](../../web/packages/app/src/bootstrap/AppThemeSynchronizer.test.tsx)、[ColorFoundations.test.tsx](../../web/packages/app/src/bootstrap/UiLab/ColorFoundations/ColorFoundations.test.tsx)、[LayoutFoundations.test.tsx](../../web/packages/app/src/bootstrap/UiLab/LayoutFoundations/LayoutFoundations.test.tsx)

### 批次 01 本地验收记录（2026-12-29）

基于 `516e8f2c` 工作区，在 Chrome 159、100% 缩放下检查 UI Lab 与 `/#/session-demo`，会话页使用模拟智能体列表。覆盖 1280×860、900×844、390×844 三种窗口和中英文界面。

| 项目 | 实测结果 |
| --- | --- |
| 01.1 | 应用和组件库的[主题变量一致性测试](../../web/packages/app/tests/components/ThemeTokens.test.ts)通过。两处主按钮的背景、文字和焦点样式一致，浅色和深色下文字对比度分别约为 5.19∶1、6.26∶1。 |
| 01.2 | 复验后以原版为准，无偏好时默认深色。明确选择 system 后，首屏先为深色，挂载后按系统偏好显示。系统切换时草稿保留，手选主题刷新后仍生效。禁用本地存储后可启动，会话仅保存在内存中。[首屏脚本测试](../../web/packages/app/tests/bootstrap/DocumentBootstrap.test.ts)、[会话页测试](../../web/packages/app/tests/components/SessionDemoPage.test.tsx)及服务端 CSP 哈希校验通过。 |
| 01.3 | 阻断外部网络后，从本地子路径加载构建产物，4 个 WOFF2 均加载成功。浏览器实际使用 Inter、Noto Sans SC 和 JetBrains Mono 渲染英文、中文及代码样例，引导页字体加载正常。 |
| 01.4 | 间距、圆角和字阶映射通过检查。Tab 焦点可见，Esc 关闭菜单后焦点恢复。减少动态效果时实测过渡和动画时长均为 1 ms。 |

- **手工回归**　LAY、TXT、LOC 在上述视口中通过，长文本未造成整页横向滚动。FORM、FLOW 覆盖键盘操作、主题切换、空态、加载和存储异常。未验证移动真机、原生桌面壳及真实后端任务流程。
- **定向检查**　34 个测试文件共 133 项通过，设计检查工具的 13 项测试通过。应用和组件库类型检查、改动范围的 ESLint 与 Prettier、Vite 生产构建和 `go test ./internal/server` 均通过。
- **全量检查**　前端 55 项失败集中在 FeedbackDialog、ChatSidePanel、DrivePage、composer 和 TurnProgress。Go 的 `TestDesktopPlanMCP` 和 `TestReleasePlatformsHaveCodexDownloadMappings` 失败。以上失败均在改造前复现。`app check` 停在本批范围外 12 个文件的格式检查，`design:check --all --summary` 列出 831 条待人工复核建议。以上勾选仅代表本批本地验收。

<a id="batch-02"></a>

## P1 · 02 基础控件

对应 DS-LAYOUT-04/06、DS-RAD、DS-IXD-06。按 [#478](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/478) 复用已公开的变体和尺寸，先在 UI Lab 对照，再选一个真实表单和一行工具栏验证。

- [x] **02.1 按钮、图标按钮与链接按钮**
  - 文件　[Button.tsx](../../web/packages/csgclaw-ui/src/components/Button/Button.tsx)、[Button.module.css](../../web/packages/csgclaw-ui/src/components/Button/Button.module.css)、[ButtonFoundations.tsx](../../web/packages/app/src/bootstrap/UiLab/ButtonFoundations/ButtonFoundations.tsx)
  - 验收　普通按钮 sm/md/lg/xl/2xl 的目标高度依次为 28/32/36/38/42 px，圆角 8 px。主次操作明确，危险按钮两种主题均为白字。加载中不能重复提交，纯图标有本地化可访问名称，键盘焦点可见。
- [x] **02.2 文本输入、下拉与搜索选择**
  - 文件　[FormControls.module.css](../../web/packages/csgclaw-ui/src/components/FormControls/FormControls.module.css)、[Select.module.css](../../web/packages/csgclaw-ui/src/components/Select/Select.module.css)、[Combobox.module.css](../../web/packages/csgclaw-ui/src/components/Combobox/Combobox.module.css)
  - 验收　单行输入和触发器从 md 44、sm 36 px 收紧至 32、28 px。同档同行控件高度差不超过 1 px。多行文本保留换行，选项过长可以查看，清空、无结果、禁用与校验错误可区分。
- [x] **02.3 勾选、切换与分段选择**
  - 文件　[Checkbox.module.css](../../web/packages/csgclaw-ui/src/components/Checkbox/Checkbox.module.css)、[Switch.module.css](../../web/packages/csgclaw-ui/src/components/Switch/Switch.module.css)、[SegmentedControl.module.css](../../web/packages/csgclaw-ui/src/components/SegmentedControl/SegmentedControl.module.css)
  - 验收　常规开关 40×22 px、滑块 18 px，分段控件默认高 32 px。键盘可切换，选中、焦点、禁用可区分，保存某一行时相邻行不跳动。
- [x] **02.4 卡片、状态、导航与空态**
  - 文件　[QuestionCard.module.css](../../web/packages/csgclaw-ui/src/components/QuestionCard/QuestionCard.module.css)、[MediaGeneration.module.css](../../web/packages/csgclaw-ui/src/components/MediaGeneration/MediaGeneration.module.css)、[StatusBadge.module.css](../../web/packages/csgclaw-ui/src/components/StatusBadge/StatusBadge.module.css)、[Breadcrumb.module.css](../../web/packages/csgclaw-ui/src/components/Breadcrumb/Breadcrumb.module.css)、[EmptyState.module.css](../../web/packages/csgclaw-ui/src/components/EmptyState/EmptyState.module.css)、[ConversationGlyph.module.css](../../web/packages/csgclaw-ui/src/components/ConversationGlyph.module.css)
  - 验收　选项卡片可辨识当前选项，生成中和失败有文字说明。徽标不单靠颜色表达状态，面包屑当前项可识别，空态入口可操作，加载失败不会显示成空列表。

**回归入口**　[Button.test.tsx](../../web/packages/app/tests/components/Button.test.tsx)、[LinkButton.test.tsx](../../web/packages/app/tests/components/LinkButton.test.tsx)、[ButtonFoundations.test.tsx](../../web/packages/app/src/bootstrap/UiLab/ButtonFoundations/ButtonFoundations.test.tsx)、[UiStyles.test.tsx](../../web/packages/app/tests/components/UiStyles.test.tsx)

### 批次 02 本地验收记录（2026-12-29）

基于 `c2d32e01` 和批次 01 的工作区改动。在 Chrome 159、100% 缩放下验证 UI Lab，并在本地预览中挂载实际的[模型上下文表单](../../web/packages/app/src/components/business/ModelProviderSettings/ModelMetadataFields.tsx)和[已安装技能工具栏](../../web/packages/app/src/pages/SettingsPage/sections/InstalledSkillLibrary/InstalledSkillLibrary.tsx)。覆盖 1280×860、900×844、390×844 窗口、中英文和明暗主题。表单保存、技能列表请求和开关保存使用本地模拟数据。

| 项目 | 复测操作与结果 |
| --- | --- |
| 02.1 | 在 UI Lab 的 `#secondary-gray` 切换主题，对比普通、图标、加载、禁用及导航按钮。五档高度实测 28/32/36/38/42 px，圆角 8 px。主次、危险按钮同档对齐，实心危险按钮在两种主题下均为白字。图标按钮有本地化名称，加载时阻止再次触发。Tab 聚焦文字链接有可见焦点环。 |
| 02.2 | 模型上下文表单的输入和单位选择均高 32 px，技能库筛选与操作按钮均高 28 px，同行高度差 0 px。输入负值有可访问的校验说明，改为 128 K 后提交成功，重开后取消保留原值。多行文本保留换行。窄窗搜索长模型名可换行查看，清空、无匹配、禁用和错误状态可区分，Esc 关闭后焦点回到触发器。 |
| 02.3 | 常规开关实测 40 × 22 px，滑块 18 px，默认分段控件高 32 px。用空格切换勾选和开关，方向键移动分段焦点并用空格或 Enter 确认。禁用项不可选。双行开关示例中，首行保存前、保存中和完成后，第二行顶部均为 196 px。 |
| 02.4 | 提问卡片选中后有实心标记和可访问的选中状态。媒体生成有进度、失败文字和可用重试入口。明暗主题下状态徽标有文字，面包屑当前项有 `aria-current="page"`，折叠后链接仍可导航。UI Lab 空态可添加、取消和重置。技能库失败只提示错误并提供重试，重新加载成功且无数据时才显示空列表。 |

- **自动检查**　[基础控件交互](../../web/packages/app/tests/components/BasicControls.test.tsx)、[主题变量](../../web/packages/app/tests/components/ThemeTokens.test.ts)、[面包屑](../../web/packages/app/tests/components/Breadcrumb.test.tsx)、[模型表单](../../web/packages/app/src/components/business/ModelProviderSettings/ModelMetadataFields.test.tsx)、[技能库](../../web/packages/app/src/pages/SettingsPage/sections/InstalledSkillLibrary/InstalledSkillLibrary.test.tsx)及相关回归共 35 个文件、169 项通过。设计工具测试 13 项通过。应用和组件库类型检查、改动范围内应用代码的 ESLint 与 Prettier、Vite 生产构建通过。
- **全量检查**　前端 4167 项通过、55 项失败。以本批改造前代码复跑涉及的 5 个测试文件，失败名单一致。`app check` 中 ESLint 有 3 条警告，Prettier 在本批以外的 12 个文件报错。`design:check --all --summary` 有 834 条待复核建议，改造前后数量一致。`go test ./...` 仍有批次 01 已记录的 `TestDesktopPlanMCP` 和 `TestReleasePlatformsHaveCodexDownloadMappings` 两项失败。
- **边界**　LAY、TXT、LOC、FORM、FLOW 的上述样例通过。修复[媒体生成样例](../../web/packages/app/src/bootstrap/UiLab/MediaGenerationPreview.tsx)在 390 px 英文窗口中的横向溢出后，复测按钮、字段、选择、输入、空态、提问卡片和媒体生成 7 个区域，横向溢出均为 0 px。未验证移动真机触控、原生桌面壳、真实服务持久化和所有业务页的局部样式覆盖。后续批次按页面复测。

<a id="batch-03"></a>

## P1 · 03 弹层与反馈

对应 DS-ELEV、DS-FB、DS-IXD-09、DS-COPY。先补公共能力，保留现有重试、撤销及业务链接。

- [x] **03.1 弹窗、菜单与浮层**
  - 文件　[Dialog.module.css](../../web/packages/csgclaw-ui/src/components/Dialog/Dialog.module.css)、[Popover.module.css](../../web/packages/csgclaw-ui/src/components/Popover/Popover.module.css)、[DropdownMenu.module.css](../../web/packages/csgclaw-ui/src/components/DropdownMenu/DropdownMenu.module.css)、[Tooltip.module.css](../../web/packages/csgclaw-ui/src/components/Tooltip/Tooltip.module.css)、[Select.module.css](../../web/packages/csgclaw-ui/src/components/Select/Select.module.css)、[Combobox.module.css](../../web/packages/csgclaw-ui/src/components/Combobox/Combobox.module.css)
  - 验收　弹窗和抽屉圆角 16 px，普通浮层 12 px，菜单项和 Tooltip 8 px。明暗主题均不透底。窄窗边缘与嵌套弹窗中选项可达，Esc 逐层关闭并恢复焦点。
- [x] **03.2 新增 InlineNotice 并统一导出**
  - 文件　[csgclaw-ui/src/index.ts](../../web/packages/csgclaw-ui/src/index.ts)、[components/ui/index.ts](../../web/packages/app/src/components/ui/index.ts)、[DismissibleAlert.tsx](../../web/packages/csgclaw-ui/src/components/DismissibleAlert/DismissibleAlert.tsx)、[DismissibleAlert.module.css](../../web/packages/csgclaw-ui/src/components/DismissibleAlert/DismissibleAlert.module.css)
  - 验收　在 [InlineNotice](../../web/packages/csgclaw-ui/src/components/InlineNotice/) 新增 `InlineNotice.tsx`、`InlineNotice.module.css`、`index.ts`，配套 [InlineNotice.test.tsx](../../web/packages/app/tests/components/InlineNotice.test.tsx) 验证公共入口。应用经 `@/components/ui` 可用四种反馈。关闭后原状态不重现，更新 `messageKey` 后显示新提示，键盘可关闭。
- [x] **03.3 扩展顶部通知并回归桌面点击区域**
  - 文件　[GlobalNoticeContext.ts](../../web/packages/csgclaw-ui/src/components/GlobalNotice/GlobalNoticeContext.ts)、[GlobalNotice.tsx](../../web/packages/csgclaw-ui/src/components/GlobalNotice/GlobalNotice.tsx)、[GlobalNotice.module.css](../../web/packages/csgclaw-ui/src/components/GlobalNotice/GlobalNotice.module.css)、[DesktopChrome.module.css](../../web/packages/app/src/pages/WorkspacePage/components/DesktopChrome/DesktopChrome.module.css)
  - 验收　在 info、warning 基础上补 success、error。保留现有标题栏避让与不可拖拽区域。默认窗口、最大化和窄窗下点击关闭图标上半部及中心均有效，操作按钮只触发一次。关联 [#547](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/547)。
- [x] **03.4 统一行内错误及恢复操作**
  - 文件　[InlineError.tsx](../../web/packages/csgclaw-ui/src/components/InlineError/InlineError.tsx)、[InlineError.module.css](../../web/packages/csgclaw-ui/src/components/InlineError/InlineError.module.css)、[ErrorNotice.tsx](../../web/packages/app/src/components/business/ErrorNotice/ErrorNotice.tsx)、[AgentSaveError.tsx](../../web/packages/app/src/components/business/ProfileControls/AgentSaveError.tsx)、[ComposerDraftSaveNotice.module.css](../../web/packages/app/src/components/business/ComposerDraftSaveNotice/ComposerDraftSaveNotice.module.css)
  - 验收　保存失败时保留输入、重试与充值入口。关闭错误块后再次失败可重现。字段级校验仍与对应字段关联，关闭提示不清除错误状态。错误用 danger，警告用 warning。
- [x] **03.5 对齐业务提示与反馈表单**
  - 文件　[AuthLoginNotice.module.css](../../web/packages/app/src/pages/WorkspacePage/components/AuthLoginNotice/AuthLoginNotice.module.css)、[OutdatedDataNotice.module.css](../../web/packages/app/src/pages/WorkspacePage/components/OutdatedDataNotice/OutdatedDataNotice.module.css)、[ManagerSetupNotice.module.css](../../web/packages/app/src/pages/WorkspacePage/components/ManagerSetupNotice/ManagerSetupNotice.module.css)、[FeedbackDialog.module.css](../../web/packages/app/src/components/business/Feedback/FeedbackDialog.module.css)
  - 验收　登录、数据过期与初始化提示不互相遮挡，关闭提示后仍可找到必要操作。反馈提交成功有确认，失败保留内容，可重新提交。

**回归入口**　[Dialog.test.tsx](../../web/packages/app/tests/components/Dialog.test.tsx)、[GlobalNotice.test.tsx](../../web/packages/app/tests/components/GlobalNotice.test.tsx)、[FeedbackDialog.test.tsx](../../web/packages/app/tests/components/FeedbackDialog.test.tsx)、[DesignGuide.test.tsx](../../web/packages/app/tests/components/DesignGuide.test.tsx)

### 批次 03 本地验收记录（2026-12-29）

基于 `c2d32e01` 和批次 01、02 的工作区改动。用 Playwright 验证 UI Lab 和本地挂载的业务组件，使用模拟工作区数据和反馈回执。未向外部服务提交工单。

| 项目 | 复测操作与结果 |
| --- | --- |
| 03.1 | 在 [UI Lab](../../web/packages/app/src/bootstrap/UiLab/UiLab.tsx) 的 `#dialogs-and-empty` 中以 390 × 650 打开嵌套选择，搜索并添加 Model 180。分两次按 Esc，焦点先回选择框，再回打开按钮。360 × 530 右下角长菜单用 End 和 Enter 可选末项。实测弹窗 16 px、列表和菜单 12 px、菜单项和 Tooltip 8 px。将智能体概览、详情和云盘预览的抽屉样式分别挂载到公共弹窗，390 和 1280 px 下均为 16 px，明暗主题背景均不透明。 |
| 03.2 | 四种提示均可从 `@/components/ui` 引入。Tab 和 Enter 可关闭提示，同一键重新渲染保持隐藏，新键配相同文案可再次显示。应用入口已有通配导出。测试放在应用的 `tests/components`，可覆盖实际入口，同时避免组件库将测试和 Vitest 依赖带入发布源码与类型声明。 |
| 03.3 | 用 Electron 44.8.0 的独立窗口加载 [DesktopChrome](../../web/packages/app/src/pages/WorkspacePage/components/DesktopChrome/DesktopChrome.tsx)，模拟桌面桥接。默认 1440 × 920、最大化 1920 × 972、最小 980 × 680 下标题栏均为 48 px。各窗口分别点击关闭按钮上沿内 3 px、中心和撤销，9 次均命中，撤销每次仅执行一次。撤销失败时新错误通知保留。 |
| 03.4 | [字段和草稿测试](../../web/packages/app/tests/components/InlineNotice.test.tsx)验证关闭后输入、校验关联与无效状态保留，重试和关闭回调互不触发。[智能体保存测试](../../web/packages/app/tests/components/AgentActions.test.tsx)验证充值入口。提交错误用 danger，附件与草稿存储警告用 warning。 |
| 03.5 | [工作区通知容器](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceOverlays/WorkspaceOverlays.module.css)将登录和旧数据提示纵向排列，980 px 下与顶部通知相隔 32 px，390 px 下移至底部。两种宽度的样例中均未遮住 manager 初始化操作。点“稍后再说”不影响从智能体列表配置。反馈失败后保留描述，关闭错误后焦点回到描述框，再次失败可见，重试成功后中英文均显示带前缀和前导零的工单编号。 |

- **自动检查**　定向 Vitest 48 个文件、464 项通过，设计工具测试 13 项通过。应用与组件库类型检查、生产构建、组件库声明生成及本批应用文件的 ESLint 和 Prettier 检查通过。
- **全量检查**　前端 4179 项通过、50 项失败。与批次 02 逐项比对，反馈表单原有的 5 项失败已通过，其余失败名单一致，分布为 DrivePage 39 项、TurnProgress 8 项、ChatSidePanel 2 项、composer 1 项。`app check` 仍有 3 条 ESLint 警告，因本批之外 12 个文件的格式问题中断。设计扫描有 829 项待复核。`go test ./...` 仍有 `TestDesktopPlanMCP` 和 `TestReleasePlatformsHaveCodexDownloadMappings` 两项失败。
- **边界**　桌面测试使用本机缓存版本，未验证项目锁定的 Electron 43.2.0 打包应用。抽屉检查覆盖样式和视口适配，未覆盖云盘全部业务操作、移动真机或真实反馈服务。

<a id="batch-04"></a>

## P1 · 04 工作区、侧栏与文件面板

关联 [#482](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/482)、[#494](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/494)、[#495](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/495)。以 [WorkspacePage.tsx](../../web/packages/app/src/pages/WorkspacePage/WorkspacePage.tsx) 为入口，分别打开直聊、协作空间和任务工作区。对应 DS-LAYOUT-01 至 05、07。

> **验收口径**　按本批要求，以本机同级目录 `csgclaw-demo` 的实际界面为准。保留下方原始规格供追溯。04.1、04.2 和 04.4 的尺寸冲突以验收记录中的实测值为准。勾选范围仅覆盖本批列出的界面和行为。

- [x] **04.1 同步侧栏宽度与面板分隔线**
  - 文件　[WorkspaceLayout.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceLayout/WorkspaceLayout.module.css)、[sidebarDimensions.ts](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceLayout/sidebarDimensions.ts)、[WorkspaceMainPanel.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceMainPanel/WorkspaceMainPanel.module.css)、[ChatPanel.module.css](../../web/packages/app/src/components/business/ConversationPane/ChatPanel.module.css)
  - 验收　折叠宽度在 CSS 与布局计算中均从 80 改为 64 px。展开、折叠、拖拽后没有残余空槽，相邻面板只留一条 1 px 分隔线。左右拖拽热区宽 10 px，激活线宽 2 px，经过吸顶内容仍能拖动。
- [x] **04.2 整理侧栏标题与导航密度**
  - 文件　[WorkspaceSidebar.tsx](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/WorkspaceSidebar.tsx)、[WorkspaceSidebar.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/WorkspaceSidebar.module.css)、[WorkspaceSidebarBrand.tsx](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/WorkspaceSidebarBrand.tsx)、[SidebarHeader.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/SidebarHeader.module.css)、[SidebarRailControlButton.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/SidebarRailControlButton.module.css)、[TaskWorkspaceSidebar.module.css](../../web/packages/app/src/pages/WorkspacePage/components/TaskWorkspaceSidebar/TaskWorkspaceSidebar.module.css)
  - 验收　展开显示 CSGClaw 文字，折叠显示 LogoMark。导航行 34 px，会话行 36 px，搜索框 32 px，折叠态导航按钮 36×36 px、相邻中心距 40 px。长名称和未读数不会挤掉行操作。
- [x] **04.3 统一列表行、标签页与用户菜单**
  - 文件　[WorkspaceRows.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceRows/WorkspaceRows.module.css)、[WorkspaceTabBar.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/WorkspaceTabBar.module.css)、[WorkspaceTabPanels.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceSidebar/WorkspaceTabPanels.module.css)、[WorkspaceUserMenu.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceUserMenu/WorkspaceUserMenu.module.css)
  - 验收　鼠标、Tab 和键盘均能打开行操作菜单。点更多操作不会误进会话，选中行与悬停行可区分，用户菜单在短窗中可滚动并关闭。
- [x] **04.4 对齐会话头、右侧栏和文件预览**
  - 文件　[PanelHeader.module.css](../../web/packages/csgclaw-ui/src/components/PanelHeader/PanelHeader.module.css)、[ConversationHeader.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationHeader.module.css)、[ChatSidePanel.module.css](../../web/packages/app/src/components/business/ChatSidePanel/ChatSidePanel.module.css)、[DocumentPreviewPanel.module.css](../../web/packages/app/src/components/business/DocumentPreviewPanel/DocumentPreviewPanel.module.css)、[DocumentPreviewPanel.css](../../web/packages/app/src/components/business/DocumentPreviewPanel/DocumentPreviewPanel.css)、[ConversationThreads.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationThreads.module.css)
  - 验收　常规宽度下会话与右栏标题区同高 58 px，窄窗协作模式允许工具栏换行，Tab 高 36 px，同行操作按钮 32 px。切换文件、浏览器和线程后头部无跳动。窄窗浮层可返回，关闭按钮始终可达。
- [x] **04.5 统一文件树和文件类型图标**
  - 文件　[FileTypeIcon.tsx](../../web/packages/app/src/components/business/FileTypeIcon/FileTypeIcon.tsx)、[FileTypeIcon.module.css](../../web/packages/app/src/components/business/FileTypeIcon/FileTypeIcon.module.css)、[WorkspaceFileTree.css](../../web/packages/app/src/components/business/WorkspaceFileTree/WorkspaceFileTree.css)、[WorkspaceFileTree.module.css](../../web/packages/app/src/components/business/WorkspaceFileTree/WorkspaceFileTree.module.css)、[WorkspaceFilePreview.module.css](../../web/packages/app/src/components/business/WorkspaceFileTree/WorkspaceFilePreview.module.css)、[AgentBrowserTab.module.css](../../web/packages/app/src/components/business/AgentBrowserTab/AgentBrowserTab.module.css)
  - 验收　文件与文件夹使用中性 Lucide 图标和 32 px 容器，未知类型有回退。用文档、图片、压缩包和长路径验证附件、树、预览及云盘。文件打开、下载行为保持一致。
- [x] **04.6 对齐成员、任务侧栏与悬浮窗口**
  - 文件　[RoomMembersPanel.module.css](../../web/packages/app/src/components/business/RoomMembersPanel/RoomMembersPanel.module.css)、[RoomTaskPanel.module.css](../../web/packages/app/src/components/business/ConversationWorkspace/RoomTaskPanel/RoomTaskPanel.module.css)、[RoomTaskBoard.module.css](../../web/packages/app/src/components/business/ConversationWorkspace/RoomTaskPanel/RoomTaskBoard.module.css)、[FloatingChat.module.css](../../web/packages/app/src/pages/WorkspacePage/components/FloatingChat/FloatingChat.module.css)、[WorkspaceModals.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/WorkspaceModals.css)、[ModalNativeControls.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/styles/ModalNativeControls.css)、[SharedControls.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/styles/SharedControls.css)
  - 验收　成员和任务状态可读，悬浮聊天在窄窗可输入、发送和关闭。打开全局弹窗后无重复遮罩，滚动表单时提交和关闭入口可达。

**回归入口**　[sidebarDimensions.test.ts](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceLayout/sidebarDimensions.test.ts)、[WorkspaceLayoutDimensions.test.ts](../../web/packages/app/tests/components/WorkspaceLayoutDimensions.test.ts)、[WorkspaceSidebar.test.tsx](../../web/packages/app/tests/components/WorkspaceSidebar.test.tsx)、[FileTypeIcon.test.tsx](../../web/packages/app/tests/components/FileTypeIcon.test.tsx)

### 批次 04 本地验收记录（2026-12-29）

基于 `c2d32e01` 和前 3 批工作区改动。用 Playwright 和 Chrome 159 对照本地 Demo，两个页面使用同一份模拟数据。1440 × 900 下分别截取展开侧栏、折叠栏、直聊与协作空间标题区和文件面板，以 RGB 逐像素比较。消息正文和输入框归批次 05、06，未计入本次比对。

| 项目 | 复测操作与结果 |
| --- | --- |
| 04.1 | 展开侧栏宽 288 px，折叠后为 64 px。两侧分隔线各 1 px，激活线 2 px。左侧拖拽热区按 Demo 取 24 px，右侧 10 px。打开预览后两侧均可拖动，折叠和展开无空槽。 |
| 04.2 | 展开显示 CSGClaw 与版本，折叠显示 LogoMark。保留原会话列表，折叠热区与导航按钮同步，触屏下为 44 px。 |
| 04.3 | 会话行保留原筛选与更多菜单。键盘打开和 Esc 关闭后仍在原页面。 |
| 04.4 | 直聊、协作空间顶部各 1440 × 59 px 的截图与 Demo 差异均为 0。标题区实测 58 px，文件、浏览器、话题切换无跳动。右栏标签外框 34 px，内部按钮 32 px，右栏工具按钮 28 px，会话工具按钮 36 px，设置按钮 32 px。390 px 下可收起右栏返回会话。 |
| 04.5 | 文件面板顶部 497 × 638 px 与 Demo 差异为 0。目录、文档、图片、压缩包和未知类型使用 32 px 中性图标。长 ZIP 文件名可截断，面板内容宽度与可见宽度均为 495 px。预览、附件、云盘搜索定位、直接下载和文件夹 ZIP 下载定向测试通过。 |
| 04.6 | 390 × 690 下成员列表滚动 498 px 后，关闭按钮和底部取消、邀请按钮仍在视口内。任务看板可读。390 × 780 下悬浮聊天输入、模拟发送一次、清空和关闭均通过。另测英文深色模式，390 px 宽下页面无横向溢出。 |

- **保留实现**　[任务会话列表样式](../../web/packages/app/src/components/business/TaskConversationList/TaskConversationList.module.css)和[任务侧栏](../../web/packages/app/src/pages/WorkspacePage/components/TaskWorkspaceSidebar/TaskWorkspaceSidebar.tsx)。
- **自动检查**　定向 Vitest 57 个文件 696 项，另测云盘 6 项，共 702 项通过。设计工具测试 13 项、应用类型检查、生产构建、本批文件 ESLint 和 Prettier 均通过。构建使用临时目录，未更新内嵌静态资源。
- **全量检查**　前端 4197 项通过、48 项失败。与批次 03 逐项对比，ChatSidePanel 隐藏文件的 2 项已通过，其余失败均为原有项，涉及 DrivePage 39 项、TurnProgress 8 项、composer 1 项。之后新增的弹窗焦点用例已随定向测试通过。`pnpm check` 有 2 条 ESLint 警告，在批次外 12 个文件的格式检查处中断。设计扫描 735 项待复核。`go test ./...` 仍有 `TestDesktopPlanMCP` 和 `TestReleasePlatformsHaveCodexDownloadMappings` 两项失败。
- **边界**　会话数据、用户隔离与加载方式沿用正式项目。

<a id="batch-05"></a>

## P1 · 05 消息与 Markdown 阅读体验

关联 [#545](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/545)、[#546](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/546)。[ConversationPage.tsx](../../web/packages/app/src/pages/ConversationPage/ConversationPage.tsx) 通过 [ConversationView.tsx](../../web/packages/app/src/components/business/ConversationWorkspace/ConversationView/ConversationView.tsx) 组装会话。使用同一段历史纯文本、[#545](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/545) 的 A32/B32 原始回复和一段流式 Markdown，对照直聊、群聊和子线程。固定窗口宽度与缩放再拍前后截图。

- [x] **05.1 统一气泡与列表节奏**
  - 文件　[ConversationPane.css](../../web/packages/app/src/components/business/ConversationPane/ConversationPane.css)、[ConversationPane.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationPane.module.css)、[ConversationMessageList.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationMessageList.module.css)、[MessageLayout.module.css](../../web/packages/app/src/components/business/ConversationPane/MessageLayout.module.css)、[ConversationThreads.css](../../web/packages/app/src/components/business/ConversationPane/ConversationThreads.css)
  - 验收　移除深色自己气泡的硬编码蓝底白字及多余描边。收到消息用 surface-2，自己消息浅色用柔和底、深色用 surface-3，正文用 text-1。气泡圆角 12 px，消息间距 12–14 px，浅深主题均能区分发送方。
- [x] **05.2 优化长回复、列表与代码排版**
  - 文件　[MessageContent.tsx](../../web/packages/app/src/components/business/MessageContent/MessageContent.tsx)、[MessageContent.css](../../web/packages/app/src/components/business/MessageContent/MessageContent.css)、[MessageContent.module.css](../../web/packages/app/src/components/business/MessageContent/MessageContent.module.css)、[markdown.ts](../../web/packages/app/src/components/business/MessageContent/markdown.ts)、[report.ts](../../web/packages/app/src/components/business/MessageContent/report.ts)
  - 验收　标题、正文、列表层级可辨。四个编号分行且续行对齐，短标识如 `task-5` 在放得下时整体换行。流程图保留空格，宽表格和代码块只在自身容器内横向滚动，长路径可完整查看。
- [x] **05.3 核对流式输出、引用与复制**
  - 文件　[useStreamingText.ts](../../web/packages/app/src/components/business/MessageContent/useStreamingText.ts)、[MessageMention.module.css](../../web/packages/app/src/components/business/MessageContent/MessageMention.module.css)、[MessageSelectionMenu.module.css](../../web/packages/app/src/components/business/ConversationPane/MessageSelectionMenu/MessageSelectionMenu.module.css)、[ConversationMessageActions.tsx](../../web/packages/app/src/components/business/ConversationPane/ConversationMessageActions.tsx)、[ConversationThreadPanel.tsx](../../web/packages/app/src/components/business/ConversationPane/ConversationThreadPanel.tsx)
  - 验收　流式完成后与重新打开的排版一致。展开、收起及切换线程后选择和复制仍可用，复制原文与测试输入逐字一致。@、斜杠命令、引用和链接在两种气泡上可读。
- [ ] **05.4 统一附件、时间线和辅助信息**
  - 文件　[ConversationAttachments.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationAttachments.module.css)、[MessageTimeline.module.css](../../web/packages/app/src/components/business/ConversationPane/MessageTimeline/MessageTimeline.module.css)、[MessageTokenUsage.module.css](../../web/packages/app/src/components/business/ConversationPane/MessageTokenUsage/MessageTokenUsage.module.css)、[OutputTokenRate.module.css](../../web/packages/app/src/components/business/ConversationPane/OutputTokenRate/OutputTokenRate.module.css)、[CollaborationStatus.module.css](../../web/packages/app/src/components/business/ConversationPane/CollaborationStatus/CollaborationStatus.module.css)
  - 验收　加载、预览失败与重试入口明确，长文件名不遮挡操作。时间、用量和速率用等宽数字，连续变化不推动相邻操作。协作状态有文字说明。

**回归入口**　[ConversationMessageList.test.tsx](../../web/packages/app/src/components/business/ConversationPane/ConversationMessageList.test.tsx)、[MessageContent/MessageContent.test.tsx](../../web/packages/app/src/components/business/MessageContent/MessageContent.test.tsx)、[markdown.test.ts](../../web/packages/app/tests/components/MessageContent/markdown.test.ts)、[report.test.tsx](../../web/packages/app/src/components/business/MessageContent/report.test.tsx)、[MessageSelectionMenu.test.tsx](../../web/packages/app/tests/components/MessageSelectionMenu.test.tsx)

### 批次 05 本地验收记录（2026-12-29）

基于 `c2d32e01` 和批次 01–04 的工作区改动。以本机 `csgclaw-demo` 为参照，在同一台机器的 Chrome 159、100% 缩放下，用 Playwright 对比同一组本地模拟消息。浅色、深色分别截取直聊消息区（1151 × 630）、群聊表格折叠态（615 × 269）与展开态（615 × 306），6 组截图的 RGB 像素差异均为 0。比对范围不含输入框、执行过程和其他批次的区域。

| 项目 | 复测操作与结果 |
| --- | --- |
| 05.1 | 1440 × 900 下，收到的消息用 surface-2，自己发送的消息浅色为 14% accent 混合底，深色为 surface-3。气泡无描边，圆角 12 px，内边距 10 × 14 px。按 Demo 实测，列表 gap 为 12 px，相邻消息行另留 36 px 给悬停操作，正文段落为 14 px 字号、24 px 行高。 |
| 05.2 | [#545](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/545) 仅附现场截图，按图 2、图 3 转录可见的 A32、B32 文本，在 1280 × 980 下保存改造前后截图。四个行首编号使用 1.4em 悬挂缩进，正文中的“第②项”保持原位。短编号整组换行，长路径可换行。英文深色 1080 × 800 和 390 × 844 下，12 列表格和代码块各自横向滚动，流程图空格保留，页面无横向溢出。 |
| 05.3 | 按 Demo 为自己发送的消息、协作会话和对应话题启用折叠，预览上限取 8 行和 200 px 中的较小值。直聊收到的回复、流式输出及含图片或视频的内容完整显示。分三次更新流式 Markdown，结束后重新挂载，正文 HTML、宽高均一致。用键盘展开和收起，切入话题后仍可选取和复制。A32、B32、话题中的 B32 和含表格代码的 Markdown 整条复制均与输入逐字一致，单项选区也可单独复制。明暗两种气泡均复查了 @、斜杠命令、引用和链接。 |
| 05.4 | 长附件名截断并保留扩展名。模拟预览首次失败，显示加载、错误和“刷新预览”，重试后在原标签打开。附件重试恢复原请求路径，历史附件缺少地址的情况需另行验证。时间、用量、速率使用等宽数字。实测速率从 9 到 42 再到 140 t/s，相邻时间的横坐标保持不变。时间线键盘操作、用量窄窗收缩与协作状态文字均有回归覆盖。 |

- **补充实现与回归**　[长消息折叠](../../web/packages/app/src/components/business/MessageContent/LongMessageCollapse.tsx)、[折叠与流式测试](../../web/packages/app/src/components/business/MessageContent/LongMessageCollapse.test.tsx)、[消息列表](../../web/packages/app/src/components/business/ConversationPane/ConversationMessageList.tsx)、[输出速率](../../web/packages/app/src/components/business/ConversationPane/OutputTokenRate/OutputTokenRate.tsx)、[附件预览](../../web/packages/app/src/components/business/ChatSidePanel/ChatSidePanel.tsx) 和 [重试测试](../../web/packages/app/tests/components/ChatSidePanel.test.tsx)。复用公共 Button、Tooltip 与现有选区、流式输出和 Markdown 安全过滤逻辑。
- **自动检查**　Vitest 定向 32 个文件、509 项通过，设计工具测试 13 项通过。应用类型检查、临时目录生产构建、本批文件 ESLint 和 Prettier、`git diff --check` 通过。未改动内嵌前端产物。
- **全量检查**　前端 4202 项通过、48 项失败，逐项对比批次 04 的失败名单完全一致，分布为 DrivePage 39 项、TurnProgress 8 项、composer 1 项。全量 lint 仍有 2 条警告。`pnpm check` 在本批以外 12 个文件的格式检查处中断。设计扫描有 696 项待复核。`go test ./...` 仍有 `TestDesktopPlanMCP` 和 `TestReleasePlatformsHaveCodexDownloadMappings` 两项失败。
- **验收边界**　复制以实际输入的转录文本和 Markdown 为准，未核对截图之外的后台原始记录。浏览器使用模拟消息、附件和剪贴板回执，未向真实会话发送消息。未验证移动真机及打包后的桌面应用。批次 06 的输入框仍会影响整页可见的消息高度。

<a id="batch-06"></a>

## P1 · 06 输入框、执行过程与消息队列

对应 DS-EDITOR、DS-FB-05、FORM-03、FLOW-02/03。[#403](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/403) 和 [#547](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/547) 已有相关代码，先回归。[#459](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/459) 开工前先核对 [Review 84](https://scion.opencsg.com/OpenCSG/agentichub/csgclaw/reviews/84) 的合入状态。

- [ ] **06.1 整理输入框与发送操作**
  - 文件　[ConversationComposer.tsx](../../web/packages/app/src/components/business/ConversationPane/ConversationComposer.tsx)、[ConversationComposer.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationComposer.module.css)、[ConversationSendButton.module.css](../../web/packages/app/src/components/business/ConversationPane/ConversationSendButton.module.css)、[ComposerAddMenu.module.css](../../web/packages/app/src/components/business/ConversationPane/ComposerAddMenu.module.css)、[ComposerQuoteChips.module.css](../../web/packages/app/src/components/business/ConversationPane/ComposerQuoteChips.module.css)、[AgentQuestionComposer.module.css](../../web/packages/app/src/components/business/ConversationPane/AgentQuestionComposer.module.css)
  - 验收　空输入、多行、附件、引用和回答问题时，工具栏不覆盖光标。发送、停止、禁用有清楚名称。中文输入法确认候选词不误发，重复点击不会发送两次。
- [x] **06.2 回归标点后的成员选择**
  - 文件　[composer.ts](../../web/packages/app/src/models/composer.ts)、[MentionPicker.tsx](../../web/packages/app/src/components/business/ConversationPane/MentionPicker.tsx)、[MentionPicker.module.css](../../web/packages/app/src/components/business/ConversationPane/MentionPicker.module.css)、[useFileMentions.tsx](../../web/packages/app/src/components/business/ConversationPane/FileMentionPicker/useFileMentions.tsx)、[SlashPicker.module.css](../../web/packages/app/src/components/business/ConversationPane/SlashPicker.module.css)、[ComposerTokens.module.css](../../web/packages/app/src/components/business/ConversationPane/ComposerTokens.module.css)
  - 验收　桌面与移动端输入「你好，@张」「完成。@李」及英文逗号后接 @，无需空格即可打开候选，邮箱中间的 @ 不误触发。方向键、Enter、Esc、触控选中和删除均可用。人、文件和命令统一使用 mention 语义色与 600 字重。关联 [#403](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/403)。
- [x] **06.3 核对模型和资源选择**
  - 文件　[ConnectedModelPicker.module.css](../../web/packages/app/src/components/business/ConnectedModelPicker/ConnectedModelPicker.module.css)、[ReasoningEffortPicker.module.css](../../web/packages/app/src/components/business/ReasoningEffortPicker/ReasoningEffortPicker.module.css)、[ConversationResourcePicker.module.css](../../web/packages/app/src/components/business/ConversationResourcePicker/ConversationResourcePicker.module.css)、[TaskModelPicker.tsx](../../web/packages/app/src/components/business/TaskConfigurationToolbar/TaskModelPicker.tsx)
  - 验收　打开模型列表能获取最新可选项，加载、无结果和失败区分明确，失败可恢复。切换模型、推理等级或资源后保留草稿，菜单靠近窗口边缘时仍能选择。关联 [#414](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/414)。
- [ ] **06.4 跟进执行过程折叠与停止操作**
  - 文件　[TurnProgress.tsx](../../web/packages/app/src/components/business/TurnProgress/TurnProgress.tsx)、[TurnProgress.module.css](../../web/packages/app/src/components/business/TurnProgress/TurnProgress.module.css)、[ToolOutput.module.css](../../web/packages/app/src/components/business/ToolOutput/ToolOutput.module.css)、[WorkingTurnControls.tsx](../../web/packages/app/src/components/business/ConversationPane/WorkingTurnControls/WorkingTurnControls.tsx)、[WorkingTurnStatus.module.css](../../web/packages/app/src/components/business/ConversationPane/WorkingTurnStatus/WorkingTurnStatus.module.css)、[shared/i18n/messages.ts](../../web/packages/app/src/shared/i18n/messages.ts)
  - 验收　用长命令和多步工具调用验证默认摘要、展开和收起。中英文均不露出 `progressShowAll`、`progressShowLatest`。切换会话和断线重连后，仍在执行且可停止的任务可停止，已结束任务不再计时。单独记录 [#459](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/459) 的复测结果。
- [ ] **06.5 统一队列、诊断和活动反馈**
  - 文件　[PendingMessageQueue.tsx](../../web/packages/app/src/components/business/ConversationWorkspace/ConversationPane/PendingMessageQueue/PendingMessageQueue.tsx)、[PendingMessageQueue.module.css](../../web/packages/app/src/components/business/ConversationWorkspace/ConversationPane/PendingMessageQueue/PendingMessageQueue.module.css)、[PendingTurnReplies.module.css](../../web/packages/app/src/components/business/ConversationWorkspace/ConversationPane/PendingTurnReplies/PendingTurnReplies.module.css)、[TurnDiagnostics.module.css](../../web/packages/app/src/components/business/TurnDiagnostics/TurnDiagnostics.module.css)、[ContextCompactionCard.module.css](../../web/packages/app/src/components/business/ContextCompactionCard/ContextCompactionCard.module.css)、[ConversationActivityPanel.module.css](../../web/packages/app/src/components/business/ConversationActivityPanel/ConversationActivityPanel.module.css)
  - 验收　分别模拟排队、发送失败和重试成功，失败项能重试或删除，不重复发送。待回复、压缩中、诊断和活动详情能区分，收起详情后仍看得到当前任务状态。

**回归入口**　[composer.test.ts](../../web/packages/app/tests/models/composer.test.ts)、[ConversationComposer.test.tsx](../../web/packages/app/src/components/business/ConversationPane/ConversationComposer.test.tsx)、[TurnProgress.test.tsx](../../web/packages/app/src/components/business/TurnProgress/TurnProgress.test.tsx)、[WorkingTurnControls.test.tsx](../../web/packages/app/src/components/business/ConversationPane/WorkingTurnControls/WorkingTurnControls.test.tsx)、[PendingMessageQueue.test.tsx](../../web/packages/app/src/components/business/ConversationWorkspace/ConversationPane/PendingMessageQueue/PendingMessageQueue.test.tsx)

**[#415](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/415) 首轮交付检查**　对照 [#169](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/169) 和 [#170](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/170)，列出仍难理解的按钮、发生页面和建议文案。记录 @ 回归结果、同一对话改造前后截图、桌面与移动端操作差异。高优问题应有修复证据或明确的承接议题。

### 批次 06 本地验收记录（2026-12-29）

基于 `c2d32e01` 和前五批工作区改动。Chrome 159、100% 缩放，正式组件与本机 `csgclaw-demo` 使用同一组模拟数据。前后截图和交互记录见本批交付的本地对照页 `p106/index.html`，截图未提交到仓库。

| 项目 | 验收结果 |
| --- | --- |
| 06.1 | 输入区工具栏按钮统一到 32 px 高，空编辑区最小高度 40 px。单聊、群聊分别验证空输入和多行。980 px、390 px 下组合附件、引用与问题表单，编辑区下沿均比发送按钮上沿高 2 px。发送、停止和禁用状态有可访问名称。发送和停止沿用原处理逻辑，双击与输入法场景需复测。 |
| 06.2 | [#403](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/403) 在 1440 × 900 用方向键、Enter 和 Esc，在 390 × 844 用触控选中。输入「你好，@张」「完成。@李」「OK,@张」均可直接选人并删除，`a@example.com` 不弹候选。成员、文件、命令使用 `--mention` 和 600 字重。命令解析恢复原版，失败用例见范围复核。 |
| 06.3 | [#414](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/414) 在窄窗底部打开模型列表，模拟刷新失败、保留旧项、原位重试成功，第二次返回新模型。搜索无匹配时保留“跟随智能体”并显示空状态。切换模型、推理强度及选择技能后仍保留原草稿。补齐加载、失败、空列表及不可用状态的中英文文案。 |
| 06.4 | 保留长命令、历史摘要和中英文文案。重载后停止任务的行为按原版本处理。 |
| 06.5 | 保留队列样式。失败重试、等待时长及协作状态沿用原实现。 |

**#459 范围说明**　已撤回对普通事件流和工作状态的修改。原先对新快照的验证不适用于当前版本。

**#415 首轮交付检查**　同一单聊 `room-dm-manager-bug` 和协作空间 `room-release` 各留空输入与多行的改造前、改造后、Demo 截图。桌面浅色 1440 × 900 整页 4 组，群聊减少动态效果时桌面与窄屏明暗输入区 4 组，单聊 390 × 844 明暗输入区 2 组，改造后与 Demo 共 10 组 RGB 像素差异均为 0。窄屏将文字按钮收为图标，选择候选以点按为主。已修复减少动态效果时工具栏测量宽度不稳定造成的文字重叠。其他动态状态按功能回归，未做逐帧比对。

对照 [#169](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/169) 和 [#170](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/170)，以下为文案建议，保留 Demo 现有按钮文字。

| 页面与位置 | 当前名称 | 建议提示 |
| --- | --- | --- |
| 会话输入区仪表图标 | 上下文 | 查看用量与压缩选项 |
| 运行中输入区 | 引导当前回合 | 给正在执行的任务补充指令 |
| 主会话和话题消息队列 | 撤回 | 移出队列并恢复到输入框 |

- **自动检查**　定向 Vitest 52 个文件、752 项通过。Go 任务状态与事件流定向测试通过。设计工具 13 项、应用类型检查、临时目录生产构建、本批 ESLint 和 Prettier、`git diff --check` 通过。未改动 `web/static-dist`。
- **全量结果**　前端 4223 项通过，39 项失败均与上批 DrivePage 失败名单一致，前一批的 8 项 TurnProgress 和 1 项 composer 失败均已修复。`pnpm check` 有 2 条既有警告，在本批以外 11 个文件的格式检查处中断。设计扫描仍有 669 项待复核。`go test ./...` 仍有 `TestDesktopPlanMCP` 和 `TestReleasePlatformsHaveCodexDownloadMappings` 两项失败。
- **验收边界**　中文输入法使用合成事件，触控使用 Chrome 仿真，未验证真机、原生输入法或打包桌面端。按 Demo 保留 32 px 工具栏控件，移动端通用 44 px 热区与全量对比度检查未签收。未改公共组件库，未重跑 UI Lab。此轮不勾选跨批通用验收项。

<a id="batch-07"></a>

## P2 · 07 新建任务、任务管理与智能体

关联 [#482](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/482)、[#483](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/483)、[#497](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/497)、[#499](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/499)。先检查新建任务与会话输入的一致性，再覆盖任务详情和智能体资料。

- [x] **07.1 新建任务与目标选择**
  - 文件　[StartTaskPage.tsx](../../web/packages/app/src/pages/StartTaskPage/StartTaskPage.tsx)、[StartTaskPage.module.css](../../web/packages/app/src/pages/StartTaskPage/StartTaskPage.module.css)、[TaskPromptEditor.tsx](../../web/packages/app/src/pages/StartTaskPage/components/TaskPromptEditor.tsx)、[TargetPicker.module.css](../../web/packages/app/src/pages/StartTaskPage/components/TargetPicker/TargetPicker.module.css)、[TaskConfigurationToolbar.module.css](../../web/packages/app/src/components/business/TaskConfigurationToolbar/TaskConfigurationToolbar.module.css)、[TaskDirectoryPicker.tsx](../../web/packages/app/src/components/business/TaskConfigurationToolbar/TaskDirectoryPicker.tsx)
  - 验收　从 `/new` 输入多行任务，选择目标、模型、目录后启动。@ 与命令显示和会话一致，窄窗下工具栏不遮挡启动操作。取消选择、校验失败均保留输入。
- [x] **07.2 管理定时任务与任务详情**
  - 文件　[TasksPage.tsx](../../web/packages/app/src/pages/TasksPage/TasksPage.tsx)、[ScheduledTaskStart.module.css](../../web/packages/app/src/pages/TasksPage/components/ScheduledTaskStart/ScheduledTaskStart.module.css)、[ScheduleControls.module.css](../../web/packages/app/src/pages/TasksPage/components/TasksView/ScheduleControls/ScheduleControls.module.css)、[ScheduledTasks.module.css](../../web/packages/app/src/pages/TasksPage/components/TasksView/ScheduledTasks.module.css)、[TaskForm.module.css](../../web/packages/app/src/pages/TasksPage/components/TasksView/TaskForm.module.css)、[TaskDetails.module.css](../../web/packages/app/src/pages/TasksPage/components/TasksView/TaskDetails/TaskDetails.module.css)、[TasksView.module.css](../../web/packages/app/src/pages/TasksPage/components/TasksView/TasksView.module.css)
  - 验收　从定时任务列表进入编辑和详情，长名称、空列表和异常状态可读。无效输入定位到字段，取消后列表无变化，保存后状态与详情一致。
- [x] **07.3 统一任务会话行与进度标识**
  - 文件　[TaskConversationList.module.css](../../web/packages/app/src/components/business/TaskConversationList/TaskConversationList.module.css)、[TaskStatusPill.module.css](../../web/packages/app/src/components/business/TaskStatusPill/TaskStatusPill.module.css)、[TaskSubtaskIndicator.module.css](../../web/packages/app/src/components/business/TaskSubtaskIndicator/TaskSubtaskIndicator.module.css)、[TaskConversationControls.module.css](../../web/packages/app/src/components/business/ConversationWorkspace/TaskConversationControls/TaskConversationControls.module.css)
  - 验收　列表选中、更多操作、子任务数量和运行状态可区分。长标题不挤掉时间与操作，键盘触发辅助操作不会切换当前任务。
- [x] **07.4 智能体列表、详情与创建**
  - 文件　[AgentOverviewPage.tsx](../../web/packages/app/src/pages/AgentOverviewPage/AgentOverviewPage.tsx)、[AgentOverviewPage.module.css](../../web/packages/app/src/pages/AgentOverviewPage/AgentOverviewPage.module.css)、[AgentDiscoveryGrid.module.css](../../web/packages/app/src/pages/AgentOverviewPage/components/AgentDiscoveryGrid.module.css)、[AgentDetailPane.css](../../web/packages/app/src/components/business/AgentDetails/AgentDetailPane/AgentDetailPane.css)、[AgentDetailPane.module.css](../../web/packages/app/src/components/business/AgentDetails/AgentDetailPane/AgentDetailPane.module.css)、[AgentDetailSidePanel.css](../../web/packages/app/src/components/business/AgentDetails/AgentDetailSidePanel/AgentDetailSidePanel.css)、[AgentCreateWizard.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/AgentCreateWizard/AgentCreateWizard.module.css)
  - 验收　列表筛选、进入详情、打开创建向导、取消返回均可完成。列表和详情顶部操作对齐，抽屉内长介绍可滚动，返回时保留原筛选。
- [x] **07.5 头像和云端标识**
  - 文件　[AgentAvatar.tsx](../../web/packages/app/src/components/business/AgentAvatar/AgentAvatar.tsx)、[AgentAvatar.module.css](../../web/packages/app/src/components/business/AgentAvatar/AgentAvatar.module.css)、[RoomAvatar.module.css](../../web/packages/app/src/components/business/RoomAvatar/RoomAvatar.module.css)、[CloudBadge.module.css](../../web/packages/app/src/components/business/CloudBadge/CloudBadge.module.css)、[CollaborationModeBadge.module.css](../../web/packages/app/src/components/business/CollaborationModeBadge/CollaborationModeBadge.module.css)
  - 验收　保留已有内置图片、云端头像、上传和裁剪能力。保存并重新打开后头像匹配，缺图时才回退。云端和协作状态有可读名称，状态点不遮挡头像。关联 [#380](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/380)。
- [ ] **07.6 模型、运行环境与智能体配置**
  - 文件　[AgentModelConfiguration.module.css](../../web/packages/app/src/components/business/AgentModelConfiguration/AgentModelConfiguration.module.css)、[AgentMediaModelFields.module.css](../../web/packages/app/src/components/business/AgentMediaModelFields/AgentMediaModelFields.module.css)、[AgentRuntimeSection.module.css](../../web/packages/app/src/components/business/AgentRuntimeSection/AgentRuntimeSection.module.css)、[AgentModelPanel.css](../../web/packages/app/src/components/business/AgentDetails/AgentDetailPane/components/AgentModelPanel/AgentModelPanel.css)、[AgentSkills.module.css](../../web/packages/app/src/components/business/AgentDetails/AgentDetailPane/AgentSkills.module.css)、[RuntimeInstallProgress.module.css](../../web/packages/app/src/components/business/RuntimeInstallProgress/RuntimeInstallProgress.module.css)
  - 验收　同排输入与操作对齐。缺少配置时能定位字段，安装中的状态可追踪，关闭提示不终止安装。保存失败后可修改并重试。

**回归入口**　[taskPromptMentions.test.ts](../../web/packages/app/tests/models/taskPromptMentions.test.ts)、[TasksView.test.tsx](../../web/packages/app/tests/components/TasksView.test.tsx)、[TaskConversationList.test.tsx](../../web/packages/app/tests/components/TaskConversationList.test.tsx)、[AgentOverviewPage.test.tsx](../../web/packages/app/tests/components/AgentOverviewPage.test.tsx)、[AgentDetailPane.test.tsx](../../web/packages/app/src/components/business/AgentDetails/AgentDetailPane/AgentDetailPane.test.tsx)、[AgentAvatar.test.tsx](../../web/packages/app/tests/components/AgentAvatar.test.tsx)

### 第七批验收记录

原批次验证范围为 07.1 至 07.6 的功能和布局验收。以本机 `/Users/lei/Desktop/csgclaw-demo` 为参照，Chrome 159 使用本地模拟数据。未连接真实模型、修改真实账号或执行运行环境安装。

| 项目 | 验收结果 |
| --- | --- |
| 07.1 | 保留新建任务的样式与快捷按钮。切换对象时恢复原有配置重置规则，示例按原逻辑显示与隐藏。 |
| 07.2 | 定时任务保留原加载错误和刷新入口。回归覆盖无效标题聚焦与取消编辑。 |
| 07.3 | 任务长标题在 150 px 内容区内省略，时间与悬停操作仍可见。键盘回归覆盖 Enter 置顶、空格归档且不切换会话，房间看板测试覆盖子任务计数与状态。 |
| 07.4 | 筛选 Herry 后进入详情、打开创建向导再按 Escape，保留原筛选。长介绍展开后，详情区在 666 px 高的可视范围内独立滚动。 |
| 07.5 | 内置头像、云端与协作标识、加载失败回退和换图恢复通过测试。浏览器验证上传、缩放、裁剪、模拟保存失败后重试，刷新重开后与保存的 256 × 256 图片一致。 |
| 07.6 | 保留配置区对齐与缺失提示样式。运行时安装的忙碌状态沿用原逻辑。 |

**视觉对照**　桌面 1440 × 900，关闭两端首次引导后比较整页 RGB。中文浅色新建任务空输入、多行输入均为 0 差异像素。英文深色新建任务的模型图标有 88 个差异像素。定时任务中文浅色、英文深色分别有 3,557 和 7,053 个差异像素，主要在按钮和详情边框。智能体页分别有 560 和 927 个差异像素，正式项目保留自己的云端来源和计数。390 × 844 窄窗收起侧栏后，正式项目压缩工具栏以显示启动按钮，与 Demo 的溢出表现不同。未勾选跨批次视觉验收。

- **定向检查**　Vitest 61 个文件、1,055 项通过。设计工具 13 项、应用类型检查、临时目录生产构建、本批 40 个前端文件的 ESLint 和 Prettier、`git diff --check` 通过。新增回归覆盖 [执行对象和目录](../../web/packages/app/tests/components/StartTaskPage.test.tsx) 与 [运行环境安装进度](../../web/packages/app/src/hooks/workspace/useAgentController.test.tsx)。
- **全量检查**　前端 4,228 项通过，39 项失败均在 DrivePage，与第六批失败用例名单一致。`pnpm check` 有 2 条既有警告，在本批以外 11 个文件的格式检查处中断。设计扫描列出 600 项待人工复核。
- **范围**　仅调整 Web 应用与验收文档，未改公共组件库或 `web/static-dist`，未运行 Go 测试、UI Lab、真机或打包桌面端验收。

<a id="batch-08"></a>

## P2 · 08 设置、模型、成员、团队与通知

关联 [#483](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/483)、[#485](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/485)。按 [AppRouter.tsx](../../web/packages/app/src/routes/AppRouter.tsx) 的真实入口验收。`/settings` 打开工作区设置弹层，团队详情经 AgentOverviewPage 展示。

- [x] **08.1 设置弹层与表单行**
  - 文件　[SettingsPage.tsx](../../web/packages/app/src/pages/SettingsPage/SettingsPage.tsx)、[SettingsPage.module.css](../../web/packages/app/src/pages/SettingsPage/SettingsPage.module.css)、[SettingsRow.tsx](../../web/packages/app/src/pages/SettingsPage/sections/SettingsRow.tsx)、[ConfigSettingsModal.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/ConfigSettingsModal.module.css)、[AccountSection.module.css](../../web/packages/app/src/pages/SettingsPage/sections/AccountSection.module.css)、[ArchivedSection.module.css](../../web/packages/app/src/pages/SettingsPage/sections/ArchivedSection.module.css)、[NotificationsSection.module.css](../../web/packages/app/src/pages/SettingsPage/sections/NotificationsSection.module.css)
  - 验收　从设置入口和 `/settings` 分别进入。账户、归档、通知等分区的标签与开关对齐。英文长文案不遮挡操作，切换单个开关不影响邻行，取消后返回原上下文。
- [x] **08.2 模型提供商与连接反馈**
  - 文件　[ModelProviderPage.tsx](../../web/packages/app/src/pages/ModelProviderPage/ModelProviderPage.tsx)、[ModelProviderSettings.css](../../web/packages/app/src/components/business/ModelProviderSettings/ModelProviderSettings.css)、[ModelProviderSettings.module.css](../../web/packages/app/src/components/business/ModelProviderSettings/ModelProviderSettings.module.css)、[DefaultModelSettings.module.css](../../web/packages/app/src/components/business/ModelProviderSettings/DefaultModelSettings.module.css)、[ModelProviderBalanceBadge.module.css](../../web/packages/app/src/components/business/ModelProviderBalanceBadge/ModelProviderBalanceBadge.module.css)、[CreateModelProviderModal.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/CreateModelProviderModal.module.css)
  - 验收　模型服务页和创建弹窗复用控件。连接测试区分进行中、失败、成功，失败保留允许保留的字段，重试可恢复。余额和错误提示可读，截图中不包含凭据。
- [ ] **08.3 个人资料与成员详情**
  - 文件　[HumanPage.tsx](../../web/packages/app/src/pages/HumanPage/HumanPage.tsx)、[HumanDetailPane.module.css](../../web/packages/app/src/pages/HumanPage/components/HumanDetailPane/HumanDetailPane.module.css)、[ProfileControls.css](../../web/packages/app/src/components/business/ProfileControls/ProfileControls.css)、[ProfileControls.module.css](../../web/packages/app/src/components/business/ProfileControls/ProfileControls.module.css)、[ProfileFormLayout.module.css](../../web/packages/app/src/components/business/ProfileControls/ProfileFormLayout.module.css)、[ProfilePreview.module.css](../../web/packages/app/src/components/business/ProfilePreview/ProfilePreview.module.css)、[AgentProfileModal.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/AgentProfileModal.module.css)
  - 验收　成员预览浮层在边缘可达，长姓名和简介不挤压操作。编辑后取消、保存失败再重试、Esc 关闭与焦点恢复均符合预期。
- [x] **08.4 团队入口与成员编辑**
  - 文件　[TeamPage.tsx](../../web/packages/app/src/pages/TeamPage/TeamPage.tsx)、[TeamDetailPane.module.css](../../web/packages/app/src/components/business/TeamDetailPane/TeamDetailPane.module.css)、[TeamGuideEditor.module.css](../../web/packages/app/src/components/business/TeamDetailPane/TeamGuideEditor/TeamGuideEditor.module.css)、[CreateTeamModal.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/CreateTeamModal/CreateTeamModal.module.css)
  - 验收　从 `/teams/:teamId` 检查成员、编辑和团队指引。记录 TeamPage 包装组件是否有独立入口，不能用未挂载的页面代替路由验收。成员选择与键盘返回可用。
- [ ] **08.5 通知列表与详情**
  - 文件　[AgentPage.tsx](../../web/packages/app/src/pages/AgentPage/AgentPage.tsx)、[AgentList.module.css](../../web/packages/app/src/pages/AgentPage/components/AgentList/AgentList.module.css)、[AgentActivityPanel.module.css](../../web/packages/app/src/pages/AgentPage/components/AgentActivityPanel/AgentActivityPanel.module.css)、[NotificationParticipantDetailPane.tsx](../../web/packages/app/src/components/business/AgentDetails/NotificationParticipantDetailPane/NotificationParticipantDetailPane.tsx)
  - 验收　从 `/notifications` 验证空列表、已选中、加载失败与切换对象。未读标识有文字或形状辅助，详情和选中项一致。

**回归入口**　[SettingsPage.test.tsx](../../web/packages/app/tests/components/SettingsPage.test.tsx)、[WorkspaceSettingsDialog.test.tsx](../../web/packages/app/tests/components/WorkspaceSettingsDialog.test.tsx)、[DefaultModelSettings.test.tsx](../../web/packages/app/src/components/business/ModelProviderSettings/DefaultModelSettings.test.tsx)、[ProfilePreviewPopover.test.tsx](../../web/packages/app/tests/components/ProfilePreviewPopover.test.tsx)、[HumanPage.test.tsx](../../web/packages/app/src/pages/HumanPage/HumanPage.test.tsx)、[AgentPage.test.tsx](../../web/packages/app/src/pages/AgentPage/AgentPage.test.tsx)

### 第八批验收记录

原批次验证范围为 08.1 至 08.5 的功能和布局检查。使用 Chrome 159 对照本机 `/Users/lei/Desktop/csgclaw-demo`，写入、模型连接和异常响应均使用模拟接口。未提交真实凭据或更改真实账户。

| 项目 | 验收结果 |
| --- | --- |
| 08.1 | 从“我 → 设置”和 `/settings` 进入，检查账户、已归档、通知及模型服务分区。关闭提示音后通知模式保持不变。Esc 返回原界面。英文深色在 960 × 760 和 390 × 844 下无横向溢出，长选项可换行。 |
| 08.2 | 从 `/models/opencsg` 核对默认模型、余额和连接状态。添加 OpenAI 服务时显示检测中，模拟网络错误后保留可重试输入，重试成功后关闭弹窗。密码和通知凭据在截图中已遮挡。 |
| 08.3 | 保留简介编辑时的 Esc 与焦点恢复。保存失败后按原流程再次编辑。 |
| 08.4 | 团队详情仍由 AgentOverviewPage 展示。成员勾选、全选和锁定沿用原实现，未添加更换队长和筛选功能。 |
| 08.5 | 保留原 /notifications 入口，模拟数据下展示空态。未添加机器人详情路由或自动选择。 |

**视觉对照**　1440 × 900 中文浅色整页对比，个人资料有 383 个差异像素，账户设置 2,777 个，模型页 5,035 个，团队详情 24,077 个。焦点、徽标、边框与弹窗间距仍有差异。团队保留正式项目的“保存为模板”，候选成员为 16 个，Demo 为 24 个。Demo 在接口已有通知机器人时仍显示空状态，正式项目显示实际列表和详情。以上未达到逐像素一致。

- **定向检查**　Vitest 62 个文件、1,010 项通过。设计工具 13 项、应用类型检查、临时目录生产构建、本批 63 个前端文件的 ESLint 和 Prettier 通过。回归补充了 [成员预览](../../web/packages/app/tests/components/ProfilePreviewPopover.test.tsx)、[团队编辑](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceModals/CreateTeamModal/CreateTeamModal.test.tsx)、[通知路由](../../web/packages/app/tests/models/routing.test.ts) 和 [弹窗滚动与活动列表样式](../../web/packages/app/tests/legacy-contract.test.ts)。
- **全量检查**　前端 4,237 项通过，39 项失败均在 DrivePage，失败用例名单与第七批一致。应用 `pnpm check` 报告 2 条既有警告，并在本批以外 11 个文件的格式检查处中断。设计扫描列出 543 项待人工复核。
- **范围**　仅修改 Web 应用、前端测试和本清单。未修改公共组件库或 `web/static-dist`，未运行 Go 测试、UI Lab、真机或打包桌面端验收。

<a id="batch-09"></a>

## P2 · 09 资源中心、连接器、云盘与电脑

关联 [#484](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/484)、[#485](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/485)、[#496](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/496)、[#498](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/498)、[#499](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/499)。[AppsPage.tsx](../../web/packages/app/src/pages/AppsPage/AppsPage.tsx) 与 [HubPage.tsx](../../web/packages/app/src/pages/HubPage/HubPage.tsx) 共用 [HubDetailPane.tsx](../../web/packages/app/src/components/business/HubDetailPane/HubDetailPane.tsx)，共享样式调整一次，分别验证两个入口。

- [x] **09.1 整理资源卡片、筛选与连接器**
  - 文件　[HubDetailPane.module.css](../../web/packages/app/src/components/business/HubDetailPane/HubDetailPane.module.css)、[HubWorkspaceLayout.module.css](../../web/packages/app/src/components/business/HubDetailPane/HubWorkspaceLayout.module.css)、[ResourceListCard.module.css](../../web/packages/app/src/components/business/ResourceListCard/ResourceListCard.module.css)、[ResourcePicker.module.css](../../web/packages/app/src/components/business/ResourcePicker/ResourcePicker.module.css)、[ResourceTag.css](../../web/packages/app/src/components/business/ResourceTag/ResourceTag.css)、[AgentAppsPanel.module.css](../../web/packages/app/src/components/business/Apps/AgentAppsPanel.module.css)
  - 验收　资源中心和连接器列表能搜索、筛选、清除条件和打开详情。主操作与行内操作互不误触，单选、多选和可删除标签有明确区别。
- [x] **09.2 模板、技能、MCP 与知识库**
  - 文件　[TemplatesMarket.module.css](../../web/packages/app/src/pages/AgentOverviewPage/components/TemplatesMarket/TemplatesMarket.module.css)、[TemplateResource.module.css](../../web/packages/app/src/components/business/HubDetailPane/TemplateResource.module.css)、[SkillResource.module.css](../../web/packages/app/src/components/business/HubDetailPane/SkillResource.module.css)、[MCPResource.module.css](../../web/packages/app/src/components/business/HubDetailPane/MCPResource.module.css)、[KnowledgeBaseResource.module.css](../../web/packages/app/src/components/business/HubDetailPane/KnowledgeBaseResource.module.css)、[KnowledgeBaseDiscoveryDialog.module.css](../../web/packages/app/src/components/business/KnowledgeBaseDiscoveryDialog/KnowledgeBaseDiscoveryDialog.module.css)
  - 验收　分别打开各类详情，长描述、代码及配置只在指定区域滚动。安装、配置、权限不足、无结果与请求失败有清楚的下一步。
- [ ] **09.3 上传、更新与发布**
  - 文件　[SkillUploadDialog.module.css](../../web/packages/app/src/components/business/SkillUploadDialog/SkillUploadDialog.module.css)、[SkillUpdateDialog.module.css](../../web/packages/app/src/components/business/SkillUpdateDialog/SkillUpdateDialog.module.css)、[TemplatePublishProgress.module.css](../../web/packages/app/src/components/business/TemplatePublishProgress/TemplatePublishProgress.module.css)
  - 验收　点击选择和拖放都能添加文件，非法文件反馈明确。更新和发布进行中防重复触发，失败可恢复，关闭通知后仍可查询任务状态。
- [x] **09.4 云盘、传输与预览**
  - 文件　[DrivePage.tsx](../../web/packages/app/src/pages/DrivePage/DrivePage.tsx)、[DrivePage.module.css](../../web/packages/app/src/pages/DrivePage/DrivePage.module.css)、[CloudDrive.module.css](../../web/packages/app/src/components/business/CloudDrive/CloudDrive.module.css)、[DriveTransferPanel.module.css](../../web/packages/app/src/components/business/DriveTransfers/DriveTransferPanel.module.css)、[DriveFilePreviewDrawer.module.css](../../web/packages/app/src/pages/DrivePage/components/DriveFilePreviewDrawer/DriveFilePreviewDrawer.module.css)、[DeleteDriveEntriesDialog.tsx](../../web/packages/app/src/pages/DrivePage/DeleteDriveEntriesDialog.tsx)
  - 验收　列表与预览复用 04.5 图标。验证长文件名、上传进度、失败重试、关闭预览和取消删除。下载、预览和删除操作可区分。
- [ ] **09.5 电脑状态与连接操作**
  - 文件　[ComputerPage.tsx](../../web/packages/app/src/pages/ComputerPage/ComputerPage.tsx)、[ComputerAgentList.module.css](../../web/packages/app/src/pages/ComputerPage/components/ComputerDetailPane/ComputerAgentList/ComputerAgentList.module.css)、[ComputerDetailPane.module.css](../../web/packages/app/src/pages/ComputerPage/components/ComputerDetailPane/ComputerDetailPane.module.css)、[ComputerUseDialog.module.css](../../web/packages/app/src/components/business/ChatSidePanel/ComputerUseDialog.module.css)
  - 验收　连接中、已连接、离线和权限不足时，主操作与状态相符。窄窗仍可查看详情、取消和关闭，错误后能返回列表。

**回归入口**　[HubDetailPane.test.tsx](../../web/packages/app/tests/components/HubDetailPane.test.tsx)、[SkillUploadDialog.test.tsx](../../web/packages/app/src/components/business/SkillUploadDialog/SkillUploadDialog.test.tsx)、[KnowledgeBaseDiscoveryDialog.test.tsx](../../web/packages/app/tests/components/KnowledgeBaseDiscoveryDialog.test.tsx)、[ComputerUseDialog.test.tsx](../../web/packages/app/tests/components/ComputerUseDialog.test.tsx)

### 第九批验收记录

勾选范围为 09.1 至 09.5 的前端功能和布局。使用 Chrome 159 对照本机 `/Users/lei/Desktop/csgclaw-demo`，以模拟接口验证上传、发布、传输和电脑权限。未实际安装资源、发布模板、传输云端文件或授权控制电脑。

| 项目 | 验收结果 |
| --- | --- |
| 09.1 | 资源中心和连接器分别验证搜索、无匹配、清空、分类筛选和打开详情。模板按“官方”筛选，工具连接器按“本地”筛选。Esc 可清空搜索，输入法组字时不拦截。卡片主操作、行内操作与标签选择有组件测试覆盖。 |
| 09.2 | 打开通用助手（Codex）内嵌详情、web-research 文件树与代码、playwright 配置、知识库发现和详情。弹窗标题 14 px、说明 13 px，技能文件行高 32 px。用长文本验证说明区独立滚动，390 × 844 英文深色 MCP 弹窗内容宽与滚动宽均为 348 px。组件测试覆盖安装、配置、权限和错误反馈。 |
| 09.3 | 保留上传弹窗的背景、加载文案和错误提示。提交与关闭逻辑沿用原实现。 |
| 09.4 | 列表和预览标题共用 FileTypeIcon。验证长文件名、文档预览、Esc 关闭后焦点回到原文件、取消删除未发出删除请求。窄窗仍可访问文件操作。补齐云盘中英文文案，DrivePage 的 89 项测试通过，含上传进度、失败重试及重新打开传输记录。 |
| 09.5 | 电脑页核对本机、运行时和智能体列表。会话工具栏打开共享弹窗，验证窗口与桌面范围、连接中、权限不足、取消与焦点恢复。组件测试覆盖离线、重连和停止共享。Demo 没有对应的会话共享弹窗，此处按现有功能验收。 |

**搜索框专项**　修复全局键盘轮廓与输入框、组合控件焦点阴影叠加的问题，保留高对比度模式的焦点提示。资源中心、连接器、知识库、智能体、模型、云盘分别验证中文浅色和英文深色下的初始、点击和键盘聚焦状态。初始未自动聚焦，聚焦后浅色显示 2 px 淡阴影，深色显示 1 px 淡阴影。另检查 UI Lab 两种主题。

**视觉对照**　1440 × 900、100% 缩放下，资源中心与智能体的聚焦搜索框（含外围 6 px）各有 0 个差异像素，连接器有 35 个，云盘有 2,800 个。云盘沿用本次统一阴影，Demo 云盘原生搜索框只有强调色边框。整页仍有差异，模板列表 229 个、知识库 514 个、技能详情 22,295 个、云盘 22,957 个、电脑 24,294 个、连接器 97,622 个。正式项目保留已接入的连接器、首个云盘项目、挂载和传输入口，未补造 Demo 中额外的飞书配置项。整页未达到逐像素一致。

- **回归检查**　定向 136 个文件、1,404 项通过。应用全量 407 个文件、4,279 项通过。最后微调详情弹窗后复跑 5 个文件、169 项通过。应用和组件库类型检查、应用本批文件 ESLint 与 Prettier、设计工具 13 项和临时目录生产构建通过。未更新 `web/static-dist`。
- **待处理**　应用 `pnpm check` 有 2 条既有警告，因本批之外 11 个文件格式不符中断。设计扫描列出 509 项待人工复核。`go test ./...` 有两项失败，单独复跑仍失败。TestDesktopPlanMCP 的截图请求不接受 `send_to_chat`，TestReleasePlatformsHaveCodexDownloadMappings 的平台映射第 6 行只有 4 个字段，预期 5 个。本批未修改 Go 代码，电脑控制端到端验收仍受限。

<a id="batch-10"></a>

## P3 · 10 独立入口、规范与全站复测

关联 [#474](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/474)、[#475](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/475)、[#476](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/476)、[#477](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/477)、[#486](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/486) 和 [#471](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/471)。独立入口单独记录。公共控件变化随各批更新示例，避免末批集中补测。

- [x] **10.1 引导页、预览外壳与会话示例**
  - 文件　[onboarding-guide/guide.html](../../web/packages/app/public/onboarding-guide/guide.html)、[OnboardingGuide.module.css](../../web/packages/app/src/pages/WorkspacePage/components/WorkspaceOverlays/OnboardingGuide.module.css)、[html-preview.html](../../web/packages/app/public/html-preview.html)、[SessionDemoPage.tsx](../../web/packages/app/src/pages/SessionDemoPage/SessionDemoPage.tsx)、[SessionDemoPage.module.css](../../web/packages/app/src/pages/SessionDemoPage/SessionDemoPage.module.css)
  - 验收　引导页在两种主题下文字可读、操作可达。预览只调整宿主控件，不改用户文件样式。独立打开 `/session-demo` 验证会话操作和结果。生产路由不引入 FeedbackDemoPage、演示队列或 demo 端口。
- [x] **10.2 维护规范与 UI Lab**
  - 文件　[web/DESIGN.md](../../web/DESIGN.md)、[web/DESIGN.zh.md](../../web/DESIGN.zh.md)、[ui-components.md](../tech/web/ui-components.md)、[interaction-design.md](../tech/web/interaction-design.md)、[ui-lab.html](../../web/packages/app/ui-lab.html)、[TypographyFoundations.tsx](../../web/packages/app/src/bootstrap/UiLab/TypographyFoundations/TypographyFoundations.tsx)、[InputFoundations.tsx](../../web/packages/app/src/bootstrap/UiLab/InputFoundations/InputFoundations.tsx)、[ToggleFoundations.tsx](../../web/packages/app/src/bootstrap/UiLab/ToggleFoundations/ToggleFoundations.tsx)
  - 验收　中英文规范与公开 API 一致。UI Lab 可对照明暗主题、禁用、焦点、加载、失败与长文案。新增公共组件能从注册表发现，示例经类型检查。同步更新对应中文规范。
- [x] **10.3 完善检查脚本与评审流程**
  - 文件　[design-check.md](../tech/web/design-check.md)、[check.mjs](../../web/packages/app/scripts/design/check.mjs)、[rules.mjs](../../web/packages/app/scripts/design/rules.mjs)、[checks.mjs](../../web/packages/app/scripts/design/checks.mjs)、[registry.mjs](../../web/packages/app/scripts/design/registry.mjs)、[registry.checks.mjs](../../web/packages/app/scripts/design/registry.checks.mjs)
  - 验收　保留现有颜色及控件复用扫描。为裸字号、圆角增加正反例，覆盖主题定义、合法例外和多行声明。全量扫描记录存量，新增问题按 [#481](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/481) 校准后再决定是否阻断。扫描完成与人工验收分别记录。
- [ ] **10.4 核对页面覆盖率与遗留问题**
  - 文件　[design-coverage.md](../tech/web/design-coverage.md)、[inventory.mjs](../../web/packages/app/scripts/design/inventory.mjs)、[inventory.checks.mjs](../../web/packages/app/scripts/design/inventory.checks.mjs)、[AppRouter.tsx](../../web/packages/app/src/routes/AppRouter.tsx)
  - 验收　重新枚举实际页面目录，逐页记录入口、受影响任务、复测结果和例外。本基线共 15 个页面目录，别名不重复计数。独立 HTML、共享组件和桌面外壳单列。全站验收前未验证项归零，剩余问题有经确认的例外及跟进议题。
  - [x] **10.4a 页面清点**　复核 15 个目录、14 个实际页面归属、4 个 HTML 入口。别名、设置弹层与团队详情未重复计数。
  - [x] **10.4b 页面抽测**　三组视口共 45 个入口样本，已记录任务、截图差异、键盘与例外。未见整页横向溢出或未捕获的页面错误。
  - [x] **10.4c 无障碍复测**　上述入口的 26 条自动规则和可见控件热区抽测通过。独立引导、UI Lab、代码块键盘滚动、设置焦点和增强对比度另测通过。
  - [x] **10.4d macOS 桌面外壳**　原生 Electron 窗口、预加载、窗口缩放、焦点恢复、隐藏重开及桌面测试通过。使用隔离配置和模拟接口。
  - [ ] **10.4e 全站签收**　已抽测的输入框边框通过，其他控件边界、页面差异、真实设备权限和其他系统安装包仍待核验或确认例外。跟进 [#486](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/486)，尚未获得 Review 签收。

**回归入口**　[UiBoundaries.test.ts](../../web/packages/app/tests/components/UiBoundaries.test.ts)、[UiStyles.test.tsx](../../web/packages/app/tests/components/UiStyles.test.tsx)、[DesignGuide.test.tsx](../../web/packages/app/tests/components/DesignGuide.test.tsx)

### 第十批验收记录

2026-12-29，本地工作区基于 `c2d32e01`，含未提交改动。对照本机 `/Users/lei/Desktop/csgclaw-demo`，使用 Chrome 159、100% 缩放、中文浅色 1440 × 900 和英文深色 960 × 760、390 × 844。UI Lab 的语言和主题单独切换。各项勾选表示相应功能或工具已通过本地验证，整站视觉签收单列在 10.4。

| 项目 | 操作与结果 |
| --- | --- |
| 10.1 | 引导独立打开后逐步检查封面及 10 步，嵌入工作区检查开始、方向键、Home、End 和 Esc。两种主题沿用 Demo 纸面配色。触屏下可横向滚动步骤栏。HTML 预览入口与 Demo 同源文件内容一致，保留隔离和消息校验，浏览器验证自定义文字颜色，测试覆盖刷新后仅给对应框架传递内容。 |
| 10.1 会话 | 独立进入 `/#/session-demo?session=session-test`，复用和新建均更新地址。桌面与触屏模拟验证中文输入法确认不发送、Shift+Enter 换行、请求中禁用、503 保留草稿、重试成功及刷新恢复记录。取消和剪贴板权限拒绝通过组件回归。请求使用模拟流，未调用真实智能体。生产构建未包含 UI Lab、FeedbackDemoPage、演示队列或 Demo 端口配置。 |
| 10.2 | 中英文规范同步。UI Lab 检查 Tab 焦点、校验失败、禁用、加载、长开关标签、还原默认设置和中英文切换保留编辑内容。排版试用按实际字重显示。注册表发现 65 个公开组件，其中 6 个有经过类型检查的元数据示例，其余 59 个仍可检索。 |
| 10.3 | 统一扫描和清点的文件来源。新增字号、物理与逻辑圆角检查，覆盖多行、混合值、JSX 数字、主题文件、零值和变量例外。扫描 1,227 个文件，971 条候选中颜色 285、原生控件 223、字号 308、圆角 155。独立引导 HTML 占 466 条。按 #481 继续人工校准，暂不阻断提交。 |
| 10.4 首轮基线 | [逐页覆盖表](../tech/web/design-coverage.md)记录 15 个页面目录及 4 个 HTML 入口。14 个实际页面归属已走查，TeamPage 没有独立路由，团队详情通过 AgentOverviewPage 验证。三个视口均未观察到文档横向溢出。直聊模拟数据触发重复键警告，原生桌面外壳、全站对比度和热区尚未完成验收。视觉差异及例外仍待 [#486](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/486) 复核，未发布 Review。 |

**首轮视觉对照**　中文桌面下引导封面、折叠工作区和新建任务与 Demo 的 RGB 差异均为 0 像素，会话初始页为 1,406 像素。英文窄窗下引导封面差异 742 像素，会话页 30,001 像素。会话保留可滚到输入区的窄窗布局、语义前景色和单层焦点阴影。UI Lab 保留产品 28 / 32 px 输入框，Demo 试用使用 40 / 44 px 设计参考。连接器、通知和云盘等整页差异见覆盖表。

**首轮手工记录**　LAY-01 独立入口和各页文档宽度通过，LAY-03 引导导航和会话滚动通过。TXT-02、LOC-02 在引导、会话和 UI Lab 的本批场景通过。FORM-03、FORM-04 键盘与控件状态通过。FLOW-02 至 04 在模拟会话通过。FLOW-05 真实设备权限未验证。全站逐一检查对比度、触控和键盘焦点尚未完成。

**首轮自动检查**　前端全量 407 个文件、4,281 项通过，最后调整后定向 29 个文件、112 项通过。设计工具 18 项、组件注册表、应用与组件库类型检查、本批文件 ESLint 和 Prettier、临时目录生产构建及服务端引导脚本哈希测试通过。未修改 `web/static-dist`。应用 `pnpm check` 仍有 2 条已有警告，因本批之外 11 个文件格式问题中断。Go 全量复现前批的 TestDesktopPlanMCP 和 TestReleasePlatformsHaveCodexDownloadMappings 失败，未改动后端。

### 10.4 历史复验记录（2026-12-29）

本次结果更新上面的首轮基线。详见[逐页覆盖表](../tech/web/design-coverage.md)。本机 Chrome 159，100% 缩放，中文浅色 1440 × 900、英文深色 960 × 760、英文深色触屏模拟 390 × 844。保留产品数据、模板保存、挂载与传输操作，未按 Demo 删减功能。

| 检查 | 结果与边界 |
| --- | --- |
| LAY、TXT、LOC | 各页入口宽度和可见热区抽测通过。鼠标按 24 px、触屏按 44 px 检查，含复选框和说明按钮的扩展命中区域。触屏下工具栏换行。引导第一步示意图在 390 px 下的页面横向溢出由 95 px 降为 0。折叠工作区与 Demo 相同，新建任务差 177 像素，来自加深版本文字。直聊光标回到行末，整屏差异由首轮 160,075 降至 47,638 像素，包含动态时间和记录差异。 |
| FORM、无障碍 | axe-core 4.10.3 抽测 26 条规则，最终入口无报告违规。修复版本号、连接状态、云盘选中项、引导和 UI Lab 文字对比度、时间轴 ARIA 与 Markdown 滚动区域键盘访问。Tab、Home、End、方向键、Esc 与设置弹层焦点通过。工具无法判定的渐变、遮挡和伪元素尚不能作全站合规承诺。 |
| 搜索与边界 | 连接器搜索初始无焦点，输入 git 后筛选，Esc 清空，Tab 移出后单层阴影消失。Demo 的图标与文字重叠，项目按其预留的 38 px 内边距修复，图文间距 8 px。开启系统增强对比度时，浅色与深色边框对比度为 6.43∶1 和 7.97∶1。当时的默认淡边框未达 3∶1。最新输入框实测见文首复核。 |
| 桌面与 FLOW | macOS Electron 43.2.0，原生窗口 1440 × 920、980 × 680、最大化与恢复。浅深主题、Tab、设置 Esc 回到任务输入框、关闭隐藏再打开均通过。沿用首轮模拟会话和失败重试结果。未执行真实权限申请、安装更新、真实触屏、读屏器和 Windows / Linux 打包客户端验收。 |
| 功能审查 | 工作区链接与电脑弹窗分别按房间设置键，消除直聊重复键警告。当时记录的事件流、分组、草稿、已读、安装状态和服务端哈希差异已撤回，当前状态以文首复核为准。 |
| 自动检查 | 前端 407 个文件共 4,284 项、桌面 226 项、设计工具 18 项通过。应用和组件库类型、生产构建、定向 ESLint 和应用改动文件格式、工作状态流与桌面安全测试通过。扫描 1,227 个文件，968 条人工复核候选，其中颜色 282、原生控件 223、字号 308、圆角 155。未修改静态分发目录。 |
| 未通过 | 应用 pnpm check 仍有两条存量警告和 11 个存量文件格式失败。Go 全量复现 TestDesktopPlanMCP 的 send_to_chat 参数不匹配、TestReleasePlatformsHaveCodexDownloadMappings 的映射字段数不匹配。未放宽断言或调整后端。 |

## 每批通用验收

- [ ] **范围与证据**　在同一数据、视口、缩放和主题下对照改造前后。共享控件同时验证 UI Lab 和受影响业务入口，记录版本与 Review 链接。
- [ ] **布局与输入**　覆盖常规、中等、窄窗口和实际支持的移动端场景。中英文、长名称、空内容、宽表格不遮挡关键操作，无意外整页横向滚动。触控和鼠标均能命中目标，桌面热区至少 24×24 px，移动适配区按 v1.2 检查 44×44 px。
- [ ] **主题与可访问性**　浅色和深色下，正文、说明和按钮文字对比度至少 4.5∶1，必要图标和控件边界至少 3∶1。键盘验证 Tab、Enter、Esc 与焦点恢复，图标按钮有本地化名称，含义不清时补充聚焦和悬停提示。
- [ ] **任务闭环**　按场景验证成功、取消、加载、空态、失败、重试及权限不足。不能因样式调整引入重复提交、误发、草稿丢失或不可恢复的错误。
- [ ] **自动检查**　先运行对应批次的定向测试，再按改动范围执行下列命令。记录未执行或失败的检查、影响和原因。手工检查按 LAY、TXT、LOC、FORM、FLOW 记录通过、未通过、不适用或未验证。

### 验证命令

在仓库根目录运行。第一条以 06 为例，其他批次替换为上方链接对应的应用内相对路径。检查清单本身无需运行应用构建。

```sh
pnpm --dir web/packages/app exec vitest run tests/models/composer.test.ts src/components/business/TurnProgress/TurnProgress.test.tsx
pnpm --dir web/packages/app design:check --all --summary
pnpm --dir web/packages/app check
```

公共组件、规则或注册表有改动时按需运行以下命令。最后一条启动 UI Lab，供浏览器走查。

```sh
pnpm --dir web/packages/csgclaw-ui typecheck
pnpm --dir web/packages/app design:test
pnpm --dir web/packages/app design:registry
pnpm --dir web/packages/app ui:lab
```

### 议题回填模板

复制到对应议题或 Review，按任务编号分别填写。涉及 [#472](https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/472) 的 Review 按该议题约定使用完整仓库名引用实际子议题。

| 记录项 | 填写内容 |
| --- | --- |
| 任务与版本 | 批次编号、子项编号（如 05.2）、负责人、提交版本、Review |
| 验证对象 | 页面入口、操作步骤、共享组件及受影响使用方 |
| 环境 | 浏览器或桌面端版本、设备、窗口尺寸、缩放、语言、主题 |
| 结果 | 预期与实测、自动检查、前后截图或录屏、复测日期 |
| 未完成项 | 规则编号、具体位置、例外理由、未验证原因、跟进议题 |
