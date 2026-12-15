<!-- 场景手册：仅在 SKILL.md 路由命中「任务：意图分诊、派发、体检、跟踪、验收、多智能体协作」时读取。控制面见 super-agent.md；交接包见 delegation.md；监控/429/500 见 monitoring.md。 -->

# CSGClaw 任务分诊与协作编排

一句话：**先判断“这件事该谁做、值不值得拆”，再决定直接做、单智能体任务、还是团队房间任务；任务一旦派出，就要对结果负责，并保证 GUI 可见、长任务有进展。**

## 1. 先分诊，不要一上来建任务

用户说“帮我做 X”时，先判断真实意图，不要机械地 `task create` 或拉群。

| 用户意图 | 判断 | 默认动作 |
| --- | --- | --- |
| 问信息、解释、单轮写作、简单查询 | 当前 Agent 能直接完成 | **直接回答/执行**，不建任务 |
| 需要异步执行、持续跟踪、交付物、独立上下文 | 单智能体任务 | 选执行者后 `task create --agent-id` |
| 通用型、跨领域、需要经理式拆解 | Manager/主理人这类通用智能体 | 优先 manager agent |
| 有明确领域/人设要求 | 从 `agent list` 选匹配智能体 | 比较角色、技能、连接器、状态 |
| 多角色并行、独立评审、上下文隔离 | 多智能体协作 | 先说明成本与角色拆分，再建团队房间；默认 ≤5 个角色/并发 |
| 团队协作/固定角色/协作指南 | 团队房间 + 房间任务 | 先建绑定团队的 `on_demand` 房间，再 `task submit`；不要用 Team Task 新建 |
| 不确定 | 先列 2–3 个候选和理由 | 让用户选，不要猜 |

**原则：**

- 能当前 Agent 做的，不要为了“流程完整”建任务。
- 不要把“建任务”当成“已经完成”；任务只是执行载体。
- 不要默认所有任务都交给 Manager；Manager 是通用型候选，不是唯一入口。
- 不要默认所有任务都要开协作空间；大多数任务一个智能体就够。
- **默认最多 5 个角色和 5 个并发任务（含 Manager）**；超过必须二次确认并说明成本与风险。

## 2. 执行者体检（创建任务前必做）

**铁律：执行者不能跑，就不要创建任务。** 任务失败后再补救，会浪费 token 和时间，也会让用户误以为任务已经派出。

### 2.1 单智能体：静态检查

```bash
csgclaw-cli -o json agent get --id <agent-id>
csgclaw-cli agent logs <agent-id> -n 80
```

必须满足：

- agent 存在；
- `runtime.state == running`；
- `runtime_name` 非空；
- `model_config.model_id` 和 `model_config.model_provider_id` 非空；
- 日志没有 `level=FATAL` / `panic`，也没有 model/provider 的 `not found`、`unavailable`、`invalid`、`unknown` 错误。

推荐用 helper 一次检查：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>
```

> helper 在本技能 `scripts/` 下；helper 不可用时，用上面的 `agent get` + `logs` 手工检查。
>
> 云端 Agent 没有本地 `runtime.state`，不能跑 `preflight-agent`；改用 `cloud get` 的 `status`/`busy` 和 `cloud profile`/`resources` 检查，见 4.4。

如果失败，**不要 `task create`**。先用 `references/agents.md` 修复：

- 未启动 → `agent start`，等待 `runtime.state=running`；
- 模型/provider 缺失 → `agent update --model-id ... --provider-id ...`；
- 配置变更后 → 按 `references/agents.md` 的重启验收流程等待并检查日志；
- 修完重新跑 `preflight-agent`，通过后再创建任务。

### 2.2 最小调用（按需）

如果 agent 刚创建、刚改配置，或最近没有成功任务，**建议**先做一次最小调用；不是每次派单都要做。

1. 用它已有的私聊/任务房间，或 `room create --agent <agent-id>` 创建一个临时验收房间；
2. 发一条“只回复 OK，不执行任何写操作”的消息；
3. 30–60 秒内收到回复才继续；
4. 超时/报错 → 视为不可执行，先修。

不要用真实业务任务做第一次探测；最小调用能更早暴露模型/provider/启动问题。

### 2.3 团队：全员体检

团队任务失败往往不是任务本身，而是某个成员没启动或模型配置不对。创建/规划/启动前检查 lead + 所有 member：

```bash
csgclaw-cli -o json team get --id <team-id>
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --team <team-id>
```

必须满足：

- team 存在且 `status=active`；
- lead 和每个 member 都满足 2.1；
- 没有成员缺失、未启动、模型/provider 为空；
- 计划里的 `assigned_to` 对应成员都存在且可运行。

任何一个不通过，**不要 `team task create-batch` / `team task start`**；先修复并重新体检。

### 2.4 修不好怎么办

- 不要创建“占位任务”再等它失败。
- 不要把“已派发”说成“已执行”。
- 修复后重新体检；通过后再创建任务。
- 如果修不好，向用户说明阻塞点（未启动、缺模型、provider 不可用、日志错误），让用户决定换 agent、换模型或换执行方式。

## 3. 任务类型

| 类型 | assignment_type | 入口 | 适用 |
| --- | --- | --- | --- |
| 直接处理 | 无 | 当前对话 | 当前 Agent 有能力、上下文足够、单轮可完成 |
| 同步直连 | 无 | `agent exec --agent <id\|name>` | 即时问另一个本地 Agent 一轮；不建 room/task、不进 GUI，不用于交付跟踪 |
| 智能体任务 | `agent` | `task create --agent-id` | 给单个智能体私有聊天派活 |
| 房间任务 | `room` | `task submit --room` | on-demand 协作房间的经理/工人流程 |
| 团队任务（legacy） | `team` | `team task ...` | 仅查看/完成/审计历史；新协作改用团队房间任务；会产生 free 孤儿执行房间 |
| 云端私聊任务 | 无本地 task | `room create --cloud-agent` | 云端 Agent 一次性/补充任务；非流式，需数据出域确认 |

`task get` 会自动识别任务归属；不要混用命令。云端 Agent 没有本地 task 对象，不要把它塞进 `task create --agent-id`。

**新流程优先级：**

1. 当前 Agent 能做 → 直接做；只差另一个本地 Agent 的一轮回答/脚本调用 → `agent exec`（同步直连，不建任务）；
2. 需要单智能体异步/独立交付 → `task create --agent-id`；
3. 团队协作 → 团队房间 + `task submit/plan/dispatch`；
4. 云端 Agent → 私聊任务会话（非流式，先确认数据出域）；
5. `team task ...` 只用于历史兼容，不再新建。

## 4. 单智能体任务：选谁

### 4.1 候选顺序

1. **当前 Agent**：有对应技能、连接器和上下文，直接做。
2. **Manager/主理人**（role=manager；ID 以 `agent list` 为准，常见为 `agent-manager`，但不要假设）：通用型任务、需要经理式拆解、没有明显领域偏向。它是预设的通用类智能体，普通任务都可以处理，但不是唯一入口。
3. **从 `agent list` 选最匹配的智能体**：有明确领域/人设/工具要求。
4. **没有合适的人**：用 `references/agents.md` 按需求创建（模板优先 + 技能补齐），再派任务。
5. **云端 Agent（最后手段）**：本地确实没有合适执行者、云端有独有能力，且用户确认数据出域/稳定性/非流式限制；否则不要用。详见 4.4 与 `cloud.md`。

### 4.2 选择维度

| 维度 | 要确认什么 |
| --- | --- |
| 角色匹配 | 人设/职责是否就是这个领域 |
| 技能匹配 | 是否已安装并启用所需 skill |
| 连接器/知识库 | 是否能访问飞书、GitLab、MCP、知识库等 |
| 运行状态 | 本地看 `runtime.state` 是否为 `running`；云端看 `status`/`busy` |
| 工具权限 | 需要特定工具时看 `agent tool list`；需要显式授权的控制项先由用户确认 |
| 上下文 | 是否有足够背景，是否需要另行提供材料 |
| 位置/稳定性 | 本地更稳定；云端可能离线、排队、数据出域、无流式输出 |
| 成本 | 是否值得单独起一个执行者 |

```bash
csgclaw-cli -o json agent list
csgclaw-cli -o json agent get --id <candidate-id>
csgclaw-cli -o json agent skill list --id <candidate-id>
```

不确定时，把候选和理由列给用户：

```text
我建议由 A 做，因为它的角色是合同审阅且已装 PDF/合同技能；
B 是通用助理，适合做最终汇总；C 当前未运行。
你希望用 A，还是交给 Manager？
```

### 4.3 创建智能体任务

```bash
csgclaw-cli task create \
  --agent-id <agent-id> \
  --title "<title>" \
  --body "<requirements and deliverables>"
# 可选：--created-by <participant-id> 记录发起人（脚本/外部 Agent 代发时用）
```

任务描述必须写清：

- 输入材料和位置；
- 交付物格式/路径；
- 验收标准；
- 截止时间/优先级（如有）；
- 哪些必须人工复核。

列出/查看：

```bash
csgclaw-cli task list
csgclaw-cli task list --room <room-id>
csgclaw-cli task get --task <task-id>
```

认领与更新：

```bash
csgclaw-cli task claim --task <task-id> --actor-id <participant-id>

csgclaw-cli task update \
  --task <task-id> \
  --actor-id <participant-id> \
  --status completed \
  --result "<result>"
```

状态：`blocked`、`completed`、`failed`。

规则：

- 先确认 `agent-id` 是正确对象，且状态为 running。
- 完成后回读 `task get`。
- 不要把“已派发”说成“已完成”。
- `task create --agent-id` 只接受**本地 Agent ID**；云端 Agent 用 4.4 的私聊会话。

#### 4.3.1 创建后可见性自检（P0）

`task create` 返回成功不等于 GUI 能看到。创建后立即回读：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task \
  --task <task-id> \
  --expect-assignment agent
```

或手工：

```bash
csgclaw-cli -o json task get --task <task-id>
csgclaw-cli -o json task list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --id <room-id>
```

必须确认：

- `task get` 能读到任务，`task list` 包含同一 `task-id`；
- `assignment_type=agent`；
- `room_id` 非空，且房间在房间记录中存在（`rooms --id <room-id>`）；
- 任务卡片字段至少能拿到：任务 ID、标题、负责人、状态、`created_at`/`updated_at`、结果或交付物入口。

如果 CLI 回读正常但 GUI 任务列表看不到：立即报告 GUI 可见性缺陷，保留 `task-id`/`room-id`，不要重复建任务。详见 `references/visibility-and-progress.md`。

### 4.4 云端 Agent：私聊派单（非流式）

只有在本地没有合适执行者、云端有独有能力、且用户确认时才用。

先看清“召唤”的语义：

- `cloud recall`：加入 My Agents，**仍运行在云端**；
- `room create --cloud-agent`：开私聊/任务会话，**仍运行在云端**；
- `cloud clone`：从源模板创建**本地副本**，之后走本地任务流程。

派单前检查：

```bash
csgclaw-cli -o json cloud list --scope all
csgclaw-cli -o json cloud get --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli -o json cloud profile --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli -o json cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type skill
```

确认 `status=online`、`busy=false`、能力匹配；离线/忙碌不派。

必须向用户确认：

1. 任务正文/附件/知识库引用会发往云端（数据出域）；
2. 云端稳定性低于本地；
3. 目前没有流式输出，只能等最终消息。

派单与监控：

```bash
csgclaw-cli room create \
  --cloud-agent <cloud-agent-id> \
  --connection-id <connection-id> \
  --title "<title>" \
  --input "<完整任务>"

python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --query "<title或agent名>" --direct true
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat --room <room-id> --after-id <msg-id> --timeout 300
```

- 云端没有本地 task 状态，不要用 `monitor-task`；用 `chat` 做有界增量轮询，不要全量打印 `message list`。
- 没有增量输出是正常的；不要把“没有中途输出”误判为失败。
- 不要重复发送同一任务；补充输入用 `message create` 并保持同一房间。
- 需要稳定、可跟踪、可反复执行时，优先本地或先 `cloud clone`。

完整命令与失败处理见 `references/cloud.md` §7。

## 5. 多智能体协作：什么时候值得

### 5.1 准入条件

必须同时满足前两项：

1. **至少 2 个独立角色**，职责不能由同一个智能体自然承担；
2. **收益大于成本**：并行、独立复核或上下文隔离带来的价值，明显高于 token、算力和协调开销。

并且至少满足以下一项：

- 工作可以并行，或存在明确的上下游交接；
- 需要 **上下文隔离**（不同资料/权限/客户不能混在一起）；
- 需要 **独立评审/审批**，执行者不能自己验收自己；
- 需要不同工具/连接器/知识库，且难以在一个智能体里安全合并。

### 5.2 反模式（不要开房间）

- 一个智能体就能完成；
- 多个成员角色高度重叠；
- 只是顺序步骤，没有并行或隔离价值；
- 任务很小，协调成本大于产出；
- 没有清晰的输入/输出/验收标准；
- 用户只是说“多找几个智能体试试”，但没有说明角色分工。

### 5.3 成本警告（必须告知用户）

多智能体协作会显著增加：

- **token 消耗**：每个成员都要读上下文、写结果、互相交接；
- **协调复杂度**：依赖、验收、失败恢复、消息投递都会放大；
- **系统/算力负载**：成员越多，并发和上下文占用越高；
- **失败面**：一个角色卡住可能拖住整条链路。

所以：**协作空间不是默认选项，只有在角色拆分和上下文隔离确实有价值时才用。** 开之前先向用户说明成本，并取得确认。如果用户坚持要多个相同角色，先说明浪费和失衡风险，得到明确确认后再执行。

## 6. 协作空间设计：角色与规模

### 6.1 拆分原则

- **按角色拆**：每个成员有唯一职责和明确交付物。
- **按上下文隔离拆**：不同客户/资料/权限放在不同成员，避免互相污染。
- **不要同角色重复**：两个“通用助理”进同一个房间通常是浪费，除非用户明确要求做对照/冗余。
- **Manager 负责编排**：拆任务、分派、验收、汇报；不要和 Worker 抢同一份领域工作。
- **Reviewer 独立**：需要复核时，把复核作为单独角色/子任务，不要由执行者自己验收自己。

### 6.2 规模建议

| 规模 | 适用 |
| --- | --- |
| 1 个智能体 | 默认；绝大多数任务 |
| 2–4 个 | 常见协作：1 个 Manager + 1–3 个不同角色 Worker |
| 5 个 | 默认上限；必须有明确的多角色/多阶段理由，并向用户说明成本 |
| 超过 5 个 | 必须二次确认并说明 token、算力、协调复杂度与失败面；用户坚持时以用户意见为主，但要先告知风险 |
| 几十/几百个 | 默认拒绝；除非用户明确要求且有容量与角色设计，先沟通再操作 |

**禁止无故批量拉人。** 不要为了“看起来热闹”把 Agent 列表里的智能体都加进房间；这会造成 token、算力和协调负载失衡。即使用户要求加几十/几百个，也必须先沟通角色设计和容量，确认后再操作。

### 6.3 开房间前的确认清单

- [ ] 目标与验收标准是什么？
- [ ] 需要哪些角色？每个角色的输入/输出是什么？
- [ ] 哪些角色可以由现有 Agent 承担？哪些需要新建？
- [ ] 是否有同角色重复？能否合并？
- [ ] 谁是 Manager/Lead？谁做独立复核？
- [ ] 哪些上下文需要隔离？哪些可以共享？
- [ ] 预计 token/时间成本是否可接受？
- [ ] 什么情况下停止并升级给用户？

确认后再用 `references/conversations.md` 建 on-demand 房间；团队协作先按 `references/teams.md` 建“绑定团队的 on_demand 房间”，再在房间里跑房间任务。

## 7. 房间任务（on-demand 协作）

> 需要固定 DAG、严格顺序、计划确认和 plan hash 时，按 `dag-mode.md` 执行；优先用房间任务 `depends_on_refs`，不要用多个单 Agent 任务硬拼 DAG。

前提：房间必须是带 Manager 的 on-demand 协作房间。普通私聊/自由房间会返回 `collaboration room or manager unavailable`。

### 7.0 团队协作先有团队房间（P1）

如果这是团队协作，不要直接 `team task create-batch`。先按 `references/teams.md`：

1. `team get` 拿 lead/member；
2. `participant list` 把 agent 映射成 participant；
3. `room create --type on_demand --team <team-id> --member-ids ...`；
4. `rooms --refresh --id <room-id>` 回读 `type=on_demand`、`task_session=true`、`source_team_id=<team-id>`、成员齐全；
5. 再在房间内 `task submit → plan → dispatch`。

团队房间创建后必须先做可见性自检；房间或任务在 GUI 看不到时，不要继续扩大执行。

标准流程：

```text
经理 task submit（父任务）
  → 经理 task plan（子任务 + 依赖）
  → 经理 task dispatch（分派）
  → 工人 task claim / task update（认领、提交）
  → 经理 task review（验收；可释放依赖）
  → 经理 task report（父任务汇报）
```

### 7.1 房间任务前体检

`task submit` / `task plan` 前，确认房间里的 Manager 和将参与的子任务执行者都能跑：

```bash
csgclaw-cli task context --room <room-id>
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <manager-agent-id>
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <worker-agent-id>
```

`task context` 里看到的是 participant；用 `participant list --agent-id` 或 `agent get` 映射到 agent。任一执行者不是 running、模型/provider 为空或日志有致命错误，就不要 submit/plan/dispatch，先修复。

### 7.2 查看上下文

```bash
csgclaw-cli task context --room <room-id>
```

### 7.3 创建父任务

```bash
csgclaw-cli task submit \
  --room <room-id> \
  --source-message <source-message-id> \
  --title "<parent title>" \
  --body "<requirements and deliverables>"
```

`--source-message` 是原始用户消息 ID，用于追溯。

### 7.4 规划子任务

`plan.json`：

```json
{
  "summary": "把目标拆成可验收的子任务",
  "tasks": [
    {
      "id_ref": "extract",
      "title": "提取要素",
      "body": "输出结构化要素。",
      "assigned_to": "pt-xxxxx"
    },
    {
      "id_ref": "compare",
      "title": "比对条款",
      "body": "基于 extract 的结果做比对。",
      "assigned_to": "pt-yyyyy",
      "depends_on_refs": ["extract"]
    }
  ]
}
```

执行：

```bash
csgclaw-cli task plan --task <parent-task-id> --plan-file ./plan.json
```

- CLI 会把 `auto_start` 置为 true，规划后自动启动可执行子任务。
- 每个任务必须有 `id_ref`、`title`、`assigned_to`；`body`、`depends_on_refs` 可选。
- 只规划一层子任务，不要递归嵌套。
- `assigned_to` 必须是当前房间成员，且角色匹配。
- `--plan-json '<json>'` 可替代 `--plan-file`（内容同构）。
- 追加规划必须带 `--request-id`：

```bash
csgclaw-cli task plan \
  --task <parent-task-id> \
  --append \
  --request-id "replan-<date>-1" \
  --plan-file ./plan-extra.json
```

### 7.5 启动与分派

```bash
csgclaw-cli task start --task <parent-task-id>
csgclaw-cli task dispatch --task <child-task-id>
csgclaw-cli task dispatch --task <child-task-id> --target <participant-id>
```

### 7.6 工人认领与提交

```bash
csgclaw-cli task claim --task <child-task-id> --attempt 1

csgclaw-cli task update \
  --task <child-task-id> \
  --attempt 1 \
  --status completed \
  --result "<deliverables and verification>"
```

失败/阻塞：

```bash
csgclaw-cli task update --task <child-task-id> --attempt 1 --status failed --error "<error>"
csgclaw-cli task update --task <child-task-id> --attempt 1 --status blocked --reason "<reason>"
```

### 7.7 经理验收

```bash
csgclaw-cli task review \
  --task <child-task-id> \
  --attempt 1 \
  --accept \
  --result "<assessment>"
```

不通过时去掉 `--accept`，并写清需要补什么。`attempt` 必须与提交时一致。

### 7.8 任务内沟通

```bash
csgclaw-cli task message \
  --task <task-id> \
  --message-id "<stable-id>" \
  --body "<content>"
```

### 7.9 父任务汇报

```bash
csgclaw-cli task report \
  --task <parent-task-id> \
  --outcome succeeded \
  --result "<summary>"
```

`outcome`：`succeeded`、`issues`、`failed`、`stopped`。

### 7.10 Team Task legacy 与迁移

`team task ...` 保留用于查看、完成、审计历史任务，但**不再用于新建团队协作**。当前 `team task create-batch` 会为每个任务生成 `free` 执行房间（`task_session` 为空），不在 GUI 任务列表/协作空间形成入口。

迁移步骤：

1. 按 `references/teams.md` 创建/复用绑定团队的 `on_demand` 房间；
2. 用原 Team Task 的 title/body 创建父任务 `task submit --room <team-room-id> ...`；
3. 把原分工改写成 `plan.json` 子任务，保留原 assignee 的 participant 映射；
4. 分派并监控到终态；
5. 在原 Team Task 结果中标注“已迁移到 room `<room-id>` / task `<task-id>`”；
6. 确认旧执行房间没有仍在跑的 Worker，避免双跑。

如果用户坚持新建 Team Task，先说明 free 孤儿房间和 GUI 不可见风险，得到明确确认后再执行，并在结果中标注 legacy。

## 8. 状态与关键参数

| 命令 | 角色 | 关键参数 |
| --- | --- | --- |
| `submit` | Manager | `--room` `--source-message` `--title` |
| `plan` | Manager | `--task` `--plan-file` / `--plan-json` |
| `dispatch` | Manager | `--task`，可选 `--target` |
| `claim` | Worker | `--task` `--attempt` |
| `update` | Worker | `--task` `--attempt` `--status` |
| `review` | Manager | `--task` `--attempt` `--accept` `--result` |
| `report` | Manager | `--task` `--outcome` `--result` |

规则：

- 房间任务的 `claim` / `update` 必须带 `attempt`。
- `review --accept` 表示系统验收通过，会释放依赖任务。
- 经理验收不等于内容审查；需要独立评审时，把评审也规划成单独子任务。
- 不要在父任务未完成时提前 `report`。
- 不要把 `blocked` 当成失败；阻塞要写清原因和需要的支持。

## 9. 停止、恢复与重投递

> 用户要改任务、暂停、中断、取消或终止全部工作时，按 `task-control.md` 的任务控制协议执行；不要直接把“已发送停止请求”说成“已停止”。

```bash
csgclaw-cli task stop --task <task-id>
csgclaw-cli task recover --task <task-id> --attempt <n> --result "<assessment>"
csgclaw-cli task retry-delivery --room <room-id>
```

- `stop` 是显式停止，先确认用户意图。
- `recover` 只在确认旧执行已结束后使用，并说明恢复依据。
- `retry-delivery` 用于持久化消息投递失败，不要用它重做已完成任务。

## 10. 对结果负责

派任务不是终点。每个任务至少做到：

1. **派前定义**：目标、输入、交付物、验收标准、截止时间。
2. **派时选对人**：角色/技能/连接器/状态匹配。
3. **过程中跟踪**：用 `monitor-task` 或 `task get` 检查状态，处理 429/500/超时/blocked/failed，不静默等待。
4. **完成后验收**：对照原始需求，不只看子任务是否 completed。
5. **汇报要说清**：产物位置、验证结果、未解决风险、下一步。
6. **不虚报**：没验证就写“未验证”；没完成就写 `issues`/`failed`。

### 10.1 任务派出后必须监控

任务创建/提交/分派成功后，不能直接结束。至少做一次监控闭环：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py monitor-task \
  --task <task-id> \
  --timeout 900 \
  --interval 15
```

按 `classification.action` 处理：

- `retry_with_backoff`：429/500/超时，退避 30–120 秒后重试；同一错误最多 2 次。
- `fix_model_or_provider`：模型/provider 配置错误，按 `agents.md` 修复后 preflight，不盲目重试。
- `start_agent_then_retry`：执行者未运行，先启动、等待 running、preflight，再重试。
- `inspect_and_decide`：任务失败/阻塞，查原因；简单可逆错误可自动重试一次，其他换人/换方法/问用户。
- `continue_monitoring`：仍在执行，继续监控；超时用定时任务或下一轮继续，不要重复派单。

**同一任务不要并发派给多个执行者。** 换人前先确认旧执行已停止或结束；重试前先 `task get` 确认没有完成。详细策略见 `monitoring.md`。

## 11. 复杂任务怎么组合

- 还没有合适的执行者：用 `references/agents.md` 按需求创建（模板优先 + 技能补齐）。
- 缺能力：用 `references/skills.md`，优先 `skill-installer` 找现成技能，没有再 `skill-creator`。
- 还没有协作房间：先用 `references/conversations.md` 建 on-demand 房间。
- 需要团队/审批：建团队、团队房间和房间任务用 `references/teams.md`；Team Task 只做历史兼容。
- 需要在房间里通知：用 `references/conversations.md` 的 `message create`；任务内沟通用 `task message`。

## 12. 安全与质量

- 不要替用户猜 `source-message` / `attempt` / `task-id`；不要自动 `stop`、`recover`、`report`（改变任务状态，先确认）。
- 计划中的 `assigned_to` 必须是当前房间成员/参与者，角色不重复；复杂任务先给 3–6 步计划再执行。
- 验收对照原始需求，不只看子任务是否 completed；没验证就写“未验证”。
- 团队协作默认走团队房间 + 房间任务；Team Task 只做历史兼容；多智能体前必须说明 token/复杂度成本，成员数异常先沟通。
- 任务创建后必须做可见性自检；长任务按阶段发业务化进展；GUI 看不到就报告，不静默继续。

