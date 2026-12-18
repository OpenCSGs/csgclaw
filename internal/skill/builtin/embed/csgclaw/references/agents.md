<!-- 场景手册：仅在 SKILL.md 路由命中「智能体：创建、配置、启停、日志、重启验收、自我修改保护」时读取。 -->

# CSGClaw 智能体管理

一句话：**你是 Super Agent 的主入口之一，可以修改其他智能体，但必须先判断“改谁、改什么、会不会重启”；创建时先做能力画像，模板优先、技能补齐，最后必须验收。**

> **内置 Manager**：以下通用命令受当前身份限制。新建只走 §3.4 的参与者流程；验收用 `agent get`，跳过 `agent logs` 并注明未核验日志。不要调用 Worker 的 `agent tool`、`agent delete` 或 `agent create --replace`。权限不足即停止，不切换凭证。

## 0. 六条硬规则（每次执行前先读）

1. **配置变更可能触发重启**：`agent update`、`agent instructions set`、`agent skill/mcp add/remove`、`agent create --replace` 可能让智能体重启；`agent skill/mcp enable/disable` 等通常是热更新。命令返回成功不等于已经可用；以响应里的 `restart_required` / `runtime_state` 和 `agent get` 的 `runtime.state=running` 为准。
2. **改“自己”要格外谨慎**：目标智能体就是当前智能体时，先提醒用户可能中断当前对话；一次只改一项；不要 `agent stop` / `agent start` 自己；依赖变更后的自动重启，等它恢复。
3. **禁止智能体“自杀”**：任何智能体都不得 `agent archive` 或 `agent delete` 自己。即使用户要求，也要明确拒绝并说明：请让另一个智能体执行，或由用户在 CSGClaw 界面手动操作。
4. **创建不是先建空壳**：先做角色/能力画像 → 本地/云端模板匹配 → 技能盘点（`skill-installer` 优先，`skill-creator` 补齐）→ 连接器 → 创建/配置/启动/验收。
5. **允许改其他智能体，但要可控**：Super Agent 是用户的主入口，可以改其他 Agent 的人设、技能、模型/provider；但先读后写、先说明影响、重大变更先确认，改完必须验收。不要顺手扩权。
6. **工具开关走 agent tool**：运行时工具用 `agent tool list/show/enable/disable` 查看和切换；若控制项标记 `requires_authorization`，按服务端要求由用户确认/授权。不要绕过 `agent tool` 改配置。

## 1. 适用边界

适用：

- 创建/查看/修改/启动/停止/归档/恢复/删除本机智能体。
- 改人设、换模型/provider、设置环境变量。
- 查看运行状态、日志、归档影响。
- 给智能体挂载/启停 skill、MCP、知识库、工具权限（`agent tool`）。
- 与本地智能体同步对话或执行一轮（`agent chat` / `agent exec`）。
- 从模板创建智能体；创建后做重启验收。
- 处理“智能体自己改自己”和“不要删除自己”的安全场景。

不适用：

- 搜索/安装/上传技能包 → `references/skills.md`（并结合内置 `skill-installer` / `skill-creator`）。
- 绑定飞书机器人/用户、App/连接器 → `references/connections.md`。
- 云端智能体列表/收藏/克隆/私聊派单/发布 → `references/cloud.md`。
- 保存/发布模板 → `references/templates.md`。
- 任务分诊与多智能体协作 → `references/super-agent.md` + `references/tasks.md`；任务监控 → `references/monitoring.md`。

## 2. 先定位对象，并判断是不是“自己”

```bash
csgclaw-cli -o json agent list                 # --archived 列归档；--filter running 只列运行中
csgclaw-cli -o json agent get --id <agent-id>
csgclaw-cli -o json agent logs <agent-id> -n 50
```

判断当前智能体身份，按优先级：

1. 环境变量 `CSGCLAW_CALLER_AGENT_ID`；
2. 当前运行时上下文提供的 agent id / participant id；
3. `agent list` 中与当前智能体名称匹配的项；
4. 仍不确定 → 直接问用户，不要猜。

**风险分级：**

| 操作 | 对别的智能体 | 对当前智能体自己 |
| --- | --- | --- |
| `list` / `get` / `logs` | 安全 | 安全 |
| `update` / `instructions set` | 允许；会重启，先说明影响并验收 | 会重启；先确认影响，不手动 stop/start |
| `skill/mcp/knowledge` add/remove | 允许；通常触发重启，先说明影响并验收 | 通常触发重启；先确认影响 |
| `skill/mcp` enable/disable | 允许；多为热更新，按响应 `restart_required` 验收 | 先确认；按 `restart_required` 验收 |
| `agent tool` 开关 | 允许；需授权的控制项由用户确认，Agent 不能自授 | 默认不做；交给用户或另一智能体 |
| `agent chat` / `agent exec` | 安全；要求目标 `running`，不建任务/房间 | 安全（重启窗口内可能不可用） |
| `create --replace` | 覆盖并重启，需确认 | 默认不做；必须用户明确，并交给另一个智能体/界面 |
| `stop` / `start` | 可执行，需确认 | **不执行** |
| `archive` / `delete` | 可执行，需确认 | **禁止** |

### 2.1 修改其他智能体的控制面规则

Super Agent 可以直接承担“改其他 Agent”的工作，不必把这类操作全部推回给人。但按以下顺序：

1. **确认目标**：用 ID 确认，不用同名猜测；先 `agent get` 读取当前人设、模型、provider、技能和状态。
2. **确认授权**：用户明确要求，或任务确实需要（例如执行者模型不可用，必须换模型才能继续）。人设/模型/技能/工具权限变更默认先说明并确认。
3. **留改前快照**：把 `agent get` 的关键字段和人设保存到工作区临时文件；能导出的先导出，便于回滚。
4. **一次一类变更**：先改人设/模型/技能中的一项，验收后再改下一项；不要一次性叠加。
5. **重启验收**：按第 5 节 `wait-agent` 等 `runtime.state=running`，查日志，做一次最小真实调用。
6. **报告**：说明改了哪一项、改前/改后、是否重启、日志结论、验证结果、回滚方式。
7. **不扩权**：用户只说改人设，不要顺手加 MCP、改工具权限、换可见范围、开公网或改其他 Agent。

**改自己**仍按第 6 节的更严格规则；**自我归档/删除**始终禁止。

## 3. 创建智能体：先画像，再选模板，再补技能

### 3.1 能力画像（先和用户确认）

创建前至少确认：

- 角色与服务对象：它替谁做什么？
- 核心任务：3–5 个高频场景。
- 交付物：报告、表格、消息、代码、审阅意见等。
- 边界与禁止事项：不能做什么、哪些必须人工复核。
- 需要的技能/工具：搜索、文档、PDF、代码、浏览器、飞书、GitLab、知识库等。
- 运行方式：runtime、模型/provider、预算/频率。
- 人工复核点：哪些结果不能自动对外。

信息不全时，先给合理默认并标注假设；只有会影响正确性时才追问。

### 3.2 模板优先（本地 + 云端）

```bash
csgclaw-cli -o json template list --scope local
csgclaw-cli -o json template list --scope remote --official-and-owned
csgclaw-cli -o json template get <template-id-or-namespace/name>
```

匹配维度：

- 角色/人设是否接近；
- 已带技能、MCP、连接器是否覆盖需求；
- 运行时/模型是否可用；
- 是否包含不该复用的隐私或内部配置。

有合适模板 → 用 `--from-template` 创建。没有合适模板 → 先创建一个最小智能体：可以用内置 `builtin.codex-worker` 作为运行时基线，再按画像定制人设和资源；如果用户要求完全从零，则直接指定 `--runtime` / `--image` / `--profile`，不套业务模板。如果这是一个会复用的角色，完成后再用 `references/templates.md` 保存为模板。

### 3.3 技能盘点与补齐（能力基础盘）

创建智能体时不要跳过这一步：

1. **先找现成技能（优先）**：使用内置 `skill-installer` 技能，按业务词搜索并安装。
2. **没有再创建**：没有合适技能时，使用内置 `skill-creator` 技能编写 `SKILL.md` 和必要脚本。
3. **落到 CSGClaw**：用 `references/skills.md` 的 `skill import` / `skill install` 把技能放进工作区。
4. **挂到智能体**：用本 skill 的 `agent skill add` / `enable` 挂载。
5. **重启验收**：按第 5 节等待 running，并做一次真实调用。

> `skill-installer` / `skill-creator` 是能力发现与创作层；`references/skills.md` 是 CSGClaw CLI 的安装/导入执行层。两者是联动关系，不是二选一。

### 3.4 创建

**内置 Manager 专用流程**（新建智能体、团队补员和飞书建人均适用）：

1. 先用 `agent list` 和 `participant list --channel csgclaw` 核对现有对象。重名先澄清；仅在用户明确要求新建时执行。
2. 按 §3.2 查询并核对模板，使用返回的原始模板 ID。用户明确要求从零创建时省略 `--from-template`。

```bash
csgclaw-cli -o json participant create --channel csgclaw --type agent --bind create --role worker \
  --name "<用户指定名称>" --from-template <template-id>
```

3. 回读参与者绑定的 `agent_id`，用 `agent get --id <agent-id>` 验证状态。失败或结果不明时先核对是否已创建，不要重复建人。到此结束创建流程。

**以下创建和替换示例仅限具备相应权限的外部 CLI**：

```bash
csgclaw-cli agent create \
  --id agent-my-assistant \
  --name "我的助理" \
  --description "帮我整理会议和文档" \
  --runtime codex \
  --from-template <chosen-template>
```

没有合适模板时：

```bash
csgclaw-cli agent create \
  --id agent-my-assistant \
  --name "我的助理" \
  --description "帮我整理会议和文档" \
  --runtime codex \
  --from-template builtin.codex-worker
```

参数：

| 参数 | 说明 |
| --- | --- |
| `--id` | 智能体 ID；不填由服务端生成 |
| `--name` | 显示名称 |
| `--description` | 简介 |
| `--runtime` | `codex`、`dsh` 等 |
| `--from-template` | 模板 ID；远端模板用 `namespace/name` |
| `--image` | 运行镜像 |
| `--profile` | LLM profile |

原地替换已有智能体是覆盖式操作：

```bash
csgclaw-cli agent create --replace --id <agent-id> --name "新名字"
```

默认会要求确认；`--force` 只能在用户明确要求“跳过确认/直接覆盖”时使用。**替换自己默认禁止。**

### 3.5 设置人设

```bash
csgclaw-cli agent instructions set --id <agent-id> --text "$(cat persona.md)"
csgclaw-cli agent instructions get --id <agent-id>
```

- `--text ""` 表示清空，执行前必须确认。
- 长人设优先从文件读取，不要在命令行里塞大段文本。
- `instructions get` 返回 `{instructions, effective}`：`instructions` 是自定义人设，`effective` 含平台/运行时注入规则；只改 `instructions`，不要把 `effective` 整段回写。
- 常驻 instructions 只写角色级职责、边界和偏好；任务 ID、当前任务事实和本次假设写进 room task body，不要写进常驻人设。
- 修改后按第 5 节等待重启并验收。

### 3.6 启动与首次验收

```bash
csgclaw-cli agent start <agent-id>
csgclaw-cli -o json agent get --id <agent-id>
csgclaw-cli agent logs <agent-id> -n 80
```

验收标准：`runtime.state` 为 `running`；日志无启动错误；需要时能用 `references/conversations.md` 发消息或 `agent exec` 验证。

## 4. 修改配置

```bash
csgclaw-cli agent update --id <agent-id> \
  --name "新名字" \
  --description "新的简介" \
  --model-id <model-id> \
  --provider-id <provider-id>
```

环境变量是 JSON 对象：

```bash
csgclaw-cli agent update --id <agent-id> --env-json '{"FOO":"bar"}'
csgclaw-cli agent update --id <agent-id> --env-json '{"OLD_KEY":null}'
```

规则：

- 只传要改的字段；不要用空值批量覆盖。
- 改模型前确认 provider/model 存在且可用。
- 改运行时/镜像可能影响已有会话，先说明影响。
- 工具开关用 `agent tool`，不要用 `agent update` 绕过工具控制。
- `agent update` 也接受 `--instructions`（等价于 `agent instructions set`）、`--runtime`、`--env-json`。
- **`agent update` 可能触发重启**；改完必须走第 5 节的重启验收。
- 不要在一次修改后立刻叠加第二次修改；先确认第一次已 running。

## 5. 重启等待与验收（重点）

> 不是每次修改都会重启：`agent skill/mcp enable/disable`、`agent tool` 等热更新接口直接返回 `restart_required` / `runtime_state`。返回 `restart_required=true` 或运行时状态变化时，再按本节等待；不确定就 `wait-agent` 验证到 `running`。

### 5.1 推荐：用 helper 等待

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id <agent-id> \
  --timeout 120 \
  --interval 5 \
  --contains "<期望出现在配置里的文本>"
```

`--contains` 可选，用来确认人设/字段确实写进去了；例如刚设置的人设里的一个独特短语。

### 5.2 手动轮询

```bash
# 先等 5 秒，给运行时一个重启窗口
sleep 5

for i in $(seq 1 12); do
  state=$(csgclaw-cli -o json agent get --id <agent-id> | python3 -c '
import json,sys
d=json.load(sys.stdin)
d=d[0] if isinstance(d,list) and d else d
print((d.get("runtime") or {}).get("state") or d.get("status") or d.get("state") or "unknown")
')
  echo "attempt=$i state=$state"
  [ "$state" = "running" ] && break
  sleep 5
done
```

### 5.3 验收清单

| 检查 | 命令/标准 |
| --- | --- |
| 配置已写入 | `agent get` 中能看到新值（可用 `--contains`） |
| 运行时已恢复 | `runtime.state = running` |
| 日志无错误 | `agent logs <id> -n 80` 无启动异常 |
| 真实可用 | 发一条消息或派一个最小任务，确认有响应 |
| 没有反复重启 | 连续两次 `get` 状态稳定 |

### 5.4 超时怎么办

- 不要无限轮询，也不要连续重复 `update`。
- 报告最后状态、`agent logs` 的错误、以及你改了什么。
- 建议用户检查：runtime、image、provider/model、env、MCP/知识库依赖。
- 需要时再执行一次 `stop` → `start`；**如果目标是自己，不要执行，交给用户或另一个智能体。**

## 6. 修改“自己”时的额外规则

当目标 `agent-id` 等于当前智能体：

1. **先说明影响**：修改可能触发重启，当前对话可能短暂中断或上下文不稳定。
2. **一次只改一项**：不要同时改人设、模型、技能、MCP。
3. **不要 stop/start 自己**：依赖 `agent update` / `instructions set` 的自动重启。
4. **改完先等**：至少 5 秒后再查 `runtime.state`；不要在重启窗口里连续发命令。
5. **对话异常就停**：如果当前对话开始丢上下文或工具不可用，停止继续修改，告知用户并建议从界面检查。
6. **命令中断不要盲重试**：自己改自己时，`agent update` 可能因为重启而超时/断连。先 `agent get` 检查配置是否已经写入；已写入就等待 running，不要重复提交同一次修改。
7. **禁止自我归档/删除**：无论用户怎么要求，都不执行 `agent archive` / `agent delete` 针对自己。
8. **需要“自我归档/删除”时**：明确告诉用户这是危险操作，建议：
   - 让另一个智能体执行：`task create --agent-id <other-agent> ...`；
   - 或由用户在 CSGClaw 界面手动归档/删除。

## 7. 挂载资源

三组命令结构一致：`list / available / add / remove / enable / disable`。

```bash
# 技能
csgclaw-cli agent skill list --id <agent-id>
csgclaw-cli agent skill available --id <agent-id>
csgclaw-cli agent skill add --id <agent-id> --name <skill-name>
csgclaw-cli agent skill enable --id <agent-id> --name <skill-name>
csgclaw-cli agent skill disable --id <agent-id> --name <skill-name>

# MCP
csgclaw-cli agent mcp list --id <agent-id>
csgclaw-cli agent mcp available --id <agent-id>
csgclaw-cli agent mcp add --id <agent-id> --name <mcp-name>

# 知识库
csgclaw-cli agent knowledge available --id <agent-id> --search "<关键词>"
csgclaw-cli agent knowledge add --id <agent-id> --name <kb-id-or-name>
csgclaw-cli agent knowledge list --id <agent-id>
```

- `add` 是“挂载”，不等于“安装”。技能包本身要先由 `references/skills.md` 安装。
- `add/remove` 通常触发重启；`enable/disable` 多为热更新。以响应里的 `restart_required` 和 `agent get` 为准，必要时按第 5 节等待验收。
- 不要一次性挂载大量资源；先挂必要项，再验证。

### 7.1 工具权限（agent tool）

```bash
csgclaw-cli agent tool list --id <agent-id>
csgclaw-cli agent tool show --id <agent-id> --name <control-id>
csgclaw-cli agent tool disable --id <agent-id> --name <control-id>
csgclaw-cli agent tool enable --id <agent-id> --name <control-id> [--authorize]
```

- 使用 `list` 返回的控制项 ID。一个开关可能联动多个底层工具（如 `shell_tool` 控制 `exec_command` 与 `write_stdin`）。
- `fixed_tools` 中的能力由运行时提供，只能查询（Codex 为 `request_user_input`）。
- 若控制项带 `requires_authorization: true`，启用时按服务端要求由用户确认并使用 `--authorize`；Agent 自身不能授予需要授权的控制项（会返回 `tool_authorization_required`）。
- 个人云盘可用时，`list` 还会返回 `drive_upload` / `drive_list` / `drive_search` / `drive_delete`；如遇 `drive_account_changed`，重新 `agent tool list` 获取当前 `drive_id` 后再操作。
- 响应里的 `restart_required=true` 表示配置已保存，重启后回读确认；`restart_retry_available=true` 时表示可等待/重试重启。
- 不要把 `agent tool` 当作绕过服务端授权的通道。

### 7.2 同步对话与单轮执行（agent chat / agent exec）

> 版本门控：这两个子命令在 2026-12-15 之后的 CLI 构建中才有；旧 CLI（如桌面版 v0.13.0-beta.5）会退回 `agent` 帮助输出。遇到时先 `csgclaw-cli --version` + `CSGCLAW_CLI` 指向匹配 CLI（见 `cli-conventions.md` §2），否则走 `task create --agent-id` 或创建/发消息的既有路径。`agent chat` 只支持流式文本交互（`--agent/--session-id/--model/--reasoning-effort/--timeout`），`--json/--format/--stream/--output-last-message` 属于 `agent exec`。

```bash
# 交互式多轮（同一 session，/exit 或 Ctrl-D 退出）
csgclaw-cli agent chat --agent <agent-id-or-unique-name>

# 单轮同步执行（别名 agent run）
csgclaw-cli agent exec --agent <agent-id-or-unique-name> "总结当前变更"

# 续会话 / stdin / JSONL / 流式 / 写最终回复到文件
csgclaw-cli agent exec resume --agent <id-or-name> <session-id> "展开第二点"
cat prompt.txt | csgclaw-cli agent exec --agent <id-or-name> --json -
csgclaw-cli agent exec --agent <id-or-name> --stream --timeout 5m "生成提纲"
csgclaw-cli agent exec --agent <id-or-name> --output-last-message out.txt "总结"
```

- `--agent` 接受 Agent ID 或唯一名称；目标必须 `running`，否则报 `agent_unavailable`。
- `--session-id` 或 `exec resume <SESSION_ID>` 续会话；会话 ID 可从 stderr 或 JSONL 的 `thread.started` 事件取得，需符合 path-safe 规则。
- 输入：位置参数、`--prompt`、`--stdin` 或 `-`；位置参数与管道同时提供时，管道内容作为附加上下文。
- 输出：默认 stdout 只输出最终文本，进度/诊断在 stderr；`--stream` 实时输出正文；`--format json` 输出最终 JSON；`--json` 等价 `--format jsonl`（`thread.started` / `turn.started` / `item.completed` / `turn.completed` / `turn.failed`）。
- `--model` / `-m`、`--reasoning-effort` 仅适用于 Codex Agent；`--timeout` 接受 `5m` 等时长。
- `-o` / `--output-last-message` 只写最终回复到文件，**不是全局输出格式**；用 `--format json` 输出 JSON，或用 `--json` 输出 JSONL。
- **边界**：`agent chat/exec` 走 Agent Session API，不创建 room/message/task，不进入 GUI 任务列表，也不能用 `monitor-task`。适合单轮问答、脚本调用、内部辅助调用；需要交付追踪、GUI 可见性、多角色协作或异步执行时仍用 `task create` / 房间任务。
- 失败、中断或流未正常完成时返回非零退出码；记录错误并向用户说明。

## 8. 生命周期

```bash
csgclaw-cli agent start <agent-id>
csgclaw-cli agent stop <agent-id>
csgclaw-cli agent archive-impact --id <agent-id>
csgclaw-cli agent archive <agent-id>
csgclaw-cli agent restore <agent-id>
```

- 归档会禁用并隐藏智能体，但保留数据；恢复后定时任务仍保持暂停。
- 删除只允许针对已归档智能体：

```bash
csgclaw-cli agent archive <agent-id>
csgclaw-cli agent delete <agent-id> --name "<exact-name>"
```

- `agent delete --all` 会删除所有已归档智能体，必须二次确认。
- 不要自动加 `--force`。
- **目标是自己时，禁止 `archive` / `delete`。**

## 9. 日志与诊断

```bash
csgclaw-cli agent logs <agent-id> -n 100
csgclaw-cli agent logs <agent-id> -f
```

排查顺序：

1. `agent list` 看状态是否 running。
2. `agent get` 看 runtime、model、环境变量、资源。
3. `agent logs` 看启动/请求错误。
4. 检查 CLI 与服务连接：`csgclaw-cli --version`、`agent list`。
5. 检查资源依赖：模型 provider、MCP、知识库、技能是否可用。
6. 需要时重启：`stop` → `start`（自己除外）。

常见现象：

| 现象 | 先查 |
| --- | --- |
| 智能体不回复 | 状态、日志、模型配置、房间成员 |
| 改人设不生效 | 是否保存成功、是否还在重启、是否被模板/运行时覆盖 |
| 挂技能不生效 | 技能是否安装、是否 add/enable、是否重启完成 |
| 启动失败 | runtime、image、env、provider |
| 删除失败 | 是否已归档、`--name` 是否精确、目标是否是自己 |

## 10. 安全与质量

- 创建/替换/删除/归档前确认目标 ID 和名称；不把用户隐私、密钥写进 description/instructions/env。
- 可以改用户已有智能体的模型或人设，但先说明变更点、记录改前状态、重大变更先确认；不要顺手扩权。
- 不把“已创建”说成“已可用”：至少做一次 `get`/`logs` 和真实调用验收。
- 修改后必须报告：改了哪一项、是否重启、`runtime.state`、日志结论、验证结果。

## 11. 被派任务前的体检

任何 `task create --agent-id` 或团队任务前，先确认这个智能体能跑：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>
```

检查：

- `runtime.state=running`；
- `runtime_name` 非空；
- `model_config.model_id`、`model_config.model_provider_id` 非空；
- 日志无 fatal/panic 或 model/provider 不可用错误。

失败时先修复（启动、改模型/provider、重启验收），不要直接创建任务。团队任务用 `--team <team-id>` 检查 lead + 所有成员。
