<!-- 任务控制手册：仅在用户要求改任务、暂停、中断、取消、终止全部工作时读取。 -->

# 任务控制协议

一句话：**用户说“停/改/取消”时，先把意图、对象和影响范围说清，再执行；停止请求不等于已经停止，必须回读状态并保留产物。**

## 1. 先分清四个动作

| 动作 | 含义 | 当前平台能力 |
| --- | --- | --- |
| 暂停 | 不再派新任务，等当前节点收尾 | 没有通用 pause；房间任务可停止派发，单 Agent 任务无原生暂停 |
| 中断/停止 | 停止继续执行，尽量中断在途工作 | 房间父任务支持 `task stop`；单 Agent 任务只能协作式停止或停 Agent |
| 取消 | 任务进入 `cancelled` 终态 | 房间任务支持；单 Agent 任务没有 `task update --status cancelled` |
| 修改 | 改范围、换人、追加节点、重新规划 | 不能改已有 title/body；可追加计划、换人（未运行时）、停旧建新 |

> 不要把“已发送停止请求”说成“已取消”。只有回读到 `cancelled` / `stopped` / 任务终态，才算完成。

## 2. 当前能力边界

| 对象 | 能否停 | 说明 |
| --- | --- | --- |
| 房间父任务 | ✅ `task stop --task <parent>` | 父任务进入 `stopping`；未开始子任务取消；运行中子任务请求停止 |
| 房间子任务 | ⚠️ 随父任务停止 | 单独停子任务不是主流程；父任务停止会处理子任务 |
| 单 Agent 任务 | ❌ 没有原生 cancel | `task update` 只支持 `blocked/completed/failed`；`task stop` 只适用于房间任务 |
| 单个 Agent | ✅ `agent stop <id>` | 会停掉该 Agent 的 runtime，影响它的所有在途工作，属于粗粒度操作 |
| 云端 Agent | ❌ 没有本地 task | 用云端消息/云端侧控制；不能按本地 `task stop` 处理 |
| Team Task | ⚠️ legacy | 只做历史查看/完成/审计；不要用于新建 |
| 定时任务 | ✅ `scheduled-task update --enabled=false` | 只能停后续触发，不能停已经在跑的那次 |
| DAG Runner/脚本 | ✅ 取决于进程 | 需要 runner 自己的 pause/abort/状态文件；平台不自动管理 |

## 3. 用户意图识别

先把用户的话归到一类：

| 用户说 | 意图 | 默认动作 |
| --- | --- | --- |
| “先停一下 / 别继续了” | 暂停/停止继续派发 | 停止派发，等当前节点；确认是否要中断在途 |
| “把这个任务停掉” | 取消单个任务 | 找到任务；房间父任务走 `task stop`；单 Agent 任务说明无原生 cancel |
| “全部停掉 / 都别做了” | 全局停止 | 逐个停房间父任务 + 处理单 Agent 任务 + 停 Agent + 禁用定时任务 + 停 Runner |
| “改一下范围 / 加一步 / 换个人” | 修改 | 先判断能否追加/换人；不能就停旧建新 |
| “立刻中断” | 紧急停止 | 先停派发，再尝试停执行；必要时经确认停 Agent；明确告知哪些不能即时中断 |
| “暂停，稍后继续” | 暂停/恢复 | 房间任务没有通用 resume；单 Agent 任务没有 pause；需要重新规划或继续监控 |

## 4. 标准控制流程

### 4.1 先盘点，不要盲停

```bash
csgclaw-cli -o json task list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh
csgclaw-cli -o json agent list
csgclaw-cli -o json scheduled-task list
```

需要时逐个读：

```bash
csgclaw-cli -o json task get --task <task-id>
csgclaw-cli -o json task list --room <room-id>
```

盘点结果按类型分组：

- 房间父任务 / 子任务；
- 单 Agent 任务；
- 云端私聊；
- 定时任务；
- DAG Runner/脚本（如果有状态文件或进程）；
- 用户当前正在看的任务/房间。

### 4.2 房间父任务：停止 + 收尾 + 汇报

```bash
# 1) 请求停止父任务
csgclaw-cli task stop --task <parent-task-id>

# 2) 回读；运行中子任务需要执行控制器确认停止
csgclaw-cli -o json task get --task <parent-task-id>

# 3) 如果还有运行中/待恢复的子任务，先处理，不要提前 report
#    409 且提示 "stop saved; ..." 表示停止已保存，但仍有执行未确认
csgclaw-cli -o json task list --room <room-id>

# 4) 所有子任务 terminal 后，关闭父任务
csgclaw-cli task report \
  --task <parent-task-id> \
  --outcome stopped \
  --result "用户要求停止；已停止派发，保留已产出文件；未完成项：..."
```

规则：

- `task stop` 只接受**父任务**；
- 父任务进入 `stopping`，未开始子任务直接 `cancelled`；
- 运行中子任务会收到精确到 `attempt` 的停止请求；
- 如果执行控制器暂时不可用，命令可能返回 `409`，提示 `stop saved; ...`；不要重复建任务，先检查当前执行；
- 运行中 Worker 确认停止后，子任务变 `cancelled`；
- 只有没有 `running` / `recovery_required` 子任务时，`task report --outcome stopped` 才会成功；
- `report stopped` 会把父任务置为 `cancelled`，把剩余未终态子任务取消；
- 保留已有结果和交付物，不要删除。

### 4.3 单 Agent 任务：没有原生 cancel，必须诚实

单 Agent 任务没有 `cancelled` 状态。可选动作按优先级：

1. **协作式停止**（先试）：
   ```bash
   csgclaw-cli message create \
     --room-id <task.room_id> \
     --sender-id <participant-id> \
     --client-message-id "<task-id>-stop-1" \
     --content "用户要求停止当前工作。请立即停止写入，保留已有产物，回复当前进度和未完成项。"
   ```
   从 `task get` 读取 `room_id`。`task message` 仅适用于房间任务。这只是请求，不保证 Agent 立即停。

2. **标记阻塞/失败**（需要用户确认语义）：
   ```bash
   csgclaw-cli task update \
     --task <task-id> \
     --actor-id <participant-id> \
     --status blocked \
     --reason "用户要求停止；当前任务无原生 cancel"
   ```
   这表示任务不再继续，但**不是 cancelled**；汇报时必须说明。

3. **停掉整个 Agent**（最后手段，影响面大）：
   ```bash
   csgclaw-cli agent stop <agent-id>
   ```
   会停止该 Agent 的 runtime，影响它的所有在途工作；必须先向用户确认“会影响这个 Agent 的其他任务”。

4. **不要做的事**：
   - 不要把 `blocked` 说成“已取消”；
   - 不要调用 `task stop` 指望它处理单 Agent 任务（CLI 会拒绝非房间任务）；
   - 不要为了停一个任务而停整个 CSGClaw 服务。

### 4.4 终止全部任务

没有一条 `stop all`。按以下顺序执行：

1. **停 DAG Runner/脚本**（如果有）：先停调度器，避免它继续创建新任务；
2. **停房间父任务**：逐个 `task stop`，等待运行中子任务确认；
3. **处理单 Agent 任务**：协作式停止 + 标记 blocked/failed；必要时经确认停 Agent；
4. **停云端任务**：用云端消息/云端侧控制；没有本地 task；
5. **禁用定时任务**：`scheduled-task update --id <id> --enabled=false`；
6. **回读**：`task list`、`rooms --refresh`、`scheduled-task list`、Runner 状态；
7. **汇报**：哪些已停止、哪些还在收尾、哪些不能即时中断、产物在哪里。

### 4.5 变更任务

| 变更 | 当前做法 |
| --- | --- |
| 改标题/正文 | CLI 没有直接编辑命令；停旧任务，重新 submit/create |
| 追加步骤 | 房间任务用 `task plan --append --request-id <stable-id> --plan-file ...` |
| 换人 | 未运行时 `task dispatch --task <child> --target <participant>`；运行中先停 |
| 改依赖 | 不能改已规划依赖；停旧父任务，重新 plan |
| 改范围 | 先停旧任务，再新建父任务；不要偷偷扩大范围 |
| 改验收标准 | 写进新任务 body；旧任务按原标准验收或停止 |

变更前必须说明：**会影响哪些任务、是否保留旧产物、是否需要重新确认计划**。

## 5. 用户沟通模板

### 停止中

```text
已收到停止请求。当前状态：
- 已停止派发：<任务/节点>
- 正在收尾：<任务/节点>（预计 <时间> 或“不确定”）
- 无法即时中断：<单 Agent 任务/云端任务>，原因：<...>
- 已保留产物：<路径/房间>
我会继续回读状态，确认后再给最终停止汇报。
```

### 停止完成

```text
停止完成。
- 房间父任务：<task-id> → cancelled/stopped
- 单 Agent 任务：<task-id> → blocked/failed（无原生 cancel）
- 定时任务：<id> → disabled
- 已保留：<文件/房间/消息>
- 未完成：<list>
```

### 不能立即停止

```text
这个任务目前不能保证立即中断：
- 原因：<单 Agent 任务没有原生 cancel / 云端非流式 / 执行控制器未确认>
- 已做：<停止派发/发送停止消息/标记 blocked>
- 你的选择：<等待收尾 / 停掉整个 Agent（影响其他任务）/ 保留现状>
```

## 6. 安全与边界

- **先停调度，再停执行**：防止停止过程中又创建新任务。
- **不要停共享服务**：`csgclaw` 服务是全局的，停它会中断所有 Agent。
- **不要停无关 Agent**：只停与本次任务相关的执行者；停 Agent 前说明影响。
- **不要删除产物**：停止不是清理；除非用户明确要求删除。
- **不要把停止请求写成完成**：必须回读状态。
- **不要承诺 pause/resume**：当前没有通用 pause；房间任务 `recover` 不是 resume。
- **Manager 自己可能正在长工具调用中**：用户的新消息不一定会立即打断当前 turn；需要平台级停止/中断能力时，明确告知。

## 7. 检查清单

- [ ] 已判断是暂停、停止、取消、修改还是全部终止
- [ ] 已盘点房间任务、单 Agent 任务、云端任务、定时任务、Runner
- [ ] 已先停调度器/停止派发
- [ ] 房间父任务已 `task stop`
- [ ] 已检查运行中子任务和 `recovery_required`
- [ ] 单 Agent 任务没有假装 cancelled
- [ ] 停 Agent 前已说明影响并获得确认
- [ ] 定时任务已禁用
- [ ] 已回读 `task get/list`、`rooms`、`scheduled-task list`
- [ ] 已保留产物并给用户 stopped 汇报

## 8. 已知限制

- 单 Agent 任务没有原生 per-task cancel。
- 房间任务是协作式、异步停止，不是瞬时 kill。
- 没有通用 pause/resume。
- 没有全局 `stop all`。
- 云端 Agent 没有本地 task 状态，不能用 `monitor-task` 或本地 `task stop`。
- Team Task 是 legacy，不应用于新流程。
