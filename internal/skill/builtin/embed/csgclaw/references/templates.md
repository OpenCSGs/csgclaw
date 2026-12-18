<!-- 场景手册：仅在 SKILL.md 路由命中「模板：保存、查看、发布、删除」时读取。 -->

# CSGClaw 智能体模板

一句话：**模板是智能体状态的快照；先确认智能体状态，再保存/发布/删除。**

## 1. 适用边界

适用：

- 列出/查看本地与远端模板。
- 把本机智能体保存为本地模板。
- 发布到官方模板库。
- 删除本地模板。

不适用：

- 云端智能体列表/克隆/广场发布 → `references/cloud.md`。
- 创建/修改智能体 → `references/agents.md`。
- 技能包管理 → `references/skills.md`。

## 2. 先看模板

```bash
csgclaw-cli -o json template list --scope local
csgclaw-cli -o json template list --scope remote
csgclaw-cli -o json template list --official-and-owned
csgclaw-cli -o json template get <template-id>
```

- `--scope local` 只查本地，速度快。
- `--scope remote` 查远端模板库。
- `template get` 支持本地 ID 或远端 `namespace/name`。

## 3. 保存为本地模板

先确认智能体状态：

```bash
csgclaw-cli -o json agent get --id <agent-id>
```

保存：

```bash
csgclaw-cli template save \
  --agent <agent-id> \
  --name my-assistant-template \
  --display-name "我的助理模板" \
  --description "办公场景通用助理" \
  --registry local
```

规则：

- **一个源智能体只关联一个本地模板**：再次保存时不传 `--name`（或传该模板已用的名字）会更新同一模板的新版本；传一个新名字会报 `already saves to "<name>"`。
- 需要独立模板时，用另一个源智能体保存，不要硬换名字。
- `--name` 以字母开头，最多 32 位，只允许字母、数字、下划线、连字符。
- `--display-name` 是给人看的名称。
- `--description` 写清适用场景和边界。
- `--include-memory` 会把智能体记忆打包进模板；可能包含隐私，默认不要用。

## 4. 发布到官方模板库

```bash
csgclaw-cli template publish \
  --agent <agent-id> \
  --name my-assistant-template \
  --display-name "我的助理模板" \
  --description "办公场景通用助理" \
  --registry official
```

或发布已有本地模板：

```bash
csgclaw-cli template publish --template <local-template-id> --registry official
```

发布前检查：

- 智能体人设、技能、MCP、知识库是否都是要公开的内容。
- 是否包含密钥、客户数据、内网地址。
- 模板名称是否冲突。
- 是否有版本/变更说明（`--message`）。

## 5. 删除本地模板

```bash
csgclaw-cli template delete --id <local-template-id> --request-confirmation --confirmation-locale zh
```

`--request-confirmation` 只生成确认卡，不执行删除；用户确认后用返回的交互 ID 继续：

```bash
csgclaw-cli template delete --id <local-template-id> --confirmation-id <interaction-id>
```

内置 Manager 必须等待确认卡的结构化答复，不能用 `--confirm` 跳过确认。仅在外部终端、用户明确说“跳过确认/直接删”时，才使用：

```bash
csgclaw-cli template delete --id <local-template-id> --confirm <local-template-id>
```

删除不可恢复；先确认没有智能体/流程依赖它。

## 6. 与云端的关系

```text
references/agents.md     先把智能体调到可用状态
references/templates.md  保存/发布模板
references/cloud.md      查看云端、克隆、发布到广场
```

模板发布不等于云端实例创建；云端创建/部署交给 `references/cloud.md` 或 `agentichub-agent`。

## 7. 安全与质量

- 不把隐私/密钥/客户数据写进模板。
- `--include-memory` 必须由用户明确同意。
- 删除前确认模板 ID 和依赖。
- 发布后回读 `template list/get`，确认版本和状态。
- 不要把“已保存”说成“已发布”；两者是不同动作。
