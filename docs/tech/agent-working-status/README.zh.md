# Agent“工作中”状态实现

## 一句话说明

“工作中”表示某个 Agent 正在处理当前会话里的请求。它不是在线状态，也不是任务系统里的 `busy`，而是一段会自动过期的实时状态。

整个链路可以概括为：

```text
Agent 开始处理请求
        │
        │ 创建并定期续租
        v
worklease.Registry ── participant.work.updated ──> SSE ──> Web“工作中”提示
        ^
        │
        │ 正常结束时主动释放；异常退出时自动过期
        └─────────────────────────────────────────────────────────────
```

## 为什么使用短租约

如果只发送“开始”和“结束”两个事件，Agent 崩溃、容器退出或网络中断时，“结束”事件可能永远到不了，Web 就会一直显示“工作中”。

短租约解决了这个问题：

1. Agent 开始处理请求时创建一个租约，默认有效期为 15 秒。
2. 处理期间每 5 秒使用同一个 `lease_id` 续租。
3. 正常完成后主动释放租约。
4. 如果 Agent 无法继续续租，服务端和 Web 都会在租约到期后自动清除状态。

每次请求使用独立的 `lease_id`。同一个 Agent 可以同时处理多个请求，只要当前房间里还有一个有效租约，Web 就继续显示“工作中”。这样，一个请求结束时不会误清另一个仍在运行的请求。

## 一次请求如何变成“工作中”

1. Runtime 接受请求后生成一个 UUID 作为 `lease_id`。
2. Runtime 调用 `PUT` 创建租约，并提交房间、请求和可选的话题信息。
3. 服务端确认 participant 存在、处于 active 状态，并且仍是该房间的成员。
4. 服务端把租约保存在内存中，并通过 SSE 发布 `participant.work.updated`。
5. Web 按“房间 → participant → 租约”保存状态并显示“工作中”。
6. Runtime 完成请求后调用 `DELETE`；如果没有成功调用，租约也会自动过期。

服务端发布的状态和原因如下：

| 状态 | 原因 | 含义 |
|---|---|---|
| `working` | `started` | 创建了新租约 |
| `working` | `renewed` | 已有租约完成续期 |
| `idle` | `released` | Runtime 主动释放租约 |
| `idle` | `expired` | 租约因未续期而过期 |

## Runtime 接入

### Codex

Agent Engine 的接入位于 `internal/channel/csgclaw/execution/work.go`。处理 Turn 前用 `renew: false` 显式创建租约，处理期间使用 `renew: true` 续租，并通过 `defer` 覆盖成功、失败和提前返回等结束路径。续租遇到 `404` 表示服务端记录已清理，Runtime 会轮换新的 `lease_id` 并显式创建，保持当前 Turn 的停止控制绑定，再在新租约上重发当前状态。Relay 路径使用同样的创建、续租和轮换语义。

## HTTP 接口

容器内 Runtime 使用服务端 access token 调用以下接口：

```http
PUT    /api/v1/channels/csgclaw/participants/{participant_id}/work-leases/{lease_id}
PATCH  /api/v1/channels/csgclaw/participants/{participant_id}/work-leases/{lease_id}
DELETE /api/v1/channels/csgclaw/participants/{participant_id}/work-leases/{lease_id}
POST   /api/v1/channels/csgclaw/participants/{participant_id}/work:stop
```

`PUT` 用于创建租约或显式续租。请求体示例：

```json
{
  "room_id": "room-id",
  "thread_root_id": "optional-thread-root-id",
  "request_id": "message-or-request-id",
  "kind": "agent_turn",
  "ttl_seconds": 15,
  "capabilities": ["thinking_status_v1", "work_stage_v1", "turn_stop_v1"],
  "renew": false
}
```

`ttl_seconds` 可省略，默认是 15 秒；服务端会把显式值限制在 5～60 秒。对同一个 `lease_id` 续租时，participant、房间和请求等元数据必须保持一致。`capabilities` 在创建租约时提交，决定该租约从第一次 `PATCH` 之前就具备哪些能力；续租可以补充能力，但不能缩小或改写已有能力。省略 `capabilities` 的旧客户端仍可按原有方式通过 `PATCH` 上报能力。

`PUT` 有两种兼容契约：

- `"renew": false` 是显式创建。Runtime 开始一个新 Turn 时使用新生成的 `lease_id` 并显式创建 `revision=1`；同一 ID 在活动或 140 秒过期保留期内的重试会按相同元数据幂等恢复并递增 `revision`，不会退回 `revision=1`。已结束（`closed`）或已退休（`retired`）的同 ID 返回 `410 Gone`，Runtime 必须换新 ID。
- `"renew": true` 只续租，绝不创建。已有活动租约直接续期，过期保留期内的租约恢复并与新续租合并能力；从未创建、已退休或已清理的租约返回 `404 Not Found`，`closed` 返回 `410 Gone`。Runtime 连续续租遇到 `404` 必须生成新的 `lease_id` 显式创建，并在新租约上重新上报当前状态和 capability。
- 省略 `renew` 是旧协议兼容路径，同时承担首次创建与续租：老 Runtime 对一个新的 `lease_id` 首次 `PUT` 会创建 `revision=1` 的租约，后续重复 `PUT` 会在已有活动或保留期内的记录上续租/恢复并保留 `capabilities`，因此升级服务端不会让旧容器或远端 Runtime 无法登记新 Turn。若旧 ID 已结束或已退休（仍被记住），省略 `renew` 的 `PUT` 返回 `404` 和 `work_lease_closed`；若完整记录已被清理、只命中进程内遗忘保护窗口，则返回 `404` 和 `work_lease_forgotten`；两者 message 都要求调用方换新的 `lease_id` 发起新 Turn，而不是提示升级客户端。只有不带这些具体错误码归类时（例如显式 `renew: true` 从未创建或命中未知状态）才使用 `work_lease_renew_required`，提示同样为换新 `lease_id`。升级后的 Runtime 应发送显式 `"renew": false` / `"renew": true`，收到 `404` 后停止旧 ID 的续租循环并生成新的 `lease_id` 显式创建；旧版 Runtime 应继续为每个新 Turn 生成新的 `lease_id`。

这种分离既保留旧客户端首次创建租约的契约，也保证已结束或退休的旧 `lease_id` 在其 tombstone 被物理清理后的一段时间内，不会被迟到的续租、状态上报或旧协议 `PUT` 以 `revision=1` 复活，也不会丢掉 `turn_stop_v1` 等 capability。Runtime 必须为每个新 Turn 生成新的 `lease_id`，不能复用已清理的 ID；遗忘保护窗口结束后服务端不再记得该 ID，显式复用会按全新租约创建，因此调用方必须避免这种误用。

`PATCH` 上报单调递增的状态序号和可选阶段。阶段只来自 Runtime 可验证的事件：

| 阶段 | 页面文案 | 触发事件 |
|---|---|---|
| `preparing_reply` | 正在准备回复 | 租约创建或新一轮模型输出开始，但还没有 reasoning/正文 |
| `thinking` | 正在思考 | 收到非空 reasoning stream；空回调继续保持“正在准备回复” |
| `running_tool` | 正在执行/调用工具 | 工具或 work item 开始 |
| `generating_reply` | 正在生成回复 | 收到非空 final partial reply |

阶段通过 `work_stage_v1` capability 协商；`thinking` 正文仍通过 `thinking_status_v1` 上报。显式 `thinking` 阶段必须同时携带非空正文，最后一段正文会保留到工具执行或最终回复开始。工具结束后 Runtime 只切换回无细分阶段的 `thinking` phase，Web 在下一段 reasoning 或最终回复到达前继续展示最近的具体工具调用。服务端保留原来的 `working/thinking` phase，供旧 Runtime 和旧 Web 兼容使用。

停止能力通过 `turn_stop_v1` capability 协商。`POST work:stop` 只先持久化 `stop_requested`，再由 `TurnControlDispatcher` 调用 Runtime 的可选 `TurnController`：Codex bridge 取消对应 Prompt context，并由 app-server 执行 `turn/interrupt`。投递失败和超时分别上报 `stop_failed`、`stop_timed_out`，不会伪装成已经停止。

无租约停止与已注册 controller 的优先级：

- `work:stop` 的请求作用域匹配同时使用 participant、room、request 和 thread root；同一请求在不同话题中的回合互不影响。自治进度消息使用确定性的 Scion reply topic，而工作租约保留源事件的话题根，匹配前会把该别名归一化为空话题根后再查租约和 controller。
- 即使租约没有携带 `turn_stop_v1`，只要存在已注册且可解析到该 participant/room/request/thread 的 Runtime `TurnController`，仍会尝试停止，避免陈旧 capability 快照挡住活着的 controller；仅有旧版 `ControlBus` SSE 订阅者时仍要求租约声明 capability，避免向不支持停止的旧 Runtime 发送无效事件。
- 活跃租约在 `RequestStop` 时因关闭或清理返回 `ErrClosed` / `ErrLeaseNotFound` 竞态时，API 会走无租约路径：通过已注册 controller 的 `TurnParticipantsByRequest` / `StopTurnByRequest` 解析实际仍在运行的 participant 并先暂停其依赖的 room task goal，或为自治房间建立停止期 guard；无可停 controller 时再根据持久化进度 capability 决定 `409` 或把孤立进度收敛为 `interrupted`，不会把仍在运行的回合提前写成终态。直接无租约（一开始就没有匹配租约）与租约竞态消失两条入口共用同一实现，不会出现一条暂停、另一条漏暂停的分叉。

目标暂停与停止失败的边界：请求级停止（包括直接无租约与租约竞态兜底）在发出停止信号之前会先按已解析到的活跃 controller/sender 暂停对应 participant 的 room task goals（manager 回合暂停房间根目标，worker 回合按 dispatch source 精确匹配当前 attempt），防止 worker 在取消竞态中继续领取目标。若停止信号失败，目标暂停**不会自动回滚**，以免重新派发未领取子任务与并发 worker 冲突，也避免覆盖用户已做的暂停；用户可见后果是目标保持暂停而当前回合可能仍在执行，需在停止恢复后显式恢复目标或发送新消息重新触发。自治房间不走 room task goal 暂停，但同样在调用 controller 前建立 pending stop guard，阻止停止期间新的视频反馈等自治工作抢占；只有 controller 确认接受停止且期间没有新人类消息越过水位时才写入房间暂停，否则保持新消息可被接收。调用方不应把停止请求失败视为“已暂停且已停止”。

回合中引导能力通过 `turn_steer_v1` capability 协商：租约是否携带它按 Agent 的 Runtime 类型判定（当前只有 Codex app-server 会从回合上下文读取中途输入；新增会读取中途输入的 Runtime 时必须同步加入该判定）。判定失败（Agent 查询出错）时不携带该 capability，本回合不提供引导入口。`POST /api/v1/messages/steer` 对没有该 capability 的 `lease_id` 直接返回 `409 steer_unsupported`，Web 也不为这类租约显示“引导当前回合”。app-server 本身不支持 `turn/steer`（`-32601`）时，同一回合内后续的引导同样立即以 `steer_unsupported` 结束，不会等到回执超时。

Runtime 结束租约时，`DELETE` 可提交 `{"outcome":"released"}`、`{"outcome":"stopped"}` 或 `{"outcome":"stop_timed_out"}`。只有 Runtime 在处理停止请求后显式确认 `stopped`，服务端才发布 `stopped`；旧 Runtime 省略请求体时按普通 `released` 处理。

Runtime 显式确认 `stopped` 后，服务端会用对应 Agent 的用户身份在原房间（有话题时在原话题）写入一条 “Conversation interrupted” 记录。仅投递停止请求、投递失败或停止超时都不会写入该记录。同一 `lease_id` 使用固定消息 ID，重复完成请求不会产生重复记录；该内部控制记录只进入会话历史和 Web 实时流，不会再次分发给任何 Agent。

## 服务端如何避免脏状态

核心实现在 `internal/worklease/`：

- Registry 在内存中按 `lease_id` 保存单一生命周期记录（活动、过期保留、已退休、已结束）；只有 Runtime 显式确认 `stopped` 时，统一完成路径才会额外写入上述会话记录。
- janitor 每秒清理一次过期租约：活动租约到期后发布 `idle/expired`，并保留 `revision`、阶段、thinking、能力、停止状态和 outcome 到 140 秒过期保留期，供显式续租恢复；保留期内恢复时 `revision` 继续递增。超过保留期后记录转为轻量 `retired` tombstone（丢弃状态、能力与停止载荷，只保留租约 key 和归属 ID）：显式续租收到 `404`，Runtime 换用新的 `lease_id` 显式创建并重发当前状态；省略 `renew` 的旧协议重复 `PUT` 收到 `404` 和 `work_lease_closed`，不会用旧 ID 重建 `revision=1` 或无能力租约；新 `lease_id` 的旧协议首次 `PUT` 仍会正常创建 `revision=1`。若退休时租约仍带有未收敛的停止意图（已请求停止但未收到 `stopped`），退休前会推进 `revision`、把 `stop_state` 置为 `stop_timed_out`、同步发布 `idle/stop_timed_out` 更新；退出锁后在后台有界任务中向已注册的实时 controller 发起 `StopTurnByRequest`，不阻塞续租请求或 janitor `Sweep`。后台最多 4 个并发，每个任务排队等待与执行各自最多 10 秒；controller panic 会被 recover 并记录日志，排队超时按无法核验跳过，都不会把持久化进度写成 `interrupted`。求证使用退休时的 participant/room/request/thread 快照身份，最长 10 秒；正常每轮生成新 `request_id`，若调用方复用同一 `request_id` 开启新一轮，旧租约求证可能命中新回合，调用方必须每轮生成新 `request_id`。controller 接受停止、超时、panic 或无法解析时都不把持久化进度写成 `interrupted`，仍由 Runtime 自己写终态；只有 dispatcher 可用且所有已注册 controller 明确返回不拥有该回合（或无可用订阅者）时，才把仍为 running 的持久化进度收敛为 `interrupted`；dispatcher 为空等无法核验的情况同样不写 `interrupted`。随后该记录拒绝普通结束，迟到的 `stopped` 完成请求幂等返回且不重复发布终态。`retired` 记录在收到 `released` 的 `DELETE` 后转为 `closed` tombstone 并按 70 秒清理；没有 `DELETE` 的遗弃记录（例如 Runtime 崩溃或已轮换到新 ID）在退休满 24 小时后由 janitor 删除。`closed` / `retired` 记录被物理删除时，janitor 只把租约 key 写入紧凑的遗忘保护表（不保留完整状态），再保留 24 小时；在此期间旧 ID 的旧协议 `PUT` 返回 `404 work_lease_forgotten`、显式创建返回 `410 Gone`，24 小时后该 key 被清理，避免长进程内存无限增长。遗忘保护表和 tombstone 都在进程内存中，服务重启后归零；重启后的旧 ID 按全新租约处理，调用方不得复用旧 `lease_id`。遗忘保护表的清理只在 `Sweep` 内进行，且按 `forgottenSweepInterval`（1 分钟）节流；生产 `cli/serve` 启动时无条件运行 janitor（每秒一次），测试或嵌入场景若不启动 janitor，遗忘表不会随墙钟自动收缩。
- 租约释放或结束后的 `closed` 记录保留 70 秒 tombstone；保留期内迟到的续租或停止请求会收到 `410 Gone`，不能重新激活已经结束的请求。`closed` / `retired` tombstone 被物理清理后，遗忘保护窗口内旧 ID 上的续租（`renew: true`）返回 `404`、旧协议省略 `renew` 的 `PUT` 返回 `404 work_lease_forgotten`、显式 `"renew": false` 新建返回 `410 Gone`，都不会重建租约；Runtime 必须使用新的随机 `lease_id`。遗忘保护窗口结束后服务端不再记得旧 ID，此时复用旧 ID 会按全新租约创建，等同于服务重启，调用方不得依赖该行为。
- 每个服务进程都有独立的 `registry_epoch`。服务重启后，Web 收到新 epoch 会丢弃旧进程的状态。
- 每个租约都有递增的 `revision`，Web 用它忽略重复或乱序事件。

租约接口和 SSE 转发分别接入 `internal/api/participant_work.go`、`internal/api/handler.go` 与 `internal/server/http.go`。

## Web 如何展示

`useParticipantWorkStatus` 维护以下结构：

```text
room_id -> participant_id -> lease_id -> expires_at
```

Web 收到 SSE 后新增、续期或关闭对应租约，并根据 `expires_at` 设置本地定时器。即使 `released` 或 `expired` 事件丢失，页面也不会永久显示“工作中”。请求作用域停止状态按 `room + sender + request + thread` 精确读写，只在“没有独立的空话题 fallback 且没有其他线程回合竞争同一 request”时只读兼容服务端归一化的空话题别名，且 lease-less fallback 在 Stop all 下仍按 request 作用域停止而不是静默跳过；`released` 后保留的 fallback 停止状态最多保留 30 秒，避免 Runtime 崩溃且没有终态进度时永久悬挂；所有 request 作用域停止状态（含初始 sending）都带 30 秒 TTL，缺 `expiresAt` 的非 `unavailable` 条目按过期处理，只有 404 的 `unavailable` 保持隐藏。TTL 到期后停止按钮恢复可点依赖持久化 progress 仍为 running 且声明 `turn_stop_v1`；若 Runtime 在停止被接受后写入了不声明该 capability 的非终态 progress，按钮仍会保持隐藏，需要等终态进度、房间删除或服务端无租约停止兜底。停止失败文案在前端存稳定错误码，经 `localizeAPIError` 渲染中英文；Web 不发起租约 `PUT`，因此不为 HTTP 租约端点的 `work_lease_closed`、`work_lease_forgotten`、`work_lease_renew_required` 展示用户文案。

Web 还会在 participant 被更新或删除、房间被删除、成员离开房间时清理相关状态。主要实现位于：

- `web/packages/app/src/hooks/workspace/useParticipantWorkStatus.ts`
- `web/packages/app/src/hooks/workspace/participantWorkState.ts`
- `web/packages/app/src/hooks/workspace/useWorkspaceRealtime.ts`

## 明确边界

- “工作中”不等同于 participant presence。
- “工作中”不复用 team task 的 `busy`。
- 租约和 SSE 都是实时状态，不作为 IM 消息持久化。
- 普通回复或单个工具结束，不能清除其他并发请求的租约。
- Runtime 异常退出时，以租约自动过期作为最终兜底。
- `closed` tombstone 的 70 秒保护期与无 `DELETE` 的 `retired` tombstone 的 24 小时保护期结束后，完整记录会从进程内 registry 删除，但租约 key 会在紧凑遗忘保护表中再保留 24 小时；该窗口内旧 ID 的所有 `PUT` 都不会重建租约（旧协议省略 `renew` 返回 `404 work_lease_forgotten`，显式 `renew: false` 返回 `410 Gone`，显式 `renew: true` 返回 `404`）。遗忘保护窗口也结束后，服务端不再记得该 ID；若调用方违反约定复用旧 `lease_id`，服务端会把它当成全新租约（`revision=1`），服务重启后同样如此。遗忘保护表按 key 记录并有界清理，但仍允许在高峰期保留最近一个窗口内的租约 key；Runtime 必须始终为下一回合生成新的随机 `lease_id`。遗忘表和 tombstone 都是进程内状态，重启清零意味着重启后旧 ID 保护窗口不存在，不能依赖它跨重启生效。
- 请求级停止（`work:stop` 按 room/request）在存在匹配租约时经 `RequestStop` 停止，在租约缺失或竞态消失时经已注册 controller 的 `StopTurnByRequest` 停止；两条路径都会在停止前暂停匹配 participant 的 room task goals 并在自治房间建立停止期 guard。若停止投递失败，目标暂停按上文边界保持，不会自动回滚，页面需展示“目标已暂停、当前回合仍可能继续”的真实状态。请求带 `sender_id` 时按该 sender 解析 participant / controller / progress；sender 非空但映射不到任何 participant 时按 404 fail-closed，绝不退化成空 participant 的通配停止或进度对账；只有 sender 为空才允许按 request 通配。请求级目标暂停会继续尝试其余已解析 participant 并汇总全部错误，部分暂停成功不回滚。自治房间停止成功后若 `PauseAutonomousRoom` 保存失败：接口仍返回 `202` 并记录错误日志，pending stop guard 标记 `pauseFailed` 并记录失败时的房间状态，继续阻塞后续自治反馈；该 guard 不设墙钟 TTL，避免持久化未恢复前自动重新放出自治反馈。只有以下出口会清理 guard 并关闭等待者：后续停止成功持久化暂停（客户端重试同一停止请求可完成恢复）、后续人类消息经 `AdmitAutonomousNotification` 准入使 `AutonomousState.Paused` / `SourceID` 发生变化（房间恢复）、房间已不存在（`ErrRoomNotFound` 或下一次反馈检查发现房间缺失）、以及通过 API 删除房间成功。
- 进程退出时不等待正在执行的退休后台求证（单任务最长 10 秒）；`waitRetiredStops` 只供测试等待后台任务。进程在求证完成前终止会丢弃该次求证，持久化 progress 可能保持 `running`，需要等 Runtime 自身写入终态、后续停止对账或前端 30 秒 TTL 后恢复停止按钮。
- 退休后台求证的 4 个 slot 是进程级全局并发池，不按房间或 participant 隔离；并发高峰时一个房间的求证可能排在其它房间之后，排队超过 10 秒会按无法核验跳过且不写 `interrupted`，不提供按房间保底或公平调度。
- 前端停止错误在中文界面按既有中英文错误字典映射：旧版本持久化的 `runtime did not confirm turn stop before the control timeout` 与本 PR 新增的退休超时句都有对应翻译；其它任意旧 controller 英文错误句子会回退到统一的中文兜底“停止请求未成功，请重试。”，不做逐条历史文案映射。
- ControlBus 请求级 fallback 的 `TurnRef` 不带 `LeaseID`（请求级入口没有可解析的租约时只能按 participant/room/thread/request 下发）；仓内注册了 `TurnRefForRequest` 的 controller 走带 `LeaseID` 的注册路径并带 lease 重试；仍按旧 `LeaseID` 匹配当前 turn 的仓外旧消费端不在本 PR 可核验范围内，升级前需确认其兼容无 `LeaseID` 的停止事件，或保持注册 controller 提供 resolver。
- 请求级停止的 `InterruptTurnProgress` 在存在多条匹配 running 进度时，`write.id` 分支逐条持久化并发布；若第二条持久化失败，第一条已落盘并发布而接口返回 500，调用方重试会继续处理剩余条目；该限制仅影响同一 request 下多条活跃进度的极端并发，不回滚已收敛的条目。
