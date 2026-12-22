# Auto 路由与用量诊断

仅在诊断记录器可用或启用 Debug 日志时创建尝试观测。
两者共用 `model.usage`。
日志中的 `observation` 只含下列字段。
在协议转换前采样，不读取本地估算、提示词长度或转换器补出的零值。
原有 `modelusage.Usage` 回调、界面和计费保持原口径。

## 字段字典

| 字段 | 来源及含义 |
| --- | --- |
| turn_id | Agent、原生会话和轮次的 HMAC-SHA-256 前 128 位，进程启动时生成随机密钥，重启后不可关联。没有原生轮次时用诊断房间和轮次，仍缺失则退回随机 request_id，此时无法跨请求归并。 |
| request_id、attempt | 本地随机请求标识和从 1 开始的上游尝试序号。以两者为联合键去重，不使用网关路由标识。 |
| retry_count | 同一 request_id 内重复调用相同上游路径的累计次数，从 0 开始，取最大值。连接重试、限流重试和刷新认证后重发均计入，首次切换到另一协议路径不计入。 |
| role | 按 Agent 身份区分 manager、worker，缺失为 unknown。 |
| request_model | 通过 GetBody 读取发往上游的请求体 model。网关和普通 JSON 请求均可重读，无法重读时记为 unknown。 |
| tier | 请求头 CSG-Router-Auto-Profile 的 economy、balanced、quality，其他为 unknown。 |
| reported_model、reported_source | 上游 model 及其路径。保留 auto 回显，缺失时省略。所有模型字段均过滤 auto: 前缀、路由标识和已识别的鉴权值（含请求及最终传输请求中可见的认证头、Cookie 和密钥查询参数），不安全值记为 unknown。过滤策略偏保守，模型名最多 128 个字符，首位须为 ASCII 字母或数字，其余只允许 ASCII 字母、数字及 _ . : / -。含 @、+、ses_ 或 turn_ 的合法名称也可能被隐藏。 |
| routed_model、routed_source | 只认上游显式 routed_model 及其路径。没有该字段、仅回显具体模型、auto、以 auto 加分隔符（冒号、连字符、下划线、点、斜杠）开头的别名或单独的 economy、balanced、quality（忽略大小写）、值不安全时均为 unknown 且无来源。此字段仅用合成样本验证，尚未确认生产网关是否提供。 |
| status | completed 正常结束，incomplete 上游声明未完成，interrupted 提前关闭、读失败或缺少流结束标志，failed 传输、HTTP 或上游错误。超过下述缓冲上限时跳过该项，正常读完仍无法确认终态记为 unmeasured，保留先前已报告的计数。 |
| usage.input | input_tokens、prompt_tokens、inputTokens |
| usage.output | output_tokens、completion_tokens、outputTokens |
| usage.cached | input_tokens_details.cached_tokens、prompt_tokens_details.cached_tokens、cached_input_tokens、cachedInputTokens 为输入子集。cache_read_input_tokens、cacheReadTokens、cacheReadInputTokens 为单列读取量。 |
| usage.cache_write | cache_creation_input_tokens、cacheWriteTokens、cacheWriteInputTokens。存在子集读取字段时仍记录写入量，按输入已含缓存处理，不额外相加。 |
| usage.total | total_tokens、totalTokens。缺失不补算。 |
| input_total | 有子集读取字段时使用原始输入。没有子集时，仅 input_tokens 或 inputTokens 可加单列读写。prompt_tokens 与单列读或写并存且无子集时，保留原始计数，省略 input_total 和 cache_ratio，避免将已包含的缓存量再次相加。口径只按字段确定，不根据 total 和 output 反推。原始输入缺失时省略。同一尝试出现子集和单列两种读取口径时，即使分属不同快照，也省略 usage.cached、input_total 和 cache_ratio。 |
| cache_ratio | 缓存读取除以 input_total，范围 0 到 1。分母缺失、为零、读取缺失或读取超过分母时省略。 |

模型与 usage 可来自根对象、response 或 message。
每项原始计数的 value 是上游非负整数，source 是完整字段路径。
未报告或无效的值省略，明确的 0 保留。
input_total 和 cache_ratio 是本地按表中公式派生的指标。
观测器只输出每次尝试的记录。
消费方可按 request_id 和 attempt 去重后汇总已上报值。
计算整体命中率时，仅对 cache_ratio 有效的尝试求缓存读取之和与输入合计之和的比值。

例如 Messages 报告 input_tokens 为 200、cache_read_input_tokens 为 800 时，即使 output_tokens 为 5 且 total_tokens 为 205，或没有报告输出，输入合计仍为 1000，缓存读取占比为 80%。

Chat、Responses 和 Messages 的用量均为累计快照。
消息开始与 message_delta 逐字段合并，同一字段取最后一次有效报告。
正文增量不计量。
首个终态、读结束或关闭只结算一次，重复终态忽略。
断流保留已收到的完整事件，不自动重放已经交付的流。
调用方重发时可按同一 turn_id 检索，不能仅凭同轮判定为重试。

例如 Chat 同时上报 prompt_tokens 为 1000 和 cache_read_input_tokens 为 800 时，无法确定是否重叠，两个派生指标均省略。
若改为 prompt_tokens_details.cached_tokens 为 800，输入合计为 1000，命中率为 80%。

## 读取边界

- 原有 `model.upstream_request` 的采集独立于用量观测。
诊断 URL 移除用户信息和片段，保留 `api-version` 等普通查询参数。
含 key、token、secret、auth、signature、password、credential 或已识别路由标识的查询键不区分大小写，值替换为 `[redacted]`。

- 单个 SSE 事件和启用旧回调的普通 JSON 上限为 8 MiB。
SSE 在一个缓冲区内拼接 data 行，超限后从下一个事件恢复。
只有诊断观测的普通 JSON 上限为 1 MiB。
非 2xx 只检查最多 16 KiB 内的完整 JSON，状态为 failed，不调用旧回调。
超限不截断交付给调用方的响应。
- 普通响应在 EOF 前关闭时，仅用已读字节判断。
完整 JSON 对象可结算诊断，残缺对象记为 interrupted。
旧回调仍要求读到 EOF 才返回非空用量。
- 调用方重新发起请求生成新的 request_id，attempt 从 1 开始，retry_count 从 0 开始。
每次尝试最多输出一条 model.usage 调试日志。
- 缓存读写别名及混合写入字段的口径只用合成数据验证，生产网关的组合尚未核实。
传输层未通过请求或响应暴露的凭证无法按值匹配。

## 合成日志示例

```json
{
  "turn_id": "7d940e07da90bbf819f9b58f2e19e254",
  "request_id": "synthetic-request",
  "attempt": 2,
  "retry_count": 1,
  "role": "worker",
  "request_model": "auto",
  "tier": "quality",
  "reported_model": "auto",
  "reported_source": "response.model",
  "routed_model": "fixture-v2",
  "routed_source": "response.routed_model",
  "status": "completed",
  "usage": {
    "input": {"value": 1000, "source": "response.usage.input_tokens"},
    "output": {"value": 0, "source": "response.usage.output_tokens"},
    "cached": {"value": 800, "source": "response.usage.input_tokens_details.cached_tokens"}
  },
  "input_total": 1000,
  "cache_ratio": 0.8
}
```

用 `go test ./internal/llm ./internal/modelusage -run Usage` 复现。
样本不含凭证、路由原值、正文或工具结果。
