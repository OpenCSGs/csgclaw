# csgclaw-cli 共享执行约定

> v3.1 起优先使用 `scripts/csgclaw_cli.py`：它会自动定位 CLI、找到/启动桌面版、等待服务并写入状态缓存（`bootstrap` / `init` / `state`）。下面的手工查找仅用于 helper 不可用或需要自定义路径时。

## 0. 外部 Agent 第一次接入

本技能可以被本机 Codex、Claude Code 等外部 Agent 使用；外部模式只需要 shell：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap
python3 "<本技能目录>/scripts/csgclaw_cli.py" state
python3 "<本技能目录>/scripts/csgclaw_cli.py" doctor
```

- `bootstrap`：找 CLI → 找桌面版 → 服务不可达时尝试启动 → 等待服务 → 写缓存。
- `--no-launch`：只探测，不自动打开桌面版（headless/远程/CI）。
- `--wait`：等待 CLI/服务就绪的秒数，默认 90。
- `--endpoint` / `--token`：连接远程服务；token 不打印、不写缓存。

完整接入步骤、平台启动命令和限制见 `external-agent.md`。

## 1. 可移植地定位可执行文件

按顺序查找，**不要假设某台机器的固定路径**：`CSGCLAW_CLI` 环境变量 → PATH 上的 `csgclaw-cli` → 桌面版常见安装位置（仅兜底）→ 用户提供的路径。

`bootstrap/doctor/init` 已实现这套查找并在状态里给出 `cli` 与 `cli_version`；helper 不可用时手工确认：

```bash
CLI="${CSGCLAW_CLI:-$(command -v csgclaw-cli || true)}"
[ -n "$CLI" ] || CLI="/Applications/CSGClaw.app/Contents/Resources/backend/csgclaw/bin/csgclaw-cli"   # macOS 兜底
[ -x "$CLI" ] && "$CLI" --version || echo "未找到 csgclaw-cli：设置 CSGCLAW_CLI 或加入 PATH" >&2
```

Windows 通常用 `where csgclaw-cli` 或 `%LOCALAPPDATA%\Programs\CSGClaw\` 定位；skill 不写死盘符。

## 2. 服务与鉴权

| 配置 | 环境变量 | 全局参数 | 默认 |
| --- | --- | --- | --- |
| 服务地址 | `CSGCLAW_BASE_URL` | `--endpoint` | 由 CLI/桌面版自身配置决定 |
| 访问令牌 | `CSGCLAW_ACCESS_TOKEN` | `--token` | 空 |

```bash
# macOS / Linux：只有 CLI 报连接失败、或用户明确指定时才覆盖
export CSGCLAW_BASE_URL="<user-provided-endpoint>"
export CSGCLAW_ACCESS_TOKEN="<token>"
```

```powershell
# Windows PowerShell
$env:CSGCLAW_BASE_URL = "<user-provided-endpoint>"
$env:CSGCLAW_ACCESS_TOKEN = "<token>"
```

- **不要默认写 `127.0.0.1:18080`**；不同安装、容器或远程模式端口可能不同。
- 先跑 `doctor` 或 `agent list`，让 CLI 用自己的配置连接。
- 连接失败时先问用户 endpoint，不要猜端口。
- CLI 与正在运行的服务版本可能不一致（例如 PATH 上的 CLI 指向旧版 App，服务却是新版构建）；新命令报 `unknown` 时先查 `csgclaw-cli --version`，用 `CSGCLAW_CLI` 指向与运行服务匹配的 CLI，再执行 `scripts/csgclaw_cli.py init --refresh`。

## 3. 全局参数位置

CLI 只解析命令最前面的全局参数：

```bash
csgclaw-cli -o json agent list              # ✅
csgclaw-cli --endpoint <url> agent list     # ✅
csgclaw-cli agent list -o json              # ❌ flag provided but not defined
```

> `agent exec` / `agent run` 的本地 `-o` 是 `--output-last-message`，不是输出格式；用 `--format json` 输出 JSON，或用 `--json` 输出 JSONL。

## 4. 输出格式

- 默认格式随输出目标切换：**终端默认 `table`，管道/重定向默认 `json`**（v0.13.0-beta.5 与 2026-12-15 dev 构建实测一致）；不要依赖它来判定格式；
- 脚本一律显式 `-o json`；需要给人看时再显式 `-o table`；
- `task`、`scheduled-task`、`template list`、`message read` 等命令本身固定输出 JSON。

## 5. ID 与名称

- 大多数命令要求 **ID**：`agent-xxxxx`、`room-xxxxx`、`pt-xxxxx`、`team-xxxxx`、`task-xxxxx`。
- 少数位置支持名称：`participant bind --agent <name-or-id>`、`agent chat/exec --agent <id-or-unique-name>`（名称必须唯一，脚本优先用 ID）。
- 不要猜 ID。先列：

```bash
csgclaw-cli -o json agent list
csgclaw-cli -o json participant list
csgclaw-cli -o json team list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh     # 房间：不要裸跑 room list（§6.2）
```

用 `scripts/csgclaw_cli.py resolve <agent|room|participant|team|template> <名称>` 模糊解析；`resolve room` 读 `rooms` 索引，`--refresh` 强制刷新。

## 6. 重试幂等

| 场景 | 稳定 ID 参数 |
| --- | --- |
| 发消息 | `--client-message-id` |
| 房间任务消息 | `--message-id` |
| 追加规划 | `--request-id` |
| 创建房间 | `--request-id` |

重试时复用同一个 ID，避免重复消息/重复计划。

### 6.1 任务派出后的监控

任务创建/提交/分派成功后至少做一次监控，不能任务出去就结束：

```bash
python3 <skill-dir>/scripts/csgclaw_cli.py monitor-task --task <task-id> --timeout 900 --interval 15
```

- 429/500/超时：退避 30–120 秒重试，同一错误最多 2 次；模型/provider 错误先修配置再 preflight；failed/blocked 查原因。
- 超时返回 `monitoring_timeout`：继续监控或交给下一轮/定时任务，**不要重复派单**。
- **云端 Agent 例外**：没有本地 task 对象，也没有流式输出。不要用 `monitor-task`，用 `chat --room <room-id>` / `message list --room-id` 有界轮询最终消息（`cloud.md` §7）。

完整分类、重试规则、终态汇报见 `monitoring.md`。

### 6.2 大数据量与轮询（P0）

`room list` 和 `message list` 都能跑通，但在房间/消息多时返回体极大；任何脚本化或轮询客户端都必须按下面的方式处理，否则会重复传输近百 MB、解析失败或误判“回复已结束”。

#### `room list`：只取一次，落盘再筛

- 每个 room 对象内联完整 `messages[]` 和 `context_usage[]`；实测 500 个房间单次约 **105 MB**。
- 当前 CLI **没有** `room get`、`--limit/--offset`、`--fields`、`--with-messages`；`| head` / `| jq` 提前截断会得到**非法 JSON**。
- 禁止在循环里调用；每次调用都重复传同样历史，无法缓存。

```bash
# 用 helper：只拉一次，只保存轻量摘要
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --query "协作空间" --direct false
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --id room-xxxxx
```

- 缓存位置由 `CSGCLAW_SKILL_STATE_DIR` 决定（默认是各平台缓存目录）：只保存轻量索引，不保存原始聊天记录。`rooms-index-<摘要>.json` 是轻量索引（约 220 KB）；日常查询只读索引，`--refresh` 才重新拉取原始数据。
- 摘要字段：`id/title/type/is_direct/task_session/source_team_id/member_names/last_message_at/message_count`；`last_message_at` 和 `message_count` 由 helper 从 `messages[]` 计算。
- 房间索引和状态缓存按服务地址、访问令牌和调用方 ID 隔离。查询时沿用刷新时的参数或环境变量。升级后首次使用请运行 `rooms --refresh`，空列表也是有效缓存。旧版共享缓存不会自动读取或删除。若多个身份共用相同地址且没有独立凭证，请分别设置 `CSGCLAW_SKILL_STATE_DIR`。
- `verify-task` 默认复用该索引；目标房间不在缓存时自动刷新一次，`--refresh-rooms` 可强制刷新。

#### `message list`：按 message id 增量

- 每条消息的 `metadata.turn_progress` 可能内嵌整轮工具入参/输出，平均约 19 KB/条；90 条消息可达 1.7 MB。
- 当前 CLI **没有** `--after-id/--since/--tail/--limit/--no-metadata`；轮询只能靠客户端自己按 `id` 去重，避免 O(n²) 重复解析和打印。

```bash
# 发送并跟随到最终消息（推荐）
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat   --room room-xxxxx   --sender-id pt-xxxxx   --message "请汇总今天的进展"   --client-message-id "chat-20261213-1"   --timeout 300

# 只跟随，不发送
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat --room room-xxxxx --timeout 120 --after-id <msg-id>
```

#### 消息状态与内容坑

- **零宽占位**：生成中的消息可能先以 `content="\u200b"` 出现，随后原地增长/替换；`strip()` 后为空但 `content != ""`，不能据此判断“有内容”。
- 显示前清洗零宽字符：`\u200b`、`\ufeff`、`\u200c`、`\u200d`；清洗后为空就继续等。
- **完成判定**：优先看消息 id 是否以 `-final` 结尾，或 `metadata.csgclaw.delivery_kind == "final"`，或 `metadata.csgclaw.turn_progress.status` 为 `succeeded/failed/canceled`；不要只看顶层 `content`。
- **内容不稳定**：同一条消息的 `content` 会分块增长或被整段替换；如需展示增量，做“新内容前缀比较”，拿不到前缀就整段替换。
- **发送者名字**：`sender_name/sender_type` 常为 `null`；用 `room.member_names`（或 `members`）建一次 `sender_id -> 名称` 映射，不要每条消息重新查房间。
- **空输出**：超时/被中断时可能 stdout 为空但退出码未反映；脚本必须检查“返回码 + stdout 非空”再 `json.loads`，空输出按失败处理并重试/报错。

#### 脚本化“跟某个 Agent 聊天”

- 需要同步问一轮、脚本调用或内部辅助调用：可用 `agent exec --agent <id-or-unique-name> "..."`；它走 Agent Session API，要求 Agent `running`，**不创建 room/message/task，也不进入 GUI 任务列表**，不能替代交付/跟踪类任务。
- 优先用 `task create --agent-id`：它会复用该 Agent 的私聊/任务房间，GUI 可见，完成后还能回写结果。
- `room create --agent` **每次都会新建房间**，不要在循环里用它；当前也没有 `room ensure`。确需私聊房间时，先 `rooms --direct true --query <agent名>` 复用已有房间。
- 云端 Agent 没有本地 task 对象，用本节的 `chat --room` 有界轮询最终消息，不要 `monitor-task`。

## 7. 破坏性操作

以下操作必须先确认目标，并优先使用交互式确认：

```bash
csgclaw-cli template delete --id <id> --request-confirmation --confirmation-locale zh
csgclaw-cli team delete --id <id> --request-confirmation --confirmation-locale zh
csgclaw-cli cloud unpublish --agent <id> --request-confirmation --confirmation-locale zh
```

- `--confirmation-locale` 用 `zh` 或 `en`，与当前对话语言一致。
- `--request-confirmation` 只生成确认卡，不执行删除；把它作为当前回合的最后一步，等用户回复后再继续。
- 用户明确确认后，用返回的交互 ID 继续：`--confirmation-id <interaction-id>`（例如 `team delete --id <id> --confirmation-id <interaction-id>`、`template delete ...`、`cloud unpublish ...`）。
- 只有用户明确说“跳过确认/直接删/覆盖”时，才使用 `--force` 或 `--confirm <exact-id>`。
- 用户拒绝、跳过或回答不一致时按取消处理并报告；不要因为命令卡住就自动加 `--force`。

## 8. 智能体变更后的重启验收

以下操作可能触发智能体重启：

- `agent update`
- `agent instructions set`
- `agent skill add/remove`
- `agent mcp add/remove`
- `agent knowledge add/remove`
- `agent create --replace`
- `agent tool enable/disable`（看返回的 `restart_required`）

`agent skill/mcp enable/disable`、`agent tool` 等在 host runtime 上可能热更新而不重启；以响应里的 `restart_required` / `runtime_state` 和 `agent get` 为准。写操作返回成功 ≠ 智能体已经可用。必须：

1. 如响应要求重启或状态变化，等至少 5 秒（给运行时一个重启窗口）；
2. 轮询 `agent get`，确认 `runtime.state` 为 `running`；
3. 看 `agent logs` 是否有启动错误；
4. 做一次真实调用验证（发消息、`agent exec` 或派一个最小任务）。

推荐用 helper：

```bash
python3 <skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id <agent-id> \
  --timeout 120 \
  --interval 5 \
  --contains "<期望出现在配置里的文本>"
```

没有 helper 时：用 `agent get --id <id>` 读 `runtime.state`，每 5 秒轮询一次、最多约 60 秒（完整脚本见 `agents.md` §5.2）。

超时后不要无限重试，也不要连续重复修改；报告最后状态、日志错误和建议动作。

### 8.1 任务派发前

创建单智能体任务或团队房间任务前，先确认执行者能跑：

```bash
python3 <skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>
python3 <skill-dir>/scripts/csgclaw_cli.py preflight-agent --team <team-id>
```

检查 `runtime.state=running`、`runtime_name`、`model_config.model_id`、`model_config.model_provider_id`，以及最近日志中的 fatal/panic/model/provider 错误。团队房间任务必须检查 lead + 所有成员；任何一个不通过就不要创建任务。

创建后先做可见性自检：

```bash
python3 <skill-dir>/scripts/csgclaw_cli.py verify-task --task <task-id> --expect-assignment agent
python3 <skill-dir>/scripts/csgclaw_cli.py verify-task --task <task-id> --expect-assignment room --team <team-id>
```

## 9. 修改其他智能体与自我修改保护

### 9.1 修改其他智能体

Super Agent 可以改其他 Agent 的人设/技能/模型，但按 `agents.md` 的流程：先读后写、留改前快照、一次改一类、重大变更先确认、改完等待 running 并做最小调用。

工具开关单独走 `agent tool`（`list` / `show` / `enable` / `disable --id AGENT --name CONTROL`）；若控制项标记 `requires_authorization`，按服务端要求由用户确认并提供 `--authorize`，Agent 自身不能授予需要授权的控制项。

### 9.2 自我修改保护

- 目标智能体 = 当前智能体时，先确认身份：`CSGCLAW_CALLER_AGENT_ID`、运行时上下文里的 agent id，或 `agent list` 中与当前名称匹配的项；不确定就问用户。
- 自己改自己：先说明可能中断当前对话；一次只改一项；依赖 `agent update` / `instructions set` 的自动重启，**不要** `agent stop` / `agent start` 自己。
- 命令因自身重启而超时/断连时，先 `agent get` 检查是否已写入；已写入就等待 running，不重复提交。
- **禁止** `agent archive` / `agent delete` 自己；即使用户要求也拒绝，并建议交给另一个智能体（`task create --agent-id <other>`）或用户在界面操作。

## 10. 常见错误映射

报错速查表统一维护在 `troubleshooting.md` §2（含 `flag provided but not defined`、`unknown agent subcommand`、`connection refused`、`401/403`、`tool_authorization_required` 等）。先按报错原文查表，不要凭猜测改参数。

## 11. 写后回读

创建或修改后至少做一次读回：

```bash
csgclaw-cli -o json agent get --id <id>
csgclaw-cli -o json agent tool list --id <id>
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>   # 不要裸跑 room list
csgclaw-cli -o json scheduled-task list
```

确认字段、状态、成员、下一次运行时间与预期一致。

## 12. 安全底线

- 不打印飞书 App Secret、Verification Token、Encryption Key、API token、cookie、连接串；不把用户隐私、客户数据、内网地址写进公开模板或技能包。
- 不替用户做未经确认的外发消息、公开分享、删除、撤回、覆盖式替换；不绕过需要显式授权的工具控制。
- 不写死本机路径、端口、用户目录；不把“建议”说成“已经完成”，写操作失败要明确报告。
