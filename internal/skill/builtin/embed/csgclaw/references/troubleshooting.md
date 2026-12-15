<!-- 排查手册：仅在出现报错、连接失败、行为不符合预期时读取。 -->

# 报错与排查

## 1. 先按顺序排除

1. **CLI 是否存在**：`bootstrap` / `doctor` / `init --refresh`。
2. **服务是否可达**：`agent list` 能否返回。
3. **身份与权限**：token、participant、manager/worker 身份。
4. **对象是否存在**：`get` / `list` 确认 ID。
5. **参数位置与拼写**：`csgclaw-cli <命令> --help`。
6. **是否处于正确的房间/任务状态**：`rooms --id <room-id>` / `task get`（CLI 没有 `room get`，不要裸跑 `room list`）。

## 2. 常见报错

| 报错 | 原因 | 处理 |
| --- | --- | --- |
| `Python 3 not found` / `py` 不存在 | 机器没有 Python 3 或不在 PATH | 安装 Python 3；Windows 依次尝试 `py -3`、`python`、`.cmd` 启动器；仍没有就绕过 helper，直接调用 `csgclaw-cli` |
| `command not found: csgclaw-cli` | 未安装或不在 PATH | `bootstrap`；设置 `CSGCLAW_CLI` 指向可执行文件；桌面版从应用安装目录定位；不要写死路径 |
| `bootstrap` 找不到桌面版 | 安装路径非默认或未安装 | 让用户确认 `CSGCLAW_APP`；macOS 常见 `/Applications/CSGClaw.app`，Windows 常见 `%LOCALAPPDATA%\Programs\CSGClaw\CSGClaw.exe` |
| `bootstrap` 启动了但服务仍不可达 | 未登录/启动慢/endpoint 错 | 等 30–60 秒后 `bootstrap --no-launch`；检查登录与 `doctor`；不要让用户猜端口 |
| 外部 Agent 收不到房间/任务更新 | 外部模式没有实时事件 | 用 `message list` / `task get` / `monitor-task` 主动轮询；不要假装收到推送 |
| `flag provided but not defined: -o` | 全局参数放在子命令后，或把 `agent exec -o` 当成输出格式 | 全局 `-o json` 放在 `agent` 前；`agent exec` 内 `-o` 是 `--output-last-message`，JSON 用 `--format json` 或 `--json` |
| `unknown agent subcommand` / 新命令不存在 | 用了旧版 CLI（PATH 上的 CLI 与运行服务版本不一致；`agent chat/exec/tool` 需要 2026-12-15 之后的构建，桌面版 v0.13.0-beta.5 还没有） | 用 `CSGCLAW_CLI` 指向与运行服务匹配的 CLI，再 `init --refresh`；没有新 CLI 就退回 `task create --agent-id` / `agent update` 等既有命令 |
| `connection refused` | 服务未启动或 endpoint 错 | 先确认服务与用户 endpoint；不要猜端口；`doctor --refresh` 看 `endpoint_source` |
| `401 Unauthorized` | token 缺失/过期 | 检查 `CSGCLAW_ACCESS_TOKEN` 或 `--token`；不要在回复中打印 |
| `403 Forbidden` | 身份/权限不足 | 确认当前 participant 是否有该操作权限；不要改用其他身份重试 |
| `agent not found` | ID 错或已删除 | `agent list` 重新解析；名称不能替代 ID |
| `room not found` / `member not found` | ID 错或不在房间 | `rooms --refresh --id <room-id>` 确认；CLI 没有 `room get`，不要调用 |
| 团队房间 GUI 看不到 | 房间不是 on_demand，或 `source_team_id` 不对（`--team` 会同时写入 `task_session=true`） | `rooms --refresh --id <room-id>` 检查 `type=on_demand`、`task_session=true`、`source_team_id`；仍看不到就报告 GUI 缺陷 |
| `verify-task` 报 `task 不在 task list` | 任务记录未进入全局任务列表 | 先 `task get` 确认存在；不要重复建任务，按可见性缺陷报告 |
| `verify-task` 报 `room.source_team_id` 不匹配 | 房间不是绑定该团队的协作空间 | 用 `room create --type on_demand --team <team-id>` 重建/复用正确房间 |
| Team Task 执行房间是 `free` 且 `task_session` 为空 | 使用了 legacy Team Task | 改用团队房间 + 房间任务；见 `teams.md` §9 |
| `--cloud-agent and --connection-id must be used together` | 云端私聊缺参数 | 两个参数同时提供；`connection-id` 从 `cloud list` 取 |
| 云端 Agent `offline` / `busy` | 云端不可执行 | 不要派单；等待、换云端或改本地；向用户说明 |
| 云端 Agent 长时间没有输出 | 非流式/排队/离线 | 用 `message list` + `cloud list` 检查；不要重复发同一任务 |
| 把云端 ID 传给 `task create --agent-id` | 云端不是本地 Agent | 改用 `room create --cloud-agent`，或先 `cloud clone` 得到本地 ID |
| `collaboration room or manager unavailable` | 房间不是带 Manager 的 on-demand 房间 | 房间任务只能用于 on-demand + manager；普通群不能派任务 |
| `unread consumption requires an autonomous room` | 对非 autonomous 房间用了 `message read --unread` | 改用 `message list` 或进入 autonomous 房间 |
| `task ... belongs to room ..., not ...` | 传了错误的 `--room` | 去掉 `--room`，让 CLI 自动解析归属 |
| `attempt is required for room tasks` | 房间任务更新缺 attempt | `task get` 读取当前 attempt 后重试 |
| `task is not in a dispatchable state` | 任务未 plan/start 或已完成 | 先 `task plan` / `task start`；确认当前状态 |
| `agent is not running` / `agent_unavailable` | 智能体未启动（`agent chat/exec` 也要求 running） | `agent start`；等待 `runtime.state=running`；不要直接派任务 |
| `tool_authorization_required` | 该工具控制项需要用户身份显式授权 | 向用户说明用途，按服务端要求由用户执行 `agent tool enable --id <id> --name <control-id> --authorize`；Agent 不能自授 |
| `drive_account_changed` | 个人云盘账号已变化 | 重新 `agent tool list --id <id>` 获取当前 `drive_id` 后再操作 |
| `runtime_capability_unsupported` | 运行时或工具控制不支持该操作 | 查看 `agent tool list` 的固定工具/能力，不要强行修改 |
| `skill name conflict ... confirmation` | 当前 worker 已有同名不同来源的技能 | 先向用户确认是否覆盖；同意后 `skill install/import --force --confirmation <token>` |
| `model ... not found` / `provider ... unavailable` | 模型/provider 配置错误 | 用 `agents.md` 改成可用模型；重新 `preflight-agent` |
| `replace requires confirmation` | 覆盖操作未确认 | 向用户确认后再加 `--force`；不要默认加 |
| `restart_required=true` | 工具/配置已保存，但需要重启后生效 | 按 `agents.md` §5 等待 `runtime.state=running` 后回读再验证 |
| `skill import requires a CSGClaw worker home` | Manager 身份执行了 worker 专属命令 | 在 worker 运行时上下文执行；Manager 改用复制到 skills 目录或让 worker 执行 |
| App 写操作被拦截 | CLI 在智能体运行时上下文中限制 App 写操作 | 引导用户到 CSGClaw 界面完成 |
| `429` / `too many requests` / 限流 | 模型或服务端限流 | 退避 30–120 秒后重试；连续失败换模型/provider/执行者 |
| `500` / `502` / `503` / `504` / compatibility | 模型服务或上游兼容性错误 | 记录原文，退避重试；连续失败换 provider/model |
| `context canceled` / 超时 | 网络或任务耗时过长 | 先 `get` 确认状态，避免重复提交；用幂等 ID 重试 |
| `room list` 输出近百 MB、`json.load` 报 `Expecting value` | 每个 room 内联完整 messages；`| head`/`| jq` 提前截断会破坏 JSON | 用 `scripts/csgclaw_cli.py rooms` 落盘一次再本地筛；不要管道截断、不要循环调用 |
| 轮询回复越来越慢 / 内存上涨 | `message list` 每条内嵌 `turn_progress`，每轮全量重拉 O(n²) | 用 `scripts/csgclaw_cli.py chat` 按 message id 增量；不要反复打印原始 metadata |
| 生成中消息 `content` 是空白但 `!= ""` | 服务端可能用零宽字符 `\u200b` 占位 | 清洗 `\u200b/\ufeff/\u200c/\u200d`；清洗后为空就继续等 |
| 客户端提前判定“回复结束”或打印空行 | 完成状态在 `-final` id 后缀或 `metadata.csgclaw` 里，顶层 `content` 不可靠 | 用 `chat` helper；或检查 `delivery_kind=final` / `turn_progress.status` |
| `message list` 的 `sender_name/sender_type` 为 null | CLI 不回填发送者信息 | 从 `room.member_names`/`members` 建一次 id→名称映射 |
| `room create --agent` 房间越建越多 | 该命令每次新建，不会复用私聊房；当前无 `room ensure` | 脚本化聊天优先 `task create --agent-id`；确需房间时用 `rooms --direct true` 复用 |

## 3. 智能体“改完没生效”

按顺序检查：

1. `agent get --id <id>` 的 `runtime.state` 是否 `running`；
2. `agent logs <id> -n 80` 是否有启动错误、模型/provider 错误；
3. 修改的内容是否真的写入（`agent instructions get`、`agent get`）；
4. 是否在重启完成前就调用了它；
5. 是否改的是另一个同名智能体（用 ID 确认）。

**不要**连续重复修改或手动 stop/start 自己；先定位再改。

## 4. 任务失败/卡住/限流

1. 先用 `monitor-task` 看状态和错误分类；或 `task get` 或房间任务事件（`room_task_events` 工具）手工检查；
2. 429/500/超时：退避 30–120 秒后重试，同一错误最多 2 次；
3. 模型/provider 错误：先按 `agents.md` 修 agent，再 `preflight-agent`；
4. 执行者未运行：`agent start`，等待 `runtime.state=running` 后再试；
5. 任务 failed/blocked：查原因；简单可逆错误可自动重试一次，权限/范围/输入问题先问用户；
6. 如果是消息投递失败，用 `task retry-delivery`，不要重做已完成任务；
7. 换人/换模型前先确认旧执行已停止或结束，避免双跑；
8. 修不好就向用户说明阻塞点、错误原文和已尝试的恢复，让用户决定换人/换模型/换方式。

## 5. 连接与飞书

- 飞书收不到消息：先 `participant list` / `app-info` 确认绑定，再看 agent 是否 running，最后看日志。
- 不要打印 App Secret、verification token、encryption key；用 `[REDACTED]` 表示。
- 绑定错误智能体时，先解绑再绑定正确对象；解绑前向用户确认。

## 6. 房间/消息数据量与轮询

规则与示例集中在 `cli-conventions.md` §6.2，这里只列现象与处理：

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `room list` 输出近百 MB、`json.load` 报 `Expecting value` | 每个 room 内联完整 `messages[]`/`context_usage[]`；`| head`/`| jq` 提前截断会破坏 JSON | 用 `scripts/csgclaw_cli.py rooms --refresh` 落盘一次（`rooms.json` + 轻量 `rooms-index.json`），之后 `rooms --query/--id` 查索引；不要循环裸跑 |
| 轮询 `message list` 越来越慢、内存上涨 | 每条消息 `turn_progress` 几十 KB，且每轮全量重拉 | 用 `scripts/csgclaw_cli.py chat --room <id>` 按 message id 增量 |
| 生成中消息 `content` 空白但 `!= ""`、客户端提前判定“回复结束” | 零宽字符 `\u200b` 占位、内容原地增长；完成状态在 `-final` 后缀或 `metadata.csgclaw` 里 | 清洗 `\u200b/\ufeff/\u200c/\u200d`；完成判定看 `-final` → `delivery_kind=final` → `turn_progress.status` 终态；用 `chat` helper |
| `sender_name/sender_type` 为 null | CLI 不回填发送者信息 | 用 `room.member_names` 建一次 id→名称映射 |
| `room create --agent` 房间越建越多 | 该命令每次新建，不复用私聊房；无 `room ensure` | 脚本化聊天优先 `task create --agent-id`；确需房间用 `rooms --direct true --query <agent名>` 复用 |

## 7. 仍然无法解决

收集并报告：

- 执行的完整命令（隐去 token）；
- 错误原文；
- `doctor` 输出（含 CLI 路径、版本、endpoint 来源）；
- 相关对象 ID 与状态；
- 已经尝试过的步骤。

不要凭空猜测或反复重试同一命令。
