<!-- 外部 Agent 接入手册：仅在非 CSGClaw 运行时（本机 Codex / Claude Code / 其他能执行 shell 的 Agent）首次接入、需要启动 CSGClaw、或 CLI/服务不可达时读取。 -->

# 在 CSGClaw 之外使用本技能

一句话：**本技能既能在 CSGClaw 内当 Super Agent，也能被本机 Codex、Claude Code 等外部 Agent 当作 `csgclaw-cli` 控制面使用；外部模式只需要 shell，不需要 CSGClaw 内置工具。**

## 1. 两种运行模式

| 模式 | 你在哪里 | 你用什么 | 主要差异 |
| --- | --- | --- | --- |
| 内置模式 | CSGClaw 内的智能体 | 内置 `room_task_*` / `message_*` 工具 + `csgclaw-cli` | 能收到房间/任务事件，能作为参与者直接读写当前房间 |
| 外部模式 | 本机 Codex / Claude Code / 其他 Agent | 只有 shell + `csgclaw-cli` | 没有 CSGClaw 的实时通知；必须用 CLI 轮询；不能冒充房间里的 Manager/Worker |

外部模式不是“另一个 CSGClaw Manager”。你是用户电脑上的操作员：用当前 CSGClaw 桌面版的登录身份执行 CLI 操作，并把结果交回用户。

## 2. 第一次接入：先 bootstrap

技能目录下的 helper 会做四件事：找 CLI → 找桌面版 → 服务不可达时尝试启动 → 等待服务并写状态缓存。

```bash
# macOS / Linux
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap

# Windows：优先 py -3，其次 python
py -3 "<本技能目录>\scripts\csgclaw_cli.py" bootstrap
```

常用参数：

```bash
# 只探测，不自动打开桌面版（headless / 远程服务 / 不希望弹窗）
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap --no-launch

# 指定等待时间（默认 90 秒）
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap --wait 120

# 远程/容器模式：先由用户提供 endpoint 和 token
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap \
  --no-launch \
  --endpoint "<user-provided-endpoint>" \
  --token "<token>"
```

成功后输出应包含：

- `ok: true`
- `cli`：CLI 可执行文件路径
- `app`：桌面版路径（找到时）
- `cli_version`
- `service_ok: true`
- `participant_count` / `agent_count`（轻量探测，`bootstrap/doctor` 不会调用 `room list`）
- `room_count`：仅在已有 `rooms` 索引缓存时给出，`room_count_source` 标明来源
- `next`：下一步建议

然后做只读冒烟测试：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" state
python3 "<本技能目录>/scripts/csgclaw_cli.py" doctor
python3 "<本技能目录>/scripts/csgclaw_cli.py" run -- agent list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --limit 5
```

`state` 只读缓存；`doctor` 会检查缓存并在需要时刷新（两者都只做轻量探测，不会拉取百 MB 的 `room list`）；`run --` 后面的参数会按 CLI 全局参数的正确位置执行。

## 3. 找不到 CLI / 启动不了时

### 3.1 先找桌面版，不要猜端口

| 平台 | 常见位置 | 启动方式 |
| --- | --- | --- |
| macOS | `/Applications/CSGClaw.app`、`~/Applications/CSGClaw.app` | `open -a CSGClaw` 或 `open "/Applications/CSGClaw.app"` |
| Windows | `%LOCALAPPDATA%\Programs\CSGClaw\CSGClaw.exe`、`%ProgramFiles%\CSGClaw\CSGClaw.exe` | 双击或 `start "" "<path>\CSGClaw.exe"` |
| Linux | `/opt/csgclaw/csgclaw`、`/usr/local/bin/csgclaw`、`~/.local/bin/csgclaw`、AppImage | 运行对应可执行文件 |

启动后等 10–60 秒，再执行：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" bootstrap --no-launch
```

如果外部 Agent 的沙箱/权限不允许启动 GUI，`bootstrap` 可能启动失败；这时改用 `--no-launch`，请用户手动打开 CSGClaw，再重试。不要因为不能弹窗就反复重试。

如果桌面版已经打开但 CLI 仍找不到，让用户确认安装路径，然后用环境变量指定：

```bash
export CSGCLAW_CLI="/path/to/csgclaw-cli"
# 或
export CSGCLAW_APP="/path/to/CSGClaw.app"
```

Windows PowerShell：

```powershell
$env:CSGCLAW_CLI = "C:\path\to\csgclaw-cli.exe"
$env:CSGCLAW_APP = "C:\path\to\CSGClaw.exe"
```

**不要**默认写死 `127.0.0.1:18080`，也不要猜端口。桌面版会用自己的配置连接本地后端。

### 3.2 CLI 在、但服务不可达

按顺序检查：

1. 桌面版是否真的启动并完成登录；
2. 是否有多个 CSGClaw 安装/账号，CLI 指向了另一个（`csgclaw-cli --version` 与运行服务/桌面版本不一致时，用 `CSGCLAW_CLI` 指定匹配的 CLI，再 `init --refresh`）；
3. 是否应该连接远程服务（`CSGCLAW_BASE_URL`）；
4. token 是否通过环境变量或 `--token` 提供（不要在回复中打印）；
5. 仍然不行就报告 `doctor` 输出、CLI 路径、endpoint 来源和错误原文，不要反复重试。

## 4. 外部模式怎么用

### 4.1 只读优先

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" run -- agent list
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --refresh --limit 5
python3 "<本技能目录>/scripts/csgclaw_cli.py" run -- task list
python3 "<本技能目录>/scripts/csgclaw_cli.py" run -- team list
```

先看清对象 ID、状态和当前资源，再决定是否写。

### 4.2 派本地任务

外部 Agent 可以像内置 Super Agent 一样使用 `task create`，但要注意：

- `--agent-id` 必须是**本地 Agent ID**；
- 派单前先 `preflight-agent`；
- 派出后用 `monitor-task` 轮询；
- 外部 Agent 收不到 CSGClaw 的实时任务事件，必须主动轮询或在每个检查点调用 helper。

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" preflight-agent --id <agent-id>
csgclaw-cli task create --agent-id <agent-id> --title "<title>" --body "<body>"
python3 "<本技能目录>/scripts/csgclaw_cli.py" monitor-task --task <task-id> --timeout 900 --interval 15
```

### 4.3 云端 Agent

云端 Agent 可以“召唤到本地”使用，但它仍然运行在云端：

- `cloud recall` = 加入“我的智能体”，**不是本地副本**；
- `room create --cloud-agent ... --connection-id ...` = 开一个本地私聊/任务会话，消息仍发往云端；
- `cloud clone` = 从源模板创建真正本地副本（源模板可访问时）。

云端 Agent 目前**没有流式输出**；把它当作非流式执行者使用：发完整任务，等最终消息，用 `chat --room ... --timeout ...` 有界轮询，不要等待逐字输出，也不要全量打印 `message list`。详见 `cloud.md`。

### 4.4 房间与消息

外部 Agent 没有内置的 `message_*` 工具，但可以用 CLI：

```bash
python3 "<本技能目录>/scripts/csgclaw_cli.py" rooms --query "<title/agent>" --direct true
python3 "<本技能目录>/scripts/csgclaw_cli.py" chat --room <room-id> --after-id <msg-id> --timeout 300
csgclaw-cli message create \
  --room-id <room-id> \
  --sender-id <current-human-participant-id> \
  --content "<message>"
```

> `room list` 会内联完整消息，房间多时近百 MB；用 `rooms` 索引。轮询用 `chat`，它会清洗零宽占位并按 message id 增量；规则见 `cli-conventions.md` §6.2。

`sender-id` 用当前登录用户在房间里的 participant ID；不要用云端 Agent 的 ID 冒充发送者。

### 4.5 同步调用某个本地 Agent

只需要即时答案或脚本调用时，可直接调用 Agent Session API：

```bash
csgclaw-cli agent exec --agent <agent-id-or-unique-name> --timeout 5m "总结当前变更"
csgclaw-cli agent exec --agent <id-or-name> --format json "只返回 JSON 结果"
csgclaw-cli agent chat --agent <id-or-name>
```

- 目标 Agent 必须 `running`；否则 `agent_unavailable`。
- 不创建 room/message/task，也不在 GUI 任务列表里出现；需要交付、跟踪、审计或异步执行时仍用 `task create` / 房间任务。
- `agent exec` 的 `-o` 是 `--output-last-message`，不是全局输出格式。
- 如需查看或切换目标 Agent 的运行时工具，用 `agent tool list/show/enable/disable`（见 `agents.md` §7.1）；需要显式授权的控制项按服务端要求由用户确认。

## 5. 安装到通用 skill 目录

目标：让本机其他 Agent 也能发现本技能。**通用目录不是所有 Agent 都自动扫描的**；先放一份 canonical 副本，再按各 Agent 的约定链接。

```bash
# 1) 选一个稳定位置（示例：用户级 agents 目录）
mkdir -p "$HOME/.agents/skills"
cp -R "<解压后的>/csgclaw" "$HOME/.agents/skills/csgclaw"

# 2) 对支持 ~/.agents/skills 的 Agent，已经能发现
# 3) 对只扫描自己目录的 Agent，做软链接（示例）
mkdir -p "$HOME/.codex/skills" "$HOME/.claude/skills"
ln -sfn "$HOME/.agents/skills/csgclaw" "$HOME/.codex/skills/csgclaw"
ln -sfn "$HOME/.agents/skills/csgclaw" "$HOME/.claude/skills/csgclaw"
```

如果用户不想复制多份，优先用软链接；更新 canonical 目录后所有 Agent 同步生效。

安装后让外部 Agent 先读本文件，再执行 `bootstrap`。不要要求用户手动记 CLI 路径。

## 6. 外部模式的限制

- **没有实时事件**：房间消息、任务状态、云端回复都要主动轮询；不要假装自己收到了推送。
- **没有房间身份**：不能直接调用 `room_task_*` 内置工具；需要房间任务时用 CLI，并确认当前 participant 身份。
- **不能替代 CSGClaw 内的 Manager**：需要 Manager 规划/验收时，创建或派单给本地 Manager Agent，而不是在外部自封 Manager。
- **GUI 操作不适用**：本技能通过 CLI 完成等价操作；不要尝试点击界面。
- **云端数据出域**：发任务正文、附件、知识库引用到云端前，必须向用户说明并确认。
- **非流式**：云端 Agent 没有逐字输出；只按最终消息验收。

## 7. 安全底线

- 不打印 token、cookie、App Secret、连接串；需要表示时用 `[REDACTED]`。
- 不请求管理员 token，不切换到其他身份重试被拒绝的操作。
- 删除/归档/覆盖/发布/撤回/批量拉人前，先确认目标与影响。
- 任何 Agent 都不得 `archive` / `delete` 自己。
- 不代用户绕过需要显式授权的工具控制；不绕过 `agent tool` 或用户确认。
- 云端任务先确认数据出域；敏感材料优先本地执行或先脱敏。
