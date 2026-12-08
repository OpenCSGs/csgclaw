# GitLab Connector

GitLab Connector 统一使用 Personal Access Token（PAT），不再通过 OAuth 获取 GitLab Token，也不再把 MCP 地址固定为 GitLab 官方的 `/api/v4/mcp`。

## 配置职责

- GitLab Connector 是全局状态；所有 Agent 共享同一个 GitLab 实例根地址和 PAT，并通过 `GET <base_url>/api/v4/user` 校验凭据。
- Agent 的 GitLab App 保存实际使用的 MCP 服务地址和 GitLab 实例根地址。
- App 发起 MCP 请求时，Connector 默认注入 `PRIVATE-TOKEN` 和 `X-GitLab-Base-URL`；用户可按 MCP 服务约定覆盖或增加 Header。
- MCP 服务位于 OpenCSG 域名时，还可选择复用当前 OpenCSG 登录凭据作为入口 `Authorization`；GitLab PAT 与平台 Token 相互独立。

因此，不同 Agent 可以各自配置不同的上游 GitLab MCP 服务，但使用同一份全局 GitLab 实例地址和 PAT。

## PAT 配置

在 App 页面填写：

1. MCP 服务的完整地址，例如 `https://service.public.opencsg.com/mcp`。
2. GitLab 实例根地址，例如 `https://gitlab.example.com`。
3. 具有所需权限的 GitLab PAT。只读调用可使用 `read_api`，需要写操作时使用 `api`。

也可直接调用 Connector API：

```bash
curl -X PUT "$CSGCLAW_BASE_URL/api/v1/connectors/gitlab/config" \
  -H "Authorization: Bearer $CSGCLAW_ACCESS_TOKEN" \
  -H "Content-Type: application/json" \
  --data '{"base_url":"https://gitlab.example.com","access_token":"<gitlab-pat>","auth_method":"personal_access_token"}'
```

PAT 只保存在全局 Connector 状态中，不会写入 App 配置或状态响应。编辑已有 App 时 Token 输入框留空会继续使用当前全局 PAT。“测试连接”只使用表单中的临时 PAT，不会覆盖已保存的 Connector；“保存配置”或“保存并连接”才会持久化。

## 请求头

连接 App 时，请求会直接发送到 App 配置的 MCP 地址：

```text
PRIVATE-TOKEN: <connector-managed GitLab PAT>
X-GitLab-Base-URL: https://gitlab.example.com
Authorization: Bearer <current OpenCSG login token>  # 仅选择复用 OpenCSG 登录时
```

Connector 会校验 App 中的 GitLab 实例地址与当前 Connector 配置一致，避免把 PAT 用到错误实例。HTTP 客户端也会限制凭据只发送到配置的 MCP origin，并拒绝携带凭据跟随跨地址重定向。

`PRIVATE-TOKEN` 和 `X-GitLab-Base-URL` 只是内置默认值，不是保留 Header。自建 MCP 可以在 App 高级设置中覆盖它们或使用完全不同的 Header。选择复用 OpenCSG 登录时，`Authorization` 用于 OpenCSG 网关认证，因此最终由当前平台登录凭据设置。

## 当前实现边界

GitLab Connector 负责保存和校验全局 GitLab PAT；每个 Agent 的 GitLab App installation 仍独立保存 MCP 服务地址和非托管 Header。App 运行时由 `internal/apps` 创建 Streamable HTTP MCP client，并在建立连接时解析 Connector 凭据、构造受限 HTTP transport。当前没有独立的通用 Connector MCP 反向代理层。

全局 PAT 更新后，所有引用 GitLab Connector 的 Agent App session 都会关闭并使用新凭据重新连接；断开 Connector 时则关闭这些 session 并从 Agent 工具目录移除相应工具，避免已建立的 client 继续使用旧 PAT。

## 状态与断开

```bash
curl "$CSGCLAW_BASE_URL/api/v1/connectors/gitlab"
curl -X POST "$CSGCLAW_BASE_URL/api/v1/connectors/gitlab/disconnect"
```

状态响应的 `auth_method` 为 `personal_access_token`。断开会清除 PAT 和账号信息，但保留 GitLab Base URL。

旧版本的 `auth.gitlab_agents` 数据会在首次读取时迁移到 `auth.gitlab`；优先采用 Manager 的配置，否则按 Agent ID 选择第一份配置。

旧的 GitLab App `auth_mode = "oauth2"` 配置在加载或更新时会归一化为 `connector`，用户需要在 App 页面补充 MCP 地址、GitLab 实例地址和 PAT 后重新测试连接。

## 工具发现与 Agent 上下文

- 同一批 Agent 恢复中，使用相同 MCP 地址、请求头和服务端初始化信息的 GitLab 无状态连接可以复用一次成功的工具发现结果。可通知工具列表变更的服务、有会话 ID 的连接和复用 OpenCSG 登录的连接各自发现工具。
- GitLab 工具超过 30 个或目录 JSON 超过 32 KiB 时，Agent 会看到该实例的两个入口。先按关键词搜索操作，再用操作全名查询参数 schema，最后传入操作名和参数对象调用。只读 Agent 只能查找和调用上游标记为只读的操作。
- 若上游支持 toolset，可在 MCP URL 的查询参数或自定义请求头中按它的约定配置。CSGClaw 会将这些配置传给上游。
- Debug 日志中的 `GitLab MCP discovery` 记录客户端初始化和工具发现各自耗时、工具数量和目录是否复用。

GitLab 设置中的「测试连接」只检查 MCP 初始化，并按现有规则校验新提供的 PAT。结果会提示尚未检查工具访问权限。Web 设置中的保存流程仍会重新初始化 MCP 并校验新 PAT，随后在后台检查工具目录和重连已绑定的 Agent。目录检查完成前，资源可能显示「连接中」。正式连接在工具发现完成后注册 Agent 工具。

部署支持工具分组的 Python GitLab MCP 后，可将地址设为 `https://service.example/mcp?toolsets=repos,mr,issues`，或在高级设置中添加 `X-GitLab-Toolsets: repos,mr,issues`。两种方式选其一，不设置会保留完整目录。可用分组为 `repos`、`mr`、`issues` 和 `pipelines`。

### Agent 按需调用示例

在 Agent 的 MCP 工具目录里，按描述选中目标 GitLab 实例的「搜索」和「调用」入口。网关为每个安装实例生成实际工具名，因此应使用目录返回的名字。以下 JSON 是相应 MCP `tools/call` 请求的 `params.arguments`。

1. 调用搜索入口，按关键词查找 GitLab 操作。查询不区分大小写，所有关键词都须出现在工具名或描述中。结果最多 8 条，包含操作名和简短描述。

   ```json
   {"query":"get_issue"}
   ```

2. 再调用搜索入口，将结果中的上游操作名原样传给 `name`。响应的文本内容是 JSON 数组，匹配项包含 `inputSchema`。如果已知准确操作名，可以从这一步开始。

   ```json
   {"name":"get_issue"}
   ```

3. 调用同一连接器的调用入口，传入操作名和符合该 schema 的参数对象。没有参数的操作也要传 `"arguments":{}`。以 Python GitLab MCP 的 `get_issue` 为例：

   ```json
   {"name":"get_issue","arguments":{"project_id":"group/project","issue_iid":"42"}}
   ```

Agent 无需传 PAT、MCP 地址或 GitLab 实例地址，网关会使用该连接器的配置。若目录直接列出了所需工具，可按该工具自己的 schema 调用。
