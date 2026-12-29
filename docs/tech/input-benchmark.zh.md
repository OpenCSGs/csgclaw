# Codex 输入量对照

使用同一个采集器比较两个 Git 版本的 Manager 和 Worker。
所有模型请求都发往本地模拟服务。
结果反映序列化输入量，不能用来推算实际扣费或网关缓存命中率。

## 运行

使用 Python 3.12 或更高版本、项目指定的 Go 和 Codex CLI 0.167.1。
先下载 go.mod 锁定的依赖，测试在离线模式下执行。
从仓库根目录运行，确保两个版本在本地可用。

```sh
make build-codex-cli
export CSGCLAW_TEST_CODEX_BINARY="$PWD/bin/codex"
python3 scripts/benchmark-input.py --baseline origin/main --candidate HEAD --repeats 6 > input-report.json
python3 scripts/compare-manager-requests.py origin/main HEAD
```

基线应选择优化前的提交。
合并后可将 `origin/main` 换成 `6169716b`。
脚本通过 Git 导出两个版本的源码，在临时目录内用 Go overlay 注入当前采集器。
报告记录 Git 树 ID、采集器与脚本摘要，未提交的产品代码不会进入对照。
两侧至少各跑三轮，默认六轮。
使用 `--control` 可以在候选版本上做自对照，报告会标记为不可用于版本比较。

## 解读

每个角色覆盖首问、同一线程追问、目标工具、文档协作和浏览器五个场景。
后两项使用合成 MCP 工具，浏览器场景的首次响应为 503，重试也计入完整任务。
采集器检查请求次数、消息历史和工具结果。
工具返回值和使用量均为测试数据。

- `first` 统计第一笔请求，`first_success` 统计第一笔成功请求，`task` 累计整个任务。
- `tokens` 按紧凑 JSON 使用 o200k_base 估算，`boundary` 表示各部分分别分词后与整体分词的差值。
- `percent` 是两侧中位数之差相对基线的百分比，基线为零或未知时显示 N/A。
- `varying_fields` 仅列出同侧重复采集时变化的字段摘要。
- `input_missing` 等字段记录缺少用量的次数，未报告的用量不能视为零。

## 按需加载平台工具

默认保持现有工具列表。
启动服务前设置 `CSGCLAW_TOOL_DISCOVERY=1` 可以启用按需加载，取消变量并重启即可恢复。
启用后，支持命名空间且没有原生工具搜索的请求会按当轮内容预加载工具。
模型也能调用 `discover_platform_tools` 查找其他有权限的工具。用精确工具名作为 `query` 并传 `help=true` 查看参数。对 `room_scion_work` 和 `room_scion_inspect`，可再传 `operation` 查看单项操作。
如果必须先查找再调用，可能多一次模型请求，完整任务的输入量也可能增加。
单独运行以下测试检查真实 Codex 进程发出的工具定义和请求次数。

```sh
go test -count=1 -v -run '^TestPlatformDiscovery(Fallback)?Native$' ./internal/api
```

[Manager 规则迁移与撤回](../releases/manager-instructions.zh.md)适用于需要检查旧工作区的用户。
[用量诊断](auto-usage.zh.md)说明了实际请求中模型和缓存字段的含义。
