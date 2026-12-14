# Agent 模板清单字段

本文档记录 CSGClaw Agent 模板中 `agent.toml` 的字段含义、必填要求，以及后续是否计划保留。

知识库 MCP 随 Agent 发布和从社区模板恢复的过程，见 [AgenticHub 知识库 MCP 流程](knowledge-base-mcp.zh.md)。

> 注意：表格记录字段精简决策。标记为 ❌ 的字段已经从当前实现中移除；旧清单中残留的这些字段会被忽略。

| 字段名 | 含义 | 是否必须 | 是否计划保留 |
|---|---|---|---|
| `schema_version` | `agent.toml` 的格式版本。目前发布模板时会写入 `agentfile/v1`，但读取时尚未校验 | 否 | ✅ |
| `name` | 模板名称，用于模板展示；创建 Agent 时可作为默认名称 | 是 | ✅ |
| `avatar` | 本地模板保存的智能体头像，支持内置头像路径和上传头像的数据 URL；旧模板未设置时使用默认图标 | 否 | ✅ |
| `description` | 模板说明；创建 Agent 时可作为 Agent 的默认描述 | 否 | ✅ |
| `role` | 模板角色，旧格式只支持 `manager` 或 `worker` | 否，已移除 | ❌ |
| `runtime_kind` | Agent 运行时类型，只支持 `codex` 或 `dsh` | 是 | ✅ |
| `version` | 模板版本，用于模板展示及判断沙箱镜像是否需要升级 | 否 | ✅ |
| `updated_at` | 模板更新时间，必须是 RFC 3339 时间格式，用于 Hub 展示和排序 | 否 | ✅ |
| `image.ref` | 沙箱运行时使用的容器镜像地址 | 可选，主机运行时不使用 | ✅ |
| `image.digest` | 容器镜像摘要 | 否，已移除 | ❌ |
| `image.platforms` | 镜像支持的平台列表 | 否，已移除 | ❌ |
| `image.env` | 容器镜像所需的环境变量定义列表 | 否 | ✅ |
| `image.env[].name` | 环境变量名称；同一模板内不允许出现大小写不同但名称相同的重复项 | 存在 `image.env` 条目时必须 | ✅ |
| `image.env[].required` | 是否要求用户在创建 Agent 时填写该环境变量，默认值为 `false` | 否 | ✅ |
| `image.env[].secret` | 是否为敏感信息。设置为 `true` 时不允许同时设置 `default` | 否 | ✅ |
| `image.env[].default` | 环境变量默认值；创建 Agent 时自动填入。敏感变量不能设置默认值 | 否 | ✅ |
| `image.env[].description` | 环境变量说明 | 否，已移除 | ❌ |
| `image.env[].choices` | 环境变量可选值列表 | 否，已移除 | ❌ |
| `image.env[].pattern` | 环境变量值的正则表达式约束 | 否，已移除 | ❌ |
| `image.env[].example` | 环境变量示例值 | 否，已移除 | ❌ |
| `image.env[].placeholder` | 环境变量输入提示 | 否，已移除 | ❌ |
| `runtime_options` | Codex 和 DSH Worker 的运行时选项 | 否 | ✅ |
| `runtime_options.execution_mode` | Codex Worker 的执行模式；`standard` 表示标准模式，`read_only` 表示只读模式 | 否，未设置时按 `standard` 模式运行 | ✅ |
| `runtime_options.local_workspace_dir` | Worker 的默认工作目录，使用运行环境中的绝对路径 | 否 | ✅ |
| `runtime_options.permission_mode` | DSH Worker 的权限模式 | 否 | ✅ |
| `runtime_options.memory_mode` | Codex 或 DSH Worker 的记忆模式；`enabled` 表示启用，`disabled` 表示不启用 | 否，未设置时按 `enabled` 模式运行 | ✅ |
| `model_config.model_id` | 创建 Agent 时使用的默认模型标识 | 否 | ✅ |
| `model_config.auto_profile` | OpenCSG 自动模型的路由档位 ID，适用于 `model_id = "auto"` | 否 | ✅ |
| `model_config.reasoning_effort` | 创建 Agent 时使用的默认推理强度 | 否 | ✅ |

## Worker 工作目录

模板作者可以在 `agent.toml` 中指定运行环境里的目录。

```toml
[runtime_options]
local_workspace_dir = "/workspace"
```

创建请求通过 `runtime.options.local_workspace_dir` 指定的目录优先。请求省略目录时使用模板默认值，两处都省略时使用运行时原有目录。刷新模板会更新继承的目录，并保留 worker 自己指定的目录。模板移除默认目录后，继承该目录的 worker 恢复使用运行时默认目录。已有 worker 保存的自定义目录也会保留。清空自定义目录会立即恢复最近一次同步的模板目录。

CSGClaw 保存或发布模板时省略此字段。Codex worker 首次使用声明了工作目录的模板时，将 Runtime 凭据迁移至 worker 私有目录。此后 `initShell` 始终在该私有目录执行，可以通过 `CSGCLAW_WORKSPACE_DIR` 访问生效的工作目录。清理旧凭据时会保留用户修改过的文件并记录提示，中断后会继续处理。历史模板沿用原有初始化目录。

## 模型默认值

模板可以通过 `[model_config]` 配置模型和推理强度：

```toml
[model_config]
model_id = "example-model"
reasoning_effort = "high"
```

模型与推理强度可以独立省略。创建 Agent 时，每个字段按照用户明确选择的值、模板默认值、系统默认值的顺序读取；用户明确选择的 `auto` 会被保留。未配置 `[model_config]` 的模板保持原有默认行为。

在 OpenCSG 连接中选择「Auto · 极致」（`auto:quality`），发布后的模板会分别保存模型 ID 和路由档位。

```toml
[model_config]
model_id = "auto"
auto_profile = "quality"
```

从这个模板创建 Agent 时，请求可以只传 `agent_profile.auto_profile` 来覆盖档位。最终选用具体模型时，传入档位会导致创建失败。

向 OpenCSG Auto 发起推理时，本轮指定的档位优先。模板实例的部署配置 `CSGCLAW_LLM_AUTO_PROFILE` 只覆盖启动时绑定的 worker，显式空值会清除该 worker 的模板档位。同一模板创建的其他 worker 使用各自保存的档位。未指定档位时，由网关选择默认档位。

`reasoning_effort` 支持 `auto`、`none`、`minimal`、`low`、`medium`、`high`、`xhigh` 和 `max`。读取时会去除两端空白并转换为小写，`off` 会转换为 `none`。可用的模型与推理强度取决于当前供应商和运行时。

本地保存、替换模板和发布到社区都会保存这些默认值，从现有模板复制时也会保留。API 地址、API Key 和供应商配置由当前环境提供。

## 当前约束

- 内置模板的角色由内置模板注册表决定；本地模板和社区模板统一作为 Worker。
- 从 Manager 保存或发布的模板仍允许创建，但保存后会作为普通 Worker 模板使用。
- `runtime_kind` 当前只接受 `codex` 或 `dsh`。
- `codex` 和 `dsh` 都是主机运行时，不要求 `image.ref`。
- `runtime_options.execution_mode` 当前只接受 `standard` 或 `read_only`。
- `runtime_options.memory_mode` 当前只接受 `enabled` 或 `disabled`。
- `image.env[].secret = true` 时不能同时设置非空的 `default`。

## 平台部署的模型检查

当 `[sandbox].provider = "csghub"` 时，服务启动不请求模型目录；通过 `--from-template` 创建 Codex Worker 时，不在线探测模型可用性。运行时依赖、运行时选项和 MCP 配置仍会校验。模型不可用的错误在实际聊天调用时通过现有失败事件返回，不阻止平台模板 Worker 的创建。本地部署和非模板创建保持原有模型检查行为。

未配置 `[bootstrap].default_worker_template` 或配置为空时，默认使用 `builtin.codex-worker`；显式配置的模板不受影响。未传 `--from-template` 但实际解析了默认模板的创建，同样跳过上述平台模型探测。

### 模板展示名称

保存智能体为模板时，`name` 默认使用智能体 ID，可手动修改，仍须符合原有名称规则：以英文字母开头，最多 24 位，仅允许英文字母、数字、下划线及连字符。新增可选的 `display_name` 支持中文，默认使用智能体名称，留空时回退到 `name`。该字段保存在 `agent.toml` 中，模板列表和详情优先展示它；发布到社区的 `/api/v1/codes` 请求将其映射为 `nickname`，`name` 保持原有标识用途。旧模板没有该字段时继续使用原名称。
