<!-- 监控手册：仅在任务已派出、需要跟踪状态、处理失败/重试/恢复时读取。 -->

# 任务监控、重试与恢复

一句话：**任务派出去只是开始；必须监控到终态，并在关键节点发业务化进展，不能任务出去就断，也不能只让用户看工具调用。**

> `agent exec` / `agent chat` 是同步直连 Agent Session API，不产生 task，不能用 `monitor-task` 跟踪；需要监控的任务仍走 `task create` / 房间任务。

> **云端 Agent 不是本地 task**：云端私聊没有本地 task 对象、没有流式输出。不要跑 `monitor-task`；用 `message list --room-id` 有界轮询，等到最终消息。详见 `cloud.md` §7。

## 1. 监控闭环

> 用户要求暂停、中断、取消或全部终止时，先转到 `task-control.md`；停止请求不等于已停止，必须回读状态。

```text
dispatch / submit / create
  → monitor-task（有界轮询）
  → 状态变化 / 错误分类
  → 继续等待 | 退避重试 | 换模型/provider | 换执行者 | 问用户
  → 终态验收
  → 一条终态汇报
```

每次派单后至少执行一次监控；长任务可在每个检查点继续调用 `monitor-task`，或创建定时任务定期检查。可以 sleep/退避，但要用有界轮询，不要用无限 `while true` 占住对话。

### 1.1 长任务进展消息（P0）

长任务只在内部轮询、不给用户发进展，会被当成失联。节点、节奏、模板与禁止事项的**唯一权威版本**在 `visibility-and-progress.md` §4，要点：

- 节点：创建、派发、认领、25%/50%/75%、阻塞、复核、完成/失败；每 2–5 分钟或每阶段一次，无实质变化不发。
- 发到任务所属房间（`task.room_id`），`--sender-id` 用 Manager/执行者 participant，`--client-message-id "<task-id>-progress-<stage>"` 防重复；用业务语言，不转发工具日志/原始 JSON。
- 阻塞/失败第一时间发并写清用户要做什么；完成给交付摘要（路径、验证、已知局限）。

## 2. 推荐命令

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" monitor-task \
  --task <task-id> \
  --timeout 900 \
  --interval 15
```

参数：

| 参数 | 默认 | 作用 |
| --- | --- | --- |
| `--timeout` | 900 秒 | 本次监控窗口；超时返回 `monitoring_timeout`，不重复派单 |
| `--interval` | 15 秒 | 初始轮询间隔 |
| `--max-interval` | 120 秒 | 指数退避上限 |
| `--stale-after` | 4 | 连续多少次状态不变给 `stalled` 警告 |

输出包含：`status`、`classification.kind`、`classification.action`、`classification.transient`、`events`、`task` 摘要。不要只把原始 JSON 丢给用户。

`terminal` 表示任务是否已到达本手册定义的终态。查询被拒绝、任务不可见或连续四次临时读取失败时，本次监控停止，返回 `status=unreachable`、`terminal=false`。不要据此重新派单。总超时时间包括每次读取和退避等待。

## 2.1 本地任务与云端私聊的监控差异

| 执行者 | 监控方式 | 终态 | 失败恢复 |
| --- | --- | --- | --- |
| 本地 Agent | `monitor-task --task <task-id>` | `completed` / `failed` / `blocked` / `cancelled` | 启动 Agent、修模型、重试、换人 |
| 云端 Agent 私聊 | `message list --room-id <room-id>` 有界轮询 | 出现最终回复或明确错误 | 检查 `cloud list` 的 online/busy；换本地/换云端/问用户 |
| 云端 clone 到本地 | 按本地 Agent 流程 | 本地 task 状态 | 同本地 Agent |

云端没有增量输出是正常现象；不要因为“中途没有字”就重复发送任务。

## 3. 错误分类与动作

| kind | 典型文本 | 动作 |
| --- | --- | --- |
| `rate_limited` | 429、too many requests、quota、限流 | 退避 30–120 秒重试；连续失败换模型/provider 或执行者 |
| `provider_5xx` | 500/502/503/504、compatibility、internal server error | 退避重试；记录原文；连续失败换 provider/model |
| `timeout` | timeout、deadline exceeded、context canceled | 先 `task get` 确认原任务是否完成/仍在跑；未完成才重试 |
| `model_config` | model not found/invalid/unavailable | 不重试；按 `agents.md` 修模型/provider，再 preflight |
| `agent_not_running` | agent not running/stopped | `agent start`，等 running，preflight 后重试 |
| `task_blocked` | 缺输入、权限、外部依赖 | 能补的补；需要用户决定的，带具体问题问 |
| `task_failed` | 执行失败 | 查原因；简单可逆错误可自动重试一次；其他换人/换方法/问用户 |
| `stalled` | 长时间无状态变化 | 查 `agent logs`、任务事件、执行者状态；必要时停止旧执行并重新派单 |
| `task_not_found` | 任务 ID 错/不可见 | 先 `task list` / `task get` 重新确认；不要继续轮询 |
| `cli_unreachable` | CLI/连接/endpoint 异常 | 先 `doctor` / `init --refresh`，修好后再监控 |
| `monitoring_timeout` | 监控窗口结束 | 继续监控或设置定时任务；不要重复派单 |

## 4. 自动重试规则

允许 L2 自动重试的情况：

- 429 / 500 / 502 / 503 / 504 / 网络超时；
- 任务确认没有完成；
- 重试不会产生重复外部副作用；
- 原任务没有进入“已完成/已发布/已发送”等终态；
- 重试次数有上限（同一错误最多 2 次）。

不允许自动重试：

- 模型/provider 配置错误；
- 缺输入、权限、范围不清；
- 删除/归档/发布/发送等有外部副作用的操作；
- 用户说“先不要动手”；
- 任务已经完成或结果已交付；
- 同一个错误连续两次以上仍无法定位。

## 5. 换方法 / 换人

当同一错误连续出现：

1. **先退避**：30 → 60 → 120 秒，不要立即打爆 provider。
2. **换模型/provider**：如果错误明确是模型不可用/兼容性，按 `agents.md` 修配置，等待重启，preflight。
3. **换执行者**：如果当前 Agent 持续 429/500 或未运行，选一个角色匹配、状态正常的 Agent；重新派单时保留原任务 ID 和错误。
4. **换方法**：如果任务本身不适合异步执行，改为当前 Agent 直接做，或拆成更小的只读步骤。
5. **问用户**：如果缺权限/范围/关键输入，停止自动尝试，给具体问题和已尝试的补救。

## 6. 恢复与去重

- 重试前先 `task get`；已完成的任务不要重跑。
- 房间任务投递失败用 `task retry-delivery`，不要重做已完成任务。
- 不确定旧执行是否结束时，先 `task get` 或房间任务事件（`room_task_events` 工具），必要时 `task recover`；不要双跑。
- 重试任务标题加 `[retry of <task-id>]`，body 附原任务和本次错误。
- 同一任务不要并发派给多个执行者；换人前先停止/结束旧执行。
- 重启后先 reconcile：列出进行中的 task/attempt/assignee，和本地计划对比，处理孤儿任务/重复派单。

## 7. 终态汇报模板

```text
任务：<task-id> · <title>
状态：完成 / 失败 / 阻塞 / 取消
结果：<交付物路径/链接；关键结论>
验证：<实际做过的检查；没有验证就写没有>
问题：<错误分类、原文摘要、已尝试的恢复>
下一步：<需要用户决定什么 / 可以继续做什么>
```

不要写“应该完成了”“大概可以”；只写实际状态和证据。完成时同时给交付摘要：交付物路径/链接、验证结果、已知局限、是否还有子任务在跑。

## 8. 监控检查清单

- [ ] 已记录 task-id、执行者、attempt、来源消息 ID
- [ ] 已做创建后可见性自检（`verify-task` 或手工 `task get/list` + `room list`）
- [ ] 已调用 `monitor-task` 或等价检查
- [ ] 429/500 已退避，没有无限重试
- [ ] 重试前确认原任务未完成
- [ ] 换人/换模型前已说明影响并确认（重大变更）
- [ ] 创建/派发/认领/阶段/阻塞/复核/完成等节点已发进展（长任务）
- [ ] 阻塞/失败第一时间告知，并写清用户需要做什么
- [ ] 终态已验收，交付物可打开/可复核
- [ ] 已给用户一条终态消息，没有只丢 JSON
