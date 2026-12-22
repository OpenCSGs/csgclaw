# 前端开发规范

本规范适用于 `web/packages/app` 下的 Vite 前端应用。

英文版为 `development.md`，Agent 默认以英文版为准。

开发前先按[设计指南](../../../web/DESIGN.zh.md)选择组件和语义变量。

## 何时使用本规范

- 修改 Vite 应用源码、测试、包或配置文件、public 资源，或生成式前端资产链路前，先阅读并遵循本规范。
- 常见触发范围包括 React 页面、组件、hooks、共享 models、路由 helper、API client、CSS/Tailwind/tokens、i18n 文案、Vite/Vitest/TypeScript 配置、依赖变更、public 资源 URL 和 `web/static-dist` 处理。
- 修改 UI primitives、Radix wrappers、表单控件、浮层或组件库 export 时，还要遵循 `docs/tech/web/ui-components.md` 或 `docs/tech/web/ui-components.zh.md`。
- 修改用户可见界面时，还需遵循[交互设计规范](interaction-design.zh.md)，覆盖布局适配、图标文案、多语言、字段、反馈与浏览器验证。

## 工具链

`web/` 是 pnpm 工作区，包含私有应用 `web/packages/app` 和可发布的组件包 `web/packages/csgclaw-ui`。应用用 `workspace:*` 引用组件包，Vite 直接读取源码。安装使用共享的 `web/pnpm-lock.yaml`。

- 前端开发使用 Node.js 22.13.x 或更新版本，但不包括 Node.js 25 及以上。
- 仓库根目录有 `.nvmrc`；使用 `nvm` 时，在 `csgclaw` 根目录运行 `nvm use`。
- `web/packages/app/package.json` 通过 `engines.node` 声明 Node.js 版本范围。
- 包管理使用 `pnpm`。`web/packages/app/package.json` 通过 `engines.pnpm` 声明支持的 pnpm 版本，并保留 `packageManager` 字段供 Corepack 使用。
- 项目的 Make 目标会通过 `scripts/web-pnpm.sh` 执行前端包管理命令。该脚本只把 `.nvmrc` 作为默认 nvm 版本；如果当前 Node.js 已在支持范围内，就不会强制切换，并且优先使用已有的兼容 pnpm，之后才回退到 Corepack。
- 日常开发优先使用这些项目级命令:

```bash
make web-install
make web-dev
make build-web
```

- 如果手动执行前端包管理命令，使用支持范围内的 Node.js 和 pnpm。如果切换 Node.js 版本后本机没有 `pnpm`，用 Node.js 自带的 Corepack 安装推荐版本:

```bash
corepack enable
corepack prepare pnpm@11.1.3 --activate
pnpm --dir web install --frozen-lockfile
```

## 范围

- 前端源码放在 `web/packages/app/src`。
- `web/static-dist` 是给 Go embed 使用的构建产物。
- 新增模式或依赖前，优先沿用 `web/packages/app` 里已有的约定。

## TypeScript 类型检查

- `pnpm --dir web/packages/app typecheck` 是严格 TypeScript 门槛，普通前端改动必须保持通过。
- 缺失类型声明、模块无法解析、隐式 `any` 和其它 TypeScript 报错，都属于本次改动要处理的内容。通过补充或收敛本地类型、包类型、运行时 guard 或 typed adapter，让类型检查通过。
- 处理 strict 类型报错时，优先处理本次触碰的代码和共享底座：`src/models`、`src/shared`、controller hooks、API 边界 helper 和可复用 UI primitives。
- 优先使用准确的输入/输出类型、外部边界运行时 guard、小范围 null 处理；不要用大范围断言或 `any` 掩盖问题。
- 不要为了满足 TypeScript 改变用户可见行为。类型修复如果必须伴随行为变化，需要给受影响路径补聚焦测试。

## 静态资源与部署路径

- 引用 `web/packages/app/public` 资源时用部署相对路径，例如 `brand/logo.svg` 或 `icons/users.svg`。
- 不要写 `/brand/...`、`/icons/...`、`/favicon.ico` 这类根路径 public 资源；云端可能挂在子路径。
- `src` 里的打包资源用 ESM import 或 `new URL("./asset.svg", import.meta.url)`。
- 改资源路径后跑一次临时 Vite build，确认没有新增根路径 public 资源引用。

## 顶层结构

- `src/api/`: HTTP 请求封装和 API 边界代码。
- `src/bootstrap/`: 应用启动、providers、根装配、错误边界和应用级 wiring。
- `src/components/`: 跨页面复用组件。
- `src/models/`: 纯数据归一化、格式化、路由解析和领域 helper。
- `src/pages/`: 路由页面和页面私有模块。
- `src/shared/`: 跨模块通用的常量、i18n、storage key、realtime、theme、样式和通用 helper。

不要随意新增顶层目录。只有模块确实是跨领域通用，并且不适合现有目录时再新增。

## 源码目录细则

创建、移动或重组 `web/packages/app/src` 下的文件时，使用这张表判断归属。

| 路径                               | 职责                                                                                    | 避免                                                      |
| ---------------------------------- | --------------------------------------------------------------------------------------- | --------------------------------------------------------- |
| `src/main.tsx`                     | React 入口。                                                                            | 应用逻辑、路由规则或 provider 细节。                      |
| `src/bootstrap/`                   | 应用启动、providers、根装配、错误边界和共享 client。                                    | 页面私有行为、feature 专属 helper 或万能 constants 文件。 |
| `src/routes/`                      | 路由声明和 route 到 page 的装配。                                                       | 页面实现细节。                                            |
| `src/api/`                         | HTTP client、请求封装、endpoint 类型和传输边界。                                        | 渲染逻辑、页面状态或可复用数据归一化。                    |
| `src/models/`                      | 可共享或可独立测试的纯数据整理、格式化、解析、路由和领域 helper。                       | React hooks、浏览器存储、fetch 调用或 UI 状态。           |
| `src/hooks/`                       | 复用型 React hooks，用于组合共享应用数据或 controller 状态。                            | 只属于单个页面的 hooks；这类 hooks 放页面附近。           |
| `src/components/ui/`               | `csgclaw-ui` 的统一转发入口。                                      | 组件实现和样式文件。                         |
| `src/components/business/`         | 跨页面复用的业务组件，组合 UI 基础件和业务文案、状态、动作或 API 数据。                 | 只被单个页面使用的组件。                                  |
| `src/pages/<PageName>/`            | 路由页面和该页面拥有的模块。                                                            | 没有真实复用前提前抽跨页面抽象。                          |
| `src/pages/<PageName>/components/` | 页面私有组件。                                                                          | 从其它页面导入私有模块。                                  |
| `src/shared/constants/`            | 小而明确的跨模块稳定契约常量，例如 API endpoint、agent 默认值、结构化消息 type 字符串。 | 单个万能 constants 文件、页面私有值或领域逻辑。           |
| `src/shared/i18n/`                 | 文案表、语言选择和翻译 helper。                                                         | 只属于单个未国际化路径的一次性文案。                      |
| `src/shared/storage/`              | storage key 和 local/session storage 封装。                                             | 页面专属持久化策略。                                      |
| `src/shared/realtime/`             | event bus、SSE/shared worker、实时事件解析和订阅 helper。                               | 页面渲染或组件私有 effect。                               |
| `src/shared/theme/`                | 主题选择和主题相关共享逻辑。                                                            | 组件 CSS 或页面专属视觉规则。                             |
| `src/shared/styles/`               | 全局 CSS、reset、设计 token 和全局 CSS 变量。                                           | 组件或页面自有样式。                                      |
| `src/shared/lib/`                  | 不依赖 React、API、storage 或页面的小型通用 helper。                                    | 应放进 `src/models/` 的领域 helper。                      |

默认把代码放在最接近 owner 的地方。只有出现真实跨页面复用，或边界确实共享时，才提升到 `src/components`、`src/models`、`src/hooks` 或 `src/shared`。

如果后续某个子目录需要自己的规则，在该子目录加一个短 README，并从本规范链接过去。

## 常量与共享契约

- 页面私有常量放在拥有它的页面、组件、hook 或 helper 附近。
- 被 model helper 使用的纯领域常量放在对应的 `src/models/<domain>.ts`。路由常量、pane type、route segment alias 和 path builder 应一起放在 `src/models/routing.ts`。
- 被多个远距离模块导入的稳定跨模块契约，放在 `src/shared/constants/` 下的聚焦文件里，例如 `api.ts`、`agents.ts`、`messages.ts` 或 `workspace.ts`。
- 成组字符串值优先使用 enum-like 的 `as const` 对象，并从对象推导 union type；只有孤立的一次性常量或外部协议字符串才用平铺 `export const`。
- 除非外部 API 明确需要运行时 enum 对象，否则避免 TypeScript `enum`；`as const` 对象生成的 JavaScript 更简单，也更容易表达 alias。

## 页面模块

- 路由页面放在 `src/pages/<PageName>/`。
- 页面私有组件放在 `src/pages/<PageName>/components/`。
- 页面私有 hooks、helpers、constants、types 放在拥有它们的页面附近。
- 只有出现真实跨页面复用后，才把页面私有代码提升到 `src/components`、`src/models` 或 `src/shared`。
- 页面私有组件通过页面本地入口导入，例如 `./components`。

## 共享组件

- 通用 UI 实现在 `web/packages/csgclaw-ui/src/components/`。App 的 `src/components/ui/index.ts` 只转发组件库导出。
- `src/components/business/` 暂放跨页面共用、仍依赖应用状态、业务规则、产品展示或静态资源的组件。应用图标放在 `src/components/business/Icons/`。页面专用组件放在所属页面。
- 改动业务组件时顺带评估其通用部分。可以仅通过 props 和组件库主题 token 使用，且脱离应用 API、hook、路由、文案和资源后，将组件或可复用部分迁入 `csgclaw-ui`。应用专用的组合逻辑留在所属业务。
- 新增按钮、表单、选择器、浮层或 tooltip 交互前，先查组件库和已有业务组件。
- 如果共享组件不适合，优先在当前页面或 feature 附近实现页面私有组件，不要过早增加新的共享组件面。只有出现复用需求或交互契约稳定后，再提升为共享组件。
- 新增或修改 UI 基础件、Radix wrapper、表单控件、浮层层级或组件库 export 时，遵循 `docs/tech/web/ui-components.md` 或 `docs/tech/web/ui-components.zh.md`。当你需要判断“应该用现有组件、直接用 Radix、还是抽一个新的本地组件”时，也先看该组件库规范。

## 组件命名

- 导出的组件包使用 PascalCase 目录名。
- 主实现文件使用与组件相同的 PascalCase 名称。
- 每个导出的组件包都有 `index.ts` 入口。
- `index.ts` 只 re-export 公开符号；组件实现直接导入自身 CSS Modules，入口不注入组件样式。
- 避免 `message-content` 这种 kebab-case 组件目录，也避免 `workspace-views` 这种语义模糊的分组名。

示例:

```text
src/pages/WorkspacePage/components/
  AgentDetailPane/
    AgentDetailPane.tsx
    AgentDetailPane.module.css
    index.ts
```

## 组件粒度

- `src/components/**` 里的公开组件必须是文件夹包。
- `src/pages/<PageName>/components/**` 里导出的页面组件建议也是文件夹包。
- 很小的私有子组件可以留在父组件 `.tsx` 文件里，前提是它不导出、没有独立 CSS、测试、types 或 helpers。
- 当组件有 CSS、测试、`types.ts`、`utils.ts`、常量、子组件、两个及以上导入方，或超过约 150-200 行时，升级成文件夹包。

## 导入

- 共享应用模块使用 `@/` alias。
- 同一个 feature 或 page 包内部使用相对导入。
- 共享组件从包入口导入，例如 `@/components/ui` 或 `@/components/business/ProfileControls`。
- 组件移动后不要新增旧路径兼容 re-export，直接更新调用方。
- 不要从一个页面导入另一个页面的私有模块。确实复用时，先提升为共享代码。

## 样式

- 组件自有样式默认使用同目录的 CSS Modules，例如 `AgentDetailPane.module.css`，由实现文件导入。
- `csgclaw-ui` 的组件样式使用 CSS Modules 和组件库主题 token，类名和动画保持局部化。
- 现有工作区 CSS 入口通过有序 import 加载历史业务样式。迁移具体组件时保持顺序，不继续在入口汇总组件皮肤。
- 全局样式和设计 token 放在 `src/shared/styles/`。
- 新增 UI 工作遵循渐进式样式顺序：先组合已有全局组件或 feature 局部组件；如果没有合适组件，再实现最小必要的局部组件。
- 新增样式时，颜色、间距、圆角、阴影和层级值优先使用已有 CSS 变量和 token。
- 如果只是普通布局或少量通用样式，并且不需要新的语义选择器，优先使用 Tailwind CSS utility class。
- 稳定组件外观、复杂选择器、渲染后内容或 utility 难表达的状态使用 CSS Modules；第三方 DOM 适配限定在局部内容根下。
- CSS class 名应绑定组件或 feature 语义。迁移期间保留已有公开布局钩子，不通过它们覆盖其他控件的皮肤或状态。
- 历史原生输入和禁用按钮选择器排除 `data-csg-control` 元素；组件自身管理 variant、focus、invalid、loading 和 disabled。
- 不要把页面专属样式放进 `src/shared/styles/`。
- 跨组件浮层必须使用 `src/shared/styles/tokens.css` 中的 z-index token；modal、popover、portal 和 tooltip 的层级模型见 `docs/tech/web/ui-components.md` 或 `docs/tech/web/ui-components.zh.md`。
- 这些样式规则作为新增文件和新增组件工作的渐进式规范。已有文件没有遵循时，不需要只为样式规范做无功能改动；如果正在对单个文件做功能重构，可以把本次触及的样式顺手按该顺序优化。

## 状态与数据

- API 请求代码放在 `src/api/`。
- 数据整理、归一化、格式化和路由解析，如果是共享逻辑或足够复杂，应放在 `src/models/`。
- 临时 UI 状态留在拥有它的页面或组件里。
- 只有多个远距离模块都需要读写时，才引入共享状态。
- 不要把 fetch、数据归一化和渲染逻辑都混在一个大组件里；可以清晰拆分时就拆出去。

## 工作区路由维护

- URL 是工作区导航面向用户的契约。每个可直接打开的 pane 都需要规范路由，以保证 deep link 和浏览器前进后退可用。
- 当前 pane 通过 `paneFromLocation(useLocation().pathname)` 读取，可见 workspace tab 通过 `workspaceTabForPane` 推导。
- 用户选择 conversation、agent、computer、hub 或 workspace tab 时，通过 `pathForPane` 构造目标路径，再使用 React Router 导航。
- 路由解析和路径构建放在 `src/models/routing.ts`。路由声明放在 `src/routes/`，页面行为留在 `WorkspacePage` 附近。
- Zustand 只保存不属于 URL 的辅助 UI 状态，例如偏好设置、折叠分组、hub 选择、composer 状态和临时 UI flags。
- 路由变化相关 effect 应保持显式且范围有限，只处理辅助状态，例如更新 `activeConversationId`、关闭临时工具，或把 route alias 替换为规范路径。
- 新增或重命名工作区 pane 时，同步更新路由声明、`src/models/routing.ts`、tab 推导、sidebar 选择行为、路由测试和架构图。

## 数据流

- 把 `src/api/` 当作传输边界。API 模块负责 endpoint path、请求 payload、响应类型、底层错误映射，以及与 OpenAPI/server 返回形态的兼容；不要在这里承载 React 状态、渲染决策或页面专属默认值。
- 原始 API 响应进入大范围 UI 代码前，如果转换逻辑会复用、足够复杂或需要回归测试，先转换成前端应用使用的形态。纯转换 helper 放在 `src/models/<domain>.ts` 或聚焦的 model 模块里。
- 路由页面或页面拥有的 hook 负责组合数据加载、mutation、loading/error/empty 状态和页面专属默认值。只要还没有其它页面复用，就把这层编排留在路由附近。
- 共享组件应接收已经整理好的 props 或聚焦的 callback。组件可以展示业务状态，但不要直接 fetch；除非它是 `src/components/business/` 下有明确跨页面用途的 app-aware 组件。
- `csgclaw-ui` 的基础组件通过 props 接收数据，依赖限定在包内和声明的外部库。
- 实时事件、轮询和共享订阅放在 `src/shared/realtime/`；如果只有一个页面消费，放在页面拥有的 hook 里。能复用 HTTP 数据的 model helper 时，实时 payload 也通过同一套 helper 归一化。
- mutation 流程保持显式：在页面/controller 层调用 API，在一个明确位置更新本地或共享状态，并通过 props 暴露 loading、disabled 和 error 状态。只有回滚行为清晰时才使用 optimistic update。
- 只有状态确实需要跨远距离路由或布局区域共享时，才引入全局 store 或 context。单一可见 owner 的数据优先使用页面本地 hook 和派生 props。
- 优先测试数据流中的纯逻辑：API shape adapter、model normalizer、serializer、routing helper 和状态流转 helper。组件测试只补用户可观察的 wiring。

### Workspace Controller 分层

- `src/hooks/workspace/useWorkspaceController.ts` 只作为 `WorkspacePage` 的组合层。它负责汇总共享数据、调用聚焦的 controller hooks，并组装 sidebar、route views 和 overlays 消费的 props。
- 不要把大块业务流程直接加回 `useWorkspaceController.ts`。workspace 行为放在 `src/hooks/workspace/` 下的聚焦 hook 中:
  - `useConversationController`: rooms、邀请、当前 conversation 状态、IM realtime events、消息输入框、mentions、消息列表滚动，以及 conversation modal props。
  - `useAgentController`: agent 列表和详情页状态、创建/编辑 modal、manager profile setup、manager rebuild、provider auth、agent actions、agent direct message，以及 template publishing。
  - `useUpgradeController`: upgrade modal 状态、apply-upgrade mutation、upgrade status 更新和重连轮询。
  - `useProfilePreviewController`: participant/agent preview popover 状态、outside-click 处理和 preview actions。
- 如果 ownership 清楚，可以继续拆小的辅助组合 hook，例如 shell 偏好/theme/localStorage wiring，或 Hub selection refresh 状态。
- `useWorkspaceNavigation` 只负责 pane 导航和同步路由派生状态，不要持有 member menu、channel tools 这类 feature UI state。
- Controller hooks 可以调用 API 并更新 query/local state；纯解析、归一化、序列化和路由 helper 仍应放在 `src/models/` 或 `src/shared/`。
- 新增 workspace feature 时，先判断哪个 controller 拥有该用户流程。只有新功能有独立生命周期或状态面、放进已有 controller 会明显膨胀时，才新增 controller。

## i18n 与文案

- 需要翻译的用户可见文案放在现有 i18n message 结构里。
- 页面私有组件沿用当前模式，通过传入的 translator 函数获取文案。
- 除非当前路径本来就未国际化，否则不要在组件里硬编码新的双语 UI 文案。
- 代码注释和开发文档默认用英文；如果明确维护中文 companion 文档，再同步中文版本。

## 可访问性

- 交互元素尽量使用原生 button 和表单控件。
- 只有图标的按钮需要 `aria-label`，通常也需要 `title`。
- 可点击的非 button 元素必须保留键盘访问能力，或者直接改成 button。
- 不要移除可见 focus 状态。
- 操作可能失败时，loading、disabled 和 error 状态要在 UI 中明确表达。

## 测试与验证

- 前端 TypeScript、import 路径、包依赖或配置变化后，运行 `pnpm --dir web/packages/app typecheck`，并在交付前修复缺失类型声明和类型报错。
- 前端源码变化后，运行 `pnpm --dir web/packages/app lint`。
- 提交或共享改动前，运行 `pnpm --dir web/packages/app format:check`；需要应用 Prettier 格式化时运行 `pnpm --dir web/packages/app format`。
- 运行 `pnpm --dir web/packages/app test` 执行前端 Vitest 测试。
- 运行 `pnpm --dir web/packages/app check` 执行标准前端验证组合。
- 需要验证打包但不想改 `web/static-dist` 时，运行 `pnpm --dir web/packages/app exec vite build --outDir /private/tmp/csgclaw-web-build --emptyOutDir`。
- 只有确实需要更新嵌入产物时，才运行 `pnpm --dir web/packages/app build`。
- 数据整理、路由解析、格式化、parser、serializer、状态流转 helper 应优先补纯单元测试。典型目标包括 `src/models/**`、`src/shared/lib/**`，以及组件包里不依赖 React 渲染的纯逻辑 helper。
- 纯单元测试放在 `tests/models`、`tests/shared` 或匹配语义的专门目录下，保持小而聚焦：覆盖表格化边界、非法输入、默认值和回归案例；函数调用足够时，不要为了测试而渲染 React。
- 组件行为用 React Testing Library + jsdom：渲染公开组件，用 role/label/text 查询，用 `userEvent.setup()` 驱动交互，并断言用户可见输出、disabled/loading/error 状态或回调。
- 如果逻辑已经抽出来，不要用组件测试替代单元测试。先直接测纯 helper，再给用户可观察的组件 wiring 补一两个行为测试。

## 构建产物

- 不要手动编辑 `web/static-dist`。
- 使用前端构建流程重新生成 embedded assets。
- 如果验证构建意外写入了 `web/static-dist`，需要说明，并且只在明确安全或获得确认后清理。

## 工作区契约与共享视图归属

`hooks/workspace/workspaceControllerContract.ts` 显式定义 ready/loading 联合类型，Context 使用该契约；共享侧栏契约位于 `hooks/workspace/contracts/`。根控制器组合数据和操作；`bindings/` 负责局部视图适配，`useModelProviderCreation` 负责模型服务创建、检查、刷新和导航。

路由页面负责适配 props。AppsPage 和 HubPage 共同使用 HubDetailPane，由 AppsPage 管理连接器的专属适配。AgentDetails、TeamDetailPane 和 ConversationWorkspace 是共享业务视图；AgentActivityPanel、AgentList 仍由 AgentPage 私有管理。业务组件和控制器不引用页面所属模块。页面之间可以通过 package 入口或同名路由组件进行组装，其他 helper 和私有组件归所属页面管理；规则无需逐个登记页面例外。

## 应用级主题与 UI Lab

`workspaceUiStore.theme` 保存用户偏好，`bootstrap/AppThemeSynchronizer` 负责 DOM 主题、持久化、系统变化订阅、Mermaid 和桌面 bridge 同步。页面和外壳控制器消费偏好，不再各自安装主题 effect。`shared/theme/theme.ts` 管理解析与默认深色退化。

本轮保留 `index.html` 现有首屏脚本：React 挂载前应用保存的 light/dark，system 仍回退到深色。AppThemeSynchronizer 在 React 启动后解析系统偏好，因此浅色系统下首次显示短暂深色的可能性继续保留。未来修改首屏脚本时必须同步更新 `internal/server/desktop_security.go` 的 `documentBootstrapCSPHash`，服务端回归测试校验源码哈希。运行时存储受限或系统 API 缺失不会阻断主题同步。

`lint` 运行 ESLint；`test` 和 `check` 通过 Vitest 运行 `tests/components/UiBoundaries.test.ts`。公共源码解析逻辑放在 `tests/helpers/sourceDependencies.ts`，检查直接 import、re-export 和写明路径的动态 import。

检查按目录职责判断：基础 UI 不依赖 API、控制器、页面及应用 storage/realtime/platform；共享业务组件和 hooks 不依赖页面模块；跨页组装使用公开页面入口。允许使用纯 model helper，不维护按组件名称写死的名单。

组件交互和字段状态的测试尽量放在组件旁边，公共测试工具放在 `tests/helpers/`。颜色与 token 归属在组件样式中审查；CSS 级联、主题颜色及视口行为补真实浏览器验证，不再按特定组件名单禁止一组 CSS 字符串。

在 `web/packages/app` 运行 `corepack pnpm ui:lab`，使用项目固定包管理器打开 `ui-lab.html`。展示入口直接使用生产组件，无需后端、账号或控制器，且不进入生产构建。验收明暗主题、错误状态、长列表和嵌套弹窗；Portal 裁切、视口碰撞和焦点行为必须补真实浏览器验证。
