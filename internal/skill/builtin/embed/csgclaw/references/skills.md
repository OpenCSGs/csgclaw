<!-- 场景手册：仅在 SKILL.md 路由命中「技能：搜索、安装、导入、上传、能力补齐」时读取。 -->

# CSGClaw 技能安装与管理

一句话：**先判断能力缺口，再搜索/安装/创建；安装 ≠ 挂到智能体。**

## 0. 能力缺口处理顺序（创建智能体时必用）

当用户要创建一个智能体，或要求“让它会做某件事”时：

1. **先盘点**：它需要哪些能力？现有技能是否已经覆盖？
2. **优先找现成技能**：使用内置 `skill-installer` 技能，按业务词搜索、查看版本、安装。
3. **没有再创建**：没有合适技能时，使用内置 `skill-creator` 技能编写 `SKILL.md` 和必要脚本。
4. **落到 CSGClaw**：用本 skill 的 `skill import` / `skill install` 放进工作区。
5. **挂到智能体**：用 `references/agents.md` 的 `agent skill add` / `enable` 挂载。
6. **重启验收**：等待 `runtime.state=running`，再做一次真实调用。

> `skill-installer` / `skill-creator` 负责“发现与创作”，本 skill 负责“CSGClaw CLI 层安装与导入”，`references/agents.md` 负责“挂载与重启验收”。三者是联动关系。

## 1. 适用边界

适用：

- 按关键词搜索 OpenCSG / ClawHub 技能。
- 查看技能详情与版本。
- 安装技能到当前工作区。
- 导入本地技能目录。
- 上传 ZIP 到共享技能库。
- 从共享库安装技能。
- 给智能体补能力时做技能盘点和落地。

不适用：

- 把技能挂到某个智能体 → `references/agents.md`（`agent skill add`）。
- 保存/发布智能体模板 → `references/templates.md`。
- AgenticHub 远端技能仓库管理 → `agentichub-skills`。

## 2. 搜索

```bash
csgclaw-cli skill search "<关键词>"
csgclaw-cli skill search "<关键词>" --limit 10
```

搜索顺序：先 OpenCSG，再 ClawHub。

搜索建议：

- 用业务词，不要只用精确包名。
- 例如“合同审阅”“PDF 解析”“网页搜索”“Excel 分析”。
- 多个候选时先看描述和版本，再选。
- 搜不到时换同义词/英文词再试；仍没有，再走 `skill-creator`。

## 3. 查看

```bash
csgclaw-cli skill get <slug>
csgclaw-cli skill get <slug> --registry opencsg
csgclaw-cli skill get <slug> --registry clawhub --version <version>
csgclaw-cli skill versions <slug>
```

确认：

- 技能是否解决用户的问题。
- 是否包含危险脚本/依赖。
- 版本是否兼容当前运行时。
- 许可证和来源是否可接受。

## 4. 安装到工作区

```bash
csgclaw-cli skill install <slug>
csgclaw-cli skill install <slug> --version <version>
csgclaw-cli skill install <slug> --registry opencsg
csgclaw-cli skill install <slug> --force
```

安装目录由 CLI 决定，常见优先级：

1. `--skills-dir`
2. `CSGCLAW_SKILLS_DIR`
3. `DSH_HOME/skills`
4. `CODEX_HOME/skills`
5. `~/.codex/skills`

> 这些是 CLI 的默认顺序，不是本 skill 写死的机器路径；以 `csgclaw-cli skill install --help` 的实际输出为准。

`--force` 会覆盖已有目录；只有用户明确要求时才用。

如果目标目录已有**同名但不同来源**的技能，CLI 会返回：

```text
skill name conflict "<name>": installed source "...", requested source "...".
Ask the user whether to overwrite. Only after confirmation retry with replace and confirmation <token>
```

处理顺序：

1. 停下，把已安装来源和请求来源告诉用户，询问是否覆盖；
2. 用户明确同意后，才重试 `skill install <slug> --force --confirmation <token>`；
3. 用户拒绝就保持现状，不要继续覆盖。

安装后验证：

```bash
skills_dir="${CSGCLAW_SKILLS_DIR:-${CODEX_HOME:-$HOME/.codex}/skills}"
ls -la "$skills_dir/<slug>"
```

如果用户使用了 DSH 或其他运行时，把上面的目录替换成实际目录；不要假设一定是 Codex。

## 5. 导入本地技能

```bash
csgclaw-cli skill import ./my-skill
csgclaw-cli skill import ./my-skill --force
csgclaw-cli skill import ./my-skill --source-url "<url>"
```

- 目录根部必须有 `SKILL.md`。
- 导入只复制到当前 worker，不会自动启用。
- `--force` 会替换已有技能；先确认。
- 当前 worker 同名不同源时同样会返回 `skill name conflict ... confirmation <token>`；先问用户，确认后用 `--force --confirmation <token>` 重试。

## 6. 上传到共享库

```bash
csgclaw-cli skill upload --file ./my-skill.zip
csgclaw-cli skill upload --file ./my-skill.zip --remote-path owner/my-skill --ref <version-or-ref>
csgclaw-cli skill install-global --remote-path owner/my-skill --ref <version-or-ref>
csgclaw-cli skill install-global --file ./my-skill.zip
```

- ZIP 必须包含根级 `SKILL.md`。
- 上传前检查是否包含密钥、客户数据、内网地址。
- 公开前确认许可证和可见范围。
- 上传/发布属于外发动作，先取得用户确认。

## 7. 安装后怎么用

安装技能只是把文件放到工作区；要让某个智能体使用：

```bash
csgclaw-cli agent skill available --id <agent-id>
csgclaw-cli agent skill add --id <agent-id> --name <skill-name>
csgclaw-cli agent skill list --id <agent-id>
```

`agent skill add/remove` 通常触发重启；`enable/disable` 可能热更新。以响应里的 `restart_required` 和 `agent get` 为准；必要时等待并验收：

```bash
python3 <csgclaw-skill-dir>/scripts/csgclaw_cli.py wait-agent \
  --id <agent-id> --timeout 120 --interval 5
csgclaw-cli agent logs <agent-id> -n 80
```

如果目标就是当前智能体自己，不要手动 `stop`/`start`；先提醒用户，等自动重启完成。

## 8. 安全与质量

- 不安装来源不明、要求高权限或包含可疑脚本的技能。
- 不默认 `--force`；覆盖前确认。
- 不把密钥/隐私写进技能包。
- 上传前做一次内容审查。
- 安装后验证目录和 `SKILL.md` 存在。
- 不要把“安装成功”说成“智能体已具备该能力”；还要挂载、重启、验证。
- 创建智能体时，技能补齐是基础盘，不要为了省步骤跳过。
