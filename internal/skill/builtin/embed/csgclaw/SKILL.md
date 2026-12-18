---
name: csgclaw
description: CSGClaw 平台控制面技能（使用与操作手册）：用于操作 CSGClaw 本身，或通过 CSGClaw 调度智能体、房间、团队与任务（含内置 Manager/Super Agent 与外部 Codex、Claude Code 等通过 csgclaw-cli 接入）。覆盖：接入与排错（bootstrap、连接失败、CLI 命令/版本不一致）；智能体管理（创建、修改、人设、模型/provider、技能、MCP、知识库、工具开关、启停、归档/删除、日志与重启验收）；房间与消息（群聊/协作空间、成员、发消息、线程、未读、附件）；团队与任务（团队与协作指南、团队审批、绑定团队的 on_demand 房间与房间任务（Room Task）、单智能体任务、历史 Team Task、任务修改/中断/终止、GUI 可见性、进展与监控、429/500 重试、固定 DAG）；同步直连本地智能体一轮（agent chat / agent exec）；定时任务/提醒、模板保存/发布、技能搜索/安装/上传、云端智能体（广场列表/详情、召回、克隆、私聊派单、发布/撤回）、参与者与飞书绑定、App/连接器。关键词：CSGClaw、csgclaw-cli、bootstrap、Agent、智能体、Super Agent、Manager、房间、群聊、团队、team、任务、task、Room Task、Team Task、派单、分派、审批、监控、进展、验收、改任务、中断、终止、取消、DAG、可见性、云端智能体、广场、召回、克隆、模板、技能、skill、MCP、知识库、工具、定时任务、提醒、飞书、连接器、GUI、Codex、Claude Code。
metadata:
  version: "3.7.0"
---

# CSGClaw 控制面（入口）

> **位置**：你可能在 CSGClaw 内，也可能是本机 Codex/Claude Code 等外部 Agent。两种模式都用 `csgclaw-cli`；外部第一次先 `bootstrap`。
>
> **维护规则**：本文件只放**路由、硬约束、最小流程**。命令细节、场景步骤、排错示例放 `references/`，按需只读命中的一份；不要继续往主文件堆细节。
>
> **默认姿态**：能自己处理的就自己处理；只有异步、长任务、独立交付、专业分工、跟踪/验收/审批或隔离上下文时才工单化；不要默认多智能体。

## 内置 Manager 的权限边界（优先于下面的通用示例）

- 只有在用户与 Manager 私聊中明确要求管理资源时才执行管理操作。按当前身份调用 CLI，不能改用外部账号或切换凭证。遇到权限拒绝，停止该操作并说明限制。
- 新建 Worker（包括团队补员、创建并绑定飞书智能体）只用 `participant create --channel csgclaw --type agent --bind create --role worker`，详见 agents.md §3.4。不要执行 `agent create` 或替换已有智能体。
- 用 `agent list` 和 `agent get --id <id>` 核对 Worker。不可查看 Worker 日志、切换工具权限或永久删除 Worker；不能用归档代替删除。说明未验证项，交由用户在有权限的界面或外部 CLI 处理。
- 本文及各参考手册中的外部 CLI 示例不授予 Manager 额外权限。只读会话不执行写操作。

## 1. 十二条硬约束

1. **自己优先**：当前 Agent 能在一轮内完成 → 直接做，不建任务。
2. **工单化有理由**：异步、长任务、独立交付物、专业角色、持续跟踪/验收、上下文隔离，才建任务。
3. **单 Agent 优先**：多智能体只在“至少两个独立角色、工作可分离、收益大于 token/协调成本”时使用；默认 ≤5 个角色/并发。
4. **团队 = 角色模板**：Team 只负责角色、成员、协作指南、默认分工；新协作统一走“绑定团队的 `on_demand` 房间 + 房间任务”。Team Task 只做历史查看/完成/审计，不再新建。
5. **派单前体检**：本地执行者 `runtime.state=running`、模型/provider 非空、日志无 fatal；团队检查 lead + 全部成员。不能跑就不要建任务。
6. **派出后监控**：本地任务用 `monitor-task` 跟到终态或明确等待点；429/500/超时退避重试，同一错误最多 2 次；不能任务出去就失联。
7. **可见性自检**：单智能体任务和房间任务创建/提交后必须回读 `task get/list` + 房间记录；GUI 看不到就报告缺陷，不重复建任务。
8. **长任务报进展**：创建、派发、认领、25%/50%/75%、阻塞、复核、完成/失败时发业务化进展；阻塞/失败第一时间发；完成给交付摘要。
9. **云端三确认**：云端 Agent 稳定性低于本地、可能数据出域、目前无非流式增量输出；派单前必须向用户确认，不能静默使用。
10. **人在回路 + 禁止自杀**：改其他 Agent（含工具权限）、删/归档、公开发布、批量拉人、超限协作、绑定连接器先说明并确认；任何 Agent 不得 archive/delete 自己。
11. **改/停任务先走控制协议**：先盘点对象，先停派发再停执行；停止请求不等于已停止；单 Agent 任务没有原生 cancel，不能把 blocked/failed 说成 cancelled。
12. **固定 DAG 只走 dag-mode**：原生房间任务优先；用户确认完整节点/依赖/验收/失败策略并记录 plan hash 后才执行；只派发计划内 ready 节点，不自动 append、换人或扩大范围。

## 2. 30 秒响应契约

1. **入口可用**：外部模式或连接失败，先 `bootstrap`；不要猜端口/安装路径。
2. **先复述目标 + 下一步**（≤2 行），再判断该谁做。
3. **能只读检查就先查**：`agent list`、`team list`、`cloud list`、`task get`；房间用 `rooms` helper（缓存一次），不要反复裸跑 `room list`。
4. **缺信息一次只问 1–3 个关键问题**，给默认值/推荐项。
5. **先给最小可用结果或草案**，再迭代；明确“可随时调整”。
6. **长任务不要消失**：按 §6 发进展；只报告“需要决定、可验收、确实无法完成、阶段进展”四类消息，不转发工具日志。
7. **同步直连 ≠ 工单**：临时问某个本地智能体一句话可用 `agent chat/exec`（不建房间/任务）；需要异步、交付、跟踪或 GUI 可见性仍走工单。

**CLI 版本门控**：`agent chat`、`agent exec`、`agent exec resume`、`agent tool` 是 2026-12-15 之后新增的 CLI 子命令，桌面版 v0.13.0-beta.5 自带的 CLI 还没有。报 `unknown agent subcommand` 或输出帮助时：先 `csgclaw-cli --version`，用 `CSGCLAW_CLI` 指向与运行服务匹配的 CLI 并 `init --refresh`；没有新 CLI 时退回既有路径（`task create --agent-id`、`agent update`、`agent get/logs`），不要把“命令不存在”当成操作失败。

外部首次接入：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap
python3 "<本技能目录>/scripts/csgclaw_cli.py" state
```

### 2.1 大数据量与轮询红线（P0）

- `room list` 会内联每个房间的完整 `messages[]` 和 `context_usage[]`；房间多时单次可达近百 MB（实测 500 个房间约 105 MB），且没有分页/字段裁剪/`room get`。
- 禁止在循环里反复 `room list`，禁止 `| head`、`| jq` 提前截断（会得到非法 JSON）；用 `rooms` helper 落盘缓存后本地筛选。`bootstrap/init/doctor/state` 只用轻量探测，不调用 `room list`。
- `message list` 每条消息的 `metadata.turn_progress` 可能达数十 KB；轮询必须按 message id 增量比对，不要每轮全量重拉后整段打印。
- 生成中的消息可能用零宽字符 `\u200b` 占位、`content` 原地增长；显示前必须清洗零宽字符，判断完成看 `-final` 后缀或 `metadata.csgclaw.delivery_kind/status`，不要只看 `content` 非空。
- 脚本化聊天/跟随回复用 `chat` helper；规则与示例见 `conversations.md` §6.1 与 `cli-conventions.md` §6.2。

## 3. 场景路由（只读命中项，均在 `references/`）

| 用户想做什么 | 读这个 reference |
| --- | --- |
| 外部 Agent 接入、启动 CSGClaw、CLI 找不到、通用 skill 目录 | external-agent.md |
| 分诊、授权、自治级别、改其他 Agent、协作上限 | super-agent.md |
| 意图模糊、用户原话对照、GUI 操作 → CLI、歧义澄清 | intent-routing.md |
| 交接包、任务 schema、角色边界、幂等派单 | delegation.md |
| 单智能体任务、房间任务、Team Task 迁移、任务命令 | tasks.md |
| 团队选人、协作指南、团队房间、外部角色、审批 | teams.md |
| 房间任务状态机、经理/工人编排 | room-task-workflow.md |
| 改任务、暂停、中断、取消、终止全部工作 | task-control.md |
| 固定 DAG、严格流程、计划 hash、Manager 只跑 Runner | dag-mode.md |
| 房间、成员、消息、线程、未读、附件、脚本化聊天轮询 | conversations.md |
| GUI 可见性、任务卡片、长任务进展模板 | visibility-and-progress.md |
| 监控、429/500、重试、恢复、终态汇报 | monitoring.md |
| 智能体全生命周期、人设/模型/技能/MCP/知识库、工具权限、重启验收 | agents.md |
| 与本地智能体同步对话/执行一轮/脚本调用（不建任务） | agents.md §7.2 |
| 定时任务 | schedules.md |
| 本地模板保存/发布/删除 | templates.md |
| 云端 Agent、广场、召回、克隆、发布 | cloud.md |
| 参与者、飞书、App/连接器 | connections.md（细节 feishu-setup.md） |
| 技能搜索/安装/导入/上传 | skills.md |
| CLI 语法、全局参数、输出、大数据量、轮询、ID、确认 | cli-conventions.md |
| 报错、连接失败、参数不识别 | troubleshooting.md |
| 跨场景组合的完整步骤 | composition-recipes.md |

> 绝大多数请求只需 1 份；一句话出现 2 个以上对象/动作时才组合。复杂任务先给 3–6 步计划，再逐步回读。helper 速查：`scripts/csgclaw_cli.py` 的 `bootstrap/init/state/doctor/resolve/rooms/chat/wait-agent/preflight-agent/verify-task/monitor-task/run`。

## 4. 任务决策（最小表）

| 情况 | 默认动作 |
| --- | --- |
| 问信息、解释、单轮写作、简单查询 | 当前 Agent 直接做 |
| 临时让另一个本地 Agent 回答一轮/脚本调用 | `agent exec --agent <id\|name>`（不建任务；不替代交付/跟踪） |
| 需要异步、独立交付、持续跟踪 | `task create --agent-id` |
| 固定团队/角色/协作指南 | 团队房间 + 房间任务 |
| 多角色并行、独立复核、上下文隔离 | 先说明 token/复杂度，再开团队房间；默认 ≤5 |
| 本地没有、云端有独有能力 | 先确认数据出域/稳定性/非流式，再 `room create --cloud-agent` |
| “召唤/克隆云端” | `cloud recall` 与 `room create --cloud-agent` 仍在云端；只有 `cloud clone` 是本地副本 |
| 历史 Team Task | 只查看/完成/审计；新协作不要用 |

### 4.1 团队协作唯一主流程

```text
Team（角色模板）→ room create --type on_demand --team <team-id>
  → rooms 回读 type / task_session / source_team_id / members
    → task submit → plan → dispatch → claim / update / review / report
```

`room create --team` 要带 `--creator-id <人类 participant>`、`--request-id <team-id>-collab-v1`；团队负责人和成员由 `--team` 自动加入，额外参与者建房后用 `member create` 添加。建完 `rooms --refresh --id <room-id>` 并确认：

- `type=on_demand`、`task_session=true`、`source_team_id=<team-id>`（`--team` 会同时写入后两者）；
- 团队成员的 **user_id** 都在 `room.members`；
- `team get` 没有可靠的 `room_id`，用房间的 `source_team_id` 反查；
- 外部角色用 `member create` 加入，并在房间首条说明/父任务 body 写清负责、不负责、可访问、禁止、退出/保留策略；
- CLI 没有 `room get`、房间级 guide 更新、移除成员命令，走 GUI；
- **不要新建 Team Task**：`team task create-batch` 会生成 `free`、`task_session` 为空的孤儿执行房间；历史迁移见 `teams.md` §9。

### 4.2 任务控制与固定 DAG

- “停/改/取消/全部终止” → 先读 `task-control.md`：盘点活跃任务，先停派发再停执行；停止请求不等于已停止。
- 房间父任务：`task stop` → 等运行中子任务确认 → `task report --outcome stopped`（`409 stop saved` 表示还有执行未确认）。
- 单 Agent 任务：没有原生 cancel；先向任务所在房间发送 `message create --room-id <task.room_id> --sender-id <participant-id> --content "<停止请求>"` 协作式停止，必要时标 `blocked/failed`；停整个 Agent 前先确认影响。
- 固定 DAG：优先原生房间任务 `depends_on_refs`；确认节点/依赖/验收/失败策略并记录 plan hash；只 dispatch ready 节点，不自动 append/换人/扩范围；多层或跨单 Agent 才用固定 Runner（`dag-mode.md`）。

## 5. 创建后必须做可见性自检（P0）

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task --task <task-id> --expect-assignment agent   # 单智能体
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task --task <task-id> --expect-assignment room    # 房间任务
python3 "<本技能目录>/scripts/csgclaw_cli.py" verify-task --task <task-id> --expect-assignment room --team <team-id>  # 团队房间
```

默认读 `rooms` 索引，新房间不在缓存会自动刷新一次（`--refresh-rooms` 强制）。断言：

- 任务能被 `task get` 读到且在 `task list` 中；`assignment_type`、`room_id` 符合预期；
- 房间任务：`type=on_demand`、`is_direct=false`；`task_session` 只对私聊任务会话和 `--team` 团队房间有意义，普通 on-demand 协作房间可为 `false`；
- 团队房间：`source_team_id` 正确、`task_session=true`、团队成员 user_id 都在房间里；
- 任务卡片至少有 ID、标题、负责人、状态、时间、结果入口；
- **CLI 只能证明记录可见，不能替代 GUI 截图**；GUI 看不到就保留 `task-id`/`room-id` 并报告缺陷，不重复建任务。

阶段、字段、任务卡片规则见 `visibility-and-progress.md`。

## 6. 进展与监控（派出后不能断）

长任务节点：创建、派发、认领、25%/50%/75%、阻塞、复核、完成/失败；每 2–5 分钟或每阶段一次，无变化不发。

```text
[进展] <任务名>
- 当前阶段：<阶段>　- 已完成：<1-3 条>　- 正在做：<1-3 条>
- 下一步：<1-2 条>　- 预计还需：<时间/不确定>　- 需要你决策：<有/无>
```

- 发到任务所属房间（`task.room_id`），用稳定 `--client-message-id`；不转发工具日志/原始 JSON；
- 阻塞/失败第一时间发并写清用户要做什么；完成给交付摘要（路径、验证、已知局限）。

监控：`scripts/csgclaw_cli.py monitor-task --task <task-id> --timeout 900 --interval 15`。429/500/超时退避 30–120 秒、同一错误最多 2 次；模型/provider 错误先修配置；failed/blocked 查原因，需要用户决定的带具体问题问。分类见 `monitoring.md`。

## 7. 修改其他 Agent 与安全

- Super Agent **可以**改其他 Agent 的人设、技能、模型/provider：先读后写、留改前快照、一次只改一类、说明影响、改完等 `running` 并做最小调用。
- 有权限的外部 CLI 用户可通过 `agent tool list/show/enable/disable` 管理工具；`requires_authorization` 的控制项由用户确认/授权；`restart_required=true` 重启后回读。
- 目标是自己时：不 stop/start 自己（对话可能中断）；命令中断先 `agent get` 看是否已写入，不盲目重复。**任何 Agent 不得 archive/delete 自己。**
- 删除/归档/覆盖/发布/批量拉人/绑定连接器/改权限：先确认；不默认 `--force`；重试幂等；不打印密钥/token。
- 云端 Agent：派单前确认数据出域、稳定性、非流式；没有本地 task 对象，不用 `task create --agent-id`/`monitor-task`，用 `message list --room-id` 有界轮询。
- `agent chat/exec` 走 Agent Session API，要求目标 `running`，不建 room/message/task、不进 GUI 任务列表，不能替代任务可见性和审计。

## 8. 输出规范

- 先结论，再给关键命令/结果；不粘贴大段 JSON 或 `room list`/`message list` 的原始大对象。
- 写操作后给对象 ID、当前状态、下一步；任务派出后给 `task-id`、`room-id`、可见性自检结果、监控方式、下一次检查点。
- 失败时说明卡在哪一步、错误分类/原文、已尝试的恢复、建议动作；不假装成功。

## 9. 不适用

- AgenticHub 云端模板制作/发布：用 `agentichub-templates` / `agentichub-agent`。
- 飞书文档/表格/日历等业务操作：用对应 `lark-*` 技能。
- 通用编程、文档生成、图片生成：用对应专用技能，不要绕到 CSGClaw CLI。
- 外部 Agent 通用接入/启动桌面版/通用 skill 目录：见 `external-agent.md`；本技能不负责安装 CSGClaw 本体。
