# CSGClaw 桌面端 OpenCSG OAuth 登录

在「设置 → 账号与登录 → 登录 OpenCSG」中选择主站，或选择「自定义分站点」并填写对应站点地址。浏览器授权完成后，桌面端自动读取当前账号和模型列表。用户无需填写 Client ID、Client Secret 或模型 API Key。

## 环境配置

| 环境 | 站点地址 | Hub API 和 OAuth 发现地址的前缀 | AI Gateway |
| --- | --- | --- | --- |
| STG | https://opencsg-stg.com | https://opencsg-stg.com | https://opencsg-stg.com/aigateway/v1 |
| QA | https://qa.opencsg.com | https://qa.opencsg.com | https://qa.opencsg.com/aigateway/v1 |
| PROD | https://opencsg.com | https://opencsg.com | https://ai.space.opencsg.com/v1 |

所有支持 OAuth 的站点均使用固定的 Client ID `csgclaw` 登记应用。桌面端每次启动都会在后台检查已保存账号的站点。没有账号时检查主站。检查不会更改当前会话或打开浏览器。不同站点共用同一套授权与刷新逻辑。切换站点后，模型请求只使用该站点的网关和登录凭据。

## 环境验证记录

| 环境 | 验证结果 | 需要协调的事项 |
| --- | --- | --- |
| STG | 已启用 `csgclaw`。桌面端完成浏览器登录、获取模型列表、使用 `deepseek-v4-flash` 聊天、刷新令牌并继续聊天。 | 保持当前登记和网关配置。 |
| QA | `/api/v1/oauth/metadata` 可用，桌面端授权请求返回 `invalid_client`。当前测试账号无权管理 OAuth 应用。 | 请 [QA 平台管理员](https://qa.opencsg.com/admin_panel/oauth_clients) 按下方配置登记或启用应用。仍需验证登录和聊天。 |
| PROD | `https://opencsg.com/api/v1/oauth/metadata` 已返回生产 OAuth 元数据。 | 确认各托管环境的网关转发、生产客户端回调登记和真实账号授权。 |

## 平台管理员登记

使用对应站点的「管理后台 → OAuth 应用」，或在部署流程中调用 Hub 的 `POST /api/v1/admin/oauth/clients`。管理接口要求平台管理员权限 `AdminPermissionAll`。部署脚本可通过 `GET /api/v1/admin/oauth/clients` 核对已有登记，仅在缺少应用时创建。桌面端不持有管理员凭据。

```json
{
  "client_id": "csgclaw",
  "name": "CSGClaw",
  "client_type": "public",
  "redirect_uris": ["http://127.0.0.1/oauth/callback"],
  "is_active": true
}
```

工作区登录和 CSGScion 连接器登录都省略 `scope`，各自使用独立的 OAuth 会话。请先升级到支持 `ScopesAgentDefault` 的 StarHub Server，再使用上面的登记示例。新服务端对省略 `allowed_scopes` 或已登记 `["*"]` 的 `csgclaw` 应用默认授予 `ScopesAgentDefault`，管理员明确设置的更小权限范围仍然生效。旧服务端省略 `allowed_scopes` 时仍会授予 `*`。

为各环境的桌面端登记 `http://127.0.0.1/oauth/callback`，省略端口。客户端授权和交换授权码时使用相同的完整回调地址，包含本地服务实际监听的端口，例如 `http://127.0.0.1:30301/oauth/callback`。旧版 SSO 使用 `/api/v1/auth/callback`。CSGScion 连接器向生产 OpenCSG 发起授权，通过 `/oauth/callback` 接收回调。连接器使用这次授权的访问令牌换取 Scion 凭证，随后请求撤销该 OAuth 会话。应用通过 PKCE S256 交换授权码。

## 托管沙箱固定回调

设置非空 `CSGCLAW_NAME` 时，OAuth 使用沙盒所在环境的 `CSGHUB_AIGATEWAY_URL` 拼接 `/v1/sandbox-oauth/callback`。若该变量为空，使用 `CSGCLAW_LLM_BASE_URL`，并避免重复拼接 `/v1`。例如 QA 沙盒的回调为 `https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback`，即使授权目标是生产环境也保持该地址。网关地址须使用 HTTPS。

授权请求的 `state` 格式为 `<CSGCLAW_NAME>:<随机 nonce>`。网关校验沙盒归属后，将原始查询参数转发到该沙盒的 `/oauth/callback`。CSGClaw 校验完整 `state`，并使用授权时相同的固定地址交换 Token。未设置沙盒名时继续使用本地回调逻辑。

可灵等 MCP OAuth 连接器也使用这一公网回调，动态注册客户端及交换授权码时发送同一个地址。服务端仍需接受该回调地址；实际可用性须使用目标环境和真实可灵账号验证。

CSGScion 始终向 `https://opencsg.com` 请求授权。生产 OpenCSG 的 `csgclaw` 应用需登记各启用环境实际发送的完整 `redirect_uri`，即使沙盒位于 QA 或 STG。生产沙盒使用 `https://ai.space.opencsg.com` 作为网关时，登记 `https://ai.space.opencsg.com/v1/sandbox-oauth/callback`。核对登记时以目标沙盒「使用 OpenCSG 账号连接」实际发出的 `redirect_uri` 为准。GitHub 连接器需在其 OAuth 应用配置中登记该地址。旧版 SSO 仍使用原有回调流程。

部署时先验证固定回调路由能到达网关，再用真实账号完成连接和断开。未登录时授权入口可能先跳转到登录页，这一步无法验证回调是否已登记。固定回调端点返回 404 时，需确认网关已发布该路由，并检查其是否能把请求转发到归属沙盒。

## 每个环境需要确认的内容

1. 平台同事确认站点、Hub、AI Gateway 域名及证书，提供已启用的 Client ID，核对应用类型、回调和权限范围。应用未启用或不存在时，浏览器会显示 `invalid_client`。回调地址不匹配时显示 `invalid_redirect_uri`。
2. StarHub 同事确认 API、用户服务和授权页面均已发布。Hub 的 `/.well-known/oauth-authorization-server` 或 `/api/v1/oauth/metadata` 应提供授权、换取令牌和撤销地址，支持 S256 和回调参数 `iss`。签发方须匹配所选 Hub 或站点，三个端点须与签发方同源。所有站点（包括自定义站点）的两个发现地址均明确返回未找到时，使用原有 SSO。遇到网络错误、无效配置或应用未登记时，登录会提示错误。
3. 用户服务需接受 OAuth Bearer，支持 `GET /hf/api/whoami-v2` 及 `GET /api/v1/user/{username}`，返回匹配的用户名和非空 UUID。
4. 网关同事确认 AI Gateway 接受该环境的 OAuth Bearer，提供有可用额度的测试账号和至少一个可聊天的模型。检查 `GET /models` 及所选模型使用的 `POST /chat/completions` 或 `POST /responses`。
5. 在桌面端登录后，确认设置中的站点、模型列表和聊天回复。切换站点时重新授权。退出登录后检查本地账号状态已清除。

## 代码职责

- `internal/auth` 管理站点映射、发现、PKCE、回调校验、账号核验、令牌刷新与撤销。默认凭据保存在 `~/.csgclaw/state.json` 的 `auth.opencsg`，刷新时通过文件锁协调多个进程。请勿分享该文件。
- `internal/api` 负责桌面登录入口、回调页面和账号变更通知。登录状态接口不返回令牌。
- `internal/llm` 和模型服务通过 `internal/auth` 获取网关凭据。内置模型请求收到 HTTP 401 后，最多使用更新的凭据重试一次。已经开始返回的聊天内容不会重新发送。
