<!-- 意图路由：仅在用户原话模糊、跨场景或需要 GUI 操作对照时读取。 -->

# 用户原话 → 场景 / GUI 操作对照

先判断“对象 + 动作 + 意图”，不要只匹配单个关键词。用户在 CSGClaw 界面里说的“帮我点一下/建一个/改一下”，对应的就是下面这些 CLI 能力。

## 1. 五步判断

1. **我能不能直接做**：当前 Agent 有技能/工具/上下文且一轮可完成 → 直接答/做，不建任务。
2. **问 / 做 / 派 / 协作**：只是问信息 → 直接答；要改对象 → 对应场景；要让别人做 → `tasks.md`；要多角色一起做 → 先成本确认再协作。
3. **对象**：agent、room、task、team、schedule、template、cloud agent、participant/app、skill。
4. **动作**：list/get（读）、create/update/delete（写）、bind/enable（连接）、send/reply（消息）、plan/dispatch/review（编排）。
5. **是否跨对象**：一句话出现 2 个以上对象时，读 `composition-recipes.md`。

> 默认是 Super Agent 控制面：自己优先、单 Agent 次之、多 Agent 最后。完整判断见 `super-agent.md`。

## 2. GUI 操作 → CLI 对照

| 用户在界面里想做的事 | CLI 能力（细节见对应 reference） |
| --- | --- |
| 外部 Agent 第一次接入 / 启动 CSGClaw / 找不到 CLI | `bootstrap` → `external-agent.md` |
| 智能体页新建一个智能体 | `agent create --from-template ...` → `agents.md` |
| 编辑人设/系统提示词（包括其他 Agent） | `agent instructions set --id ... --text ...` → `agents.md` |
| 换模型 / 换 provider（包括其他 Agent） | `agent update --model-id ... --provider-id ...` → `agents.md` |
| 开启/关闭运行时工具 | `agent tool list/show/enable/disable` → `agents.md` |
| 直接和某个本地智能体聊两句 / 同步执行一轮 / 脚本调用 | `agent chat` / `agent exec` → `agents.md`（不建任务/房间；需追踪仍走 `task create`） |
| 启用/停用技能、MCP、知识库 | `agent skill/mcp/knowledge add|enable|disable` → `agents.md` |
| 启动 / 停止 / 重启 / 归档 / 恢复 | `agent start|stop|archive|restore` → `agents.md` |
| 看运行状态、日志、为什么没反应 | `agent get` / `agent logs` → `agents.md` |
| 聊天页发消息、回复、@人 | `message create` → `conversations.md` |
| 新建群 / 协作空间、拉人 | `room create` / `member create` → `conversations.md` |
| 看未读、读消息、下载/删除附件 | `message read --unread` / `room attachments` → `conversations.md` |
| 任务页给某个智能体派任务 | `task create --agent-id ...` → `delegation.md` → `tasks.md` → `visibility-and-progress.md` |
| 在协作空间里建任务、规划、分派、验收 | `task submit/plan/dispatch/review/report` → `tasks.md` + `room-task-workflow.md` |
| 看任务卡片/GUI 是否可见、任务是否像丢了 | `task get/list` + `rooms` + `verify-task` → `visibility-and-progress.md` |
| 任务派出后看进度、失败重试、换人 | `task get` / `monitor-task` / 进展消息 → `monitoring.md` + `visibility-and-progress.md` |
| 团队页建团队、选人、写协作指南 | `team create` / `team update` → `teams.md` |
| 给团队建协作空间、拉外部角色 | `room create --team` / `member create` → `conversations.md` + `teams.md` |
| 处理审批、查看/完成历史 Team Task | `team approval` / `team task list/get/update` → `teams.md`（Team Task 为 legacy，不新建） |
| 定时任务页建提醒/周期任务 | `scheduled-task create` → `schedules.md` |
| 模板页保存/发布/删除模板 | `template save/publish/delete` → `templates.md` |
| 智能体广场收藏/克隆/发布/撤回 | `cloud recall/clone/publish/unpublish` → `cloud.md` |
| 召唤云端 Agent 做任务 / 与云端 Agent 私聊 | `room create --cloud-agent --connection-id` → `cloud.md` |
| 绑定飞书机器人/用户、App、连接器 | `participant bind` / `app bind` → `connections.md` |
| 技能页搜索/安装/导入/上传 | `skill search/install/import/upload` → `skills.md` |

## 3. 常见歧义（先澄清再动手）

| 用户说 | 可能的两种意思 | 怎么问 |
| --- | --- | --- |
| “做一个智能体” | 长期角色 / 一次性任务 | “你要一个以后一直能用的助手，还是这次只交付一个结果？” |
| “建个群” | 普通聊天群 / 带 Manager 的协作空间 | “只是聊天，还是要能派任务、验收的协作空间？” |
| “建个团队” | 长期组织 / 一次多智能体协作 | “是长期团队，还是这次临时拉几个角色一起做？团队要不要一个可见的协作空间？” |
| “团队任务” | 历史 Team Task / 团队房间任务 | “新建协作请用团队房间 + 房间任务；你是要查看历史 Team Task，还是新建团队房间任务？” |
| “装个技能” | 安装到工作区 / 挂到某个智能体 | “先装到工作区，还是直接挂到某个智能体上？” |
| “发布一下” | 保存为模板 / 发布到广场 / 上传云端共享库 | “发布到本地模板库、智能体广场，还是云端技能库？” |
| “改完重启” | 手动 stop/start / 等自动重启 | 配置变更后应等待自动重启并验收，不要手动停自己 |
| “删掉它” | 归档 / 永久删除 | “先归档（可恢复），还是永久删除？” |

## 4. 任务分诊优先（不要让用户先选工具）

| 用户可能说 | 真实意图 | 动作 |
| --- | --- | --- |
| 帮我解释一下 / 写一段 / 查一下 | 当前 Agent 能直接完成 | 直接回答，不建任务 |
| 让某个智能体做 / 派个任务 / 跟踪进度 | 单智能体异步任务 | `delegation.md` → `tasks.md`，先选执行者并体检，派出后 `monitoring.md` |
| 这个任务该谁做 / 谁来处理 / 帮我选个智能体 | 意图识别与路由 | `super-agent.md`，给候选 + 理由 |
| 交给主理人 / 让 Manager 处理 | 通用型/经理式任务 | `tasks.md`，Manager 是候选之一 |
| 找个懂合同/懂招聘的智能体来做 | 按人设选人 | `tasks.md` → `agents.md`（缺人再建） |
| 云端有个合适的 Agent，叫它来做 / 召唤到本地 | 云端私聊派单 | `cloud.md` → `tasks.md` 4.4；先确认数据出域、稳定性、非流式 |
| 多找几个智能体一起做 / 开协作空间 | 多智能体协作 | `super-agent.md` → `teams.md`/`conversations.md` → `tasks.md`，先说明 token/复杂度并确认，默认 ≤5 |
| 建团队 / 团队协作 / 写协作指南 | 团队搭建 + 团队房间 | `teams.md` → `conversations.md`（建绑定团队的 on_demand 房间）→ `tasks.md` |
| 加很多智能体 / 把所有人都拉进来 | 规模异常 | 先解释负载，缩成按角色的最小集合；>5 必须二次确认 |


## 5. 按对象的详细路由

按对象（智能体 / 会话 / 任务 / 团队 / 定时任务与其它）的完整路由表只在 `SKILL.md` §3 维护一份；本文件不重复，避免两处漂移。遇到只涉及单一对象的问题，直接按 §3 命中对应 reference。

## 6. 路由原则

1. **意图优先**：先判断“问/做/派/协作/建对象”，不要只匹配命令词。
2. **对象优先**：再判断要动哪种对象。
3. **动作优先**：创建、修改、删除、绑定、发送、编排，分别走不同流程。
4. **不确定先读再问**：先 `list` / `get` 查清现状，再让用户选。
5. **一次只加载一个 reference**：用户一句话只有一个主场景时，不要读第二个。
