<!-- 场景手册：仅在 SKILL.md 路由命中「定时任务：一次性/间隔/每天/每周/每月/每年」时读取。 -->

# CSGClaw 定时任务

一句话：**先把“执行谁、做什么、什么时候、跑多久”确认清楚，再创建或修改。**

## 1. 先看上下文

```bash
csgclaw-cli -o json scheduled-task context
csgclaw-cli -o json scheduled-task list
```

`context` 返回：

- `now`：当前时间。
- `time_zone`：默认时区。
- `recurrences`：支持的周期。
- `agents`：可分配的智能体。

## 2. 创建前确认

必须和用户确认：

1. **执行哪个智能体**（`agent-id`）。
2. **执行什么提示词**（`prompt`）。
3. **周期**（`recurrence`）。
4. **第一次运行时间**（`first-run-at`，RFC3339 带时区）。
5. 是否需要有效期（`starts-at` / `expires-at`）。

不要替用户猜时间、时区或执行智能体。

创建前先确认执行智能体能跑：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py preflight-agent --id <agent-id>
```

如果 `runtime.state` 不是 running、`model_config.model_id` / `model_provider_id` 为空，或日志有 fatal/model 错误，先修复再创建定时任务；否则到点执行时同样会失败。

## 3. 创建

每天 09:00：

```bash
csgclaw-cli scheduled-task create \
  --title "每日待办汇总" \
  --agent-id <agent-id> \
  --prompt "汇总今天的待办，按优先级排序。" \
  --recurrence daily \
  --schedule-detail '{"clock":"09:00","time_zone":"Asia/Shanghai"}' \
  --first-run-at "2026-12-12T09:00:00+08:00"
```

每周一 10:00：

```bash
csgclaw-cli scheduled-task create \
  --title "每周项目周报" \
  --agent-id <agent-id> \
  --prompt "生成本周项目进展周报。" \
  --recurrence weekly \
  --schedule-detail '{"weekdays":[1],"clock":"10:00","time_zone":"Asia/Shanghai"}' \
  --first-run-at "2026-12-14T10:00:00+08:00"
```

每 30 分钟：

```bash
csgclaw-cli scheduled-task create \
  --title "半小时巡检" \
  --agent-id <agent-id> \
  --prompt "检查服务状态并报告异常。" \
  --recurrence interval \
  --schedule-detail '{"interval_minutes":30}' \
  --first-run-at "2026-12-11T09:00:00+08:00"
```

一次性：

```bash
csgclaw-cli scheduled-task create \
  --title "一次性提醒" \
  --agent-id <agent-id> \
  --prompt "提醒我下午三点开会。" \
  --recurrence once \
  --first-run-at "2026-12-11T15:00:00+08:00"
```

## 4. 周期与 detail

`--recurrence`：

```text
once | interval | daily | weekly | biweekly | monthly | yearly
```

`--schedule-detail` 常用字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `interval_minutes` | number | `interval` 间隔分钟 |
| `weekdays` | number[] | 0=周日、1=周一 … 6=周六 |
| `month_days` | number[] | 每月几号，1–31 |
| `month` | number | 指定月份，1–12 |
| `day` | number | 指定日，1–31 |
| `clock` | string | `HH:MM` |
| `time_zone` | string | 如 `Asia/Shanghai` |

## 5. 修改与停用

```bash
csgclaw-cli scheduled-task update --id <id> --prompt "<new prompt>"
csgclaw-cli scheduled-task update --id <id> --enabled=false
```

清空有效期：

```bash
csgclaw-cli scheduled-task update --id <id> --starts-at= --expires-at=
```

- `--first-run-at` 必须是带显式时区偏移的 RFC3339，例如 `2026-12-12T09:00:00+08:00`。
- 更新 `--first-run-at` 会映射为新的 `next_run_at`。
- 修改后回读 `scheduled-task list`，确认下一次运行时间。

## 6. 复杂场景

- 需要先创建智能体 → `references/agents.md`。
- 需要飞书推送 → `references/connections.md` 绑定机器人；在 prompt 里说明推送目标。
- 需要搜索/浏览 → 先安装对应技能（`references/skills.md`）并挂到智能体。
- 需要团队协作 → `references/teams.md` / `references/tasks.md`，定时任务只负责触发。

## 7. 安全与质量

- 不要创建高频、无意义的循环任务；确认间隔合理。
- 不要静默改用户已有的时间/时区/执行人。
- 定时任务失败时先看智能体状态和日志，不要盲目重建。
- 暂停用 `--enabled=false`，不要删除；删除不可恢复。
