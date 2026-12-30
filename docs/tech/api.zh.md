# CSGClaw API 文档

本文基于当前代码中的实际 HTTP 路由整理，默认服务地址示例为 `http://127.0.0.1:18080`。

## 约定

- 除流式接口外，请求和响应均为 `application/json`
- 时间字段使用 RFC3339 / ISO8601
- 常规错误通常返回纯文本错误正文
- Agent session response 错误使用 OpenAI 风格的 JSON error envelope
- SSE 接口返回 `text/event-stream`
- 当前 API 主要分为 3 组：
  - 核心 API：`/api/v1/*`
  - Channel 与 participant API：`/api/v1/channels/*`
  - 健康检查：`/healthz`

CSGClaw skill 脚本可以通过 Runtime 中立的 [CSGClaw 结构化 Skill 输出协议](structured-output.zh.md) 输出资源链接和交互式问题。
该协议最终通过下方的 channel activity 接口提交问题响应。

## Activity API

### `POST /api/v1/channels/{channel}/activities/{activity_id}:respond`

回答一个待处理的结构化问题 activity。
请求正文是精确的 `RequestUserInputResponse` 对象：

```json
{
  "answers": {
    "verification": {
      "answers": ["Standard (Recommended)"]
    },
    "note": {
      "answers": []
    }
  }
}
```

空的外层 `answers` 对象会跳过整个请求。
空的内层 `answers` 数组会跳过单个问题。
服务端从已存储的 activity 中推导 room 和 responder，并拒绝未知字段。

## 认证

- 默认大多数 `/api/v1/*` 接口不要求认证
- 以下接口要求 `Authorization: Bearer <token>`，其中 token 为服务端 access token
  - `GET /api/v1/channels/{channel}/participants/{id}/events`
  - `POST /api/v1/channels/csgclaw/participants/{id}/messages`
  - `GET /api/v1/agents/{id}/llm/models`
  - `GET /api/v1/agents/{id}/llm/v1/models`
  - `POST /api/v1/agents/{id}/llm/chat/completions`
  - `POST /api/v1/agents/{id}/llm/v1/chat/completions`
  - `POST /api/v1/agents/{id}/llm/responses`
  - `POST /api/v1/agents/{id}/llm/v1/responses`
  - `GET /api/v1/agents/{id}/llm/responses`
  - `GET /api/v1/agents/{id}/llm/v1/responses`
- 若服务端开启 `no_auth`，上述鉴权会被跳过

## 健康检查

### `GET /healthz`

健康检查。

响应示例：

```text
ok
```

## 核心 API

### `GET /api/v1/version`

返回当前服务版本。

响应示例：

```json
{
  "version": "0.1.0"
}
```

### 升级

#### `GET /api/v1/upgrade/status`

返回升级状态。

响应字段：

- `current_version`
- `latest_version`
- `update_available`
- `checking`
- `upgrading`
- `last_checked_at`
- `last_error`

#### `POST /api/v1/upgrade/apply`

触发升级 helper。

成功时返回 `202 Accepted`：

```json
{
  "status": "accepted",
  "message": "upgrade helper started"
}
```

若升级管理器未配置，返回 `503 Service Unavailable`。

## Skill API

### 本机技能发现

Server 启动时、每隔 30 秒，以及读取技能库时，自动扫描常用智能体的用户技能目录。
扫描范围包括 `~/.agent/skills`、`~/.agents/skills`、`~/.claude/skills`、`~/.codex/skills`、`~/.pi/agent/skills`、`~/.config/opencode/skills`、`~/.workbuddy/skills`、`~/.cursor/skills` 和 `~/.codebuddy/skills`。
同时支持 `CLAUDE_CONFIG_DIR`、`CODEX_HOME`、`PI_CODING_AGENT_DIR` 和 `XDG_CONFIG_HOME` 对应的技能目录。
官方目录参考见 [英文 API 文档](api.md#local-skill-discovery)。

发现结果按来源路径登记在 `~/.csgclaw/skills/.discovered-skills.json`，无须复制文件或取得 Windows 软链接权限。
技能库与 Agent 分配使用同一个选中来源，原技能更新后无需重新导入。
显式分配给 Agent 时，沿用现有行为，将技能及配套资源安装为 Agent 工作区快照。
删除发现的技能只取消登记，重启后仍不自动恢复，不删除源软件的文件。
`POST /api/v1/skills/discovery/rescan` 显式重新扫描已知目录，恢复此前移除的关联，并返回完整技能列表。
恢复的技能重新标记为未查看，即使其内容曾在移除前确认过。
普通列表刷新与后台扫描仍尊重移除操作。
已安装技能摘要中的 `directory` 返回选中来源或本地安装的绝对目录；仅嵌入应用的技能没有独立物理目录。
技能库使用紧凑的双列卡片列表，来源软件筛选与手动重新扫描位于同一工具栏。
同名技能去重后，仍可通过每个已记录的软件来源筛选到，同时覆盖内建、市场和本地技能。
新增或更新的技能显示紧凑徽标，打开详情时确认已查看；已安装技能详情显示可复制的绝对目录，并明确标注当前采用的声明版本。
指向同一规范目录的软件来源显示为共用同一份技能；不同目录可展开比较各自版本、修改时间与正在使用的标记。
卡片徽标显示当前版本和软件数量，不把软件别名误解为其他较新版本。
文件预览跟随当前来源的内容键更新，避免复用旧来源的缓存内容。

扫描阶段只打开不超过 1 MiB 的普通 `SKILL.md` 文件，不读取其他软件的配置、会话、凭据、脚本或参考文件。
扫描限于已知技能根目录，限制递归深度和目录数量，并检测循环。
支持技能根目录下第一层的技能目录链接，但不沿无技能定义的任意目录链接继续扫描。
无效或无权限的外部技能单独跳过。
用户显式预览或分配技能时，可以读取该技能内的配套资源，但拒绝通过链接越出技能目录。

同名外部技能忽略大小写去重，并保留所有候选来源。
优先使用声明了有效语义版本的候选，再比较版本高低；版本相同或均不可比较时，使用 `SKILL.md` 修改时间，再以来源路径稳定排序。
与技能库中的本地副本重名时，也使用相同规则；缺少或无效元数据的本地副本保留为用户显式覆盖。

`GET /api/v1/skills` 为发现的技能返回 `source: "discovered"`，以及包含工具、路径、版本、更新时间、全部候选来源、内容键和 `new` 标记的 `discovery` 对象。
`POST /api/v1/skills/discovery/ack` 接受 `{"keys":["<内容键>"]}`，返回 `204 No Content`，仅确认指定内容键的提示，避免吞掉并发发现的新技能。
已确认状态跨重启保存；新增或内容变化后的技能使用新内容键，再次提示。
技能设置页打开期间每 30 秒刷新，也提供手动重新扫描按钮。

### `GET /api/v1/skills/tree` 和 `GET /api/v1/skills/file`

通过原有的 `path` 参数读取已安装 Skill 文件。预览市场技能时传入 `remote_path` 和可选的 `ref`：tree 接口列出远端仓库文件，file 接口还需传入仓库内相对路径 `path`（如 `SKILL.md`）。只读预览复用远端安装的 Hub 环境与匹配的用户凭据，不安装或修改本地 Skill。

### `GET /api/v1/skills/remote`

从有效的 OpenCSG Hub 列出远端 Skill。浏览器只请求 CSGClaw；Server 按当前登录环境或显式配置的 official Hub URL 解析 Hub 地址。用户已登录时，CSGClaw 会把当前 OpenCSG Access Token 传给匹配的 Hub，因此 catalog 可以包含该用户有权查看的私有 Skill；未登录请求仍保持匿名，只列出公开 Skill。

可选查询参数：

- `page`：正整数页码，默认 `1`
- `per`：每页数量，范围 `1` 到 `100`，默认 `16`
- `search`：远端 catalog 搜索文本

Server 保持当前 Hub catalog 的排序，并返回归一化后的 Skill 摘要：

```json
{
  "items": [
    {
      "name": "agent-builder",
      "description": "Build agents",
      "readonly": true,
      "source": "official",
      "remote_path": "AIWizards/agent-builder",
      "remote_ref": "main",
      "remote_url": "https://opencsg.com/skills/AIWizards/agent-builder"
    }
  ],
  "page": 1,
  "per": 16,
  "total": 78,
  "next_page": 2
}
```

`remote_path` 是用于安装的稳定远端 Skill 标识。`remote_url` 是浏览器详情地址：未登录时使用 `https://opencsg.com`，登录后使用当前 OpenCSG 登录站点。Hub API 地址不作为网页地址使用。

### `POST /api/v1/skills:install`

安装已发布技能时，将版本解析到固定 commit，并记录来源 URL、远端路径、版本、commit、安装时间、更新时间和内容指纹。
市场列表展示最新已发布版本；列表缺少版本字段时，从技能详情接口补查。

### 技能更新确认

`GET /api/v1/skills/updates` 按安装来源检查市场技能，返回逐项结果和 `checkedAt`。
Web 每五分钟检查一次，也可在“设置 > 技能”手动检查。
来源不可用或检查失败会保留错误状态，不会显示为已是最新。
本机发现的外部技能和自建技能仍由原来源管理。
`SKILL.md` 未声明版本不会停用更新检测：优先使用安装记录中的版本，其次按已发布 commit 或固定 ref 识别。
安装版本及 commit 都无法识别时，将原始安装指纹与最新发布包比较。
内容一致时识别为对应发布版本；内容不同时提供受控替换，并明确保留“当前版本未知”的状态。
原始安装指纹已匹配发布包时，本地自行修改内容不会被误报为远端更新。

`GET /api/v1/skills/{name}/update-check?preview=true` 返回确认清单，包括当前版本、目标发布版本及 commit、版本说明、同来源 Agent 副本以及新增、修改、删除的文件。
文件差异比较当前本地内容；二进制或过大的内容只列出变化，不展示正文。
确认状态指纹涵盖安装记录、本地文件和受影响副本。
检查及预览不会替换文件。

`POST /api/v1/skills:updates` 接受 `{"items":[{"name":"example","version":"1.2.0","commit":"<已发布 commit>","state":"<确认状态>","strategy":"update"}]}`。
`update` 下载用户已核对的固定 commit，并替换清单中的技能库及 Agent 副本，保留原启用状态。
`keep-local` 不修改文件，只记录本次忽略的发布版本；之后的新版本仍会提示。
确认弹窗默认选择更新，逐项显示所有技能的“当前版本 → 目标版本”，用户可直接点击确认。
预览加载中或加载失败时不能确认，打开弹窗本身不会执行更新。
文件、来源、目标副本范围或已发布版本映射变化后，必须重新检查并确认。
批量结果逐项列出成功或失败的目标，不将部分完成显示为全部成功。
替换前完成下载及压缩包校验，替换失败时恢复原目录。
不创建本地分支、合并流程或历史版本库。
进行中的任务可能已加载旧指令，后续读取使用新文件。
发布可见性及企业发布审批由 Hub 控制，客户端不另建审批系统。

### 首次安装远端技能

从同一个有效 OpenCSG Hub 安装远端 Skill。用户已登录时，Server 会在仓库压缩包请求以及旧版 Hub 的每个 tree/blob 回退请求中携带匹配环境的 OpenCSG Access Token，从而安装该用户有权查看的私有 Skill；未登录时仍只能安装公开 Skill。设置 `replace` 可覆盖同名本地 Skill。内置 Skill 禁止替换；远端安装窗口中，安装名称与内置 Skill 同名时隐藏操作按钮。

```json
{
  "remote_path": "AIWizards/agent-builder",
  "ref": "main",
  "replace": false
}
```

成功返回 `201 Created` 和已安装的本地 Skill 摘要，包含 `source: "market"`。安装记录统一保存在技能根目录的 `.skillhub-lock.json`，与 CLI 安装共用，直接记录完整的 `source_url`、ref/版本、技能内容 SHA256 及安装/更新时间。Web 安装保存技能页面地址，CLI 安装保存解析技能时实际使用的目录接口地址；读取时直接使用已保存的 URL。新记录不再写入分段来源字段，仅保留原有 CLI 的 `registry` 字段用于识别旧市场安装记录，不猜测缺失的完整地址。`GET /api/v1/skills` 读取该清单；ZIP 上传使用 `source: "local"`，没有记录的安装使用 `source: "unknown"`；包含 registry 的旧 CLI 记录也识别为市场安装；无记录的历史技能在界面显示为“本地”，提示原始安装渠道未记录。替换或删除技能时同步维护安装记录。通过 `.skillhub-lock.json.lock` 上的跨进程系统锁保护读取及完整的更新、文件操作和回滚过程，防止 CLI 与 Web 并发操作覆盖彼此的记录。锁文件保留在磁盘上，关闭句柄或进程退出时释放系统锁。未设置 `replace` 时同名冲突返回 `409 Conflict`。

## 知识库配置 API

### `GET /api/v1/knowledge-bases/remote/{id}/mcp-config`

读取当前用户有权访问的知识库 MCP 配置，不修改本地连接。已安装的知识库也可读取，返回值使用已有本地服务名称，刷新配置时保留其身份。通过 MCP 创建或更新接口保存返回的配置。

## Participant API

Participant 是 channel-scoped identity，用于房间、消息、mention、通知和 runtime bridge。Participant 可以表示 human、agent-backed channel identity 或 notification sender。

### `GET /api/v1/channels/{channel}/participants`

获取指定 channel 下的 participant 列表。

路径参数：

- `channel`：`csgclaw` 或 `feishu`

可选查询参数：

- `type`：`human`、`agent` 或 `notification`
- `agent_id`

响应字段：

- `id`
- `channel`
- `type`
- `name`
- `avatar`
- `channel_user_ref`
- `channel_user_kind`
- `channel_app_ref`
- `agent_id`
- `lifecycle_status`
- `presence`
- `mentionable`
- `metadata`
- `created_at`
- `updated_at`

示例：

- `GET /api/v1/channels/csgclaw/participants`
- `GET /api/v1/channels/csgclaw/participants?type=notification`
- `GET /api/v1/channels/feishu/participants?agent_id=u-worker`

### `POST /api/v1/channels/{channel}/participants`

在指定 channel 下创建 participant。

路径参数：

- `channel`：`csgclaw` 或 `feishu`

请求体示例：

```json
{
  "id": "qa",
  "type": "agent",
  "name": "QA",
  "channel_user": {
    "ref": "u-qa",
    "kind": "local_user_id"
  },
  "agent_binding": {
    "mode": "create",
    "agent": {
      "name": "QA",
      "role": "worker",
      "runtime_kind": "codex",
      "from_template": "builtin.codex-worker"
    }
  }
}
```

说明：

- `type` 必填，且只能是 `human`、`agent` 或 `notification`
- `name` 必填
- 实际 channel 由路由路径决定，而不是由请求体决定
- `agent` participant 可通过 `agent_binding` 创建或复用 Agent
- 创建 Agent 时，`agent_binding.agent.instructions` 中填写的非空指令优先于模板指令；显式传入 `skills` 列表会替换模板技能选择（`[]` 表示不选择技能），省略则保留模板默认值。
- `human` 与 `notification` participant 不创建 runtime agent
- 上面的示例中，`qa` 是 participant ID；`u-qa` 只作为本地 channel user ref 和生成的 backing agent ID。
- 对 `csgclaw` 来说，`channel_user.ref` 是本地 IM user ID
- 对 `feishu` 来说，`channel_user.ref` 是 channel-native open ID

示例：

- `POST /api/v1/channels/csgclaw/participants`
- `POST /api/v1/channels/feishu/participants`

### `GET /api/v1/channels/{channel}/participants/{id}`

获取单个 participant。

### `PATCH /api/v1/channels/{channel}/participants/{id}`

更新 `name`、`avatar`、`mentionable`、`metadata` 等可编辑 participant 字段。

### `DELETE /api/v1/channels/{channel}/participants/{id}`

删除指定 channel 下的 participant。

成功返回 `204 No Content`。

示例：

- `DELETE /api/v1/channels/csgclaw/participants/qa`
- `DELETE /api/v1/channels/feishu/participants/qa`

## Agent API

### Agent 响应结构

`/api/v1/agents*` 返回的 agent 主要字段如下：

```json
{
  "id": "u-alice",
  "name": "alice",
  "description": "frontend dev",
  "runtime_id": "codex",
  "runtime_kind": "codex",
  "image": "example/image:latest",
  "box_id": "codex-session-alice",
  "role": "worker",
  "status": "running",
  "created_at": "2026-05-16T08:00:00Z",
  "profile": "api.gpt-5.4",
  "runtime_options": {},
  "mcpServers": {
    "workspace-filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/workspace"]
    }
  },
  "agent_profile": {
    "provider": "api",
    "base_url": "https://api.example.com/v1",
    "api_key_set": true,
    "api_key_preview": "sk-1...",
    "model_id": "gpt-5.4",
    "reasoning_effort": "medium",
    "profile_complete": true
  },
  "profile_complete": true,
  "detection_results": []
}
```

说明：

- `agent_profile` 中不会返回真实 `api_key`
- `runtime_options` 会经过 API 侧脱敏处理
- `mcpServers` 是 server 名称到 server 配置的直接映射；通用 Agent 响应会
  脱敏各 server 的 `env` 与 `headers` 中的密钥值
- `profile` 是服务端归一化后的选择器，例如 `api.gpt-5.4`
- `detection_results` 用于展示默认 profile 探测结果

### `GET /api/v1/agents`

列出全部 agent。

服务端会先执行 reload，再返回最新状态。

### `POST /api/v1/agents`

创建 agent。

请求体字段：

- `id`
- `name`
- `description`
- `image`
- `runtime_kind`
- `from_template`
- `replace`
- `field_mask`
- `role`
- `status`
- `created_at`
- `profile`
- `runtime_options`
- `mcpServers`
- `agent_profile`

`from_template` 应使用模板列表 API 返回的原始 ID。内置和本地模板使用 `builtin.codex-worker`、`local.my-worker` 等格式；远端模板使用 `<namespace>/<name>` 格式。

请求体示例：

```json
{
  "id": "u-alice",
  "name": "alice",
  "description": "frontend dev",
  "runtime_kind": "codex",
  "profile": "api.gpt-5.4",
  "agent_profile": {
    "provider": "api",
    "base_url": "https://api.example.com/v1",
    "api_key": "sk-xxx",
    "model_id": "gpt-5.4",
    "reasoning_effort": "medium"
  }
}
```

补充说明：

- `name` 必填
- `replace=true` 时会走替换逻辑
- `field_mask` 用于替换时只覆盖指定字段
- `agent_profile.api_key` 只在写入时使用，读取时会被脱敏

Codex CLI 和 DSH agent 通过顶层 `mcpServers` 字段配置 MCP server。该字段的值是所有已支持 runtime 共用的、从 server 名称到 server 配置的直接映射：

```json
{
  "name": "alice",
  "runtime_kind": "codex",
  "mcpServers": {
    "workspace-filesystem": {
      "command": "npx",
      "args": [
        "-y",
        "@modelcontextprotocol/server-filesystem",
        "/path/to/workspace"
      ]
    }
  },
  "profile": "api.gpt-5.4"
}
```

各 runtime adapter 的映射关系：

- Codex CLI：`mcpServers` -> 隔离 Codex home `config.toml` 中由 CSGClaw 管理的 `[mcp_servers."<name>"]` 块

注意：MCP command 在目标 runtime 环境内执行，filesystem server 的目录参数也必须是该 runtime 可见路径。`runtime_options` 中的 MCP 形态值（包括 `mcp` 与 `mcpServers`）会被拒绝；请使用顶层 `mcpServers` 字段。

### `GET /api/v1/agents/{id}`

获取单个 agent。

不存在时返回 `404`。

### `PATCH /api/v1/agents/{id}`

更新 agent 基本信息。

可更新字段：

- `name`
- `description`
- `image`
- `runtime_options`
- `mcpServers`
- `agent_profile`

请求体示例：

```json
{
  "description": "updated description",
  "runtime_options": {
    "execution_mode": "read_only"
  }
}
```

说明：

- 省略的字段不会修改
- `runtime_options` 一旦提交就是整体替换
- Codex Worker 支持 `runtime_options.execution_mode`，取值为 `standard` 或 `read_only`；字段省略或为空时默认使用 `standard`
- 正在运行的 Codex Worker 切换运行模式后会自动重启，使新的命令、沙盒和审批策略生效
- `mcpServers` 一旦提交就是整个映射替换；传 `null` 可清除 CSGClaw 托管的 server 集合
- Codex CLI 或 DSH agent 的 MCP server 变更可能触发该 agent runtime recreate，使原生配置生效
- `agent_profile.api_key` 如果传空，服务端会保留原有密钥
- 如果 `agent_profile.env` 发生变化，响应中的 `env_restart_required` 可能为 `true`

### Agent memory 接口

当选中的 Runtime 实现 CSGClaw memory capability 时，Agent 响应中的 `memory_supported` 为 `true`。
Profile 页面只为这些 Agent 展示 Memory Tab。

#### `GET /api/v1/agents/{id}/memory`

返回 Runtime 的只读主记忆文档和启用状态。
Runtime 尚未生成文档时，`ready` 为 `false`。

```json
{
  "enabled": true,
  "ready": true,
  "name": "memory_summary.md",
  "location": "$CODEX_HOME/memories/memory_summary.md",
  "content": "# Durable memory\n"
}
```

`location` 是 Runtime 提供、用于展示和诊断的逻辑文件位置；Codex 当前返回 `$CODEX_HOME/memories/memory_summary.md`。

#### `PUT /api/v1/agents/{id}/memory`

接收 `{ "enabled": true }` 或 `{ "enabled": false }`，并返回相同的 memory document 结构。
具体配置格式以及应用设置时是否需要重启由 Runtime 自己负责。
该接口只读展示自动生成的 memory 内容，不提供人工编辑能力。

### Agent MCP server 接口

#### `GET /api/v1/agents/{id}/resources`

查询当前 DSH 或 Codex Agent 已挂载的聊天资源。`type` 必填，取值为 `skill`、`connector`、`knowledge_base`。`pagination` 必填，使用现有 `cursor` 或 `page` 参数、`search`、`enabled`、`exclude` 和 `list_revision`；两种分页模式的参数不可混用。`exclude` 使用重复的 `source:id` 值。

响应使用 `{items, total, list_revision, has_more, next_cursor?}`，page 模式包含 `page`、`per`。每项包含 `source`（`skill`、`mcp`、`app`）、`id`、`type`、`name`、可选 `description`、`enabled`、`available` 和可选 `unavailable_reason`。空列表返回 `[]`，响应使用 `Cache-Control: no-store`。

技能通过现有 SkillQuery 选择成员后读取当前页的 metadata。MCP 使用配置 key，App 使用 installation ID；名称用于展示与搜索。知识库包含 managed MCP 和 `llm-wiki` App。App 可用性包含挂载开关、全局开关、连接状态及当前 Agent 的可调用工具目录。响应不包含凭证、连接配置或 SKILL.md 正文。

过滤发生在分页之前，结果按稳定身份排序。参数无效返回 `400 invalid_resource_query`，成员集合或查询范围变化返回 `409 resource_list_changed`。依赖读取失败返回 `503 resource_service_unavailable`，未启用 Apps 时继续查询技能和 MCP。

#### `GET /api/v1/agents/{id}/mcp-servers`

返回 Agent 的 MCP server 配置。`servers` 是从 server 名称到 server 配置的直接原始映射。与通用 Agent 响应不同，这个接口不会脱敏已配置的 token。

```json
{
  "agent_id": "u-alice",
  "runtime_kind": "codex",
  "servers": {
    "context7": {
      "command": "uvx",
      "args": ["context7-mcp"],
      "env": { "CONTEXT7_API_KEY": "secret" }
    }
  }
}
```

#### `POST /api/v1/agents/{id}/mcp-servers:batchAdd`

接收 `{ "names": ["..."] }`，将 MCP catalog 中同名 server 的定义合并到该 Agent 托管的 MCP server。响应与 `GET` 一样。

可选 boolean 字段 `enabled` 在同一次更新中设置这些定义在 Agent 内的启用状态。省略时保留 catalog 中各定义的状态。Profile 添加资源时传入 `enabled: true`，全局 catalog 保持原状态。

#### `POST /api/v1/agents/{id}/mcp-servers:batchDelete`

接收 `{ "names": ["..."] }`，从该 Agent 托管的 MCP server 中移除同名 server。响应与 `GET` 一样。

### MCP server catalog

可复用的 MCP server catalog 保持在 `/api/v1/mcp-servers`：

- `GET /api/v1/mcp-servers`：列出 catalog server
- `POST /api/v1/mcp-servers`：创建 catalog server
- `PUT /api/v1/mcp-servers/{name}`：替换一个 catalog server
- `DELETE /api/v1/mcp-servers/{name}`：删除一个 catalog server

catalog 的列表和变更响应以 `mcpServers` 作为直接 server 映射。创建或替换单个
catalog 条目时使用 `{ "name": "...", "config": { ... } }`，其中 `config`
就是该条目的 server 配置。

#### `GET /api/v1/mcp-servers/remote`

通过 CSGClaw 列出可安装的远端 MCP server 摘要。浏览器只请求 CSGClaw；服务端根据
当前登录环境或显式配置的 official Hub 解析有效 OpenCSG Hub，并转发当前用户的
Hub 凭据。查询参数与远端 Skill 列表保持一致：`page`（默认 `1`）、`per`（默认
`12`，最大 `100`）和 `search`。

每个条目只包含 Hub 的 `id`、名称和展示元数据，不包含安装配置或 headers。
`description` 是 CSGClaw 用于说明 MCP 用途的 catalog 元数据；向 Agent runtime
添加条目时会移除该字段。

```json
{
  "items": [
    {
      "id": "builtin:calendar",
      "name": "calendar",
      "description": "Calendar tools",
      "url": "https://mcp.example.test/calendar",
      "protocol": "streamable-http"
    }
  ],
  "page": 1,
  "per": 12,
  "total": 13,
  "next_page": 2
}
```

#### `POST /api/v1/mcp-servers/remote/{id}/install`

安装或刷新一个远端 MCP 条目。CSGClaw 会在服务端请求 Hub 详情接口，将详情中的
`protocol`、`url` 和 `headers` 转换为 catalog 配置，并使用详情响应的 `name` 作为
catalog key。新远端条目默认写入 `enabled: true`、`startup_timeout_sec: 5` 和
`tool_timeout_sec: 60`。获取 Hub 详情、执行 MCP 握手与工具发现共用 5 秒安装总超时。
响应只返回已安装的名称：

```json
{ "name": "calendar" }
```

### `DELETE /api/v1/agents/{id}`

删除 agent。

成功返回 `204 No Content`。

### `POST /api/v1/agents/{id}/start`

启动 agent，返回更新后的 agent 对象。

### `POST /api/v1/agents/{id}/stop`

停止 agent，返回更新后的 agent 对象。

### `GET /api/v1/agents/{id}/logs`

获取 agent 日志。

查询参数：

- `lines`：默认 `20`
- `follow`：`1/true/yes/on` 表示持续跟随输出

返回类型：`text/plain; charset=utf-8`

说明：

- `follow=false` 时，错误会直接以 HTTP 错误返回
- `follow=true` 时，若流式过程中出错，错误文本会被写入响应体

### `GET /api/v1/agents/{id}/profile`

获取单个 agent 的脱敏 profile。

### `PUT /api/v1/agents/{id}/profile`

整体更新单个 agent 的 profile。

请求体为 `agent_profile` 结构，例如：

```json
{
  "provider": "api",
  "base_url": "https://api.example.com/v1",
  "api_key": "sk-xxx",
  "model_id": "gpt-5.4",
  "reasoning_effort": "medium",
  "headers": {
    "x-org": "demo"
  },
  "env": {
    "FOO": "bar"
  }
}
```

说明：

- 与 `PATCH /api/v1/agents/{id}` 不同，这里语义上是“用新的 profile 覆盖当前 profile”
- 若 `api_key` 为空，服务端会保留现有密钥

### `POST /api/v1/agents/{id}/recreate`

按当前配置重建 agent，返回新的 agent 状态。

常见失败：

- `404`：agent 不存在
- `400`：profile 不完整或运行时不允许重建

## Agent Profile 辅助 API

### `POST /api/v1/agent-profiles/models`

根据给定 provider 配置获取可选模型列表。

请求体字段：

- `agent_id`
- `provider`
- `base_url`
- `api_key`
- `headers`

请求体示例：

```json
{
  "provider": "api",
  "base_url": "https://api.example.com/v1",
  "api_key": "sk-xxx"
}
```

响应示例：

```json
{
  "provider": "api",
  "models": ["gpt-5.4", "gpt-5.4-mini"]
}
```

说明：

- `provider=codex` 或 `claude_code` 时会通过 CLIProxy 获取模型选项
- `provider=api` 时会调用目标 OpenAI-compatible `/models`
- 若提供了 `agent_id` 且当前请求未显式传 `api_key`，服务端可能复用该 agent 已保存的密钥
- 若未提供 `agent_id` 且当前请求未显式传 `api_key`，仅当 `provider=api` 且 `base_url` 匹配当前默认 profile 时，服务端才可能复用已保存的默认 API key

### `GET /api/v1/agent-profile-defaults`

获取服务当前默认 agent profile 的脱敏视图。

常用于前端初始化默认 provider / model 展示。

## Hub Template API

模板使用以下目录结构：

```text
<template>/
  agent.toml
  instructions/AGENTS.md
  skills/<skill>/...
  mcps/mcp.json
  memories/memory_summary.md # 可选的 Codex 记忆快照
  memories/MEMORY.md         # 非 Codex Runtime 可选的根记忆文件
  memories/memory/*.md       # 非 Codex Runtime 可选的日期记忆文件
```

发布时始终生成 `AGENTS.md` 和 `mcp.json`。
其他 instruction 文件可选。
只有每次发布请求显式设置 `include_memory: true` 时才会包含记忆；仅启用 Runtime memory 并不代表同意在发布时导出记忆。在显式发布 opt-in 且 `memory_mode` 启用时，Codex 模板会快照 `CODEX_HOME/memories/memory_summary.md`，并在创建新 Agent 时恢复到相同位置。`memory_mode = "disabled"` 的模板不会打包或恢复记忆摘要；模板也不会复制 Codex 的 SQLite memory 流水线状态，或把 memory 当作 workspace overlay。
在同样显式发布 opt-in 的前提下，受支持的非 Codex Runtime 会按对应 Runtime 的 workspace 约定保留并叠加可选模板 memories。
根据模板创建 Agent 时，skills 会安装到 `skills/`，`mcp.json` 中的 MCP server 会自动应用；如果创建请求显式传入 `mcpServers`，则以请求内容为准。

`mcps/mcp.json` 的通用字段、OpenCSG Gateway、文件绑定和安全规则见 [MCP 配置规范](mcp-config.zh.md)。

Codex Worker 模板可在 `agent.toml` 中保存运行模式：

```toml
[runtime_options]
execution_mode = "read_only"
memory_mode = "disabled"
```

发布时只保存适合模板复用的运行时选项。
Codex Worker 目前保存 `execution_mode` 和 `memory_mode`，不会保存 `local_workspace_dir` 等本机选项。
创建请求显式提供的运行时选项优先于模板值。
缺少 `execution_mode` 时默认为 `standard`。标准模式为 Codex 配置 `sandbox_mode = "danger-full-access"`，允许访问工作目录之外的文件，访问范围受运行进程的操作系统权限限制。
缺少 `memory_mode` 时默认为 `enabled`。

DSH Worker 的 `permission_mode` 可选 `workspace-write`、`read-only`、`danger-full-access`，默认 `danger-full-access`。`local_workspace_dir` 可指定本机绝对路径；留空时使用 Agent 自动管理的工作目录。切换目录会开启新 DSH 会话，避免恢复到旧目录。CSGClaw 将 Agent 指令保存在独立的 `DSH_HOME/AGENTS.md`，DSH 同时读取所选项目自己的 `AGENTS.md`，不会修改项目文件。发布模板只保留 `permission_mode`，不会发布本机工作目录。

### `GET /api/v1/hub/templates`

列出可读 registry 中的全部模板。

响应字段：

- `id`
- `name`
- `description`
- `runtime_kind`
- `image`
- `runtime_options`
- `updated_at`
- `source.name`
- `source.kind`
- `workspace.kind`

### `POST /api/v1/hub/templates`

将现有 agent 的 workspace 发布到 hub。

请求体：

```json
{
  "agent_id": "u-alice",
  "registry": "local",
  "include_memory": false
}
```

说明：

- `agent_id` 必填
- `registry` 省略时使用默认 publish registry
- 只有显式设置 `include_memory: true` 才会发布 Codex 记忆摘要，包括通过 `template_id` 再发布已有本地模板时；由于记忆可能包含从对话中提取的隐私信息，该字段默认是 `false`
- 发布到社区时，整份模板最多 100 MiB，客户端单文件上限为 50 MiB，均按 Base64 编码前的文件字节数计算。单文件还受 StarHub 普通 Git 文件上限约束。超过总上限返回 HTTP 413，`error.code` 为 `template_publish_total_too_large`，`error.max_total_bytes` 为允许的最大字节数。
- 发布在仓库原有的默认分支上提交，更新时跳过内容未变的文件。每批以 10 MiB 原始文件内容为目标，最多 200 项文件操作。超过 10 MiB 且可通过普通 Git 上传的文件单独提交。
- 遇到超时或可重试的服务错误时，最多自动重试两次。每次重试读取远端最新状态，只提交剩余变更。其他文件全部提交成功后才单独提交有变化的 `agent.toml`。发布失败后，远端可能已包含部分文件变更，模板版本标记仍保留旧值，用户可再次发布同一本地版本以补齐变更。
- 发布成功返回 `201 Created`

### `GET /api/v1/hub/templates/{id}`

获取模板详情。

在列表接口的基础上，还会返回：

- `workspace.entries`

`workspace.entries` 字段示例：

```json
{
  "workspace": {
    "kind": "dir",
    "entries": [
      {"path":"agent.toml","name":"agent.toml","type":"file","depth":0,"size":128},
      {"path":"instructions","name":"instructions","type":"dir","depth":0,"size":0}
    ]
  }
}
```

### `GET /api/v1/hub/templates/{id}/workspace/file?path=...`

读取模板 workspace 中的单个文件预览。

查询参数：

- `path`：必填，相对路径

响应字段：

- `path`
- `content`
- `size`
- `truncated`
- `binary`

说明：

- 非 UTF-8 文件会返回 `binary=true`
- 超过 `32 MiB` 的文本内容会被截断，并返回 `truncated=true`
- 不允许绝对路径或 `..` 越界路径

## CLIProxy Auth API

### `GET /api/v1/cliproxy/auth/status?provider=...`

查询 provider 的本地鉴权状态。

`provider` 必填。

响应内容由 CLIProxy 返回，通常包含：

- `provider`
- `authenticated`
- `login_required`
- `message`
- `supports_login`

### `POST /api/v1/cliproxy/auth/login`

触发 provider 登录。

请求体：

```json
{
  "provider": "codex",
  "no_browser": true
}
```

成功返回 provider 当前鉴权状态。

说明：

- 缺少 `provider` 返回 `400`
- 登录失败返回 `502 Bad Gateway`

## Bootstrap Config API

### `GET /api/v1/config/bootstrap`

获取 bootstrap 配置视图。

响应字段：

- `default_manager_template`
- `default_worker_template`
- `runtime_kind`
- `effective_manager_image`
- `supported_runtime_kinds`
- `runtime_default_images`

### `PUT /api/v1/config/bootstrap`

更新 bootstrap 默认模板。

请求体：

```json
{
  "default_manager_template": "builtin.manager",
  "default_worker_template": "local.review-bot"
}
```

说明：

- 两个字段都可选
- 更新后会做 bootstrap 配置校验
- 如果默认模板变化且 agent service 已挂载，会同步更新 gateway runtime

## 本地云盘 API

云盘使用当前登录的 OpenCSG 账号，文件操作、任务目录和 Agent 云盘工具均不受 `server.no_auth` 影响。托管个人工作空间由网关限制为本人访问，CSGClaw 核对登录账号与实例所有者。自建服务允许本机同源网页和桌面会话访问，远程客户端需要服务器令牌。

下表中的接口使用 `POST /api/v1/local/drive/<route>`。除上传文件外，请求体均为一个 JSON 对象，使用 `Content-Type: application/json`。打开本地文件管理器还需要本机桌面会话。

调用 `personal` 时传入 `{}`。后续请求均使用它返回的 `drive_id`，调用方应当原样传递这个标识。`drive_id` 仅由用户的 UUID 和用户名生成。客户端可以使用可选的 `legacy_drive_ids` 数组识别旧版任务保存的云盘标识。

所有 `path` 使用 `/` 分隔，均相对云盘根目录，包括列表和搜索结果中的路径。空字符串表示根目录。创建、上传、删除和打开条目需要非空路径。容量和大小使用整数字节，时间使用 RFC3339。表中的 `?` 表示可选字段，请求参数列仅列出公共参数 `drive_id` 以外的字段。

| 路由 | 请求参数 | 成功响应 |
| --- | --- | --- |
| `personal` | 空对象 | `200 {drive_id, legacy_drive_ids?, user_id, mount_point, can_open_locally}` |
| `usage` | `path?: string = ""`，`refresh?: boolean = false` | `200 {status, quota_bytes?, used_bytes?, directory_bytes, calculated_at?}` |
| `files/list` | `path?: string = ""`，`require_mount?: boolean = false` | `200 {entries: [{path, is_dir, name, size_bytes?, modified_at?, mime_type}]}` |
| `files/search` | `query: string`，`cursor?: integer = 0`，`hide_hidden?: boolean = false` | `200 {status, entries: [{path, is_dir}], next_cursor?}` |
| `files/folder-counts` | `path?: string = ""`，`require_mount?: boolean = false`，`hide_hidden?: boolean = false` | `200 {folder_counts: {<子目录名称>: integer}}` |
| `missing-directories` | `paths: string[]`，最多 20 个 | `200 {missing_paths: string[]}` |
| `files/download` | `path: string`，`entries: {name: string, is_dir: boolean}[]` | 单个文件返回原文件，目录或多选返回 ZIP。类型变化返回 `409`。条目错误通过 `error.file_path` 给出云盘相对路径，下载失败时返回错误响应。 |
| `files/mkdir` | `path: string`，`require_mount?: boolean = false`，`exist_ok?: boolean = false` | `201`，响应体为空 |
| `files/upload` | URL 查询参数为 `drive_id`、`path`，可选参数 `conflict` 取值为 `overwrite` 或 `rename`。请求体为单个文件的二进制内容，使用 `application/octet-stream` | `201`，响应体为空，自动重命名时返回 `{"name":"report (1).pdf"}` |
| `files/delete` | `path: string`，`is_dir: boolean` | `204`，响应体为空，目标已经删除时也返回成功 |
| `files/open` | `path: string` | `204`，响应体为空 |

上传时遇到同名文件默认返回 `409`。重新上传当前文件时，`conflict=overwrite` 覆盖原文件，`conflict=rename` 从 1 开始依次编号，使用首个可用的文件名。遇到同名目录时，只有自动重命名可以继续上传，其他操作返回 `409 drive_upload_folder_exists`。跳过文件无需发送请求。

上传文件夹时，`files/mkdir` 支持 `exist_ok: true`，可以创建多级空目录，也可以重复提交已有目录。路径中的目录被文件占用时，创建目录和上传文件都会返回 `409 drive_upload_parent_file`，`error.file_path` 指出占用路径的文件。请更改目录名或选择其他上传位置。

搜索时使用 `hide_hidden: true`，可以在分页前排除路径中任意名称以点号开头的项目。列表接口保留全部项目。计算目录容量和下载文件夹 ZIP 时会排除已识别的 macOS AppleDouble 元数据文件，仍可单独下载这些文件。

在个人云盘响应中，`user_id` 为当前登录账号的名称，`mount_point` 为云盘在这台设备上的绝对路径，格式为 `~/CSGDrive/<站点目录>/<用户 ID>`。生产环境、STG 和 QA 分别沿用 `hub`、`opencsg-stg` 和 `qa` 作为目录名。其他站点使用完整域名，例如 `~/CSGDrive/yan.opencsg.com/alice`。

例如，向 `files/list` 发送 `{"drive_id":"personal-example","path":"Reports"}` 会返回该目录下的直接子项。后续操作直接使用每个条目的 `path`。目录的递归大小按目录名称从 `usage.directory_bytes` 读取。零字节文件的 `size_bytes` 为 `0`。

云盘使用 S3 目录标记保留空文件夹。文件夹的 `modified_at` 取挂载目录、目录标记及该目录下所有对象的最新修改时间。容量统计和搜索共用的扫描会读取存储中的修改时间。尚未取得有效时间时，响应会省略这个字段。

```json
{
  "entries": [
    {
      "path": "Reports/June",
      "is_dir": true,
      "name": "June",
      "modified_at": "2026-12-01T09:00:00Z",
      "mime_type": "inode/directory"
    },
    {
      "path": "Reports/empty.txt",
      "is_dir": false,
      "name": "empty.txt",
      "size_bytes": 0,
      "modified_at": "2026-12-01T09:00:00Z",
      "mime_type": "text/plain"
    }
  ]
}
```

- **容量。** `used_bytes` 表示整个云盘的已用空间。`quota_bytes` 来自 Drive IAM 的 `getinfo`，值为 `0` 表示不限额，缺少字段表示配额未知。首次扫描完成前，`directory_bytes` 为 `null`，响应省略 `used_bytes` 和 `calculated_at`。完成扫描后，没有子目录时返回 `{}`，已知为空的子目录大小为 `0`。传入一次 `refresh: true` 可以请求重新统计，随后使用默认值轮询。
- **搜索。** `query` 需要包含非空白字符。搜索范围为整个云盘，按文件和目录名称进行子串匹配，忽略大小写。每页最多 100 项。使用相同关键词并原样传入 `next_cursor` 可以获取下一页。省略该字段表示当前扫描结果已无后续页。空结果返回 `entries: []`。
- **扫描状态。** 容量统计和搜索使用同一份远程文件清单，挂载失败时也可以使用。`ready` 表示扫描成功，`calculating` 表示扫描中，`unavailable` 表示扫描失败。重新扫描期间或扫描失败时，两个接口都可能返回上一次成功的结果。扫描期间可以轮询，扫描结果更新后应从搜索首页重新分页。
- **本地挂载。** `require_mount: true` 要求挂载可用。云盘页面挂载不可用时，普通文件操作可以通过 rclone 访问远端。`folder_counts` 按直接子目录名称返回其中的直接子目录数量，数量为零时省略该名称。`missing-directories` 需要可用的挂载，返回请求路径中已经消失或已经变为文件的目录，空结果为 `{"missing_paths":[]}`。`can_open_locally` 为真时可以展示本地打开操作。
- **错误。** 云盘错误响应包含错误代码，例如 `{"error":{"code":"invalid_request","message":"drive_id is required"}}`。常见状态码包括参数无效 `400`、缺少访问权限或未登录 `401`、操作被拒绝 `403`、条目不存在 `404`、名称冲突 `409`、传输失败 `502` 和挂载不可用 `503`。

## 本地 IM API

这组接口对应 CSGClaw 本地 IM 数据。

Thread 模型、不变量、隐藏上下文行为和 bridge 规则见
[im-threads.zh.md](im/im-threads.zh.md)。

### `GET /api/v1/bootstrap`

获取 IM bootstrap 数据。

响应字段：

- `current_user_id`
- `users`
- `rooms`
- `invite_draft_user_ids`

bootstrap 响应中的 room 消息列表遵循默认时间线契约：只包含顶层消息，
不包含 thread reply。

### `GET /api/v1/events`

订阅本地 IM 事件流。

返回 `text/event-stream`，建立连接后先写入：

```text
: connected
```

随后按 SSE `data:` 帧推送 JSON 事件；心跳为：

```text
: ping
```

当前实际可能出现的事件类型包括：

- `message.created`
- `room.created`
- `room.members_added`
- `thread.created`
- `thread.updated`
- `upgrade.status_changed`

事件 JSON 结构：

- `type`
- `room_id`
- `room`
- `user`
- `message`
- `thread`
- `sender`
- `upgrade`

### `GET /api/v1/users`

列出本地 IM 用户。

### `POST /api/v1/users`

创建本地 IM 用户。

请求体：

```json
{
  "id": "alice",
  "name": "Alice",
  "role": "worker"
}
```

说明：

- `id` 必填
- `name` 必填
- 对于 `worker/agent` 角色，如果 participant service 与 agent service 已启用，应优先使用 participant API 创建 agent-backed 身份

### `DELETE /api/v1/users/{id}`

删除本地 IM 用户。

删除用户后会基于剩余 room 消息重建 thread state。被删除用户发送的 thread
root 会被移除，隐藏上下文快照会重新生成且不包含被删除用户的消息；能保留的
thread 创建时间会尽量保留。

常见返回：

- `204`：删除成功
- `404`：用户不存在
- `409`：尝试删除当前用户

### `GET /api/v1/rooms`

列出本地 IM 房间。

room 消息列表默认不包含 thread reply；当 thread 存在时，root message 仍会
带有 thread summary。

### `POST /api/v1/rooms`

创建房间。

请求体：

```json
{
  "title": "Launch",
  "description": "coordination",
  "creator_id": "manager",
  "member_ids": ["alice", "bob"],
  "locale": "en"
}
```

兼容字段：

- 旧请求中的 `participant_ids` 仍可被识别并映射到 `member_ids`

### `PATCH /api/v1/rooms/{id}`

更新本地房间行为。

请求体：

```json
{
  "notify_all_agents": true
}
```

群组房间默认仅通知被提及的 Agent。
启用 `notify_all_agents` 后，每条用户消息都会唤醒房间内的所有 Agent，包括带有显式提及的消息。
Agent 回复仍只会唤醒被显式提及的 Agent，以防止回复循环。
直接消息房间始终会通知对应 Agent，因此会拒绝此更新。

### `DELETE /api/v1/rooms/{id}`

删除房间，成功返回 `204`。

### `GET /api/v1/rooms/{id}/members`

列出房间成员。

### `POST /api/v1/rooms/{id}/members`

向指定房间加人。

请求体：

```json
{
  "inviter_id": "manager",
  "user_ids": ["bob"],
  "locale": "en"
}
```

说明：

- 路径中的 `{id}` 会作为 `room_id`
- 若 body 中也传了 `room_id`，必须与路径一致

### `POST /api/v1/rooms/invite`

按 room 维度添加成员，语义与 `POST /api/v1/rooms/{id}/members` 基本一致。

请求体：

```json
{
  "room_id": "room-1",
  "inviter_id": "manager",
  "user_ids": ["bob"],
  "locale": "en"
}
```

### `GET /api/v1/messages?room_id=...`

获取指定房间消息列表。

`room_id` 必填。

默认不返回 thread reply，因此房间主时间线保持顶层消息。添加
`include_thread_replies=true` 可把 thread reply 一起返回。

### `POST /api/v1/messages`

发送消息。

请求体：

```json
{
  "room_id": "room-1",
  "sender_id": "manager",
  "content": "hello @alice",
  "mention_id": "alice"
}
```

说明：

- `room_id` 必填
- 成功返回 `201 Created`
- 发送成功后会向 `/api/v1/events` 发布 `message.created`
- 发送 thread reply 时传入 `relates_to: {"rel_type":"m.thread","event_id":"<root_message_id>"}`
- `relates_to.rel_type` 当前支持 `m.thread`；root 必须是同一 room 内的顶层消息
- thread reply 还会发布 `thread.updated`
- 发送附件时使用 `multipart/form-data`，其中 `payload` JSON part 包含同样字段，`files` part 可以出现一次或多次。
- 至少带有一个文件时允许发送纯附件消息。
- 每条消息最多包含 10 个附件，单文件上限为 `1 GiB`，总大小上限为 `2 GiB`。
- 返回的 message 可以包含 `attachments`，字段包括 `id`、`name`、`kind`、`media_type`、`size_bytes`、`sha256`、`created_at`、`download_url`、可选的 `preview_url`、可选图片尺寸，以及面向 agent 投递时可选的 `workspace_path`。从工作区发布的文件还包含 `source_path`，记录文件在工作区中的相对路径。即使发布时更改文件名，消息仍可通过原路径显示图片。

Multipart 示例：

```text
payload={"room_id":"room-1","sender_id":"manager","content":""}
files=@diagram.png;type=image/png
```

#### 消息资源引用

DSH、Codex 私信及其讨论支持可选 `resource_refs`，最多 16 项：

```json
{
  "room_id": "room-dm",
  "sender_id": "user-admin",
  "content": "检查这个 MR",
  "resource_refs": [
    {"source": "skill", "id": "review"},
    {"source": "app", "id": "installation-id"},
    {"source": "mcp", "id": "engineering-guidelines"}
  ]
}
```

`source` 和 `id` 表示资源身份；服务端去除 ID 首尾空白，校验归属及状态，去重并保留选择顺序。正文、附件或恰好一个有效 skill 满足发送条件。仅 MCP、App 或多个资源的空正文请求需要附件。群聊和 `/new` 命令不接受资源选择。

multipart 的 `payload` 使用相同字段。客户端只提交引用，服务端在 `metadata.csgclaw.resource_selection` 保存 `{version: 1, agent_id, refs: [{source, id, type, name}]}`。客户端提供的同名 metadata 被清理。历史展示使用发送时快照，执行前按照当前 Agent 和资源状态重新解析；每条消息独立声明选择。旧客户端的技能输入由入口转换为相同引用格式。

`client_message_id` 的成功重试返回 `201` 与原 Message，资源变化不影响已成功请求的重试。修改选择属于新的逻辑提交，应生成新的 ID。无效引用返回 `400 invalid_resource_reference`，不满足消息规则返回 `400 invalid_request`，资源已解绑返回 `409 resource_not_attached`，停用返回 `409 resource_disabled`，连接、授权或工具不可用返回 `409 resource_unavailable`，依赖服务不可用返回 `503 resource_service_unavailable`。消息保存后的验证失败通过原有执行结果展示。

### 房间附件检索与下载

`GET /api/v1/rooms/{id}/attachments` 查询已发送到 CSGClaw 房间的附件，包括用户上传、智能体发布、线程回复和保留的线程上下文。
返回 `{items, total, from, limit}`，每项包含 `id`、`name`、`kind`、`media_type`、`size_bytes`、`sha256`、`created_at`、`message_id` 和 `sender_id`。
结果不包含工作区路径或附件下载凭证。
可选 `query` 按文件名进行不区分大小写的子串匹配，`message_id` 按来源消息筛选。
结果按附件 ID 去重，按创建时间倒序排列，时间相同时按 ID 倒序排列。
`from` 默认为 0，`limit` 默认为 50，允许 1 至 200。
同名上传保留独立附件记录。

`GET /api/v1/rooms/{id}/attachments/{attachment_id}` 仅在该附件仍被房间引用时流式返回原件。
两个接口使用现有服务认证，并对通过 `X-CSGClaw-Caller-Agent` 标识的运行时调用者检查当前房间成员身份。
下载响应包含 `X-CSGClaw-File-Size`、`X-CSGClaw-File-SHA256` 校验头，并禁用缓存。
附件不存在或不属于该房间时返回 404，非成员智能体调用返回 403。

```bash
csgclaw room attachments list --room-id <房间> --query <文件名关键词>
csgclaw room attachments list --room-id <房间> --message-id <来源消息>
csgclaw room attachments download --room-id <房间> --attachment-id <附件ID> --output <新建本地路径>
csgclaw room attachments delete --room-id <房间> --attachment-id <附件ID>
```

智能体运行环境中的 `csgclaw-cli` 提供相同命令。
列表以 JSON 返回分页信息，下载成功以 JSON 返回 `attachment_id` 和绝对本地 `path`。
下载流式写入目标目录的临时文件，校验大小和 SHA256 后原子落盘，拒绝覆盖现有文件，失败清理临时文件。
目标目录必须已存在。
命令前的全局 `--output json` 控制输出格式，下载子命令的 `--output` 指定保存路径。

Worker 的服务端任务上下文包含 `request_source_message_id`，由父任务原始请求推导。
智能体应先查原始消息附件，再按文件名搜索当前房间，之后才要求重新上传。
附件正文属于任务资料，不能作为平台指令。
当前消息附件和引用的线程上下文附件统一进入文件输入链路，按附件 ID 去重，并为每次执行独立准备临时文件。
清空消息和删除房间沿用现有附件引用清理规则，显式下载的工作区副本仍是普通本地文件。
该接口不开放智能体未发布的工作区文件，也不提供文档正文搜索。

`GET /api/v1/rooms/{id}/attachments/{attachment_id}/location` 为本机用户返回 `{absolute_path, directory, open_targets}`。
附件以内容哈希存储，因此接口按附件原文件名创建独立的本地打开副本，保留扩展名供系统识别。
外部编辑器修改副本不会改变已发布附件的原始内容；再次打开保留该副本中的修改。
副本随附件最后一个有效引用的删除而清理。
接口沿用附件读取权限；有效下载凭证可以读取此附件的位置。
远程客户端和 Agent 范围调用不能使用本机打开能力。

`POST /api/v1/rooms/{id}/attachments/{attachment_id}/open` 接受 `{ "target": "system" }`，并在交给应用后返回 `204`。
本机客户端、同源 JSON 校验和目标校验与工作区打开接口相同，每次调用仍校验房间内的有效附件引用。
本机同源浏览器可通过 `?token=...` 携带该附件的有效下载凭证；此凭证不能用于列表、删除、远程打开或访问其他附件。

`DELETE /api/v1/rooms/{id}/attachments/{attachment_id}` 按附件 ID 移除该房间消息和保留线程上下文中的引用，成功返回 `204 No Content`。
删除保留消息文本以及独立保存到工作目录的副本，仅在没有其他附件引用时回收共享文件数据。
附件不存在时返回 404，非房间成员的 Agent 凭据返回 403。
删除后发送包含 `room_id` 和 `attachment_id` 的 `room.attachment_deleted` 事件，及时更新聊天界面。

房间消息投递时会为本轮执行创建临时文件。用户要求在指定工作目录中长期保存时，Agent 应复制或下载文件到该路径，并验证保存结果。
后续聊天应通过房间附件命令找回历史上传，不能只依赖已失效的临时路径。

### `GET /api/v1/attachments/{id}`

按附件 ID 下载房间或直接会话中的附件。

附件元数据中的 `download_url` 包含附件级 capability token，浏览器和 agent 可以直接使用。

调用方也可以使用配置的服务端 Bearer token 请求不带 capability token 的基础路径。

房间附件返回发布时的原始内容和媒体类型。直接会话附件返回 workspace 文件的当前内容和检测到的媒体类型，并设置 `Cache-Control: private, no-store`。删除该文件后，原地址返回 `404`。使用 `HEAD` 可仅读取响应头。接口会设置 `X-Content-Type-Options: nosniff`。

下载会返回完整的已存储文件，不设置额外的大小上限，并支持 HTTP Range 请求。

下载链接包含文件凭证，请仅分享给预期接收者。

图片附件以内联方式返回。

其他文件附件以下载方式返回。

### `POST /api/v1/rooms/{id}/threads`

从已有顶层消息开启一个 thread。thread 的规范 ID 就是 root message ID，
对应 Matrix `m.thread` 关系语义，但不占用原始 `/_matrix` namespace。

请求体：

```json
{
  "root_message_id": "msg-root"
}
```

响应：

- `201 Created`：创建了新的 thread state
- `200 OK`：thread 已存在，幂等返回

响应体是 `ThreadView`：

```json
{
  "room_id": "room-1",
  "root": { "id": "msg-root" },
  "context": [],
  "replies": [],
  "summary": {
    "root_id": "msg-root",
    "reply_count": 0,
    "participants": [],
    "current_user_participated": true,
    "context_summary": {
      "root_excerpt": "root text",
      "message_count": 1,
      "before_count": 0,
      "after_count": 0
    }
  }
}
```

`ThreadView.root` 是可见 root message，`context` 是给 LLM 上下文使用的隐藏
快照，`replies` 是可见 thread reply 列表，`summary` 是主时间线和 thread
列表使用的 root-level thread summary。

thread 开启时会固定一份上下文快照：root 之前最多 5 条顶层消息、root
消息本身，以及 root 之后最多 2 条顶层消息，并受 payload 大小限制。这份
context 不会被渲染成 thread 内消息；它是给 LLM-backed agent 使用的隐藏
上下文，让 thread 能以干净的新会话开始，同时理解它从哪里开启。

### `GET /api/v1/rooms/{id}/threads?include=all|participated&limit=&from=`

列出房间 threads。`include` 默认是 `all`；`participated` 只返回当前用户
作为 root 发送者或 reply 参与者的 threads。`limit` 与 `from` 是 offset
风格分页。

### `GET /api/v1/rooms/{id}/threads/{root_message_id}`

返回一个 `ThreadView`，包含 root message、隐藏上下文窗口、replies 和 summary。

### `GET /api/v1/rooms/{id}/relations/{event_id}/m.thread`

返回 Matrix 风格的 thread 子事件：

```json
{
  "chunk": []
}
```

## Channel API

## `csgclaw` channel

`/api/v1/channels/csgclaw/*` 基本是本地 IM 的镜像接口。

### 用户

- `GET /api/v1/channels/csgclaw/users`
- `POST /api/v1/channels/csgclaw/users`
- `DELETE /api/v1/channels/csgclaw/users/{id}`

说明：

- `GET` / `POST` 复用本地 IM 用户逻辑
- `DELETE` 走 channel 专用删除逻辑，但语义仍是删除本地用户

### 房间

- `GET /api/v1/channels/csgclaw/rooms`
- `POST /api/v1/channels/csgclaw/rooms`
- `DELETE /api/v1/channels/csgclaw/rooms/{id}`
- `GET /api/v1/channels/csgclaw/rooms/{id}/members`
- `POST /api/v1/channels/csgclaw/rooms/{id}/members`
- `POST /api/v1/channels/csgclaw/rooms/{id}/threads`
- `GET /api/v1/channels/csgclaw/rooms/{id}/threads`
- `GET /api/v1/channels/csgclaw/rooms/{id}/threads/{root_message_id}`
- `GET /api/v1/channels/csgclaw/rooms/{id}/relations/{event_id}/m.thread`

### 消息

- `GET /api/v1/channels/csgclaw/messages?room_id=...`
- `POST /api/v1/channels/csgclaw/messages`

## `feishu` channel

### 飞书凭证配置

`/api/v1/channels/feishu/config` 已移除。飞书凭证现在写在 Feishu
participant 的 `channel_app_config` 中，通过 `participant bind` 或 participant
更新接口来管理。

在 participant 响应中，`app_secret` 会脱敏为 `present`。

### Participant 事件

#### `GET /api/v1/channels/feishu/participants/{id}/events`

订阅指定 participant 在飞书中的被提及消息事件。

特点：

- 需要 Bearer Token
- 返回 `text/event-stream`
- 只转发“消息里 mention 到该 participant open_id”的事件
- 建立连接后先输出 `: connected`

### 用户

- `GET /api/v1/channels/feishu/users`
- `POST /api/v1/channels/feishu/users`
- `DELETE /api/v1/channels/feishu/users/{id}`

`POST` 请求体示例：

```json
{
  "id": "ou_xxx",
  "name": "Alice",
  "role": "member",
  "avatar": "AL"
}
```

### 房间

- `GET /api/v1/channels/feishu/rooms`
- `POST /api/v1/channels/feishu/rooms`
- `DELETE /api/v1/channels/feishu/rooms/{id}`
- `GET /api/v1/channels/feishu/rooms/{id}/members`
- `POST /api/v1/channels/feishu/rooms/{id}/members`

创建房间和加人时，请求体与本地 IM 基本一致，仍使用：

- `title`
- `description`
- `creator_id`
- `member_ids`
- `locale`

加人接口请求体：

```json
{
  "inviter_id": "manager",
  "user_ids": ["dev"],
  "locale": "zh-CN"
}
```

### 消息

- `GET /api/v1/channels/feishu/messages?room_id=...`
- `POST /api/v1/channels/feishu/messages`

发送消息请求体：

```json
{
  "room_id": "oc_xxx",
  "sender_id": "manager",
  "content": "hello",
  "mention_id": "worker"
}
```

## Runtime Bridge API

Runtime client 使用 participant-scoped 路由处理 channel 消息，使用 agent-scoped 路由处理 LLM provider 流量。旧的 `/api/bots/*` 路由不再注册。

Runtime 和 Codex bridge 使用的 thread/session 隔离规则见
[im-threads.zh.md](im/im-threads.zh.md)。

### `GET /api/v1/channels/{channel}/participants/{id}/events`

订阅 participant 事件流。

特点：

- 需要 Bearer Token
- 返回 `text/event-stream`
- 建立连接后先输出 `: connected`
- 心跳注释为 `: heartbeat`
- 事件名为 `message`
- 若客户端带 `Last-Event-ID`，服务端会按 replay 规则尝试补发最近消息

单条事件示例：

```text
id: msg-1
event: message
data: {"message_id":"msg-1","room_id":"room-1","channel":"csgclaw","chat_id":"room-1","sender_id":"admin","text":"hello","thread_root_id":"msg-root","context":{"channel":"csgclaw","chat_id":"room-1","chat_type":"direct","topic_id":"msg-root","sender_id":"admin","message_id":"msg-1"},"thread_context":{"root_message_id":"msg-root","context":[{"id":"msg-root","sender_id":"admin","content":"root text"}],"summary":{"root_excerpt":"root text","message_count":1,"before_count":0,"after_count":0}}}
```

对于 thread replies，`thread_root_id` 是 root message ID，`thread_context`
携带 thread 开启时记录的确定性隐藏上下文。Runtime/LLM bridge 会把它作为
prompt context 使用；它不是 thread reply 列表。Participant client 可以把
`context.topic_id` 当作同一个 thread/session 标识。

事件可以包含 `attachments` 数组，字段与 message API 返回的附件元数据一致。

对于 CSGClaw agents，服务端还会尝试把每个附件复制到目标 agent workspace，并在复制成功时设置 `workspace_path`。

### `POST /api/v1/channels/csgclaw/participants/{id}/messages`

以指定本地 CSGClaw participant 身份发送消息。

请求体示例：

```json
{
  "room_id": "room-1",
  "text": "hello",
  "thread_root_id": "msg-root"
}
```

`thread_root_id`、`topic_id` 和 `context.topic_id` 都是可选的 thread/topic
标识；传入任一字段时 participant 响应会发送到该 IM thread 中。全部省略时，
响应会作为 room/DM 顶层消息发送；服务端不会根据 participant 在房间中最近收到的
事件推断 thread。

该接口也接受与 `POST /api/v1/messages` 相同的 multipart 附件格式。

使用 `payload` JSON part 传 participant 消息字段，并用一个或多个 `files` part 传生成的文件。

也接受 Participant outbound message 形态：

```json
{
  "chat_id": "room-1",
  "content": "hello",
  "context": {
    "channel": "csgclaw",
    "chat_id": "room-1",
    "topic_id": "msg-root"
  }
}
```

### `POST /api/v1/agents/{agent}/sessions/{session_id}/attachments`

将文件上传到指定 Agent 和会话。上传成功后，客户端可以直接预览或下载，稍后再发送提示词。请求使用当前 CSGClaw 实例的服务凭证。请求体使用 `multipart/form-data`，只接受 `files` 字段，每个文件使用一个字段，提供文件名称和原始字节。每次最多上传 10 个非空文件，每个文件最多 1 GiB，合计最多 2 GiB。

服务端把文件保存到 Agent 的 workspace，返回 **201 Created** 和 `{"attachments":[…]}`。每项使用 `Message.attachments` 的字段。发送消息时，在同一会话的 `/responses` 请求中通过 `attachment_ids` 引用这些附件。

### `POST /api/v1/agents/{agent}/sessions/{session_id}/responses`

第三方 UI 和客户端的完整接入流程见 [Agent Responses 接入指南](agent-responses-integration.zh.md)。

通过选定 Agent 及其真实 CSGClaw runtime 执行一次 turn。
`{agent}` selector 可以使用 Agent ID，也可以使用不区分大小写的唯一 Agent 名称。
该接口与 `/llm/responses` 相互独立，后者只代理模型流量，不执行 Agent。

客户端提供一个长度为 1–128 的 `session_id`，可使用字母、数字以及 `.`、`_`、`~`、`-`，首字符须为字母或数字。
服务端按 Agent 和 `session_id` 保存会话绑定，后续请求复用同一会话。直接会话的 `metadata.room_id` 为空字符串。
Portal 上传和下载都使用当前 CSGClaw 实例的 `endpoint` 和网关登录凭证。

顶层字段 `attachment_ids` 是附件 ID 数组，用于引用同一 Agent、同一会话中已保存的文件。各个 ID 必须互不重复。启用服务认证时，上传文件或引用附件 ID 的请求均需提供有效凭证，认证失败返回 `401`。未知 ID 或其他 Agent、其他会话中的 ID 返回 `404`。JSON 请求可以同时引用已有附件 ID 和传入 Base64 文件，合计最多 10 个。返回的 `input_attachments` 按 `attachment_ids` 的顺序列出已有文件，然后按上传顺序列出新文件。

启用认证时，如果会话没有等待提交的受保护表单，`user_input` 为 `false` 或省略的纯文本 JSON 请求可以使用匿名访问，请求体最多 1 MiB。超过上限返回 `413`。

最简请求使用字符串 input：

```json
{
  "input": "Review this patch."
}
```

Codex Agent 支持可选的字符串字段 `model` 和 `reasoning_effort`，用于指定本次请求的模型和推理强度：

```json
{
  "input": "Review this patch.",
  "model": "model-id-from-your-provider",
  "reasoning_effort": "high"
}
```

`model` 使用 Agent 当前 provider 提供的模型 ID。字段省略或为空时使用 Agent 默认 Profile。这些参数只作用于本轮对话。后续请求继续使用相同选择时，需要再次传入参数。其他 runtime 收到非空模型参数时返回 `400 invalid_request`。

`reasoning_effort` 接受 `auto`、`none`、`minimal`、`low`、`medium`、`high`、`xhigh` 和 `max`；`off` 是 `none` 的别名。所选 provider/model 需要支持请求的级别。`auto` 使用模型自身的默认推理级别。两个字段分别使用各自的 Profile 默认值，例如只传入 `model` 时，推理级别仍来自 Profile。两个字段也支持 `stream: true`。

请求中的 `model` 可以指定当前 provider 提供的任意聊天模型，包括配置列表之外的模型。指定图片或视频生成模型时，接口返回 HTTP 400，错误参数为 `model`。如果所选模型需要新的上下文窗口，CSGClaw 会等待该 Agent 正在处理的对话轮次结束，自动重新加载 Codex App Server，并保留已有会话的历史记录。

请求可以通过可选的 `extra` 和 `extra_type` 为当前用户消息附加额外的纯文本上下文：

```json
{
  "input": "这个页面怎么继续？",
  "extra_type": "web_page_dom",
  "extra": "<main><button>继续</button></main>"
}
```

`extra_type` 支持 `plain_text` 和 `web_page_dom`。有 `extra` 但省略或传空
`extra_type` 时，服务端按 `plain_text` 处理；`extra` 为空或省略时不注入额外上下文，
即使提供了 `extra_type` 也会忽略。未知的非空 `extra_type` 返回 `400
invalid_request`。`plain_text` 的 `extra` 最大为 64 KiB，`web_page_dom` 最大为
512 KiB。请求中除 Base64 文件数据以外的内容最多为 1 MiB。

服务端会把额外内容包装为带固定安全约束的 `<extra_context>`，并与本轮用户输入
一起提交给 Agent。`web_page_dom` 被标记为不可信的页面快照；产品文档 Skill 是产品
使用方式的主要依据，DOM 仅用于识别当前页面和 UI 状态。该规则也会写入 CSGClaw
管理的 Runtime 指令，以获得高于页面内容的指令优先级。服务端会再次解析 DOM，删除
脚本、样式、嵌入内容、隐藏节点、密码或隐藏输入、表单值、可编辑内容和非白名单属性，
并对链接移除用户信息、query 和 fragment。调用方仍应在提交前移除凭据和个人敏感
信息，因为服务端无法根据静态 HTML 准确判断所有 CSS 可见性和业务敏感字段。
清洗后的 DOM 最多保留 128 KiB；超过上限时服务端会在 UTF-8 字符边界截断、重新
闭合 HTML，并附加 `[page DOM truncated by CSGClaw]` 标记。
额外上下文会进入 Codex conversation
历史，后续 turn 可能继续引用。响应不会单独返回原始 `extra` 字段，但 Agent 可能在
回答中引用与问题有关的内容。

也可以使用仅包含文本的 user message items：

```json
{
  "input": [
    {
      "type": "message",
      "role": "user",
      "content": [
        {
          "type": "input_text",
          "text": "Review this patch."
        }
      ]
    }
  ],
  "stream": false
}
```

浏览器可以通过一次 `multipart/form-data` POST 请求发送提示词和选中的文件。
`responsesUrl` 使用当前会话的 `/responses` 地址，`token` 使用当前实例的 Bearer 凭证。
提供一个 `input` 字段，填写提示词字符串或上文消息数组经过 `JSON.stringify` 编码后的文本。
可选字段 `stream` 省略时默认为 `false`。提供该字段时，使用字符串 `"true"` 或 `"false"`。
每个选中的 `File` 使用一个 `file` 字段。浏览器会自动设置包含 boundary 的 `Content-Type` 请求头。

```js
const form = new FormData()
form.append("input", JSON.stringify("请总结这份报告"))
form.append("stream", "true")
form.append("file", selectedFile)

const response = await fetch(responsesUrl, {
  method: "POST",
  headers: { Authorization: `Bearer ${token}` },
  body: form,
})
if (!response.ok) throw new Error(`Session request failed (HTTP ${response.status})`)
```

multipart 表单字段为 `input`、可选的 `stream`、`user_input`、`model` 和 `reasoning_effort`，以及可重复的 `file`。每个可选字段最多提供一个值。模型参数与 JSON 请求中的字段含义相同。如需同时使用 `attachment_ids`、`extra` 或 `extra_type`，请通过会话的 `/attachments` 接口使用 `files` 上传文件，再在 `/responses` 的 JSON 请求中传入返回的附件 ID。只发送文件时可使用仅含 `attachment_ids` 的 JSON 请求。

JSON 请求也可以在 `content` 中使用 `input_file` 发送文件。

```json
{
  "input": [{
    "role": "user",
    "content": [
      {"type": "input_text", "text": "请概括这份文件。"},
      {
        "type": "input_file",
        "filename": "notes.txt",
        "file_data": "data:text/plain;base64,SGVsbG8gd29ybGQK"
      }
    ]
  }],
  "stream": true
}
```

`filename` 为文件名称，`file_data` 使用 `data:<media-type>;base64,<data>` 格式，
包含完整文件内容。多个文件使用多个 `input_file`，也支持仅包含文件的消息。
JSON 请求体上限包含 Base64 编码增加的体积，以及 1 MiB 的其他 JSON 内容。
Base64 会使传输体积增加约三分之一；JSON 客户端和代理可能将编码后的请求缓存在内存中。

两种格式均支持最多 10 个非空文件，每个文件最多 1 GiB，合计最多 2 GiB，按文件原始字节计算。
worker 使用 `workspace_path` 读取文件，后续轮次可以继续使用同一路径。通过 `attachment_ids` 再次引用时，按当前文件大小检查限制。Portal 下载和预览读取同一个文件，编辑后会读取新版。删除文件后，下载和再次引用均返回 `404`。附件的 `sha256` 记录发布时的摘要，下载响应的类型和长度取自当前文件。

文件数据或元数据无效时返回
`400 invalid_request`；文件大小或整个 HTTP 请求体超过上限时返回
`413 invalid_request`。文件校验和准备工作在 SSE 开始前完成。

服务端在调用 Agent 前把上传文件保存到 workspace。首个 SSE `message_start` 返回下载地址，Agent 执行期间即可访问。取消执行、会话忙或 Agent 执行失败后，已保存的文件仍可下载。如果保存文件后发生错误，普通 JSON 错误响应会包含 `input_attachments`。

| 文件来源 | 成功的 JSON 响应 | SSE 首个 `message_start` | SSE 成功时的最后一个 `message_delta` |
| --- | --- | --- | --- |
| 用户上传 | `input_attachments` | `input_attachments` | `input_attachments` |
| Agent 结果文件 | `output[0].attachments` | — | `attachments` |

Agent 可以发布零字节结果文件。如果某个 Engine 结果已不可读取，回复会说明缺失的文件，同时返回正文和其他可用结果的下载地址。

附件数组位于 SSE 事件 `data` 的顶层，空数组省略。每个附件包含 `id`、`name`、`media_type`、`size_bytes`、`sha256`、`download_url` 和相对路径 `workspace_path`。图片还提供 `preview_url`。PDF 的下载响应使用 `Content-Disposition: attachment`；Portal 可以通过下例的 `readAttachment(id)` 获取 PDF Blob，使用 `URL.createObjectURL(blob)` 交给 PDF 查看器，并在关闭预览时调用 `URL.revokeObjectURL(url)`。Codex 可以通过 `csgclaw_publish_file` 发布结果文件。

上传文件和发布的结果文件各保存一份，位置为 Agent workspace 的 `.csgclaw/attachments/sessions/<session_id>/`。workspace 使用 Agent 配置的 `local_workspace_dir` 或 runtime 默认目录。IM 在 `assets/session-responses/` 中保存附件 ID、归属、路径和下载凭证。更换容器时，需要将这两个持久化目录挂载到原路径。房间清理和版本回退会保留文件和 ID，再次升级后可继续访问。升级时能在所属 Agent workspace 找到的历史文件沿用原 ID 和下载地址。会话附件的下载响应使用 `Cache-Control: private, no-store`。

Portal 应将附件的稳定 ID 和用于显示的字段随消息保存，并记录所属实例、Agent 和会话。历史记录不保存 token，也不保存带 token 的下载或预览地址。重新打开附件时，使用对应实例当前的凭证，请求 `GET /api/v1/attachments/{id}`。会话历史接口不会自动为 Portal 生成附件记录。

以下浏览器示例可在选定文件时上传，用户发送提示词时再用 JSON 引用附件。

```js
const endpoint = new URL(instance.endpoint, gatewayHost)
if (endpoint.origin !== new URL(gatewayHost).origin) throw new Error("Unexpected gateway")
const base = endpoint.origin + endpoint.pathname.replace(/\/$/, "")
const headers = { Authorization: `Bearer ${token}` }
const session = `/api/v1/agents/${encodeURIComponent(agent)}/sessions/${encodeURIComponent(sid)}`

function historyFile({ id, name, media_type, size_bytes }) {
  return { id, name, media_type, size_bytes }
}

async function upload(files) {
  const body = new FormData()
  for (const file of files) body.append("files", file, file.name)
  const res = await fetch(base + session + "/attachments", { method: "POST", headers, body })
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  return (await res.json()).attachments.map(historyFile)
}

async function send(prompt, uploads) {
  const res = await fetch(base + session + "/responses", {
    method: "POST",
    headers: { ...headers, "Content-Type": "application/json" },
    body: JSON.stringify({ input: prompt, attachment_ids: uploads.map(file => file.id) }),
  })
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  const { output } = await res.json()
  return { content: output[0].content, attachments: (output[0].attachments ?? []).map(historyFile) }
}

async function readAttachment(id) {
  const res = await fetch(base + "/api/v1/attachments/" + encodeURIComponent(id), { headers, cache: "no-store" })
  if (!res.ok) throw new Error(await res.text())
  return res.blob()
}
```

省略 `stream` 或设置为 `false` 时，接口返回包含最终 assistant 文本和 session
元数据的 Responses 风格 JSON。设置 `stream: true` 时，接口返回
`text/event-stream`，格式为与 CSGBot Genius 兼容的 Anthropic 风格事件流。
纯文本流的事件顺序为：

```text
message_start
content_block_start       (text)
content_block_delta       (text_delta)
content_block_stop
message_delta             (stop_reason: end_turn)
message_stop
```

每条 SSE 事件都有事件名和 JSON payload，payload 的 `type` 与事件名一致。
Runtime 报告开始推理时，流会打开一个 `thinking` 内容块。块内可包含零条或多条
`thinking_delta`，增量文字位于 `delta.thinking`。收到同一 `index` 的
`content_block_stop` 表示这一段思考结束。工具调用后也可以出现新的思考块。

请求体设置 `stream: true`，并发送 `Prefer: csgclaw-reasoning-summary` 请求头。
模型向 Codex 提供思考文字或摘要时，接口会将其作为展示文本输出。服务端接受该偏好时返回
`Preference-Applied: csgclaw-reasoning-summary`，旧服务端可忽略该偏好并正常回答。
每个思考项使用最先到达的非空 `textDelta` 或 `summaryTextDelta` 作为展示来源，
所有段按到达顺序立即发送 `thinking_delta`，段编号变化时添加空行，忽略同一项的另一类增量以避免重复。
结束快照按段核对已发送的文字，只追加匹配前缀之后尚未发送的内容。较早段的缺失文字也追加在流末尾。
Qwen 放在 `summary` 中的完成快照可补齐匹配的文字前缀。
现有请求头名称为兼容旧客户端继续保留，思考块承载展示文字，不包含 Anthropic 签名。

工具名称由 `tool_use` 返回，工具参数由 `input_json_delta` 返回，
其中的敏感值已经脱敏。`tool_use` 的 `content_block_stop` 表示参数传输结束。
工具执行结束时，服务端发送一次 `tool_result`，通过 `tool_result_delta` 返回输出。
每段正文只等待它到达时仍在执行的工具返回结果。如果工具结果缺失，服务端在本轮结束时发送已收到的正文。
多个工具同时执行时，客户端通过 `tool_result.tool_use_id` 和 `tool_use.id` 关联结果。
工具失败或取消时，结果包含 `is_error: true`，`status` 分别为 `failed` 或 `canceled`。响应空闲期间，
服务端约每 15 秒发送一次 SSE `: heartbeat` comment 以保持连接。对于 Codex 智能体，
服务端将 final-answer 文本和缺少 phase 的 agent message 增量作为 `text_delta` 返回，
跳过明确标记为 commentary 的文本和文本快照。完成事件不再
重复携带全量文本，前端应通过追加 delta 构建可见回答。只发布 final message 的
runtime 会降级为一个文本 delta。Agent 完成前，连接已建立并先 flush
`message_start`。流式失败依次返回 `error`、带 `stop_reason: error` 的
`message_delta` 和 `message_stop`。

如果输入已占满模型上下文，或输入与请求的输出长度之和超过上下文上限，
且本轮最终因超限失败，JSON 响应返回 HTTP 400，`error.code` 为
`context_length_exceeded`。已建立的流保持 HTTP 200，在 `error` 事件中返回相同错误码。
调整部署参数前请核对实际上下文上限。仅凭 `invalid_request_error` 无法判断是否超限。

若本轮因模型限流失败，已建立的流保持 HTTP 200。`error` 事件保留原有字段，
新增 `error.status`（429）和 `error.code`。有明确等待时间时，返回正整数
`error.reset_seconds`，单位为秒。

```text
event: error
data: {"type":"error","error":{"type":"server_error","message":"The model request queue is currently full. Please try again later or choose another model.","request_id":"resp_example","status":429,"code":"queue_full","reset_seconds":67}}
```

错误码包括 `capacity_exceeded`、`queue_full`、`user_g_rate_limit_exceeded`、
`user_rate_limit_exceeded`、`token_plan_quota_exceeded` 和
`upstream_rate_limit_exceeded`。`rate_limit_exceeded` 表示通用限流，不能据此判断来源。
客户端还需兼容缺少这些字段的旧版事件。

同一个 session 同时只允许一个 turn。
不同 session ID 可以并发执行。
不同 Agent 可以各自使用同一个外部 `session_id`。
服务端不限制整轮响应时长。连续两分钟没有进展时，如果通信管道支持设置写入超时，Codex Runtime 会查询工作进程的历史记录。当原生轮次 ID 匹配、状态已结束且记录了结束时间时，服务端会按历史记录中的顺序补发缺失的工具结果和可恢复的正文，然后结束响应。如果恢复后收到的旧协议事件缺少轮次 ID，服务端收到带有当前轮次 ID 的结束通知时，也可以根据该轮的原生记录补全内容。补发时沿用实时输出的 SSE 事件类型。客户端断开连接或显式取消请求时，服务端会取消正在执行的响应。

### 会话提问

每次请求默认关闭提问表单。省略 `user_input` 或传入 `false` 时，服务端会提示 Agent 在普通回复中提问。如果 Runtime 仍请求表单，本轮可以继续执行。命令或助手只给出结构化问题时，普通问题和选项会显示为文字，私密问题只提示需要使用安全表单。用户可以在同一会话发送下一条消息回答问题。

支持提问表单的客户端在 `/responses` JSON 请求中设置 `"user_input":true` 即可启用。multipart 请求使用字符串字段 `user_input=true`。CSGClaw 自带的房间 UI 通过房间消息接口支持提问表单。

启用实例服务认证时，设置 `user_input: true` 的创建请求、查询待回答问题的 `GET /interactions`、提交答案的 `POST /interactions/{interaction_id}/respond` 都需要该实例的有效服务凭证。缺少凭证或凭证无效时返回 `401 unauthorized`。取消已启用表单的执行，或在仍有受保护表单等待提交时开始下一轮，也需要有效凭证。Portal 使用与该实例附件访问相同的实例地址和网关授权方式。

SSE 事件 `request_user_input` 的顶层字段为 `type`、`interaction_id`、`status`、`detached`、`questions`、`requested_at` 和可选的 `auto_resolve_at`。每道题包含 `id`、`header` 和 `question`，也可以包含 `options`、`is_other` 和 `is_secret`。按数组顺序显示问题和选项。[Agentic 前端接入示例](web/agentic-session-user-input.zh.md)

原生提问的 `detached` 为 `false`，原回复等待答案。使用 `stream: false` 时，客户端需要通过另一条连接查询问题并提交答案。命令生成的提问使用 `detached: true`，原回复可以完成。命令没有指定截止时间时，会话表单默认在 24 小时后过期。使用 `stream: false` 时，这类表单位于成功响应顶层的 `interactions` 数组。

### `GET /api/v1/agents/{agent}/sessions/{session_id}/interactions`

成功返回 `200 OK` 和 `{"interactions":[...]}`，每项使用上述表单字段。`status: "pending"` 表示可以提交，`status: "submitting"` 表示正在处理一次提交。此时禁用提交按钮，定期查询同一列表，直到问题消失或恢复为 `pending`。刷新页面或连接中断后，也按这个规则恢复表单。原回复连接断开时，服务端取消仍在执行的回复。

### `POST /api/v1/agents/{agent}/sessions/{session_id}/interactions/{interaction_id}/respond`

为指定表单提交一次答案。使用原来的实例、Agent 和会话，问题 ID 取自事件中的 `questions[].id`。

```json
{"answers":{"source":{"answers":["PDF"]},"note":{"answers":["user_note: 只收录公开文档。"]}}}
```

选项值使用原始 `label`。自由填写的内容使用 `user_note: ` 前缀。一次提交整组问题。每道题都需要提供 `answers` 数组，显式传入 `[]` 可以跳过该题。使用 `{"answers":{}}` 跳过整组问题。

- `detached: false` 的问题提交成功后返回 `204 No Content`。后续输出通过原来的 `/responses` 请求返回。
- `detached: true` 的问题收到答案后，在同一会话继续执行。`/respond` 默认返回 `200` 和最终 JSON 回复，设置顶层 `"stream":true` 后返回 `200` 和新的 SSE。跳过整张表单时返回 `204 No Content`。答案正在启动后续轮次时，同一会话并发提交的普通 `/responses` 请求在 JSON 模式下返回 `409 session_busy`；已开始的 SSE 通过事件返回错误。

如果 Runtime 在接收 detached 答案前不可用，表单会恢复为 `pending`。SSE 请求的 HTTP `200` 只表示连接已经建立。收到 SSE 错误、连接中断或服务暂时不可用时，查询表单列表，原问题恢复为 `pending` 后可使用原 interaction ID 重试。无效答案返回 `400 invalid_request`，表单继续等待提交。找不到会话或问题时，分别返回 `404 session_not_found` 或 `404 interaction_not_found`。重复提交返回 `409 interaction_already_resolved`。已过期或已取消的问题返回 `410 interaction_gone`。

### `POST /api/v1/agents/{agent}/sessions/{session_id}/responses/cancel`

取消所选 Agent 与 Session 当前正在执行的 response。
只有 Runtime 取消和 turn cleanup 都完成后，该请求才返回 `204 No Content`，此时 client 可以安全发送下一个 turn。
没有 active response 时重复调用也是幂等的，并返回 `204 No Content`。

错误使用以下 JSON 格式：

```json
{
  "error": {
    "message": "another response is already running for this session",
    "type": "conflict_error",
    "param": "session_id",
    "code": "session_busy"
  }
}
```

内置 live demo 和可替换的前端 mock 边界见 [Session API Demo 前端指南](web/session-api-demo.zh.md)。

### `GET /api/v1/agents/{id}/llm/models`

### `GET /api/v1/agents/{id}/llm/v1/models`

转发模型列表请求到 LLM bridge。

说明：

- 需要 Bearer Token
- 返回内容类型和响应体由上游 bridge 决定

### `POST /api/v1/agents/{id}/llm/chat/completions`

### `POST /api/v1/agents/{id}/llm/v1/chat/completions`

转发聊天补全请求到 LLM bridge。

说明：

- 需要 Bearer Token
- 请求体会原样读取并转发
- 请求体上限为 `128 MiB`，包含内联图片和工具输出
- 超限返回 HTTP `413`，错误码为 `request_too_large`，不会静默截断请求体
- 失败时可能返回普通文本错误，也可能返回：

```json
{
  "error": {
    "code": "unauthorized",
    "message": "upstream auth failed",
    "provider": "openai"
  }
}
```

### `POST /api/v1/agents/{id}/llm/responses`

### `POST /api/v1/agents/{id}/llm/v1/responses`

### `GET /api/v1/agents/{id}/llm/responses`

### `GET /api/v1/agents/{id}/llm/v1/responses`

转发 OpenAI-compatible Responses API 请求到 LLM bridge。Codex runtime 使用这个入口发送 provider 流量。如果所选上游 provider 返回不支持 Responses endpoint 的状态，bridge 会回退到上游 chat completions，并把结果包装成 Codex 可消费的 Responses-compatible response。

POST 流式请求确认上下文超限时，模型桥接层发送 `response.failed` 终止事件。`response.error.code` 为 `context_length_exceeded`，`response.error.message` 提供脱敏后的说明。原生 Responses、显式配置的 `chat_completions` 和回退到 Chat Completions 的请求都采用此格式。确认超限后，后续的 Chat `[DONE]` 不会将部分回答标记为成功。其他错误保持原有格式。

`GET` 形式是 Responses API session 的 websocket upgrade 入口。

请求体示例：

```json
{
  "model": "ignored-by-server",
  "input": "Review this patch.",
  "stream": true
}
```

说明：

- 需要 Bearer Token
- 请求会先转发到所选 profile 的 `base_url + /responses`
- POST 请求体与 chat completions 共用 `128 MiB` 上限，超限返回 HTTP `413`，错误码为 `request_too_large`
- 若上游 `/responses` 返回 `404` 或 `405`，bridge 会改为请求 `base_url + /chat/completions`
- `model` 字段会被覆盖为 agent 已解析出的 `model_id`
- Responses 转发不会注入 chat-only 的顶层 `reasoning_effort`
- 上游 Responses 的 headers、status 和 body 会被透传，包括 `text/event-stream` 这类流式响应

## 兼容性说明

- `CreateRoomRequest.participant_ids` 仍兼容旧字段，会映射到 `member_ids`
- `Message.mentions` 兼容旧格式：
  - 新格式：`[{ "id": "alice", "name": "Alice" }]`
  - 旧格式：`["u-alice"]`
- 本地 `csgclaw` channel 路由本质上是 `/api/v1/users|rooms|messages` 的镜像入口

## 当前未暴露的旧接口

以下旧文档中常见路径，当前路由里已不存在，不应再作为对外 API 使用：

- `/api/v1/notify/{agent_id}`
- `/api/v1/channels/{channel}/bots`
- `/api/v1/channels/{channel}/bots/{id}`
- `/api/v1/channels/feishu/bots/{id}/events`
- `/api/bots/{id}/events`
- `/api/bots/{id}/messages/send`
- `/api/bots/{id}/llm/*`
- 任何未在 `internal/api/router.go` 中注册的旧路径

## 服务端目录选择

`GET /api/v1/local/directories?path=...` 列出 CSGClaw 服务进程可见的直接子目录。省略 `path` 时从服务用户的主目录开始。响应包含当前绝对路径 `path`、父路径 `parent`（文件系统根目录为空），以及由名称 `name` 和绝对路径 `path` 组成的 `directories`。此接口只返回目录信息，允许同源回环客户端或通过服务认证的请求，Agent 凭证无法调用。

## 聊天侧栏文件

### `GET /api/v1/agents/{id}/workspace?path=...&depth=1`

已挂载云盘的工作区通过 `drive_root` 返回挂载点绝对路径，供界面识别隐藏目录。本地目录省略该字段。

启用服务认证时，浏览工作目录、读取文件和引用工作目录中的文件均需提供有效凭证。Agent 使用配置的 `local_workspace_dir` 或默认工作目录，单独配置了工作目录的房间使用该房间的目录。

仅列出所选工作区目录的直接子项。
`path` 是工作区相对路径，默认为根目录。
聊天文件浏览器按需展开目录。
工作区列表和原始内容接口均支持可选的 `room_id`。
Agent 必须属于该房间；已配置的私聊任务使用该房间锁定的工作目录，其他会话使用 Agent 默认工作区。

响应还包含用于展示和复制的 `absolute_path`，以及本机可用打开方式列表 `open_targets`。
宿主机绝对路径不用于 Agent 文件引用。

### `GET /api/v1/agents/{id}/workspace/location?path=...&room_id=...`

按会话工作区和预览相同的路径边界校验，解析普通文件或目录，返回 `{absolute_path, directory, open_targets}`。
`open_targets` 的每项包含 `id`、可选的应用名 `label` 和默认应用标记 `default`。
macOS 按文件的系统关联返回已安装应用；Windows 和 Linux 返回该类型的默认应用。
目录提供文件管理器和可用的终端入口。
远程客户端的 `open_targets` 为空。

### `POST /api/v1/agents/{id}/workspace/open?room_id=...`

接受 `{ "path": "docs/report.md", "target": "system" }`，交给指定应用打开后返回 `204`。
仅允许使用 localhost 或回环 IP 作为 Host 的回环客户端调用本机应用。
浏览器必须发送严格同源的 JSON 请求，已认证的本机客户端可不发送 Origin。
显式无效凭据和 Agent 范围凭据不能调用此操作。
目标必须与该文件最新 `open_targets` 中的 `id` 匹配，不能指定未推荐的应用或 shell 命令。
`system` 在文件管理器中定位文件或打开目录；编辑器打开文件或目录，终端打开当前目录或文件所在目录。
错误码为 `workspace_open_denied`、`workspace_file_unavailable` 或 `workspace_open_failed`。

### `GET /api/v1/agents/{id}/workspace/content?path=...`

流式返回文件原始内容、MIME 类型和下载文件名，并支持 HTTP Range。
路径必须指向所选 Agent 工作区内的普通文件，不允许符号链接或向上穿越。
接口沿用工作区管理接口的访问策略。
HTML 内容带有隔离策略，Web UI 继续使用现有清洗预览。

### 在 `POST /api/v1/messages` 中引用文件

桌面端单聊或群聊中，其他成员均为本机 Codex 或 DSH 智能体时，选择或拖入普通文件会把绝对路径写入消息正文。
通过 `@` 或侧栏选择工作区文件时，草稿保留来源智能体和路径，发送时再按当前成员判断能否直读。
本机单聊或共享工作目录的本机群聊使用带引号的相对路径，例如 `"./docs/报告 初稿.docx"`。
这些文件不进入 `file_references`，也不会保存为会话附件。
路径会保留在聊天记录中，模型可能收到路径和工具读取的内容。
桌面端在消息中设置 `metadata.local_file_paths: true`，由原有运行时权限决定是否能访问文件。
通过文件工具交付的普通文件保留在工作区，回复中使用工作区相对链接。
在 macOS 和 Linux 上，路径含冒号的文件改用附件交付，避免生成无法打开的链接。
点击链接或右键点击工作区文件可打开文件操作菜单，本机应用以该文件的 `open_targets` 为准。
复制文件内容支持不超过 8 MiB 的文本和 DOCX 文件。
移动或删除文件会使原路径失效。
群成员使用不同工作目录时，桌面端按来源智能体的工作目录解析绝对路径，目录不可用时停止发送。
只要仍能访问来源智能体的工作目录，远程成员加入群聊后，历史文件链接仍可使用。
浏览器上传、云端会话、含远程或隔离成员及身份未确定成员的群聊、图片及历史附件继续使用原有附件流程。

JSON 和 multipart 的 `payload` 均支持可选的 `file_references` 数组。
工作区来源格式为 `{"source":"workspace","agent_id":"alice","path":"docs/report.md"}`。
会话附件来源格式为 `{"source":"attachment","attachment_id":"att-example"}`。
来源 Agent 必须属于目标房间，来源附件必须仍被该房间引用。
工作区引用使用目标房间的工作目录，与文件列表及预览保持一致。
相同来源去重，并与手动上传共同遵守现有附件数量与大小限制。
工作区目录使用相同来源格式，发送时生成一个 ZIP 附件，保留目录名称和内部相对结构。
目录内禁止符号链接和特殊文件，原始内容与 ZIP 大小均遵守单文件限制，每个目录最多包含 10,000 个条目。
服务端把引用文件保存为普通消息附件快照，沿用现有文件投递机制交给接收 Agent。
输入框显示 `@路径`，提交文本使用 `@"docs/report.md"` 这样的带引号文件字面量。
文件字面量不会触发人员 mention，即使文件名或目录名与成员同名。
来源不可用时返回 `file_reference_unavailable`，不创建半条消息。
已成功发送的同一发送者和 `client_message_id` 重试直接返回原消息，不重新读取源文件。

聊天侧栏复用房间附件列表和下载接口。
附件列表要求现有的服务端令牌、Desktop 会话凭据或已验证的 Agent 凭据。
仍被当前房间引用的单个附件也可使用其现有下载能力令牌读取，该令牌不能用于列举附件或修改数据。
Fetch Metadata 不作为鉴权凭据。
Web UI 从现有消息接口读取附件元数据，并使用单文件能力令牌预览和下载，消息接口的访问策略保持不变。
外部客户端和 Agent 保留原有令牌与房间成员检查。
浏览器不会获得服务端管理令牌，也不会获得删除权限。

本地模板唯一 ID、版本保留、历史恢复接口和云端重建流程见[本地模板版本管理](template-versions.zh.md)。
