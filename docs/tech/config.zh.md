# CSGClaw 配置

[English](config.md) | 中文

`csgclaw serve` 会使用本地配置文件中的 server 访问方式、bootstrap 模板和可选通信通道，并在首次运行时自动补齐缺失的本地状态。

## Worker 数据目录

`csgclaw worker` 和 `csgclaw serve` 共用 `~/.csgclaw/state.json`。每条 `agents.items` 记录包含对应的 `runtime` 和 `model_config`。同一时间只允许一个进程管理这个目录。部署配置指定的模型优先于 `agents.model_defaults` 保存的选择。

持久卷需要保存整个目录，包括 `agents/`、`codex-shared/`、`session-bindings/` 和 `worker-history/`。相同的智能体 ID 和外部会话 ID 对应同一个原生会话。Worker 单独保存执行回执。请将注册凭据保存在持久卷以外。`--config` 指定配置文件，数据目录由用户主目录决定。

## 已退役运行时的升级迁移

启动时会先迁移已有的 OpenClaw、PicoClaw 配置，再解析模板、加载 Agent。
已移除的内置模板默认值会恢复为当前 Codex 默认值，废弃的 bootstrap 运行时、镜像字段会在保存配置时删除。
已有的自定义模板选择、受支持运行时、凭据和其他设置会保留。

旧 Agent 记录会迁移到 Codex，保留身份、模型配置、资源与聊天记录。
迁移后的 Agent 会请求运行，由正常启动流程在模型配置完整时启动 Codex。
原工作目录通过 `local_workspace_dir` 继续使用，用户文件和自定义 Skill 均保留。
旧沙箱句柄、镜像、运行时专属选项及运行时专属环境变量会从活动 Agent 状态中清除。
Agent 尚无 MCP 配置快照时，会导入旧原生配置，并转换超时单位及工作目录路径。
已有显式 MCP 选择优先保留。
可读的个人记忆仅在当前 Codex 记忆文档不存在时导入。

本地模板先备份再升级落盘，已有远端模板及只读注册表在读取时适配。
新模板仅支持 `codex` 和 `dsh`。
历史活动元数据在加载消息时规范化，工具记录继续按活动消息处理。

状态与配置重写前会创建同级 `.csgclaw_backup_<日期>_<序号>` 备份。
应用数据目录外的独立 `--config` 文件会创建同级文件备份。
本地注册表备份使用相同命名规则，放在注册表目录旁。
备份可跳过容器生成且不可读的插件副本，用户工作目录仍要求完整备份成功。
已落盘的迁移不会在重复启动时再次重写。

## Codex 运行模式

在启动 CSGClaw server 前设置 `CSGCLAW_EXECUTION_MODE`：

- `standard`：允许使用运行环境提供的工具读取和修改数据，默认使用此值。
- `read_only`：允许分析对话内容和使用允许的只读工具，禁止执行命令和访问本地文件。

环境变量未设置或为空时使用 `standard`，无效值会使 server 启动失败。该配置对整个进程生效，并覆盖已有 Agent 和模板中的 `execution_mode`。Web UI 隐藏运行模式选择框。修改环境变量后需要重新启动 server。

```sh
CSGCLAW_EXECUTION_MODE=read_only csgclaw serve
```

### 模型推理能力

推理选项按所选模型的能力生成，并通过服务商目录中的 `reasoning_efforts` 字段下发。
原生 Codex 模型目录与 Web UI 使用同一套受支持档位。
Codex 模型使用经过核对的专属档位，带日期的模型快照使用相同能力。
GPT-5.6 和 GPT-6 Sol/Luna 支持 `none`、`low`、`medium`、`high`、`xhigh` 和 `max`。
GPT-6 Astra 和 GPT-6.1 Sol 支持 `low` 到 `max`，不支持 `none` 或 `minimal`。
GPT-5.4 和 GPT-5.5 支持 `none` 到 `xhigh`，不支持 `minimal` 或 `max`。
未知 Codex 模型在能力确认前只显示模型默认选项。
切换模型时，推理选项重置为模型默认。
已有配置或显式请求的档位不会被静默转换为其他档位，不受支持的请求可能被上游拒绝。

## Server 地址

`listen_addr` 是本地 HTTP server 监听的地址。

`advertise_base_url` 是 CSGClaw 传给 manager 和 worker box 的回连地址，box 会用它访问本地 HTTP server。设置后，CSGClaw 会直接使用该值，只去掉末尾的 `/`，不会再自动推断本机 IP。为空时，CSGClaw 才会回退到自动推断出的本机 IPv4 地址，并拼上监听端口。

外部客户端需要使用局域网地址或公开隧道地址时，可以设置 `advertise_base_url`。

设置该值后，Web UI 登录流程也会将它作为受信任的公开地址，用于认证回调和登录后的返回地址。反向代理或 sandbox gateway 必须将 `<advertise_base_url>/api/v1/auth/callback` 路由回 CSGClaw server。


`access_token` 用来保护需要认证的 API 路由，包括 participant channel 路由。启用鉴权时，客户端必须发送 `Authorization: Bearer <access_token>`。

`no_auth` 控制 CSGClaw 是否跳过 bearer token 检查，默认值是 `false`。仅建议在可信的本地或开发环境中设置为 `true`。

本机 Web、桌面、远程访问和云端部署均默认开启 Agent 记忆，无需额外配置或沙盒创建标识。
记忆沿用聊天的实例鉴权，用户请求使用默认用户 ID `user-admin`。
代理转发、监听地址和沙盒创建服务不决定记忆是否可用。
用户可在 Agent 的记忆页单独关闭记忆，关闭状态在重启后保留。
仅符合条件的私聊参与学习，群聊和 Agent 身份请求仍不参与。
当前不区分公共智能体部署，共享实例也默认开启记忆。

记忆保存在 `~/.csgclaw/agents/<agent-id>/memory/<user-id>/`，包含 `state.json` 和纯正文 `MEMORY.md`。
实例级记忆状态保存在 `~/.csgclaw/state.json` 的 `agent_memory` 小节，仅在首次初始化或实例模式变化时更新。
Runtime 重建或切换会保留记忆，永久删除 Agent 时会清理对应记忆。
记忆页在查看时自动更新，编辑过程中暂停刷新，保留未保存的草稿。
“重置记忆”在确认后删除当前全部记忆（含手动编辑），并从历史私聊重新生成。
“清空记忆”在确认后立即删除记忆并停止当前学习，聊天记录保留，后续私聊仍可产生新记忆。
通过 Markdown 编辑三类记忆，未分类内容会归入已确认事实。
历史初始化按时间顺序分段遍历全部符合条件的私聊，累积提炼记忆，并随每段结果保存读取位置，以便重启后继续。
长消息的后续正文会在下一段继续读取。
日常聊天仍然每轮独立触发后台记忆判断，不合并批处理。
后台记忆提炼与 Agent 聊天共用流式模型网关、服务商认证和连接重试机制。

切换到统一记忆时，不导入 Codex 或 DSH 的旧原生记忆文件。
符合条件的 Agent 会在初始化时从历史私聊重新生成个人记忆。
记忆不可用时，从未注入统一记忆的已有会话继续保留聊天上下文。
曾绑定统一记忆的会话会先被解除关联，再选择不带记忆的会话。
新建 Agent 时明确提供的模板知识单独保存在 `agents/<agent-id>/memory/template.json`，供新的可用用户作用域首次采用。
已初始化作用域的记忆被重置或清空后，不会恢复模板种子。
“忘掉这条”会排除该消息后续的历史扫描和延迟学习更新，同时保留其他排队消息及初始化读取位置。

`show_upgrade` 控制 Web UI 是否展示升级操作。默认值是 `true`；仅在当前部署不能自升级时设置为 `false`，例如托管的 Kubernetes 环境。

Server 根据当前运行版本推导更新通道：`v0.5.0` 这类纯三段版本使用 `release`，预发布、开发、本地构建以及其他非纯三段版本使用 `beta`。Web UI 中的版本通道切换是一次性安装操作，不会持久化到 `config.toml`。

`config.toml` 中的字符串值可以通过 `${NAME}` 或 `$NAME` 引用环境变量。CSGClaw 读取配置时会展开这些变量；后续重写同一个值时，会尽量保留占位符形式。如果环境变量未设置，会展开为空字符串。

```toml
[server]
listen_addr = "0.0.0.0:${PORT}"
advertise_base_url = "http://${IP}:${PORT}"
access_token = "${ACCESS_TOKEN}"
no_auth = false
show_upgrade = true
```

## Model Provider 配置示例

当 OpenCSG AIGateway 的模型目录包含 `auto` 时，CSGClaw 默认优先选择 `auto`。
这适用于内置 OpenCSG 提供方，以及基础 URL 与已配置的 OpenCSG 网关或已知公共网关入口一致的自定义提供方。
生产和 STG 的 Portal 网关地址分别为 `https://opencsg.com/aigateway/v1` 和 `https://opencsg-stg.com/aigateway/v1`。
其他环境可以通过 `CSGHUB_AIGATEWAY_BASE_URL` 配置网关地址。
已明确选择的模型会保留；如果目录中没有 `auto`，则使用第一个可用模型。

回复底部显示[本轮 token 消耗](token-usage.zh.md)；选择 `auto` 时隐藏模型名称。

### 本地 CSGHub-lite

```toml
[server]
listen_addr = "0.0.0.0:18080"
advertise_base_url = "http://127.0.0.1:18080"
access_token = "your_access_token"
no_auth = false
show_upgrade = true

[models]
default = "csghub-lite.Qwen/Qwen3-0.6B-GGUF"

[models.providers.csghub-lite]
base_url = "http://127.0.0.1:11435/v1"
api_key = "local"
models = ["Qwen/Qwen3-0.6B-GGUF"]

[bootstrap]
default_manager_template = "builtin.manager-codex"
default_worker_template = "builtin.codex-worker"

```

### 远程 LLM API

```toml
[server]
listen_addr = "0.0.0.0:18080"
advertise_base_url = "http://127.0.0.1:18080"
access_token = "your_access_token"
no_auth = false
show_upgrade = true

[models]
default = "remote.gpt-5.4"

[models.providers.remote]
base_url = "https://api.openai.com/v1"
api_key = "sk-your-api-key"
models = ["gpt-5.4"]

[bootstrap]
default_manager_template = "builtin.manager-codex"
default_worker_template = "builtin.codex-worker"

```

### 图片生成模型

Agent 可以在档案中单独选择可选的图片生成服务商和模型，与对话模型分开配置。
当前接入 Codex Runtime 的 CSGClaw 网页对话生图工具，并复用所选服务商的凭证。
服务商声明的 `text-to-image` 和 `image-to-image` 模型单独缓存在 `image_models` 中；缺少任务元数据时，也会识别已适配的 GPT Image 型号。
模型下拉列表从 `image_metadata` 读取服务商声明的输入能力。已有目录可通过重新检查服务商连接更新标签。
连接检查会刷新该缓存，但目录声明不代表当前账号或上游适配器已通过真实生图请求。
在网页对话中上传图片后，可以让 Agent 编辑图片或参考图片生成。所选模型须支持 OpenAI 兼容的 multipart `POST /v1/images/edits` 并返回 `b64_json` 或在 `data[0].url` 中提供可下载的图片链接。纯文字请求使用 `POST /v1/images/generations`。 CSGClaw 会在发送请求前检查模型目录中的文生图和图生图能力。目录中未标明能力的生图模型可以用于文生图。参考图编辑需要目录明确声明支持，或使用内置支持编辑的 GPT Image 模型。收到 HTTP 400 后，Agent 会报告错误并结束本轮生图请求。如果编辑失败后想重新生成整张图，请在新一轮明确提出重绘。

### 视频生成模型

Agent 可以在档案中单独选择视频生成服务商和模型。服务商声明的 `text-to-video` 或 `image-to-video` 模型缓存在 `video_models` 中。

Agent 可以单独选择语音识别服务商和模型。服务商目录把转写模型缓存在 `speech_models`，Agent 档案将所选模型存入 `speech_recognition`。在本地 Agent 的单聊中，可以通过消息输入框录制麦克风音频，并将转写结果插入草稿。后端将音频发往所选服务商兼容 OpenAI 的 `/audio/transcriptions` 接口。Qwen3-ASR-Flash 使用 `/chat/completions` 的 `input_audio` 格式。
视频适配器使用 AIGateway 的 OpenAI-compatible 异步接口：`POST /v1/videos` 创建任务，`GET /v1/videos/{id}` 查询状态，完成后通过 `GET /v1/videos/{id}/content` 获取视频。图生视频时，在对话中上传一张图片并要求 Agent 将其用作首帧。适配器通过 multipart `input_reference` 上传参考图。网关明确拒绝此格式时，改用 JSON 的 `input_reference.image_url`。Codex Runtime 通过 `csgclaw_generate_video` 工具调用该能力；生成结果作为会话视频附件保存和投递。

参考图支持 PNG、JPEG 和 WebP。每次请求的参考图合计最多 32 MiB，图生图最多可传入 16 张。

### 动态 Codex 或 Claude Code Profile

```toml
[server]
listen_addr = "0.0.0.0:18080"
advertise_base_url = "http://127.0.0.1:18080"
access_token = "your_access_token"
no_auth = false
show_upgrade = true

[bootstrap]
default_manager_template = "builtin.manager-codex"
default_worker_template = "builtin.codex-worker"

```

Codex 和 Claude Code Profile 通过 Web UI 写入 agent state。CSGClaw 在 `serve` 时会嵌入启动 CLIProxyAPI，并绑定到私有 localhost 端口，因此不再需要配置固定的 CLIProxy base URL。

Worker 支持 `codex` 和 `dsh` 运行时。
Manager 使用内置 Codex CLI。
创建 Worker 时可指定 `csgclaw agent create --runtime codex ...` 或 `--runtime dsh`。
API 创建 Agent 时接受相同的运行时名称。

`[bootstrap].manager_image_override` 留空时会使用代码内置的默认 manager image；只有在需要覆盖默认值时才设置它。

本地鉴权由 CSGClaw 统一管理：

- Codex 会优先从 `~/.codex/auth.json` 自动导入。
- Claude Code 会在 macOS 上优先探测 Keychain，未找到时再走 OAuth。
- 服务启动时会把 Codex 和 Claude Code auth 导入或刷新到 CSGClaw 管理的 CLIProxy auth 目录中，并统一写成 CLIProxy 兼容 JSON。
- 手动登录命令是 `csgclaw model auth login codex` 和 `csgclaw model auth login claude-code`。
- `CSGCLAW_CLIPROXY_AUTH_DIR` 可覆盖 CLIProxy auth 目录，默认是 `~/.csgclaw/auth`。
- `CSGCLAW_CLIPROXY_AUTO_LOGIN=0` 可关闭自动导入和探测。
- `CSGCLAW_CLIPROXY_NO_BROWSER=1` 会打印 OAuth URL，而不是自动打开浏览器。
- `CSGCLAW_CLIPROXY_DISABLE_KEYCHAIN=1` 可关闭 Claude Keychain 探测。

### 启动期间的消息与网关调度

服务开始接收消息后，需要恢复的 Agent 可能还在启动。
消息沿用当前会话的排队和取消规则，等待目标 Agent 的启动尝试结束后再检查可用性。
各 Agent 独立放行，用户主动停止的 Worker 不会因收到消息而被自动启动。
用户取消等待或服务退出时不会继续派发该轮请求。
等待队列存在于当前服务进程中。

同一 CSGClaw 服务按 AI Gateway 的主机、端口和凭据共享模型请求队列。
同组最多有 4 个在途请求，放行间隔至少 100 毫秒，流式响应持续占用名额直到结束、关闭或取消。
交互请求优先，调度器优先选择当前占用名额较少的 Agent。
标题生成和记忆提取共用一个后台名额，等待满 10 秒的后台请求恢复普通优先级。
账号全局 429 暂停该组所有模型，模型级 429 只影响对应模型。
HTTP 请求的排队和重试等待共用 90 秒预算，并受调用方超时限制。
WebSocket 按每次 response.create 调度，空闲连接不占名额。
不同实例不共享内存中的队列。
诊断耗时中的 `engine.startup_wait` 和 `model.gateway_queue` 分别记录启动和网关排队时间。

诊断上下文和日志在最多 120 毫秒内合批，运行摘要在 400 毫秒窗口内合并。
达到批量阈值、导出诊断和正常关闭会提前触发写入。
异常断电或强制结束服务时，最后一批尚未落盘的诊断可能缺失。
此策略不改变消息、交互和任务最终结果的保存规则。

### 共享 Codex 进程

每个 CSGClaw 服务实例按需启动一个 Codex app-server。
各 Agent 和会话使用各自的线程，单独停止 Agent 不会结束共享进程。
Shell、浏览器和 MCP 等工具仍可能启动子进程。
共享模式适用于同一信任范围内的 Agent，不提供操作系统级的文件或故障隔离。

Agent 的工作目录、配置、技能和会话映射继续保存在 `~/.csgclaw/agents/<agent-id>/.codex/`。
CSGClaw 继续按 Agent 和用户管理符合条件的私聊记忆，原生 Codex 记忆读取和生成均关闭。
可在 Agent 详情的记忆页管理或停用长期记忆。

共享运行数据保存在 `~/.csgclaw/codex-shared/`。
首次访问旧线程时才复制对应的历史文件，保留原文件，成功后在 Agent 的 `.codex/shared-threads/` 中记录线程归属。
备份或迁移实例时需要同时保留 Agent 目录和共享运行目录。
回退旧版前请备份整个数据目录，旧版不会自动读取升级后写入共享目录的新历史。

使用服务管理凭据请求 `GET /api/v1/server/codex/status`，可查看 PID、版本、Agent 数量、心跳、上次退出原因和重启次数。
进程诊断日志位于 `~/.csgclaw/codex-shared/stderr.log`。
每 15 秒进行一次 RPC 探测，每次超时 5 秒，连续三次失败时结束失去响应的子进程。
异常退出后按 1、2、4、8、16、32 秒退避重启，运行稳定满一分钟后重置退避。
已中断任务不会自动重发，请检查已完成的工具操作后再决定是否继续。

对于完整的 Codex worker profile，CSGClaw 会写入 `~/.csgclaw/agents/<agent-name>/.codex/home/config.toml`，其中 OpenAI 兼容代理 provider 始终使用 `wire_api = "responses"`，因为 Codex CLI 的 app-server 路径走的是 Responses API。
当 profile 同时提供模型名称和 base URL 时，CSGClaw 会先清理 Agent 生成配置中继承的 `model_providers`，再写入自身管理的代理 provider。
已有 Agent 重新生成配置时也会执行清理，避免未使用的宿主 provider 导致只读模式的严格配置检查失败，宿主 Codex 配置保持不变。
生成的 provider 使用 HTTP Responses，而不是 Responses WebSocket。
如果上游明确表示不支持 Responses 端点，或内置 CLIProxy 的 Codex/ClaudeCode Responses 后端在纯文本请求上返回 5xx，CSGClaw 会保持 Codex 侧的 Responses 配置不变，并在代理后面回退到上游 chat completions。
当 Responses 不受支持时，runtime 校验会继续探测 chat completions 回退，因此错误的 base URL 不会仅因为 `/responses` 返回 `404` 就通过启动校验。
当正在使用的模型 provider 修改 base URL、API key 或 headers 时，CSGClaw 会在保存前检查新连接，并在检查失败时保留之前可用的配置。
CSGClaw 在建立和恢复线程时传入对应 Agent 的本地代理凭据，主进程不以任一 Agent 的身份启动。

当 worker 使用 Codex runtime 时，CSGClaw 会通过与 CSGClaw 可执行文件同目录打包的 Codex CLI 执行 `codex app-server --listen stdio://`。不会使用 `PATH`、`CSGCLAW_CODEX_PATH` 或 `CSGCLAW_CODEX_ACP_PATH`；如该内置文件缺失，请重新安装 CSGClaw。

## 运行环境与旧沙盒配置迁移

Codex 和 DSH Agent 都作为本地进程，在 CSGClaw 所在环境中运行。
无需安装 Docker 或 BoxLite，界面不再提供 Agent 沙盒开关或沙盒提供者设置。
Codex 运行权限控制和 Electron 安全沙盒仍按原策略生效。

启动时会移除废弃的 `[sandbox]` 配置段，包括 `provider`、`storage_path`、`docker_cli_path`、`home_dir_name` 和 `debian_registries_override`。
如果旧 OpenClaw/PicoClaw Agent 尚未完成迁移，原提供者配置会临时保存在 `[migrations.retired_claws.sandbox]`，供后续重试使用。
Agent 转换成功后会移除这部分内部迁移配置。
迁移失败只记录警告，不会阻止 CSGClaw 或其他本地 Agent 启动。
完成的迁移不会重复执行，失败的半成品备份会清理。

旧的 `[sandbox].provider = "csghub"` 同时控制了与容器运行无关的平台行为。
升级会通过独立的部署字段保留该行为：

```toml
[server]
deployment_mode = "csghub"
```

该字段仅用于 CSGHub 部署，普通本地安装无需配置。
显式指定的部署模式优先于旧提供者配置。
Agent 身份、模型设置、工作文件、记忆、Skills 和聊天记录都会保留。
清理无效的 `sandbox_enabled` 元数据时，仍会保留原生运行时句柄。

## Hub 配置

CSGClaw 从内置、本地和官方 registry 读取 agent 模板。`config.toml` 只允许配置内置和本地 registry；官方远端 registry 由应用管理。

即使省略 `[hub]`，CSGClaw 也会启用 `builtin`（内置只读）、`local`（本地发布）和应用管理的 `official` 远端。官方远端使用登录站点的 Hub API。生产环境使用 `https://opencsg.com`，STG 环境使用 `https://opencsg-stg.com`。

```toml
[hub]
default_registry = "builtin"
default_publish_registry = "local"
[[hub.registries]]
name = "builtin"
kind = "builtin"
enabled = true

[[hub.registries]]
name = "local"
kind = "local"
path = "~/.csgclaw/hub"
enabled = true
```

字段说明：

- `default_registry`：当某个命令需要一个默认读取源 registry 时，使用这个值。
- `default_publish_registry`：当发布命令没有显式传入 registry 时，使用这个值作为默认发布目标。
- `name`：registry 标识符，供 CLI 和 API 使用。
- `kind`：在 `config.toml` 中可选值为 `builtin` 或 `local`。
- `path`：用于 `local` registry。
- `enabled`：控制该 registry 是否参与 hub 相关操作；如果省略，默认值为 `true`。

内置 `builtin` registry 是只读的；`local` 是可配置的写入目标。Web UI 会发布到应用管理、与当前 OpenCSG 登录站点对应的 `official` registry。`config.toml` 中的 remote registry 条目会被忽略，并在 CSGClaw 下次保存配置时移除。

托管沙箱直接使用 server 通过 `CSGHUB_API_BASE_URL` 注入的 Hub API 地址，公开站点地址 `CSGHUB_BASE_URL` 可以与它不同。启用出口代理时，代理会为匹配域名的请求替换 `CSGHUB_USER_TOKEN` 占位符。交互登录使用所选站点和对应的 access token。未登录且没有配置 Hub API 地址时，CSGClaw 使用生产环境的官方仓库。`TEMPLATE_ID` 应使用 `<namespace>/<name>` 格式的模板仓库路径。

旧模板 Hub 地址 `https://csgclaw.opencsg.com` 和 `config.toml` 中的自定义远端地址不再使用；official registry 始终跟随登录环境。

## Skill 注册表配置

`csgclaw skill` 默认同时搜索两个 skill 注册表：

- **opencsg**（主）：`https://claw.opencsg.com`，优先
- **clawhub**（官方）：`https://clawhub.ai`

`skill search` 先查 opencsg，有结果即返回；仅当 opencsg 无结果时才查 clawhub.ai。

`get` / `install` 可用 `--registry opencsg` 或 `--registry clawhub` 指定；省略时先查 opencsg，再查 clawhub。

Web UI 通过本地 CSGClaw Server 请求远端 Skill catalog，与官方模板仓库使用相同的 Hub API。CLI `csgclaw skill` 在生产和 STG 环境均使用 `https://claw.opencsg.com`。

当前 registry 支持的 API：

- `GET /api/v1/search` — `csgclaw skill search`
- `GET /api/v1/skills/:slug` — `csgclaw skill get`（OpenCSG 响应含 `versions[]`）
- `GET /api/v1/skills/:slug/versions` — `csgclaw skill versions`（clawhub.ai 分页；OpenCSG 回退到 get 的 `versions[]`）
- `GET /api/v1/skills/:slug/versions/:version` — `csgclaw skill get --version`
- `GET /api/v1/download/:slug` 或 `GET /api/v1/download?slug=` — 安装时下载

请用 `search` 浏览 skill；当前 registry 没有 catalog 列表接口（无 `GET /api/v1/skills`）。

```toml
[skill]
base_url = "https://claw.opencsg.com"
official_base_url = "https://clawhub.ai"
token = "${SKILL_TOKEN}"
non_suspicious_only = true
```

- `base_url`：主注册表（opencsg）；也可通过 `SKILL_BASE_URL` 覆盖（兼容旧名 `CLAWHUB_BASE_URL`）。
- `official_base_url`：次注册表（clawhub.ai），默认 `https://clawhub.ai`；设为 `""` 可关闭双库搜索；也可通过 `SKILL_OFFICIAL_BASE_URL` 覆盖（兼容 `CLAWHUB_OFFICIAL_BASE_URL`）。
- `token`：只读命令可选，后续 publish 需要；也可通过 `SKILL_TOKEN` 设置（兼容 `CLAWHUB_TOKEN`）。
- 旧版 `[clawhub]` 配置段仍可读取，用于兼容。
- `non_suspicious_only`：省略时默认为 `true`。

## Channel 配置

Channel 集成是可选的。默认情况下，CSGClaw 直接使用内置 Web UI；只有在你需要接入飞书等外部消息平台时，才需要增加 channel 配置。

`config.toml` 只保留通用的 server、model 和 bootstrap 配置。飞书凭证保存在 `~/.csgclaw/im/participants.json` 的 Feishu participant 上，并通过 `csgclaw-cli participant bind` 写入；participant-backed 流程不读取旧 `[channels.feishu]` 配置块或 `channels/feishu.toml`。

更详细的字段说明和示例，请参阅 [飞书 Channel 配置](channel/feishu.zh.md)。

未配置 `[bootstrap].default_worker_template` 或配置为空时，默认 Worker 模板为 `builtin.codex-worker`。显式配置的模板保持不变。
