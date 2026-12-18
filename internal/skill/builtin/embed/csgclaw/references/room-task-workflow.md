# 房间任务完整工作流

> 需要固定 DAG/严格顺序时读 `dag-mode.md`；用户要求停止/改任务/全部终止时读 `task-control.md`。

> 团队协作的默认形态是 **团队房间 + 房间任务**：Team 只做角色模板，执行统一在绑定团队的 `on_demand` 房间里。Team Task 仅用于历史兼容。

## 0. 先设计协作，再建任务

房间任务不是默认选项。先确认：

- 是否有 2 个以上**独立角色**；
- 是否需要并行、上下文隔离或独立评审；
- 一个智能体是否其实就能完成；
- 成员是否角色重复；
- token、协调和算力成本是否可接受。

### 角色设计表

| 角色 | 智能体 | 负责 | 不负责 | 输入 | 输出 |
| --- | --- | --- | --- | --- | --- |
| Manager | `<pt-manager>` | 拆解、分派、验收、汇报 | 不抢 Worker 的领域工作 | 用户目标、成员能力 | 计划、验收结论、汇报 |
| Worker A | `<pt-a>` | 领域执行 | 不做最终验收 | 指定材料/上游结果 | 结构化交付物 |
| Worker B | `<pt-b>` | 另一独立环节 | 不重复 A 的工作 | A 的输出/自己的材料 | 结构化交付物 |
| Reviewer | `<pt-r>` | 独立复核 | 不修改执行结果 | 交付物、验收标准 | 复核意见 |

### 规模建议

- 1 个智能体：默认，绝大多数任务。
- 2–4 个：常见协作（1 个 Manager + 1–3 个不同角色 Worker）。
- 5 个：默认上限；必须有明确理由，并向用户说明成本。
- 超过 5 个：必须二次确认并说明 token、算力、协调复杂度与失败面；用户坚持时以用户意见为主，但要先告知风险。
- 几十/几百个：默认拒绝；先沟通角色设计和容量，不要批量拉人。

### 反模式

| 反模式 | 问题 |
| --- | --- |
| 两个“通用助理”做同一件事 | 角色重复，浪费 token |
| 把 Agent 列表全拉进房间 | 算力/协调负载失衡 |
| 没有输入/输出边界 | Worker 互相污染上下文 |
| 执行者自己验收自己 | 缺少独立复核 |
| 只为了“看起来像多智能体” | 复杂度大于收益 |

## 角色

| 角色 | 职责 |
| --- | --- |
| Manager | 建父任务、规划、分派、验收、汇报、必要时停止/恢复 |
| Worker | 认领、执行、提交结果、报告阻塞/失败 |
| Reviewer | 独立评审（如果被规划成单独子任务） |

## 状态机

```text
submitted
  → planned
    → dispatched
      → claimed
        → in_progress
          → completed → reviewed(accept)
          → failed
          → blocked
```

- `review --accept` 后，依赖该任务的下游任务才会释放。
- `blocked` 不是终态；解决阻塞后可继续。
- `failed` 需要明确错误，不要用 `blocked` 掩盖失败。

## 步骤 1：确认房间与上下文

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --id <room-id>
csgclaw-cli task context --room <room-id>
```

> 没有索引时先 `rooms --refresh`；不要为了查一个房间反复裸跑 `room list`。

确认：

- 房间是 on-demand，且有 Manager。
- `type=on_demand`、`is_direct=false`；`task_session` 只对私聊任务会话和团队房间有意义，普通协作房间可为 false。
- 如果是团队房间：`source_team_id=<team-id>`、`task_session=true`，lead + 全部团队成员对应的 user_id 都在 `members` 中（创建时 `--member-ids` 用 participant ID）。
- 成员/参与者齐全，角色不重复。
- 没有遗留的父任务或未完成任务。
- 每个成员的状态与能力匹配任务。
- 房间在 GUI 协作空间/任务列表可见。

创建父任务/规划子任务前先体检执行者：

```bash
# 团队房间：lead + 所有成员
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --team <team-id>

# 非团队房间：对 Manager 和预计参与的 Worker 逐个检查
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>
```

任何一个不是 `running`、`model_config.model_id` / `model_provider_id` 为空，或日志有 fatal/model 错误，就不要 submit/plan/dispatch。

### 步骤 1.1：团队房间与外部角色

团队协作先按 `references/teams.md` 创建/复用：

```bash
csgclaw-cli room create \
  --title "<团队名> · 协作空间" \
  --description "<团队目标>" \
  --creator-id <human-participant-id> \
  --type on_demand \
  --team <team-id> \
  --member-ids <pt-ids> \
  --request-id "<team-id>-collab-v1"
```

外部角色按需用 `member create` 加入，并在房间首条说明/父任务 body 写清负责、不负责、可访问、禁止和退出策略。CLI 没有移除成员命令；移除/退出在 GUI 操作。不要默认把团队全部权限或上下文给外部角色。

## 步骤 2：建父任务

```bash
csgclaw-cli task submit \
  --room <room-id> \
  --source-message <source-message-id> \
  --title "<goal>" \
  --body "<inputs, deliverables, acceptance>"
```

父任务只描述目标，不写具体执行细节；细节放到子任务。

### 步骤 2.1：创建后可见性自检（P0）

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py verify-task \
  --task <parent-task-id> \
  --expect-assignment room \
  --team <team-id>
```

或手工回读：

```bash
csgclaw-cli -o json task get --task <parent-task-id>
csgclaw-cli -o json task list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --id <room-id>
```

必须确认：任务在全局任务列表；`assignment_type=room`；`room_id` 能在 `rooms` 索引找到；房间 `type=on_demand`、`is_direct=false`；团队房间 `source_team_id` 正确且 `task_session=true`；任务卡片有标题、负责人、状态、时间、结果入口。GUI 看不到就报告，不要继续扩大执行。

## 步骤 3：规划

```json
{
  "summary": "合同审阅：要素提取 → 条款比对 → 意见草稿",
  "tasks": [
    {
      "id_ref": "extract",
      "title": "提取合同要素",
      "body": "输出主体、金额、期限、违约责任等结构化要素。",
      "assigned_to": "pt-extractor"
    },
    {
      "id_ref": "compare",
      "title": "比对关键条款",
      "body": "基于 extract 结果，比对付款、违约、解除条款。",
      "assigned_to": "pt-reviewer",
      "depends_on_refs": ["extract"]
    },
    {
      "id_ref": "draft",
      "title": "输出审阅意见草稿",
      "body": "汇总风险点、依据和修改建议。",
      "assigned_to": "pt-writer",
      "depends_on_refs": ["compare"]
    }
  ]
}
```

```bash
csgclaw-cli task plan --task <parent-task-id> --plan-file ./plan.json
```

规则：

- 只规划一层，不要把子任务再拆成孙任务。
- 依赖必须是同一计划中的 `id_ref`。
- 没有依赖的任务可以并行。
- 需要独立评审时，把评审作为单独子任务，`depends_on_refs` 指向被评审任务。
- `assigned_to` 必须是房间成员，且角色匹配；不要为了凑数分配。

## 步骤 4：分派

```bash
csgclaw-cli task dispatch --task <child-task-id>
csgclaw-cli task dispatch --task <child-task-id> --target <participant-id>
```

- 默认分派给计划里的 `assigned_to`。
- `--target` 用于替换执行人；必须确认新执行人是房间成员。
- 替换执行人时保持角色匹配，不要把任务交给不相关的智能体。

## 步骤 4.1：分派后监控

分派不是结束。至少执行一次监控闭环：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py monitor-task \
  --task <child-task-id> \
  --timeout 900 \
  --interval 15
```

- 429/500/超时：退避 30–120 秒后重试；同一错误最多 2 次。
- 模型/provider 错误：先修执行者配置，再 preflight，不盲目重试。
- 执行者未运行：先启动并等待 running。
- 任务 failed/blocked：查原因；需要用户决定的，带具体问题问用户。
- 换人前确认旧执行已停止/结束；重试前先 `task get` 确认没有完成。

同时在关键节点发业务化进展：创建、派发、认领、25%/50%/75%、阻塞、复核、完成/失败；默认每 2–5 分钟或每阶段一次，无变化不发。模板见 `visibility-and-progress.md`。阻塞/失败必须第一时间发消息，说明用户需要做什么。

## 步骤 5：执行与提交

```bash
csgclaw-cli task claim --task <child-task-id> --attempt 1

csgclaw-cli task update \
  --task <child-task-id> \
  --attempt 1 \
  --status completed \
  --result "产物：<path>；验证：<checks>"
```

提交内容要包含：

- 交付物路径/链接。
- 做了哪些验证。
- 未解决的风险或假设。

## 步骤 6：验收

```bash
csgclaw-cli task review \
  --task <child-task-id> \
  --attempt 1 \
  --accept \
  --result "验收通过：<理由>"
```

不通过：

```bash
csgclaw-cli task review \
  --task <child-task-id> \
  --attempt 1 \
  --result "需补充：<具体缺口>"
```

验收检查：

- 是否满足原始需求，而不只是子任务描述。
- 交付物是否完整、可打开、可复核。
- 是否引用了正确来源/数据。
- 是否需要独立评审。

## 步骤 7：汇报

```bash
csgclaw-cli task report \
  --task <parent-task-id> \
  --outcome succeeded \
  --result "目标完成；产物：<list>；验收：<summary>"
```

- `issues`：完成但有遗留问题。
- `failed`：目标未达成。
- `stopped`：用户或经理主动停止。

## 失败与阻塞

```bash
# 失败
csgclaw-cli task update --task <child-task-id> --attempt 1 --status failed --error "<error>"

# 阻塞
csgclaw-cli task update --task <child-task-id> --attempt 1 --status blocked --reason "<reason>"
```

处理原则：

- 失败要可复现、可定位。
- 阻塞要写清“缺什么、谁能解决、下一步”。
- 不要反复重试同一个必然失败的动作；先修正输入/权限/环境。
- `blocked` / `failed` 时立即在所属房间发一条进展消息，同步 GUI 状态和用户需要做的动作；不要等用户来问。
- 完成时给交付摘要：文件路径、验证结果、已知局限、是否还有子任务在跑。

## 停止与恢复

```bash
csgclaw-cli task stop --task <task-id>
csgclaw-cli task recover --task <task-id> --attempt <n> --result "<assessment>"
```

- `stop` 只在用户明确要求或出现安全问题时使用。
- `recover` 前确认旧执行已经结束，避免双跑。

## 常见坑

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `collaboration room or manager unavailable` | 房间不是 on-demand | 用 `references/conversations.md` 建 on-demand 房间 |
| `attempt is required` | 房间任务缺少执行轮次 | 从 dispatch 取 attempt，或先 claim |
| 子任务不启动 | 依赖未完成 | 先 review --accept 前置任务 |
| 任务归属错误 | `--room` 与 task 不匹配 | 去掉 `--room`，用 `task get` 自动解析 |
| 汇报后仍有任务在跑 | 提前 report | 等必要子任务完成再 report |
| 任务派出后没有反馈 | 只 dispatch 没监控 | 用 `monitor-task` 跟到终态或明确等待点，不能失联；按阶段发进展 |
| 团队任务在 GUI 没入口 | 用了 Team Task 的 free 执行房间 | 改用团队房间 + 房间任务；见 `teams.md` §9 |
| 外部角色能看到过多内容 | 加入了无关房间或没写边界 | 只加入相关房间，写清权限边界；移除在 GUI 操作 |
| token 消耗异常 | 成员过多/角色重复/上下文广播 | 缩减成员，按角色和上下文重新拆分 |
