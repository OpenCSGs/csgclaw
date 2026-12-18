<!-- 场景手册：仅在 SKILL.md 路由命中「参与者与连接：飞书、App、连接器」时读取。 -->

# CSGClaw 参与者与连接

一句话：**先有智能体/参与者，再把飞书或 App 通道接上；密钥只走 env/file/stdin。**

## 1. 适用边界

适用：

- 列出/创建参与者（human / agent / notification）。
- 绑定飞书机器人（bot）或飞书用户（human）。
- 查看飞书 bot app-info。
- 查看 App 目录、Agent 的 App 绑定。
- 绑定/启用/禁用/移除 App 资源。

不适用：

- 创建/配置智能体 → `references/agents.md`。
- 发消息/建房间 → `references/conversations.md`。
- 飞书文档/表格/日历 → 对应 `lark-*` skill。

## 2. 先看参与者

```bash
csgclaw-cli -o json participant list
csgclaw-cli -o json participant list --channel feishu
csgclaw-cli -o json participant list --type agent
csgclaw-cli -o json participant list --agent-id <agent-id>
```

字段：ID、NAME、TYPE、CHANNEL、AGENT、USER、APP_REF、STATUS。

## 3. 创建参与者

### 3.1 新建并绑定智能体

```bash
csgclaw-cli participant create \
  --type agent \
  --name "我的助理" \
  --bind create \
  --runtime codex \
  --from-template builtin.codex-worker \
  --description "办公助理" \
  --instructions "你是一个办公助理。"
```

### 3.2 复用已有智能体

```bash
csgclaw-cli participant create \
  --type agent \
  --name "我的助理" \
  --bind reuse \
  --agent-id <agent-id>
```

常用参数：

| 参数 | 说明 |
| --- | --- |
| `--type` | `human`、`agent`、`notification` |
| `--bind` | `create`、`reuse`、`none` |
| `--agent-id` | 复用已有智能体 |
| `--from-template` | 新建时指定模板 |
| `--name` | 显示名 |
| `--instructions` | 初始人设 |
| `--model-id` / `--provider-id` | 模型配置 |
| `--runtime` | `codex`、`dsh` 等 |
| `--env KEY=VALUE` | 环境变量，可重复 |
| `--skills` | 逗号分隔技能名 |
| `--auto-publish` | 创建后发布到社区 |

## 4. 绑定飞书机器人

```bash
csgclaw-cli participant bind \
  --channel feishu \
  --feishu-kind bot \
  --agent <agent-name-or-id> \
  --app-id cli_xxxxxxxxxxxx \
  --app-secret-env FEISHU_APP_SECRET \
  --restart
```

密钥三种方式，避免明文进命令历史：

```bash
--app-secret-env FEISHU_APP_SECRET
--app-secret-file /path/to/secret
--app-secret-stdin
```

- `--restart` 会在保存配置后重建智能体。
- `--agent` 支持名称或 ID。
- 不要把 App Secret 写进聊天、日志、文档。

## 5. 绑定飞书管理员（当前仅支持管理员）

```bash
csgclaw-cli participant bind \
  --channel feishu \
  --feishu-kind human --admin \
  --open-id ou_xxxxxxxxxxxx \
  --name "张三"
```

## 6. 查看飞书 bot 信息

```bash
csgclaw-cli participant app-info --channel feishu --agent-id <agent-id>
csgclaw-cli participant app-info --channel feishu --agent-id <agent-id> --exec-provider
```

`--exec-provider` 输出 lark-cli 的 secret provider 协议 JSON；不要把它贴到公开回复。

## 7. App / 连接器

### 7.1 目录与列表

```bash
csgclaw-cli app catalog
csgclaw-cli app catalog --id <app-definition-id>
csgclaw-cli app list --global
csgclaw-cli app list --agent <agent-id>
csgclaw-cli app get --agent <agent-id> --id <installation-id>
```

### 7.2 绑定与启停

```bash
csgclaw-cli app bind --agent <agent-id> --id <resource-id>
csgclaw-cli app bind --agent <agent-id> --id <resource-id> --repository <scion-repo-url>
csgclaw-cli app enable --agent <agent-id> --id <installation-id>
csgclaw-cli app disable --agent <agent-id> --id <installation-id>
csgclaw-cli app remove --agent <agent-id> --id <installation-id>
```

### 7.3 JSON 文件

```bash
csgclaw-cli app add --global --file app-resource.json
csgclaw-cli app add --agent <agent-id> --file installation.json
csgclaw-cli app update --agent <agent-id> --id <installation-id> --file patch.json
csgclaw-cli app probe --agent <agent-id> --file installation.json
csgclaw-cli app connect --agent <agent-id> --id <installation-id>
csgclaw-cli app disconnect --agent <agent-id> --id <installation-id>
```

> 当 CLI 运行在智能体运行时上下文中时，App 的写操作会被拦截，提示到 UI 修改。这是安全限制；不要绕过。

## 8. 删除参与者

```bash
csgclaw-cli participant delete <participant-id>
csgclaw-cli participant delete <participant-id> --delete-agent if_unreferenced
```

`if_unreferenced` 表示仅当没有其他引用时清理对应智能体。

## 9. 安全与质量

- 飞书 App Secret、Verification Token、Encryption Key 只通过 env/file/stdin 传入。
- 不打印 `app-info --exec-provider` 的完整输出。
- 绑定前确认 agent、app-id、飞书身份类型。
- 绑定后回读 `participant list --channel feishu`。
- 不要让一个飞书机器人绑定到错误智能体；先确认 `--agent`。
- App 写操作在 Agent 上下文中被拦截时，走 UI，不要反复重试。
