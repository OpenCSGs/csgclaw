# CSGClaw 前端设计指南

[English](DESIGN.md) · [开发规范](../docs/tech/web/development.zh.md) · [组件规范](../docs/tech/web/ui-components.zh.md) · [交互规范](../docs/tech/web/interaction-design.zh.md)

适用于所有新旧页面、桌面端共用界面、共享组件、浮层和独立入口。详细规则见上方规范，组件参数和 Token 取值以源码为准。

## 1. 先明确用户任务

写代码前先说清用户要完成什么、主操作是什么、哪些状态会改变操作结果。列出受影响的入口，包括弹窗和共用组件的调用页面。先查[业务组件](packages/app/src/components/business)和[公共组件](packages/csgclaw-ui/src/index.ts)，每个任务保留清晰的主操作。

## 2. 按用途选择 Token

| 用途 | [应用页面](packages/app/src/shared/styles/tokens.css) | [组件库内部](packages/csgclaw-ui/src/theme.css) |
| --- | --- | --- |
| 正文 | `--text` | `--csgclaw-ui-text` |
| 辅助文字 | `--muted` | `--csgclaw-ui-muted` |
| 面板背景 | `--panel` | `--csgclaw-ui-panel` |
| 分隔线 | `--line` | `--csgclaw-ui-line` |
| 强调色 | `--primary` | `--csgclaw-ui-primary` |
| 8px 间距 | `--space-2` | `--csgclaw-ui-space-2` |
| 8px 圆角 | `--radius-md` | `--csgclaw-ui-radius-md` |
| 正文字号与行高 | `--type-body`、`--type-body-line-height` | `--csgclaw-ui-type-body`、`--csgclaw-ui-type-body-line-height` |
| 输入框聚焦 | `--input-shadow-focus` | `--csgclaw-ui-input-shadow-focus` |
| 小阴影 | `--shadow-sm` | `--csgclaw-ui-shadow-sm` |

例如分组数量属于辅助信息，使用 `color: var(--muted)`。固定灰色可能只适合浅色主题，不能仅凭色值相同替换。页面使用应用变量，组件库内部使用带前缀的主题变量。独立 HTML 无法加载应用主题时复用本地语义变量，预览仅检查宿主界面。

## 3. 按行为选择组件

应用统一从 `@/components/ui` 导入。可查看[可运行示例](packages/app/tests/components/DesignGuide.test.tsx)，或执行 `pnpm --dir web/packages/app ui:lab` 查看组件状态。

| 场景 | 公共组件 | 选择依据 |
| --- | --- | --- |
| 执行操作 | `Button` | 默认 md 和 secondaryGray。主操作用 primary，紧凑行用 sm，提交中用 loading 防止重复操作。 |
| 纯图标操作 | `IconButton` | 传入 icon 和本地化 label。含义不清时，在悬停和聚焦时提供提示。 |
| 页面跳转 | `LinkButton` | 按钮式链接保留 href。普通链接和分区导航保留原有语义。 |
| 输入 | `Field`、`TextInput`、`TextArea` | 每个字段关联一个控件、标签和错误。长内容使用多行输入，紧凑单行输入可选 sm。 |
| 选择 | `Select`、`Combobox` | 固定选项传 options。长列表需要搜索时使用后者，提供本地化 searchPlaceholder 和 emptyLabel。 |
| 开关 | `Switch` | 默认 md，密集列表可用 sm。提供可访问名称、checked 和 onCheckedChange。 |
| 弹窗 | `DialogRoot`、`DialogTrigger`、`DialogContent`、`DialogHeader`、`DialogTitle`、`DialogCloseButton`、`DialogBody`、`DialogFooter` | 提供标题，长表单使用 scrollBody。检查 Escape 关闭和焦点返回。 |
| 状态与反馈 | `StatusBadge`、`InlineError`、`EmptyState` | 用文字表达状态。区分无结果与加载失败，给出恢复路径。 |

## 4. 布局

普通布局使用工具类，稳定的组件样式使用同目录 CSS Modules。间距放在外层容器，控件自身管理字体、聚焦、悬停和禁用样式。中等宽度和窄屏都要能看到标题、操作和关闭入口。跨组件浮层使用 `--z-modal`、`--z-tooltip` 等变量，局部堆叠可以使用小整数。

## 5. 交互

按场景验证悬停、键盘聚焦、选中、禁用、加载、输入错误、空态、失败与重试。失败保留输入，提交防重，输入法确认不应触发提交。检查长名称和翻译后的文案。例如修改密集列表中的一个开关时，应确认相邻行没有跳动。

## 6. 能力缺口与例外

1. 先查组件已有变体和尺寸，再尝试用外层布局组合。
2. 单页特殊行为留在页面内。多个页面重复使用的产品交互抽为业务组件。
3. 缺少通用控件或语义变量时，列出使用页面和缺失状态，与设计和前端确认含义，再同步更新公开接口或主题、示例及测试。
4. 保留必要的原生行为。例如上传按钮可以配合隐藏文件输入。请求失败要展示错误说明，当前徽标没有错误色，不能用警告状态代替失败。

例外须记录位置、对应规则、原因和影响状态。临时例外关联跟进议题，避免整目录豁免。

## 7. 提交前检查

修改指南后运行 `pnpm --dir web/packages/app exec vitest run tests/components/DesignGuide.test.tsx` 验证示例。

- 在仓库根目录执行 `pnpm --dir web/packages/app check`。若应用已声明 design:check 脚本，针对评审目标同时运行 `pnpm --dir web/packages/app design:check`。分别记录跳过和失败项。
- 浏览器实测任务完成、取消、重试、Tab、Escape、明暗主题、中英文、长内容、窄屏和中等宽度。共享组件还要检查 UI Lab 和实际使用页面。
- Scion 评审中写明版本、任务、复用组件和变量、例外、浏览器、语言、主题、窗口尺寸及缩放。对适用的 LAY、TXT、LOC、FORM、FLOW 规则标注通过、失败、不适用或未验证，并解释原因。可见问题附修复前后证据。

### 评审证据

两版使用相同入口、数据、视口、缩放、主题和语言。通过 [UI Lab](packages/app/ui-lab.html) 对照产品字阶、实际控件和标明来源的设计参考。在应用目录运行 `design:test`、`design:registry`、`design:check --all --summary`。按[评审流程](../docs/tech/web/design-check.md)检查新增项，在[覆盖表](../docs/tech/web/design-coverage.md)按任务记录浏览器结果。扫描完成后仍需人工验收。
