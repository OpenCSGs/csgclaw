# 飞书绑定检查清单

## 绑定前

1. 智能体已创建并可启动。
2. 飞书应用已创建，拿到 App ID。
3. App Secret 只放在环境变量/文件/stdin。
4. 确认绑定的是正确智能体（`--agent`）。
5. 确认是 bot 还是 human 身份。

## 绑定 bot

```bash
export FEISHU_APP_SECRET="<secret>"
csgclaw-cli participant bind \
  --channel feishu \
  --feishu-kind bot \
  --agent <agent-name-or-id> \
  --app-id <app-id> \
  --app-secret-env FEISHU_APP_SECRET \
  --restart
```

## 绑定飞书管理员（human 当前仅支持管理员）

```bash
csgclaw-cli participant bind \
  --channel feishu \
  --feishu-kind human --admin \
  --open-id <open-id> \
  --name "<name>"
```

## 验证

```bash
csgclaw-cli -o json participant list --channel feishu
csgclaw-cli participant app-info --channel feishu --agent-id <agent-id>
```

- 参与者状态应为 active。
- `app-info` 能看到正确的 app 信息。
- 在飞书发一条消息，确认智能体有回复。

## 常见问题

| 现象 | 可能原因 | 处理 |
| --- | --- | --- |
| 飞书收不到消息 | bot 未绑定/未重启 | 重新 bind，加 `--restart` |
| 绑定到了错误智能体 | `--agent` 用错 | 先 `participant list` 核对 |
| 密钥报错 | env 未导出/文件路径错 | 检查 `--app-secret-env` 或 `--app-secret-file` |
| `app-info` 为空 | agent 没有飞书 bot 绑定 | 先完成 bot 绑定 |
| 写 App 配置被拦截 | 运行时安全限制 | 到 CSGClaw UI 修改 |

## 安全

- 不打印 App Secret、Verification Token、Encryption Key。
- 不把 `--exec-provider` 输出贴到公开回复。
- 不在截图、日志、文档中暴露密钥。
