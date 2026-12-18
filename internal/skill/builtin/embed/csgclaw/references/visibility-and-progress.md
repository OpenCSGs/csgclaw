<!-- 可见性与进展手册：仅在任务创建/提交后、需要确认 GUI 可见性、任务卡片字段、长任务进展消息时读取。 -->

# GUI 可见性与长任务进展

一句话：**任务创建成功不等于用户看得到；单智能体任务和房间任务都必须做可见性自检；长任务必须在关键节点发业务化进展，不能让用户只看工具调用。**

## 1. 两层“可见”

| 层级 | 含义 | 怎么验证 |
| --- | --- | --- |
| 记录可见 | 任务/房间能被 CLI 和平台 API 读到 | `task get`、`task list`、`rooms --id` |
| GUI 可见 | 用户能在任务列表/协作空间看到卡片和入口 | CLI 字段自检 + GUI 截图/用户目视确认 |

**CLI 自检通过是必要条件，不是充分条件。** 命令行无法替代 GUI 截图；如果 CLI 回读正常但 GUI 看不到，按 GUI 可见性缺陷处理，不要假装成功、不要重复建任务。

> `agent chat` / `agent exec` 走 Agent Session API，不创建 room/message/task，不产生 GUI 任务卡片；需要可见性与进展跟踪时必须用 `task create` 或房间任务。

## 2. 创建后立即自检（P0）

### 2.1 helper（推荐）

```bash
# 单智能体任务
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task \
  --task <task-id> \
  --expect-assignment agent

# 房间任务
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task \
  --task <task-id> \
  --expect-assignment room

# 团队房间任务：额外校验 source_team_id 和团队成员
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task \
  --task <task-id> \
  --expect-assignment room \
  --team <team-id>
```

helper 输出 `ok`、`checks`、`blocking_issues`、`task_card`、`room`。`ok=false` 时不要继续扩大执行，先修复或报告。

### 2.2 手工回读

```bash
csgclaw-cli -o json task get --task <task-id>
csgclaw-cli -o json task list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>   # 不要裸跑 room list
```

### 2.3 断言清单

- [ ] `task get` 能读到任务；
- [ ] `task list` 包含同一 `task-id`；
- [ ] `task.room_id` 非空；
- [ ] 房间记录能找到该房间（`rooms --id <room-id>`）；
- [ ] 单智能体任务：`assignment_type=agent`；
- [ ] 房间任务：`assignment_type=room`；
- [ ] 房间任务：`room.type=on_demand`；
- [ ] 房间任务：`room.is_direct=false`（`task_session` 只对私聊任务会话和 `--team` 团队房间有意义；普通 on-demand 协作房间可以是 `false`，不影响可见性）；
- [ ] 团队房间：`room.source_team_id=<team-id>`、`room.task_session=true`；
- [ ] 团队房间：lead + 团队成员对应的 user_id 都在 `room.members` 中（创建时 `--member-ids` 用 participant ID）；
- [ ] 房间不是 `free`、不是 `is_direct=true`；
- [ ] 任务卡片有任务 ID、标题、负责人、状态、时间、结果/交付物入口。

### 2.4 三种任务类型的期望

| 类型 | `assignment_type` | 房间要求 | 说明 |
| --- | --- | --- | --- |
| 单智能体任务 | `agent` | 有 `room_id`，通常是该 Agent 的任务会话 | 不要求房间 `on_demand` |
| 房间任务 | `room` | `type=on_demand`、`is_direct=false`（团队房间另有 `task_session=true` + `source_team_id`） | 团队协作必须走这个 |
| Team Task（legacy） | `team` | 常为 `free`、`task_session` 为空 | 仅历史兼容，GUI 可能无入口；不要新建 |
| 云端私聊 | 无本地 task | 本地私聊房间 | 云端非流式，用 `message list` 轮询 |

## 3. GUI 任务卡片应展示什么

任务卡片至少要有：

| 字段 | 来源 | 备注 |
| --- | --- | --- |
| 任务 ID | `task.id` | 便于排障和引用 |
| 标题 | `task.title` | 用户一眼看懂 |
| 负责人 | `assigned_to` / `assigned_to_agent_name` | 未分派时显示“待分派” |
| 状态 | `task.status` | 待开始/进行中/阻塞/待验收/已完成/失败 |
| 当前阶段 | 状态 + plan/进展消息推导 | CLI 没有独立的 `current_stage` 字段，不要假装有 |
| 开始时间 | `created_at` | 没有则说明平台字段缺失 |
| 最近更新 | `updated_at` | 长时间不变要考虑 `stalled` |
| 交付物/结果入口 | `result` / 房间附件 | 完成时必须有 |

### 3.1 阶段映射（建议展示）

| 实际状态/事件 | 展示阶段 |
| --- | --- |
| 已创建、未规划 | 待规划 |
| 已规划、未分派 | 待派发 |
| 已分派、未认领 | 已派发 |
| 已认领/执行中 | 进行中 |
| `blocked` | 阻塞 |
| 进入复核/待验收 | 待验收 |
| `completed` | 已完成 |
| `failed` | 失败 |
| `cancelled` | 已取消 |

> 阶段展示可以由任务状态、`plan_summary`、子任务进度和进展消息综合得出；不要向用户声称 CLI 有一个不存在的 `current_stage` 字段。

### 3.2 发现 GUI 不可见时

1. 保留 `task-id`、`room-id`、创建命令、`task get/list` 和 `room list` 输出。
2. 确认不是筛选/刷新/权限问题。
3. 明确告诉用户：“任务记录已创建，但 GUI 任务列表/协作空间看不到；这是可见性缺陷，我不会重复建任务。”
4. 根据用户选择：等待平台修复、改用当前可见的房间/任务入口，或停止执行。
5. 不要把“CLI 能读到”说成“用户能看到”。

## 4. 长任务进展消息（P0）

### 4.1 什么时候发

建议节点：

- 任务创建；
- 已派发；
- 已认领；
- 25% / 50% / 75%；
- 阻塞；
- 进入复核；
- 完成 / 失败。

节奏：

- 默认每 2–5 分钟或每个阶段一次；
- 没有实质变化不发；
- 多个子任务的同阶段变化可合并成一条；
- 阻塞/失败**第一时间**发，不能等用户来问；
- 完成时给交付摘要。

### 4.2 消息模板

```text
[进展] <任务名>
- 当前阶段：<阶段>
- 已完成：<1-3 条>
- 正在做：<1-3 条>
- 下一步：<1-2 条>
- 预计还需：<时间/不确定>
- 需要你决策：<有/无；如有，写清问题>
```

完成/交付摘要：

```text
[完成] <任务名>
- 状态：已完成 / 有遗留问题
- 交付物：<绝对路径/链接>
- 验证：<实际做过的检查>
- 已知局限：<没有就写“无”>
- 后续：<是否还有子任务/是否需要用户验收>
```

阻塞/失败：

```text
[阻塞] <任务名>
- 原因：<缺输入/权限/外部依赖/执行者不可用>
- 已尝试：<1-3 条>
- 需要你：<一个明确动作/决定>
- 当前保留：<任务 ID/房间 ID/已产出文件>
```

### 4.3 发送位置

- 发到任务所属房间：`task.room_id`（房间任务）或单智能体任务的任务会话房间；
- 使用 Manager/执行者的 participant ID 作为 `--sender-id`；
- 用稳定 `--client-message-id`（如 `<task-id>-progress-dispatched`）防重复；
- 进展消息必须在 GUI 房间可见；如果任务从另一个对话发起，可在原对话补一条一行指针，但不要重复整段。

```bash
csgclaw-cli message create \
  --room-id <task-room-id> \
  --sender-id <manager-participant-id> \
  --client-message-id "<task-id>-progress-<stage>" \
  --content "[进展] <任务名> ..."
```

### 4.4 不要做什么

- 不要直接转发工具调用日志、原始 JSON、命令输出；
- 不要每轮都发“还在跑”；
- 不要重复发送相同内容；
- 不要用进展消息代替真正的任务状态更新；
- 不要把“已派发”说成“已完成”；
- 不要在失败原因不清楚时编造结论。

## 5. 任务创建/监控检查清单

### 5.1 创建前

- [ ] 已判断是否真的需要工单化；
- [ ] 执行者已体检通过；
- [ ] 团队协作已确认使用团队房间，而不是 Team Task；
- [ ] 团队房间 `type=on_demand`、`task_session=true`、`source_team_id` 正确；
- [ ] 外部角色边界已写清；
- [ ] 任务 body 含目标、输入、交付物、验收标准、禁止项。

### 5.2 创建后

- [ ] `verify-task` 通过，或手工断言全部满足；
- [ ] 任务在 `task list`，房间在 `rooms` 索引；
- [ ] GUI 任务列表/协作空间可见（或已报告缺陷）；
- [ ] 负责人、状态、时间、结果入口可读；
- [ ] 已发送“任务创建/已派发”进展。

### 5.3 执行中

- [ ] 已认领/进行中进展；
- [ ] 25%/50%/75% 有业务化进展；
- [ ] 429/500/超时已退避，没有无限重试；
- [ ] `stalled` 已检查日志/事件；
- [ ] 阻塞/失败第一时间告知用户；
- [ ] 复核是独立子任务，执行者没有自验。

### 5.4 完成时

- [ ] 子任务已完成/验收；
- [ ] 父任务 `report` 已写；
- [ ] 交付物路径/链接可打开；
- [ ] 验证结果真实；
- [ ] 已知局限已写；
- [ ] 已发“完成/交付摘要”；
- [ ] 没有遗留孤儿房间/重复任务。

## 6. 验收场景

### 场景 A：单智能体任务

- 创建任务；
- `verify-task --expect-assignment agent` 通过；
- GUI 任务列表有卡片；
- 至少收到派发/进行中/完成三条进展；
- 完成消息有交付物入口。

### 场景 B：团队房间任务

- 创建 team + 绑定团队的 `on_demand` 房间；
- 房间 `type=on_demand`、`task_session=true`、`source_team_id` 正确；
- 房间在 GUI 可见；
- 房间内创建 3 个有依赖的子任务；
- 拉入 1 个团队外角色并写清边界；
- GUI 能看到房间与任务；
- 进展覆盖关键节点；
- 复核任务独立于执行任务。

### 场景 C：阻塞/失败

- 任务 blocked/failed 时 GUI 状态同步；
- 用户收到明确原因和下一步；
- 不出现“任务在跑但用户不知道”；
- 不重复建任务、不无限重试。

## 7. 已知限制

- CLI 没有 `room get`，房间信息用 `rooms` 索引（`--id`/`--query`）。
- `team get` 在 `v0.13.0-beta.5` 没有 `room_id`；团队房间用 `source_team_id` 回读。
- CLI 没有房间级 guide 更新命令；房间级覆盖用 description/首条说明/父任务 body。
- CLI 没有移除房间成员命令；移除/退出在 GUI 操作。
- CLI 没有独立的 `current_stage` 字段；阶段由状态、计划、子任务和进展消息推导。
- CLI 不能截图 GUI；最终 GUI 可见性以截图/用户确认为准。
- Team Task 仍可调用，但会产生 free 孤儿执行房间；新流程不要使用。
