<!-- 场景手册：仅在 SKILL.md 路由命中「云端智能体与广场：发现、收藏、克隆、私聊派单、发布」时读取。 -->

# CSGClaw 云端智能体

一句话：**先 `cloud list` 拿 `id` + `connection-id`，看得清再收藏/克隆/派单/发布；云端派单先确认数据出域、稳定性和非流式限制。**

## 1. 适用边界

适用：

- 列出公开、我的、已添加的云端智能体。
- 查看云端智能体详情、profile、技能/连接器/知识库。
- 收藏/移除（My Agents）。
- 检查源模板、克隆到本地。
- 查看本地智能体发布状态、发布/撤回发布。

不适用：

- 本地智能体创建/修改 → `references/agents.md`。
- 本地模板保存/发布 → `references/templates.md`。
- AgenticHub 云端实例部署/模板制作 → `agentichub-agent` / `agentichub-templates`。

## 2. 发现

```bash
csgclaw-cli -o json cloud list --scope all
csgclaw-cli -o json cloud list --scope public
csgclaw-cli -o json cloud list --scope mine
csgclaw-cli -o json cloud list --scope added
```

- `public`：公开目录。
- `mine`：我拥有的。
- `added`：我已添加（My Agents）。
- `all`：全部。

结果里同时拿：

- `id`：云端智能体 ID。
- `connection-id`：云端连接 ID（后续命令必填）。

## 3. 查看

```bash
csgclaw-cli cloud get --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli cloud profile --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type skill
csgclaw-cli cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type connector
csgclaw-cli cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type knowledge_base
```

分页/搜索（`cloud resources` 与 `cloud list` 通用）：`--search "<keyword>"`、`--limit 20`、`--cursor <next_cursor>`。

```bash
csgclaw-cli cloud resources \
  --id <cloud-agent-id> \
  --connection-id <connection-id> \
  --type skill \
  --search "<keyword>" \
  --limit 50
```

## 4. 收藏与移除

```bash
csgclaw-cli cloud recall --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli cloud remove --id <cloud-agent-id> --connection-id <connection-id>
```

`recall` 别名 `add`，表示加入“我的智能体”；**它不是本地副本，智能体仍运行在云端**。需要本地执行请用 `cloud clone`。

## 5. 源模板与克隆

```bash
csgclaw-cli cloud template --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli cloud clone \
  --id <cloud-agent-id> \
  --connection-id <connection-id> \
  --name "<local-name>"
```

克隆后：

```bash
csgclaw-cli -o json agent list
csgclaw-cli -o json agent get --id <new-local-agent-id>
```

需要改配置/人设，交给 `references/agents.md`。

## 6. 发布状态与广场

```bash
csgclaw-cli cloud publication --agent <local-agent-id>
csgclaw-cli cloud publish --agent <local-agent-id>
csgclaw-cli cloud unpublish --agent <local-agent-id>
```

撤回发布是敏感操作：

```bash
csgclaw-cli cloud unpublish --agent <local-agent-id> --request-confirmation --confirmation-locale zh
```

`--request-confirmation` 只生成确认卡，不执行撤回；用户确认后用返回的交互 ID 继续：

```bash
csgclaw-cli cloud unpublish --agent <local-agent-id> --confirmation-id <interaction-id>
```

内置 Manager 必须等待确认卡的结构化答复，不能用 `--confirm` 跳过确认。仅在外部终端、用户明确说“跳过确认/直接撤回”时，才使用：

```bash
csgclaw-cli cloud unpublish --agent <local-agent-id> --confirm <local-agent-id>
```

发布前检查：

- 智能体是否已完成配置和验收。
- 是否包含隐私/密钥/客户数据。
- 名称、描述、可见范围是否符合预期。
- 发布后是否会暴露内部工具或知识库。

## 7. 云端 Agent 作为任务执行者

一句话：**云端 Agent 可以“召唤”来派任务，但它仍然运行在云端；先确认数据出域、稳定性和非流式限制，再发完整任务。**

### 7.1 三个动作不要混

| 动作 | 命令 | 结果 | 何时用 |
| --- | --- | --- | --- |
| 收藏到“我的智能体” | `cloud recall --id <id> --connection-id <cid>` | 出现在 My Agents，**仍运行在云端** | 用户想以后方便找到它 |
| 开私聊/任务会话 | `room create --cloud-agent <id> --connection-id <cid> --title "<title>" --input "<任务>"` | 本地出现一个私聊房间，消息发往云端 | 让云端 Agent 执行一次性/补充任务 |
| 克隆到本地 | `cloud clone --id <id> --connection-id <cid> --name "<本地名>"` | 从源模板创建**真正本地 Agent** | 需要稳定、可跟踪、可反复执行 |

`cloud recall` 不等于本地副本；召回后用 `cloud list --scope added` 验证，但它仍运行在云端。`room create --cloud-agent` 也不等于本地执行。只有 `cloud clone` 成功后才按本地 Agent 走 `preflight-agent` + `task create` + `monitor-task`。

### 7.2 适合与不适合

适合：

- 本地没有同类角色/技能/连接器/知识库；
- 一次性、边界清晰、可接受最终结果的补充任务；
- 用户明确同意把任务数据发往云端；
- 云端 Agent 在线、空闲、能力匹配。

不适合：

- 需要读本地文件、本地 MCP、本地 App、桌面操作；
- 需要逐字流式输出或实时交互；
- 敏感数据、客户隐私、密钥、内部未公开材料；
- 需要长期稳定、反复执行、可审计的任务（优先本地或 clone）。

### 7.3 派单前检查

```bash
csgclaw-cli -o json cloud list --scope all
csgclaw-cli -o json cloud get --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli -o json cloud profile --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli -o json cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type skill
csgclaw-cli -o json cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type connector
csgclaw-cli -o json cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type knowledge_base
```

确认：

- `status=online`、`busy=false`；
- `executor` 是平台支持的执行器（常见 `csgclaw`）；
- 技能/连接器/知识库与任务匹配；
- 不是离线、忙碌、权限不足或来源不明。

### 7.4 数据出域确认（必须）

发任务前，用一句话向用户说明：

> “这个任务会把任务正文（以及附件/知识库引用，如有）发送到云端 Agent；它比本地 Agent 稳定性低，而且目前没有流式输出。你确认可以发送吗？”

- 用户同意后再发；不同意就改用本地 Agent 或 `cloud clone`。
- 不要把 token、密钥、客户隐私、内部未公开材料放进云端任务。
- 附件先确认是否必须；能脱敏就脱敏。

### 7.5 派单：私聊任务会话

```bash
csgclaw-cli room create \
  --cloud-agent <cloud-agent-id> \
  --connection-id <connection-id> \
  --title "<title>" \
  --input "<完整任务：目标、输入、交付物、验收标准、约束>"
```

- `--cloud-agent` 和 `--connection-id` 必须同时提供。
- `--input` 只用于 CSGClaw 房间；它会作为第一条用户消息发送。
- 任务要一次写完整：云端 Agent 没有本地上下文，不完整的需求会导致来回追问。
- 不要把云端 Agent ID 传给 `task create --agent-id`；它不是本地 Agent ID。

### 7.6 监控：非流式、有界轮询

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --query "<title或agent名>" --direct true
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat --room <room-id> --after-id <msg-id> --timeout 600 --interval 15
```

- 云端 Agent 目前**没有流式输出**：不会逐字返回，只在完成后出现最终消息。
- 用 `chat` 按 message id 增量跟随，避免每轮全量打印 `message list` 的海量 `turn_progress`。
- 用 15–30 秒起的间隔轮询，观察消息数量/最后一条消息；不要重复发送同一任务。
- 没有新消息不等于失败；先看 `cloud list` 的 online/busy，再决定继续等待、换人还是问用户。
- 需要补充输入时：

```bash
csgclaw-cli message create \
  --room-id <room-id> \
  --sender-id <当前用户 participant-id> \
  --content "<补充输入>"
```

- 不要把云端私聊当成 `task` 对象，也不要用 `monitor-task --task <cloud-id>`。

### 7.7 失败与换人

| 情况 | 动作 |
| --- | --- |
| `offline` / `busy` | 不派单；等待、换云端或改本地 |
| 长时间无最终消息 | 检查 online/busy + `message list`；给用户一个继续等待点，不要重复发 |
| 结果不完整 | 在同一房间补充输入；仍不行则换本地/clone |
| 数据不能出域 | 立即停用云端方案，改本地或 clone |
| 需要稳定/可跟踪 | 优先本地；`cloud clone` 成功后再走本地任务流程 |

## 8. 安全与质量

- `connection-id` 不是智能体 ID；不要混用。
- 克隆/收藏/发布前先 `get`/`profile` 看清内容和资源。
- 撤回发布前确认影响范围；不要在未确认时执行。
- 不要把“已发布”说成“已上线可用”；至少回读 publication 状态。
