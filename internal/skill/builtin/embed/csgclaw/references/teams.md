<!-- 场景手册：仅在 SKILL.md 路由命中「团队：选人、协作指南、团队房间、外部角色、Team Task 迁移、审批」时读取。 -->

# CSGClaw 智能体团队与团队房间

一句话：**Team 只做角色模板；团队协作统一在“绑定团队的 on_demand 协作空间”里跑房间任务。Team Task 只保留历史兼容。**

## 0. 三条原则

1. **Team = 角色模板**：团队负责角色、成员、协作指南、默认分工，不直接承载执行。
2. **协作 = 团队房间 + 房间任务**：先创建/复用绑定团队的 `on_demand` 房间，再在房间里 `task submit → plan → dispatch`。
3. **可见性与进展是交付的一部分**：房间必须出现在 GUI 协作空间/任务列表；长任务必须按阶段发业务化进展。没有可见入口，不要静默继续。

## 1. 适用边界

适用：

- 创建/查看/修改/删除团队。
- 设置负责人（lead）、成员、协作指南。
- 为团队选人、补人（从模板创建/从零创建）。
- 创建/复用绑定团队的 `on_demand` 协作空间。
- 在团队房间里创建父任务、规划子任务、分派、验收。
- 拉入团队外角色，并写清角色范围和权限边界。
- 团队审批、独立复核。
- 查看/完成/审计已有 Team Task，规划迁移到团队房间任务。

不适用：

- 普通聊天群/私聊 → `references/conversations.md`。
- 非团队的单智能体任务 → `references/tasks.md`。
- 创建/配置智能体 → `references/agents.md`。
- 技能搜索/安装 → `references/skills.md`。
- 任务卡片可见性、进展消息模板 → `references/visibility-and-progress.md`。

## 2. 先看现状

```bash
csgclaw-cli -o json team list
csgclaw-cli -o json team get --id <team-id>
csgclaw-cli -o json agent list
csgclaw-cli -o json participant list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --query "<团队名>" --type on_demand
```

创建团队前确认：

- 团队目标与交付物；
- 需要哪些角色，每个角色的输入/输出；
- 现有 Agent 中谁匹配；
- 缺什么能力，是否需要新建 Agent；
- 谁是 lead，谁做独立复核；
- 团队规模是否合理（默认 2–5 人；超过 5 人必须二次确认并说明成本与风险）；
- 是否已有绑定该团队的协作空间（看 `room.source_team_id`）；用 `rooms` 索引查，不要反复裸跑 `room list`。

> `team get` 在 `csgclaw-cli v0.13.0-beta.5` 中**没有 `room_id` 字段**。不要把 `team.room_id` 当作事实；房间绑定关系用 `room list` 的 `source_team_id` 回读。

## 3. 创建团队前：先选人，再建人

### 3.1 角色与能力盘点

先写一张角色表：

| 角色 | 职责 | 输入 | 输出 | 现有 Agent | 缺口 |
| --- | --- | --- | --- | --- | --- |
| Lead/Manager | 拆解、协调、验收 | 用户目标 | 计划、验收结论 | `<agent-id>` | 无 |
| 领域执行 | 具体业务交付 | 指定材料 | 结构化产物 | `<agent-id>` | 无 |
| 独立复核 | 质量/合规复核 | 交付物 | 复核意见 | 待建 | 需要新建 |
| 汇总/写作 | 整合输出 | 各角色产物 | 最终稿 | `<agent-id>` | 无 |

- 每个角色必须唯一，避免两个成员做同一件事。
- 如果某个角色可以由现有 Agent 兼任，优先兼任，不要为凑数新建。
- 如果角色需要不同上下文/权限，才拆成不同成员。

### 3.2 从现有 Agent 选人

```bash
csgclaw-cli -o json agent list
csgclaw-cli -o json agent get --id <candidate-id>
csgclaw-cli -o json agent skill list --id <candidate-id>
```

选择维度：

- 人设/职责是否匹配；
- 已安装技能是否覆盖任务；
- 连接器/知识库是否可用；
- `runtime.state` 是否 `running`；
- 是否有足够上下文/权限；
- 成本是否合理。

选出候选后，把“谁、为什么、负责什么”列给用户确认。

### 3.3 缺口：模板优先创建新成员

没有合适 Agent 时，用 `references/agents.md`：

1. 先查本地/云端模板：

```bash
csgclaw-cli -o json template list --scope local
csgclaw-cli -o json template list --scope remote --official-and-owned
```

2. 有合适模板 → 用 `--from-template` 创建。
3. 没有合适模板 → 先创建最小智能体：可用 `builtin.codex-worker` 作为运行时基线，按角色定制人设；用户要求完全从零时，直接指定 runtime/image/profile。如果角色会复用，保存为模板。
4. 创建后配置人设、模型、资源，启动并验收。

### 3.4 技能补齐

- 优先用内置 `skill-installer` 搜索/安装现成技能。
- 没有合适技能时，用内置 `skill-creator` 创建。
- 用 `references/skills.md` 导入/安装，用 `references/agents.md` 挂载。
- 挂载后等待 `runtime.state=running`，再做一次真实调用验证。

### 3.5 团队规模

| 规模 | 适用 |
| --- | --- |
| 2–3 人 | 小团队：Lead + 1–2 个执行/复核 |
| 4–5 人 | 多角色、多阶段协作；5 人是默认上限 |
| 超过 5 人 | 必须二次确认并说明 token、算力、协调复杂度与失败面；用户坚持时以用户意见为主，但要先告知风险 |
| 几十/几百人 | 默认拒绝；先沟通角色设计和容量，不要批量拉人 |

**不要为了“人多”而建大团队。** 角色重复会浪费 token，协调成本会指数上升。

## 4. 协作指南模板（创建团队前先写好）

协作指南不是一句“好好协作”，至少包含：

```markdown
# <团队名> · 协作指南

## 目标与交付物
- 目标：
- 最终交付：
- 验收标准：

## 角色与边界
| 角色 | 成员 | 负责 | 不负责 |
| --- | --- | --- | --- |
| Lead |  | 拆解、派发、验收、汇报 | 不替代执行 |
| Worker |  |  |  |
| Reviewer |  | 独立复核 | 不修改正文 |

## SOP
1. Lead 锁定目标、范围、输入和验收标准。
2. Worker 按任务包执行，提交结果和验证说明。
3. Reviewer 独立复核，输出 P0/P1/P2 问题。
4. Lead 终验后汇报，不通过则打回修订。

## 交接与依赖
- 上游输出格式：
- 下游输入要求：
- 依赖释放条件：

## 升级与停止
- 缺关键输入/权限 → blocked，升级给 Lead/用户。
- 同一错误连续失败 2 次 → 停止自动重试，换方法/换人/问用户。
- 不擅自扩大范围、不对外发布、不修改未授权对象。
```

## 5. 创建团队

```bash
csgclaw-cli team create \
  --title "<team-title>" \
  --lead-agent-id <lead-agent-id> \
  --member-agent-ids <agent-a>,<agent-b>,<agent-c> \
  --guide "<collaboration-guide>"
```

修改团队（只传要改的字段）：`team update --id <team-id> --title/--lead-agent-id/--member-agent-ids/--guide <新值>`。

创建后：

```bash
csgclaw-cli -o json team get --id <team-id>
python3 "<本技能目录>/scripts/csgclaw_cli.py" preflight-agent --team <team-id>
```

确认 `status=active`，lead + 全部 member 可运行。
逐一核对用户指定的成员模型和技能绑定。
只适用于本次任务的假设写在任务描述中，避免写入成员的长期指令。
如果用户也要求创建房间或发起任务，分别核实房间和首条消息。
某一步失败时，报告已保存的资源 ID 和未完成的步骤，重试时复用已有团队。

> **创建团队不会自动创建协作空间。** 团队只是角色模板；如果接下来要执行任务，团队创建成功后应立即创建/提示创建团队房间，不要停在“只有 team、没有空间”的状态。若用户只是要角色模板、暂不执行，则明确告知稍后可创建。

## 6. 创建/绑定团队协作空间（P1）

### 6.1 先把 agent 映射到 participant

团队建房时 `--team` 自动解析成员；回读 `room list.members` 时显示的是 user_id：

```bash
csgclaw-cli -o json team get --id <team-id>
csgclaw-cli -o json participant list
```

对每个 `lead_agent_id` / `member_agent_ids`，在 `participant list` 中找到 `agent_id` 相同、`type=agent`、`lifecycle_status=active` 的：

- `id`：participant ID（如 `pt-manager`），用于 `member create --user-id`、`task plan.assigned_to`；
- `user_id`：user ID（如 `user-manager`），用于和 `room list.members` 比对。

人类创建者也要用 participant ID（如 `pt-admin`），不要用 `user-admin`。

### 6.2 创建 on_demand 团队房间

```bash
csgclaw-cli room create \
  --title "<团队名> · 协作空间" \
  --description "<团队目标；默认继承团队指南，房间级补充写在这里>" \
  --creator-id <human-participant-id> \
  --type on_demand \
  --team <team-id> \
  --request-id "<team-id>-collab-v1"
```

要点：

- `--type on_demand`：有 Manager 调度，房间任务可用；
- `--team <team-id>`：绑定团队，`room list` 中应出现 `source_team_id=<team-id>`；
- 不要同时传 `--member-ids`，`--team` 自动加入 lead 和团队成员；外部角色按 §7 添加；
- `--request-id`：幂等键，重试复用，避免重复建房；
- 房间标题/描述默认继承团队；当前 CLI **没有 `room update --guide`**，房间级覆盖用 `--description` + 房间首条说明 + 父任务 body 表达，不要编造命令。

### 6.3 回读与绑定校验（不能只看创建成功）

CLI 没有 `room get`，用 `rooms` 索引回读（不要裸跑 `room list`）：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>
```

必须断言：

- 存在 `room.id`，且 `room.title` 符合预期；
- `room.type=on_demand`；
- `room.task_session=true`（`room create --team` 会写入；为 false 说明不是用 `--team` 建的）；
- `room.source_team_id=<team-id>`；
- `room.members` 包含 lead + 全部团队成员的 **user_id**（如 `user-news-briefing`）；
- 房间不是 `free`、不是 `is_direct=true`；
- 房间出现在 GUI 协作空间/任务列表。

可直接用 helper：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task \
  --task <team-room-parent-task-id> \
  --team <team-id> \
  --expect-assignment room
```

还没有任务时，先创建父任务再校验；或手工比对 `room list` 字段。

### 6.4 绑定失败/不可见怎么办

- **不要静默继续**。保留 `team-id`、`room-id`、创建命令和 `room list` 输出。
- 若 `source_team_id` 为空或 `type` 不是 `on_demand`：说明房间没有按团队房间创建；重新用 `--team --type on_demand` 创建，或让用户在 GUI 修正。
- 若 `task_session` 不为 true：不要在该房间 `task submit`；换正确房间。
- 若 CLI 回读正确但 GUI 看不到：按 GUI 可见性缺陷报告，不要重复建房间。
- 若已有团队房间：优先复用；不要为同一团队反复建多个“协作空间”。用 `room list` + `source_team_id` + 标题确认。

### 6.5 房间级覆盖

- 团队协作指南是默认；房间可以在 `description`、首条置顶说明、父任务 body 中写补充/覆盖。
- 当前 CLI 没有房间指南更新命令；如果用户要求“房间级指南”，先说明 CLI 限制，必要时引导到 GUI 房间设置。
- 不要声称已经写入一个不存在的房间字段。

## 7. 外部角色入房（P1）

### 7.1 什么时候拉外部角色

- 团队缺少某个短期专业能力（法务、设计、测试、数据）；
- 需要独立复核，且复核人不在团队内；
- 用户明确要求某个外部 Agent/人参与。

外部角色不是默认成员；不要把所有可用 Agent 都拉进房间。

### 7.2 添加成员

先确认 participant 存在：

```bash
csgclaw-cli -o json participant list
```

加入房间：

```bash
csgclaw-cli member create \
  --room-id <room-id> \
  --user-id <external-participant-id> \
  --inviter-id <manager-or-lead-participant-id>
```

回读：

```bash
csgclaw-cli -o json member list --room-id <room-id>
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>
```

注意：

- CLI 当前只有 `member list/create`，**没有 `member delete/remove`**；退出/移除要在 GUI 房间成员管理中操作，或通过“不加入其他房间、任务结束后不再派单”控制暴露面。不要承诺 CLI 能移除成员。
- 外部角色加入房间后能看到该房间的消息和附件；只把它加入与任务范围直接相关的房间。
- 不要在团队所有房间批量拉同一个外部角色。

### 7.3 权限边界模板

在房间首条说明/父任务 body 写清：

```text
【外部角色】<名称>（<participant-id>）
- 负责：<一个明确交付物/检查项>
- 不负责：<明确排除项>
- 可访问：仅本房间内与本任务相关的材料
- 禁止：修改团队其他成员配置、对外发布、拉人、改权限、访问无关房间
- 交付：<格式/路径/验收标准>
- 退出/保留：任务验收后由主理人决定移出或保留只读；CLI 无移除命令时在 GUI 操作
```

外部角色只承担被指派的子任务，不应默认获得团队全部权限或全部上下文。

## 8. 团队任务 = 房间任务（新流程）

### 8.1 先体检

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" preflight-agent --team <team-id>
```

lead + 所有 member 不通过，不要 submit/plan/dispatch。

### 8.2 建父任务

```bash
csgclaw-cli task submit \
  --room <team-room-id> \
  --source-message <user-message-id> \
  --title "<团队目标>" \
  --body "<目标、输入、交付物、验收标准、角色边界、外部角色说明>"
```

### 8.3 规划与分派

```bash
csgclaw-cli task plan --task <parent-task-id> --plan-file ./plan.json
csgclaw-cli task start --task <parent-task-id>
csgclaw-cli task dispatch --task <child-task-id>
```

规则：

- 只规划一层子任务；依赖用 `depends_on_refs`；
- `assigned_to` 默认来自团队成员，也可以指定房间内的外部角色；
- 独立复核作为单独子任务，依赖被复核任务；复核人不能是执行者本人；
- 分派后按 `references/monitoring.md` 监控；
- 创建后按 `references/visibility-and-progress.md` 做可见性自检和进展消息。

### 8.4 任务结果与交付物

- 结果、附件、交付物落在团队房间内，用户可直接查看；
- `task update --result` 要写交付物路径/链接、验证、已知局限；
- `task report` 给最终交付摘要；
- 不要只把结果留在 Worker 的本地 workspace。

## 9. Team Task：legacy（只读/兼容）

### 9.1 现状

`team task create-batch` 仍可调用，但它当前会为每个任务创建 `free` 执行房间：

- `room.type=free`；
- `room.task_session` 为空；
- 不在 GUI 任务列表/协作空间形成用户可见入口；
- 多个 team task 会产生多个孤儿执行房间。

因此：**新建团队协作不要用 Team Task。**

### 9.2 已有 Team Task 怎么处理

可以继续查看/完成/审计：

```bash
csgclaw-cli team task list --team <team-id>
csgclaw-cli task get --task <team-task-id>
csgclaw-cli team task update --team <team-id> --task <task-id> \
  --actor-id <participant-id> --status completed --result "<result>"
```

不要删除历史任务；保留审计记录。

### 9.3 迁移到 Room Task

1. 创建/复用绑定团队的 `on_demand` 房间（§6）。
2. 用原 Team Task 的 title/body 创建父任务：`task submit --room <team-room-id> --source-message <msg-id> ...`。
3. 把原任务的角色分工改写成 `plan.json` 子任务，保留原 assignee（映射到 participant ID）。
4. 分派并监控到终态。
5. 在原 Team Task 的结果/备注中写“已迁移到 room `<room-id>` / task `<task-id>`”，避免重复执行。
6. 确认旧执行房间没有仍在运行的 Worker；不要在两个地方同时跑同一任务。

### 9.4 如果用户坚持用 Team Task

先说明风险：会产生 free 孤儿执行房间、GUI 无入口、可见性不满足 P0。得到用户明确确认后才执行（`team task create-batch --team <team-id> --created-by <participant-id> --file <tasks.json>`，以及 `team task plan/start/claim-next/update`），并在结果中标注 legacy 和可见性缺陷；不要默认使用。

### 9.5 孤儿执行房间清理（P2）

新流程不应再产生孤儿房间。对历史遗留：

1. 用 `rooms` 索引筛选 `type=free`、`task_session` 为空、标题带 `[task-...]` 的执行房间。
2. 用 `task list` / `task get` 确认没有仍在运行的任务。
3. 保留审计需要的房间；不需要的，在用户明确确认后用 `room delete <room-id>` 删除，或在 GUI 归档/隐藏。
4. 删除前确认不是团队房间（`source_team_id` 为空/非当前团队）、不是用户正在使用的协作空间。
5. 不要批量删除；逐个确认，避免误删上下文。

## 10. 审批

```bash
csgclaw-cli team approval list --team <team-id>

csgclaw-cli team approval create \
  --team <team-id> \
  --requested-by <participant-id> \
  --approver-id <participant-id> \
  --kind decision \
  --summary "<what needs approval>" \
  --task-id <task-id>

csgclaw-cli team approval resolve \
  --team <team-id> \
  --approval <approval-id> \
  --status approved \
  --reason "<reason>"
```

- `kind` 是业务类型（如 `decision`、`command`），按团队约定填写。
- 不要自己审批自己；服务端会拒绝不合规的审批。
- 审批通过后回读 `approval list`。
- 需要独立复核时，复核人不能是执行者本人。

## 11. 删除团队

```bash
csgclaw-cli team delete --id <team-id> --request-confirmation --confirmation-locale zh
```

`--request-confirmation` 只生成确认卡，不执行删除；用户确认后用返回的交互 ID 继续：

```bash
csgclaw-cli team delete --id <team-id> --confirmation-id <interaction-id>
```

内置 Manager 必须等待确认卡的结构化答复，不能用 `--confirm` 跳过确认。仅在外部终端、用户明确说“跳过确认/直接删”时，才使用：

```bash
csgclaw-cli team delete --id <team-id> --confirm <team-id>
```

删除前确认：

- 没有正在运行的房间任务；
- 团队房间的归属和保留策略已确认；
- 删除不可恢复。

## 12. 安全与质量

- 改成员/lead 前先读当前状态；不要把不存在、未启动或角色重复的 Agent 拉进团队。
- 协作指南要可执行（目标、角色边界、SOP、交接、升级），不是“好好协作”。
- 删除团队前确认没有在跑的房间任务，并已确认团队房间的归属与保留策略。
- 审批不绕过；执行者不能审批/复核自己的产出。
- 团队规模异常先沟通，默认 ≤5，超过必须二次确认；团队房间必须 GUI 可见，看不到先报告，不扩大执行。
- 外部角色必须有边界，不默认给团队全部权限/上下文。

