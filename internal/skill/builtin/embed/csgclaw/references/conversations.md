<!-- 场景手册：仅在 SKILL.md 路由命中「会话与协作空间：房间、成员、消息、未读、附件」时读取。 -->

# CSGClaw 会话与消息

一句话：**先找对房间和参与者，再发送/读取；团队协作要先建“绑定团队的 on_demand 房间”，消息和任务都要在 GUI 可见。**

## 1. 适用边界

适用：

- 列出私聊、群聊、协作空间。
- 创建 on-demand / autonomous 协作空间。
- 查看/添加房间成员。
- 发消息、线程回复、@人、读取未读。
- 列出、下载、删除房间附件。

不适用：

- 房间任务编排 → `references/tasks.md`。
- 团队创建/审批 → `references/teams.md`。
- 飞书身份绑定/机器人配置 → `references/connections.md`。
- 飞书文档/表格/日历操作 → 对应 `lark-*` skill。

## 2. 先定位

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --query "<标题或成员>"
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --id <room-id>
csgclaw-cli -o json member list --room-id <room-id>
csgclaw-cli -o json participant list
```

- `room list` 会内联每个房间的完整消息，房间多时单次可达近百 MB；不要反复裸跑，也不要用 `| head` 截断。用上面的 `rooms` helper 拉一次、落盘、再本地筛选。
- 摘要中 `is_direct=true` 是私聊；`false` 是群聊/协作空间。
- 发消息需要 `room-id` 和 `sender-id`（participant ID）。
- 不确定房间时先按标题/成员筛选，不要猜 `room-xxxxx`。

## 3. 发消息

```bash
csgclaw-cli message create \
  --channel csgclaw \
  --room-id <room-id> \
  --sender-id <participant-id> \
  --content "<消息内容>"
```

线程回复：

```bash
csgclaw-cli message create \
  --channel csgclaw \
  --room-id <room-id> \
  --sender-id <participant-id> \
  --thread-root-id <root-message-id> \
  --content "<回复内容>"
```

@成员：

```bash
csgclaw-cli message create \
  --room-id <room-id> \
  --sender-id <participant-id> \
  --mention-id <mentioned-participant-id> \
  --content "@<名称> <内容>"
```

重试安全：

```bash
--client-message-id "task-123-update-1"
```

同一 `client-message-id` 重试不会产生重复消息。

### 发消息前检查

1. 房间是否正确（私聊 vs 群聊）。
2. 发送者是否是预期的参与者/智能体。
3. 内容是否需要 @ 人、是否要放在线程里。
4. 是否是外发/敏感内容；需要用户确认时先确认。

## 4. 创建协作空间

```bash
csgclaw-cli room create \
  --title "<title>" \
  --member-ids pt-manager,pt-xxxxx \
  --creator-id user-admin \
  --type on_demand \
  --description "<description>"
```

| 参数 | 说明 |
| --- | --- |
| `--type on_demand` | 经理调度模式，适合 `references/tasks.md` 的房间任务 |
| `--type autonomous` | 圆桌协作模式，支持未读游标 |
| `--member-ids` | 逗号分隔的 participant ID |
| `--creator-id` | 创建者 participant ID |
| `--team` | 绑定团队 ID；团队协作必须用 `--type on_demand --team <team-id>` |
| `--input` | 创建后自动发第一条用户消息（CSGClaw） |
| `--request-id` | 幂等键 |

创建后回读（CLI 没有 `room get`，用 `rooms` 索引，不要裸跑 `room list`）：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>
csgclaw-cli -o json member list --room-id <room-id>
```

删除房间：`csgclaw-cli room delete <room-id>`（不可恢复，先确认并检查房间内没有在跑的任务/子房间）。

如果这是多智能体协作房间，先按 `references/tasks.md` 的成本与角色拆分清单确认：默认 1 个 Manager + 1–3 个不同角色 Worker；不要同角色重复，也不要无故批量拉人。成员越多，token、协调和算力负载越高。

### 4.1 团队房间：创建与绑定（P1）

团队（Team）只是角色模板，`team create` 不会自动生成协作空间；`team get` 也没有可靠的 `room_id` 字段。团队协作必须显式创建/复用绑定团队的 `on_demand` 房间。

```bash
# 先拿 team 和 participant 映射
csgclaw-cli -o json team get --id <team-id>
csgclaw-cli -o json participant list

# 创建团队房间
csgclaw-cli room create \
  --title "<团队名> · 协作空间" \
  --description "<团队目标；房间级补充写这里>" \
  --creator-id <human-participant-id> \
  --type on_demand \
  --team <team-id> \
  --member-ids <pt-manager>,<pt-worker-a>,<pt-reviewer> \
  --request-id "<team-id>-collab-v1"

# 回读：CLI 没有 room get，用 rooms 索引刷新一次再按 id 看
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>
```

必须确认：

- `room.type=on_demand`；
- `room.task_session=true`；
- `room.source_team_id=<team-id>`；
- `room.members` 包含 lead + 全部团队成员的 **user_id**（如 `user-news-briefing`）；注意 `--member-ids` 创建时用 participant ID，`room list.members` 回读是 user_id；
- 房间不是 `free`、不是 `is_direct=true`；
- 房间在 GUI 协作空间/任务列表可见。

如果 `source_team_id` 为空、`type` 不是 `on_demand`、`task_session` 不为 true，或 GUI 看不到：**不要静默继续**。保留 `team-id`/`room-id`，重新建正确房间或报告 GUI 缺陷。详见 `references/teams.md` 与 `references/visibility-and-progress.md`。

> 当前 CLI 没有 `room update`，也没有房间级 guide 字段。房间级覆盖用 `--description`、首条房间说明、父任务 body 表达；需要真正的房间设置时引导到 GUI，不要编造命令。

### 4.1.1 与本地 Agent 私聊：复用房间，不要反复建房

- 脚本化派活/聊天优先 `task create --agent-id`：它会复用该 Agent 的私聊/任务房间，GUI 可见，完成后还能回写结果。
- `room create --agent` **每次调用都会新建一个房间**；循环里使用会产生大量空房，需要手动 `room delete` 清理。当前 CLI 没有 `room ensure`。
- 确需已有私聊房时，先 `rooms --direct true --query "<Agent 名>"` 找到并复用；不要凭标题猜。

### 4.2 与云端 Agent 开私聊任务

云端 Agent 用私聊任务会话，不用 `member-ids`：

```bash
csgclaw-cli room create \
  --cloud-agent <cloud-agent-id> \
  --connection-id <connection-id> \
  --title "<title>" \
  --input "<完整任务>"
```

- `--cloud-agent` 与 `--connection-id` 必须同时提供。
- 这是**本地私聊房间 + 云端执行**，不是本地 Agent；`cloud recall` 也不是本地副本。
- 云端 Agent 目前没有流式输出；发完整任务后用 `message list --room-id` 轮询最终消息。
- 数据出域、稳定性、失败处理见 `cloud.md` §7。

## 5. 成员与外部角色

```bash
csgclaw-cli member list --room-id <room-id>
csgclaw-cli member create \
  --room-id <room-id> \
  --user-id <participant-id> \
  --inviter-id <participant-id>
```

- 加人前确认对方是否已有 participant（`participant list`）。
- 加人后回读成员列表和 `room list`。
- 外部角色加入房间后能看到该房间的消息和附件；只加入与任务范围直接相关的房间，不要默认给团队全部上下文或权限。
- 外部角色必须有明确边界：负责什么、不负责什么、可访问什么、禁止什么、何时退出/保留。边界写在房间首条说明和父任务 body 中。
- **CLI 当前只有 `member list/create`，没有移除成员命令。** 退出/移除需在 GUI 房间成员管理中操作；不要承诺 CLI 能移除。

## 6. 读取消息

历史消息：

```bash
csgclaw-cli message list --room-id <room-id>
```

未读（主要适用于 autonomous 房间）：

```bash
csgclaw-cli message read \
  --unread \
  --room-id <room-id> \
  --participant-id <participant-id>
```

预览不消费：

```bash
csgclaw-cli message read \
  --unread \
  --room-id <room-id> \
  --participant-id <participant-id> \
  --peek
```

读取线程：

```bash
csgclaw-cli message read \
  --unread \
  --room-id <room-id> \
  --participant-id <participant-id> \
  --thread-root-id <root-message-id>
```

> 普通私聊/自由房间可能返回 `unread consumption requires an autonomous room`；此时改用 `message list`。

`--limit` 默认 50、范围 1–100。

### 6.1 脚本化聊天与增量轮询（P0）

外部脚本/Agent 想“发一句 → 跟到回复结束”，不要自己写全量轮询；用 `chat` helper：

```bash
# 发送并跟随到最终消息
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat   --room <room-id>   --sender-id <participant-id>   --message "请汇总今天的进展"   --client-message-id "chat-20261213-1"   --timeout 300   --interval 3

# 只跟随，不发送；从某条消息之后开始
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat   --room <room-id>   --after-id <message-id>   --timeout 120
```

默认行为：先打印最终文本，再输出一条 JSON 摘要；加 `--json` 则逐条输出 NDJSON 事件（progress/final），最后再输出摘要。helper 已处理这些坑：

- **按 message id 增量**：只处理新 id 和内容变化的 id，不重复打印整段历史；
- **零宽占位**：清洗 `\u200b/\ufeff/\u200c/\u200d`；清洗后为空继续等；
- **完成判定**：id `-final` 后缀、`metadata.csgclaw.delivery_kind=final`、`turn_progress.status` 终态三者取先到；
- **内容增长**：同一 id 的 `content` 变化时只输出新增部分；无法前缀比较时整段替换；
- **发送者**：用 `room.member_names` 映射 `sender_id`，不依赖为 null 的 `sender_name`；
- **空输出**：返回码非 0 或 stdout 为空按失败处理，不把空字符串当 JSON。

手工实现时必须遵守同样的规则；`message list` 没有 `--after-id/--tail/--no-metadata`，每条消息的 `turn_progress` 可能有几十 KB。详见 `cli-conventions.md` §6.2。

> 如果不需要房间记录、只要同步问某个本地 Agent 一轮，可用 `agent exec --agent <id-or-name>`（见 `agents.md` §7.2）；它不创建房间/消息/任务，需要房间历史、GUI 可见性或交付跟踪时仍用本节流程。

## 7. 附件

```bash
csgclaw-cli room attachments list --room-id <room-id>
csgclaw-cli room attachments list --room-id <room-id> --query "<文件名关键词>"
csgclaw-cli room attachments list --room-id <room-id> --message-id <message-id>
csgclaw-cli room attachments list --room-id <room-id> --from 50 --limit 50
```

下载：

```bash
csgclaw-cli room attachments download \
  --room-id <room-id> \
  --attachment-id <attachment-id> \
  --output ./<file>
```

- `--output` 指向的新文件不能已存在，避免覆盖。
- 下载后校验文件存在、大小合理。

删除：

```bash
csgclaw-cli room attachments delete \
  --room-id <room-id> \
  --attachment-id <attachment-id>
```

删除是不可逆操作，必须先确认附件 ID 和文件名。

## 8. 安全与质量

- 发消息是对外动作：发前确认房间、收件人、内容；不确定先 `rooms --query` 查标题和成员。
- 删除附件/房间不可逆，先确认 ID 与依赖。
- 建协作空间前确认角色和规模（默认 ≤5 个角色/并发，超过二次确认）；不同角色不重复拉人。
- 团队协作必须建绑定团队的 `on_demand` 房间；不要把 `free` 房间或 Team Task 副产物当用户可见协作空间。
- 消息发送失败要报告原文，不要重复刷屏。

