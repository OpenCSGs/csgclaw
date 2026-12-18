<!-- DAG 严格模式：仅在用户要求固定流程、DAG、严格按顺序、避免 Manager 随意发挥时读取。 -->

# 固定 DAG 严格模式

一句话：**优先用原生房间任务 DAG；用户确认完整计划后再执行；Manager 只派发计划内 ready 节点，不自动追加、不自动换人、不扩大范围。**

## 1. 先选实现方式

| 方式 | 适用 | 推荐度 |
| --- | --- | --- |
| 原生房间任务 DAG | 一个团队/协作空间、一层 Worker 子任务、需要依赖与独立复核 | **首选** |
| 固定 DAG Runner + 房间任务 | 需要自动派发 ready 节点、暂停/恢复/审计 | 推荐（Runner 是薄调度器） |
| 固定 DAG Runner + 多个单 Agent 任务 | 必须拆成独立单 Agent 任务、跨房间/跨类型 | 兼容方案，能力较弱 |
| Manager 每次临时写新脚本 | 一次性实验 | **不推荐**，难审计、难复现 |

> 原生房间任务已经支持 `depends_on_refs`、循环检测、依赖完成校验、review 释放下游。不要重复造一套任务状态机。

## 2. 原生房间任务 DAG 的能力

```text
父任务 submit
  → plan 子任务 + depends_on_refs
    → dispatch ready 节点（Manager 显式派发）
      → Worker claim/update
        → Manager review --accept
          → 依赖释放，dispatch 下游
```

平台行为：

- `task plan` 校验未知依赖、循环依赖；
- `task dispatch` 会拒绝依赖未完成的节点；
- 依赖任务必须是 `completed`（通常由 `review --accept` 产生）；
- 依赖变 ready **不会自动 dispatch**，仍要 Manager 显式派发；
- 房间任务当前只支持**一层 Worker 子任务**；
- 不支持条件分支、循环、跨房间依赖、动态 fan-out。

## 3. DAG 计划格式

建议在 `plan.json` 之外，先给用户一份可读的 DAG 说明；真正执行仍用 `plan.json`。

```json
{
  "summary": "研究报告：取证 → 分析 → 撰写 → 独立复核",
  "tasks": [
    {
      "id_ref": "collect",
      "title": "公开资料取证",
      "body": "输入：...；输出：证据台账；验收：每条结论有来源。",
      "assigned_to": "pt-collector"
    },
    {
      "id_ref": "analyze",
      "title": "证据链分析",
      "body": "输入：collect 输出；输出：分析框架。",
      "assigned_to": "pt-analyst",
      "depends_on_refs": ["collect"]
    },
    {
      "id_ref": "draft",
      "title": "撰写报告初稿",
      "body": "输入：analyze 输出；输出：Markdown 初稿。",
      "assigned_to": "pt-writer",
      "depends_on_refs": ["analyze"]
    },
    {
      "id_ref": "review",
      "title": "独立复核",
      "body": "检查来源、时点、口径、引用；输出 P0/P1/P2 问题清单。",
      "assigned_to": "pt-reviewer",
      "depends_on_refs": ["draft"]
    }
  ]
}
```

> `concurrency`、`failure_policy`、`timeout` 等是 DAG 元数据，当前 `task plan` 不读取；由 Manager/Runner 在执行策略和状态文件里维护，不要塞进 `plan.json` 期待平台执行。

规则：

- 每个节点必须有 `id_ref`、`title`、`assigned_to`；`body`、`depends_on_refs` 可选但强烈建议；
- `assigned_to` 必须是房间成员 participant；
- 依赖必须引用同一计划中的 `id_ref`；
- 复核节点必须是独立成员，不能是执行者本人；
- 并行节点只在依赖满足后派发，受并发上限约束；
- 计划只一层；需要多层时拆成多个父任务或使用外部 Runner。

## 4. 用户确认闸（必须先做）

执行前必须给用户看：

1. **DAG 图**：Mermaid/ASCII 均可；
2. **节点表**：节点 ID、负责人、输入、输出、验收标准；
3. **依赖边**：谁依赖谁、哪些可并行；
4. **失败策略**：`stop_all` / `retry` / `skip` / `ask_user`；
5. **并发上限**、超时、重试次数；
6. **停止/暂停语义**：停止派发、停止在途、是否停 Agent；
7. **预算**：最多任务数、预计 token/时间；
8. **交付物**：最终文件、目录、验收方式。

用户明确确认后：

- 计算计划的规范化 SHA256（plan hash）；
- 把 hash 写进执行记录/父任务 body；
- 没有匹配 hash 不启动；
- 任何节点、依赖、负责人、验收标准变化 → 生成新 hash，重新确认。

## 5. 执行规则（严格模式）

### 5.1 只派发 ready 节点

```text
ready = 所有 depends_on 节点都已 completed（且 review accept）
```

- 每次只 dispatch ready 节点；
- 不在计划内的节点不创建；
- 不自动 `task plan --append`；
- 不自动 `task dispatch --target` 换人；
- 不自动重试超过计划的次数；
- 不自动扩大范围或新增验收标准。

### 5.2 并发与顺序

- 默认并发 ≤5（含 Manager）；
- 独立节点可并行；
- 有依赖的节点严格等待前置 `completed`；
- 同一 Worker 同时只跑一个任务；Runner 要检查 busy/等待容量；
- 评审节点在写作者完成后单独派发，不能由写作者自审。

### 5.3 失败策略

| 策略 | 行为 |
| --- | --- |
| `stop_all` | 停止派发；停父任务；报告 stopped/failed；保留产物 |
| `retry` | 同一节点最多重试 N 次；超限按 `stop_all` 或问用户 |
| `skip` | 标记 skipped/blocked，继续不依赖它的节点；必须用户预先确认 |
| `ask_user` | 暂停 DAG，发消息问用户，等待指令 |

默认 `stop_all`，不要静默跳过失败节点。

### 5.4 进度与审计

每个节点记录：

- planned / dispatched / claimed / completed / reviewed / failed / blocked / cancelled；
- attempt、开始/结束时间、执行者、交付物；
- 计划 hash、实际执行的偏差；
- 用户确认/暂停/恢复/中止记录。

进度消息使用 `[进展] <DAG 名>`，列出 ready/running/completed/failed 节点数。

## 6. 暂停、恢复、中止

### 6.1 暂停

- 停止派发新节点；
- 运行中的节点：让它们收尾，或按任务控制协议请求停止；
- 不要声称“已暂停”而不回读状态；
- 没有通用 pause API；Runner 自己维护 `paused` 状态。

### 6.2 恢复

- 从状态文件恢复，不重新创建已完成节点；
- 只派发 ready 节点；
- 先回读 `task get/list`，确认没有重复执行；
- 恢复前检查计划 hash 是否仍与用户确认的一致。

### 6.3 中止

```text
停止 Runner
  → task stop 父任务
  → 等待运行中子任务确认
  → task report --outcome stopped
  → 保留产物
```

单 Agent 任务没有原生 cancel；按 `task-control.md` 处理，不要假装 cancelled。

### 6.4 变更计划

- 暂停 Runner；
- 生成新 DAG + 新 hash；
- 用户重新确认；
- 已完成的节点可复用结果，不重跑；
- 不要在原计划上静默追加/改依赖。

## 7. “Manager 只能通过脚本”模式

### 7.1 可行，但要限定含义

可以作为严格模式：

```text
Manager 只调用固定 Runner：
  dag_runner validate plan.json
  dag_runner start plan.json --confirm-hash <hash>
  dag_runner status
  dag_runner pause
  dag_runner resume
  dag_runner abort

Runner 是唯一任务写入者：
  - 创建/派发/轮询/复核/停止
  - 维护状态文件和审计
Worker 只执行被指派任务，不互相派单。
```

但平台当前**不能强制** Manager 不直接调用 `csgclaw-cli`；Manager 仍有 shell 权限。真正强制需要：

- 工具白名单/包装 CLI；
- 独立 OS 用户或受限权限；
- 平台级审计和禁止直连；
- 或一个受限的 Runner Agent。

所以当前应表述为：**行为约定 + Runner 作为唯一写入者 + 计划 hash + 审计**，不是平台保证。

### 7.2 不建议 Manager 每次生成新脚本

风险：

- 脚本质量不稳定；
- 脚本成为新的“随意发挥”入口；
- 难复现、难审计、难回滚；
- 出错后无法判断是计划错还是代码错。

推荐：

- 固定 `dag_runner.py`（通用代码）；
- 用户确认的是 `plan.json`（数据），不是每次新代码；
- Runner 只做调度/状态/审计，不替 Agent 做业务判断。

## 8. 外部 Runner 的可行性

### 8.1 Runner + 房间任务（推荐）

Runner 读取 plan，调用：

```bash
csgclaw-cli task plan --task <parent> --plan-file plan.json
csgclaw-cli task dispatch --task <ready-child>
csgclaw-cli task get --task <child>
csgclaw-cli task review --task <child> --attempt <n> --accept --result "..."
```

优点：

- 依赖/状态由平台保存；
- 可见性、review、attempt 都是原生的；
- Runner 只是自动派发器。

限制：

- 仍受一层 DAG 限制；
- 需要处理 room queue（同一房间可能有多个父任务）；
- 需要持久化 Runner 自己的 run 状态。

### 8.2 Runner + 多个单 Agent 任务（兼容）

Runner 需要自己维护：

- DAG 状态、节点 attempt、已完成结果；
- 任务 ID 映射；
- 幂等 request ID；
- 失败策略；
- 停止/恢复。

限制：

- 单 Agent 任务没有原生依赖和 cancel；
- Runner 无法保证中断在途 Agent；
- 脚本生命周期不受平台保证；
- 不建议作为首选。

## 9. 反模式

| 反模式 | 问题 |
| --- | --- |
| 让 Manager 每次临时写新脚本 | 不可审计、不可复现 |
| 计划没确认就开跑 | 用户意志没有真正锁定 |
| 依赖 ready 就自动全派 | 并发/容量/顺序失控 |
| 自动 append 新节点 | 范围悄悄扩大 |
| 执行者自己 review 自己 | 没有独立复核 |
| 失败后静默 skip | 用户不知道缺了什么 |
| 用单 Agent 任务硬做 DAG | 没有原生依赖/cancel |
| 超过一层还硬塞进一个 plan | 平台只支持一层 Worker 子任务 |
| 把 Runner 当第二套任务系统 | 与平台状态不一致 |

## 10. 检查清单

### 启动前

- [ ] 用户明确要求固定 DAG/严格流程
- [ ] 已选择原生房间任务 DAG（首选）
- [ ] 节点、依赖、负责人、输入/输出、验收标准已列清
- [ ] 失败策略、并发、超时、重试已确认
- [ ] 停止/暂停语义已确认
- [ ] 用户已确认完整计划
- [ ] 已计算并记录 plan hash
- [ ] 所有执行者 preflight 通过
- [ ] 房间是 on_demand、is_direct=false；团队房间 source_team_id 正确且 task_session=true（`room create --team` 会写入）
- [ ] 任务创建后 verify-task 通过

### 执行中

- [ ] 只 dispatch ready 节点
- [ ] 没有自动 append/换人/扩范围
- [ ] 依赖完成后才释放下游
- [ ] 复核节点独立
- [ ] 关键节点有进展消息
- [ ] 失败按策略处理，不静默跳过
- [ ] 用户变更时暂停并重新确认 hash

### 完成后

- [ ] 所有节点 completed 或明确 cancelled/blocked
- [ ] 父任务 report 已写
- [ ] 交付物路径/验证/局限已汇报
- [ ] 实际执行与计划偏差已记录
- [ ] 没有孤儿任务/重复任务

## 11. 一句话总结

**固定 DAG 的首选不是“Manager 写脚本”，而是“用户确认 DAG → 原生房间任务 plan → Manager/Runner 只派发 ready 节点 → review 释放下游”。** 只有跨单 Agent、多层或条件分支时，才用固定 Runner 作为兼容层。
