<!-- 跨场景配方：仅在组合任务时读取。 -->

# CSGClaw 跨场景组合配方

每个配方都按“判断 → 创建 → 补能力 → 连接 → 执行 → 验收”的顺序。命令中的 `<...>` 需要替换为真实 ID。

## 0. 通用验收片段

### 0.1 任务派发前体检

```bash
# 单智能体
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>

# 团队：lead + 所有成员
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --team <team-id>
```

不通过就不要创建任务；先修复启动/模型/provider/日志问题。

### 0.2 配置变更后的重启验收

任何智能体配置/资源变更后（先看写操作响应里的 `restart_required` / `runtime_state`；多数 `enable/disable` 热更新不重启，`add/remove` 可能重启）：

```bash
# 1) 等重启窗口
sleep 5

# 2) 等待 running（helper 在本技能 scripts/ 下）
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id <agent-id> --timeout 120 --interval 5 --contains "<expected text>"

# 3) 看日志
csgclaw-cli agent logs <agent-id> -n 80
```

只有 `runtime.state=running`、日志无启动错误、真实调用有响应，才算完成。

### 0.3 任务派出后的监控闭环

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py monitor-task \
  --task <task-id> \
  --timeout 900 \
  --interval 15
```

429/500/超时退避重试；模型/provider 错误先修配置；failed/blocked 查原因；每次换人/重试前确认原任务没有完成。详细分类见 `monitoring.md`。

创建后先做可见性自检：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py verify-task --task <task-id> --expect-assignment agent
# 房间任务：--expect-assignment room；团队房间再加 --team <team-id>
```

长任务按 `visibility-and-progress.md` 在创建、派发、认领、25%/50%/75%、阻塞、复核、完成/失败时发进展。

### 0.4 Super Agent 分诊示例

用户说“这个任务该谁做？”时：

1. 先判断当前 Agent 能不能直接做；
2. 不能，再看是否需要异步/独立交付/专业角色；
3. 单 Agent 足够就不要开房间；
4. 只有多角色收益明显时才提协作空间，并默认 ≤5 个角色/并发；
5. 给出 2–3 个候选、理由和成本，等用户选。

不建任务也能回答“该谁做”；不要为了展示流程而建工单。

## 1. 按需求创建领域智能体

目标：先做能力画像，再从模板库找合适的；没有就基于内置模板定制；技能优先找现成，没有再创建；最后挂载、重启、验收。

```bash
# 1) 能力画像：先和用户确认角色/任务/交付物/边界/工具/复核点

# 2) 找模板（references/agents.md）
csgclaw-cli -o json template list --scope local
csgclaw-cli -o json template list --scope remote --official-and-owned
csgclaw-cli -o json template get <template-id-or-namespace/name>

# 3) 技能盘点（references/skills.md + 内置 skill-installer / skill-creator）
csgclaw-cli skill search "<业务关键词>"
csgclaw-cli skill get <slug>
csgclaw-cli skill install <slug>
# 没有合适技能时：用 skill-creator 创建，再 csgclaw-cli skill import ./my-skill

# 4) 创建（有合适模板）
csgclaw-cli agent create \
  --id agent-domain-assistant \
  --name "<名称>" \
  --description "<职责>" \
  --runtime codex \
  --from-template <chosen-template>

# 没有合适模板时，用内置运行时基线再定制
# csgclaw-cli agent create ... --from-template builtin.codex-worker

# 5) 人设与资源
csgclaw-cli agent instructions set --id agent-domain-assistant --text "$(cat persona.md)"
csgclaw-cli agent skill available --id agent-domain-assistant
csgclaw-cli agent skill add --id agent-domain-assistant --name <skill-name>
csgclaw-cli agent skill enable --id agent-domain-assistant --name <skill-name>
# 6) 启动 + 重启验收
csgclaw-cli agent start agent-domain-assistant
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id agent-domain-assistant --timeout 120 --interval 5
csgclaw-cli agent logs agent-domain-assistant -n 80
```

验收标准：模板/技能来源清楚；人设与需求匹配；技能已挂载；`runtime.state=running`；真实调用有响应。

## 2. 办公助理上线

目标：创建/配置办公助理，绑定飞书，发消息验收。

```bash
# 1) 创建智能体（references/agents.md，模板优先）
csgclaw-cli agent create \
  --id agent-office-assistant \
  --name "办公助理" \
  --runtime codex \
  --from-template <chosen-template>

csgclaw-cli agent instructions set \
  --id agent-office-assistant \
  --text "$(cat persona.md)"

# 2) 如需技能（references/skills.md）
csgclaw-cli skill search "<关键词>"
csgclaw-cli skill install <slug>
csgclaw-cli agent skill add --id agent-office-assistant --name <skill>

# 3) 重启验收
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id agent-office-assistant --timeout 120 --interval 5

# 4) 绑定飞书（references/connections.md）
csgclaw-cli participant bind \
  --channel feishu \
  --feishu-kind bot \
  --agent agent-office-assistant \
  --app-id <app-id> \
  --app-secret-env FEISHU_APP_SECRET \
  --restart

# 5) 发消息验收（references/conversations.md）
csgclaw-cli message create \
  --channel csgclaw \
  --room-id <room-id> \
  --sender-id <participant-id> \
  --content "你好，做个自我介绍"
```

验收标准：`agent get` 的 `runtime.state=running`；飞书参与者为 active；消息有回复。

## 3. 任务分诊

目标：先判断该谁做，再决定直接做、派单、还是开协作空间。

```text
用户提出需求
  ├─ 当前 Agent 能直接完成？
  │    └─ 是 → 直接做，不建任务
  ├─ 需要异步/持续跟踪/独立上下文？
  │    ├─ 通用型 → Manager/主理人
  │    ├─ 有明确领域 → 从 agent list 选最匹配的
  │    └─ 没有合适 → references/agents.md 创建（模板 + 技能）
  └─ 多角色并行/独立评审/上下文隔离？
       ├─ 否 → 单智能体任务
       └─ 是 → 先说明 token/复杂度成本，再建协作空间
```

单智能体任务：

```bash
csgclaw-cli -o json agent list
csgclaw-cli -o json agent get --id <candidate-id>

# 先体检，通过后再创建任务
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>

csgclaw-cli task create \
  --agent-id <agent-id> \
  --title "<title>" \
  --body "<inputs, deliverables, acceptance>"
```

验收标准：执行者角色/技能匹配；`preflight-agent` 通过（running + model/provider + 日志）；任务描述含交付物和验收标准；完成后 `task get` 状态正确。

## 4. 团队协作空间

目标：按目标选人/建人 → 写协作指南 → 建团队 → 建协作空间 → 跑房间任务 → 审批/汇报。

```bash
# 1) 选人（references/teams.md + references/agents.md）
csgclaw-cli -o json agent list
csgclaw-cli -o json agent get --id <candidate-id>
csgclaw-cli -o json agent skill list --id <candidate-id>

# 2) 缺人：模板优先创建（references/agents.md）
csgclaw-cli -o json template list --scope local
csgclaw-cli -o json template list --scope remote --official-and-owned
csgclaw-cli agent create --id agent-reviewer --name "复核员" --runtime codex --from-template <template>
csgclaw-cli agent instructions set --id agent-reviewer --text "$(cat reviewer-persona.md)"
# 需要技能时：skill-installer 优先，skill-creator 补齐，再 agent skill add
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent --id agent-reviewer --timeout 120 --interval 5

# 3) 写协作指南（team-guide.md，按 references/teams.md 的模板）

# 4) 建团队
csgclaw-cli team create \
  --title "合同审阅小组" \
  --lead-agent-id <manager-agent-id> \
  --member-agent-ids agent-extractor,agent-reviewer,agent-writer \
  --guide "$(cat team-guide.md)"

# 5) 建协作空间（references/conversations.md）
csgclaw-cli room create \
  --title "合同审阅协作" \
  --member-ids pt-manager,pt-extractor,pt-reviewer,pt-writer \
  --creator-id <creator-participant-id> \
  --type on_demand \
  --team <team-id>

# 6) 房间任务（references/tasks.md）
csgclaw-cli task context --room <room-id>
csgclaw-cli task submit \
  --room <room-id> \
  --source-message <msg-id> \
  --title "完成合同审阅" \
  --body "提取要素、比对条款、输出意见草稿。"
csgclaw-cli task plan --task <parent-task-id> --plan-file plan.json
csgclaw-cli task dispatch --task <child-task-id>

# 7) 需要独立复核时（references/teams.md）
csgclaw-cli team approval create \
  --team <team-id> \
  --requested-by <participant-id> \
  --approver-id <participant-id> \
  --kind decision \
  --summary "审阅意见需人工复核" \
  --task-id <task-id>
```

验收标准：成员角色不重复；协作指南含交接/验收/升级；子任务按依赖完成；review 通过；父任务 report 为 succeeded。

**规模提醒**：默认 1 个 Manager + 1–3 个不同角色 Worker；5 人是默认上限；超过 5 人必须二次确认并说明成本与风险；不要批量拉人。

## 5. 模板上云

目标：把本机智能体保存为模板，发布到官方模板库，再在云端创建实例。

```bash
# 1) 确认智能体状态（references/agents.md）
csgclaw-cli agent get --id agent-my-assistant

# 2) 保存并发布模板（references/templates.md）
csgclaw-cli template save \
  --agent agent-my-assistant \
  --name my-assistant-template \
  --display-name "我的助理模板" \
  --registry local

csgclaw-cli template publish \
  --agent agent-my-assistant \
  --name my-assistant-template \
  --display-name "我的助理模板" \
  --registry official

# 3) 云端查看/发布（references/cloud.md）
csgclaw-cli cloud list --scope mine
csgclaw-cli cloud publication --agent agent-my-assistant
```

验收标准：`template list` 能找到；`cloud publication` 状态符合预期。

## 6. 资讯简报自动推送

目标：配置能搜索/浏览的智能体，绑定飞书，设置每天定时推送。

```bash
# 1) 创建/配置智能体（references/agents.md，模板优先）
csgclaw-cli agent create --id agent-news-brief --name "资讯简报" --runtime codex --from-template <template>
csgclaw-cli agent instructions set --id agent-news-brief --text "$(cat news-persona.md)"

# 2) 搜索/浏览技能（references/skills.md + skill-installer）
csgclaw-cli skill search "web search"
csgclaw-cli skill install <slug>
csgclaw-cli agent skill add --id agent-news-brief --name <skill>
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent --id agent-news-brief --timeout 120 --interval 5

# 3) 绑定飞书（references/connections.md）
csgclaw-cli participant bind --channel feishu --feishu-kind bot \
  --agent agent-news-brief --app-id <app-id> --app-secret-env FEISHU_APP_SECRET --restart

# 4) 定时任务（references/schedules.md）
csgclaw-cli scheduled-task create \
  --title "每日资讯简报" \
  --agent-id agent-news-brief \
  --prompt "检索今天的行业资讯，按主题归类，附来源链接，推送简报。" \
  --recurrence daily \
  --schedule-detail '{"clock":"09:00","time_zone":"Asia/Shanghai"}' \
  --first-run-at "<user-confirmed-time>"
```

验收标准：`next_run_at` 正确；飞书能收到一次测试推送。

## 7. 技能增强智能体

目标：先找/安装/创建技能，再挂到智能体并验证。

```bash
# 1) 搜索与安装（references/skills.md + 内置 skill-installer）
csgclaw-cli skill search "<业务词>"
csgclaw-cli skill get <slug>
csgclaw-cli skill install <slug>

# 没有合适技能：用 skill-creator 创建，再导入
# csgclaw-cli skill import ./my-skill

# 2) 挂到智能体（references/agents.md）
csgclaw-cli agent skill available --id agent-my-assistant
csgclaw-cli agent skill add --id agent-my-assistant --name <skill>
csgclaw-cli agent skill list --id agent-my-assistant

# 3) 等待重启并验收
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id agent-my-assistant --timeout 120 --interval 5
csgclaw-cli agent logs agent-my-assistant -n 80
```

验收标准：`agent skill list` 能看到并处于启用状态；重启后 `runtime.state=running`；真实调用能触发该技能。

## 8. 云端 Agent 本地化

目标：发现云端智能体，查看能力，克隆到本地，再按需改配置。

```bash
# 1) 发现与查看（references/cloud.md）
csgclaw-cli cloud list --scope all
csgclaw-cli cloud get --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type skill

# 2) 克隆到本地
csgclaw-cli cloud clone \
  --id <cloud-agent-id> \
  --connection-id <connection-id> \
  --name "本地副本"

# 3) 查看并调整（references/agents.md）
csgclaw-cli agent list
csgclaw-cli agent get --id <new-local-agent-id>
```

验收标准：本地 agent 存在且可启动；技能/MCP 资源与云端一致或已按用户要求调整；重启验收通过。

## 9. 云端 Agent 私聊派单（非流式）

目标：本地没有合适执行者，云端有独有能力；用户确认数据可出域后，让云端 Agent 执行一次性/补充任务。

```bash
# 1) 发现与适配检查（references/cloud.md §7）
csgclaw-cli -o json cloud list --scope all
csgclaw-cli -o json cloud get --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli -o json cloud profile --id <cloud-agent-id> --connection-id <connection-id>
csgclaw-cli -o json cloud resources --id <cloud-agent-id> --connection-id <connection-id> --type skill

# 2) 向用户确认：数据出域 / 稳定性 / 非流式；同意后继续

# 3) 开私聊任务会话（仍运行在云端）
csgclaw-cli room create \
  --cloud-agent <cloud-agent-id> \
  --connection-id <connection-id> \
  --title "<title>" \
  --input "<完整任务：目标、输入、交付物、验收标准、约束>"

# 4) 有界轮询最终消息（没有流式增量）
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --id <room-id>
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat --room <room-id> --timeout 600 --interval 15

# 5) 需要补充输入时，在同一房间发消息
csgclaw-cli message create \
  --room-id <room-id> \
  --sender-id <当前用户 participant-id> \
  --content "<补充输入>"
```

验收标准：拿到最终消息；没有重复发送同一任务；未把云端 ID 当成本地 `task create --agent-id`。

如果用户要求稳定、可跟踪、可反复执行：优先本地或先 `cloud clone`，再走本地 `preflight-agent` + `task create` + `monitor-task`。

## 10. 外部 Agent 首次接入 CSGClaw

目标：本机 Codex/Claude Code 等 Agent 通过通用 skill 目录发现本技能，并启动/初始化 CSGClaw。

```bash
# 1) 安装到通用目录（示例，按实际 Agent 调整）
mkdir -p "$HOME/.agents/skills"
cp -R "<解压后的>/csgclaw" "$HOME/.agents/skills/csgclaw"

# 2) 首次接入：找 CLI / 找桌面版 / 服务不可达时尝试启动
python3 "$HOME/.agents/skills/csgclaw/scripts/csgclaw_cli.py" bootstrap

# 3) 只读冒烟测试
python3 "$HOME/.agents/skills/csgclaw/scripts/csgclaw_cli.py" state
python3 "$HOME/.agents/skills/csgclaw/scripts/csgclaw_cli.py" doctor
python3 "$HOME/.agents/skills/csgclaw/scripts/csgclaw_cli.py" run -- agent list
```

验收标准：`ok: true`、`service_ok: true`；`agent list`、`rooms --refresh` 能返回；后续用 CLI 轮询而不是等待实时通知。


## 11. 单智能体任务（含可见性与进展）

目标：把任务交给一个本地智能体，并确保 GUI 可见、长任务有进展。

```bash
# 1) 选人 + 体检
csgclaw-cli -o json agent list
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>

# 2) 创建任务
csgclaw-cli task create --agent-id <agent-id> --title "<title>" --body "<body>"

# 3) 可见性自检
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py verify-task --task <task-id> --expect-assignment agent

# 4) 监控 + 进展
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py monitor-task --task <task-id> --timeout 900 --interval 15
```

进展消息发到 `task.room_id`，模板见 `visibility-and-progress.md`。任务完成后给交付摘要：路径、验证、已知局限。

## 12. 团队房间任务（主流程）

目标：Team 只做角色模板；执行在绑定团队的 `on_demand` 房间内完成，GUI 可见。

```bash
# 1) 团队体检
csgclaw-cli -o json team get --id <team-id>
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --team <team-id>

# 2) 映射 participant，创建团队房间
csgclaw-cli -o json participant list
csgclaw-cli room create \
  --title "<团队名> · 协作空间" \
  --description "<团队目标>" \
  --creator-id <human-participant-id> \
  --type on_demand \
  --team <team-id> \
  --member-ids <pt-manager>,<pt-worker-a>,<pt-reviewer> \
  --request-id "<team-id>-collab-v1"

# 3) 回读（刷新一次索引再按 id 查），确认 type=on_demand、task_session=true、source_team_id、members（--team 会写入后两者）
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py rooms --refresh --id <room-id>

# 4) 创建父任务
csgclaw-cli task submit --room <room-id> --source-message <msg-id> --title "<goal>" --body "<requirements>"

# 5) 可见性自检
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py verify-task --task <parent-task-id> --expect-assignment room --team <team-id>

# 6) 规划/启动/分派/监控
csgclaw-cli task plan --task <parent-task-id> --plan-file ./plan.json
csgclaw-cli task start --task <parent-task-id>
csgclaw-cli task dispatch --task <child-task-id>
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py monitor-task --task <child-task-id> --timeout 900 --interval 15
```

验收标准：房间和任务 GUI 可见；成员/角色正确；依赖按顺序释放；独立复核是单独子任务；关键节点有进展消息；Team Task 未被使用。

## 13. 外部角色入房（权限边界）

完整步骤与权限边界模板见 `teams.md` §7（`member create` → 回读 → 房间首条说明/父任务 body 写清负责/不负责/可访问/禁止/退出策略）。验收标准：外部角色只承担被指派的子任务，未默认获得团队全部权限或上下文。
