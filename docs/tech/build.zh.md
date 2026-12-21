# 构建与发布

本文说明仓库中的构建、测试与发布命令。

## 内置 Codex 版本

CSGClaw 在 `scripts/codex-cli-version.txt` 中固定内置 Codex CLI 为 `0.167.1`。
Shell、PowerShell、Docker 和发布构建均从 `/codex-cli/v<version>/<filename>` 下载同一版本，并在替换可执行文件前校验 `scripts/codex-cli-checksums.txt`。
`CODEX_CLI_DOWNLOAD_BASE_URL` 只覆盖镜像根地址，默认是 `https://csgclaw.opencsg.com/codex-cli`，不覆盖版本或校验值。
升级时，先将六个平台的官方完整包上传至镜像的 `v<version>/` 目录，核对上游发布的 SHA-256，再同时更新仓库内的版本和校验文件。
构建保留官方完整包的辅助程序、元数据和与 `bin/` 同级的资源目录。
Linux 命令执行需要包内的 `bwrap`，不能只复制 Codex 主程序。
内置 Codex 随 CSGClaw 源码升级，构建不再解析 `latest`。

CSGClaw 为新建和已有 Codex Agent 显式选择相同的 v1 记忆管线，关闭双写和专用记忆工具。
升级运行时后，记忆文档、模板和运行时重建仍遵循现有产品行为。
Shell 快照等上游稳定默认能力继续可用，不增加随版本变化的界面或配置入口。

## 默认构建

```bash
make
# 等价于：make build
```

默认构建会：

1. 将 Web UI 构建到 `web/static-dist/`。
2. 构建 `bin/csgclaw`、宿主平台的 `bin/csgclaw-cli`，并打包 `bin/codex` 和 `bin/rclone`。Windows 安装包还包含 WinFsp MSI。离线打包云盘组件时，可将 `CSGCLAW_DRIVE_DOWNLOAD_DIR` 指向包含官方 rclone ZIP 和 Windows MSI 的目录，保留原文件名。构建时按 SHA-256 校验已安装的文件，匹配时跳过下载和解压。经过校验的安装包保存在系统用户缓存目录的 `csgclaw/drive-downloads` 下，供其他构建目录复用。

`make build-all` 保留为 `make build` 的别名。应用内置 Codex，DeepSeek Harness 按需安装。

常用 target：

| Target | 说明 |
|---|---|
| `make build-server-bin` | 构建 `bin/csgclaw`、宿主平台的 `bin/csgclaw-cli` 和 bundled `bin/codex` |
| `make run` | 构建并运行 `csgclaw serve` |
| `make fmt` | 格式化 Go 源码 |
| `make test` | 运行 `go test ./...` |


CSGClaw 从当前登录账号的 `OpenCSGBaseURL` 提取域名，生成 Drive IAM 地址 `https://drive-iam.<域名>` 和 S3 地址 `https://drive.<域名>`。两个服务都使用 HTTPS 默认端口，站点的路径和端口不影响生成的地址。例如，登录 `https://qa.opencsg.com` 时，两个地址分别为 `https://drive-iam.qa.opencsg.com` 和 `https://drive.qa.opencsg.com`。CSGClaw 使用当前登录账号的个人 Access Key 调用 `getinfo?user_uuid=<uuid>`，校验响应中的 UUID，并使用 Drive 返回的桶名。挂载和文件操作共用 STS 凭据续期逻辑。每个 rclone 进程通过本机的 AWS 凭据接口读取临时凭据。进入到期前五分钟后，rclone 在下一次 S3 请求签名时领取凭据。所有传输和挂载共用续期结果，空闲挂载不触发续期。

## Windows 无 make 时

如果 Windows 环境没有 `make`，可以直接使用 PowerShell 构建脚本：

```powershell
.\scripts\build.cmd build
.\scripts\build.cmd build-server-bin
.\scripts\build.cmd desktop-package
.\scripts\build.cmd test
```

`build.cmd` 包装器会以当前进程级别的 `-ExecutionPolicy Bypass` 调用
`scripts/build.ps1`，不需要修改整机 PowerShell 执行策略。如果直接调用
PowerShell 脚本，请使用：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build.ps1 build
```

其中默认的 `build` 会对齐 `make build` 的行为：

1. 构建 Web UI 到 `web/static-dist/`。
2. 构建 `bin/csgclaw.exe`、宿主平台的 `bin/csgclaw-cli.exe` 和 bundled `bin/codex.exe`。


## Web UI

| Target | 说明 |
|---|---|
| `make web-install` | 使用固定 pnpm 工具链安装依赖 |
| `make web-dev` | 启动 Vite 开发服务器 |
| `make build-web` | 构建到 `web/static-dist/` |

修改 Vite 应用前请阅读 [Web 开发文档](web/development.zh.md)。

## 打包与发布

每个正式 `csgclaw` bundle 包含：

```text
csgclaw/
  bin/
    csgclaw[.exe]
    csgclaw-cli[.exe]            # release 宿主平台的伴生 CLI
    codex[.exe]                  # release 宿主平台的 bundled Codex CLI
    cua-driver[.exe]             # Cua Driver (MCP)
    cua-cursor-theme[.exe]
    cua-driver-uia.exe           # Windows
```

CSGClaw 平台到 Codex artifact 的统一映射维护在
[`scripts/codex-cli-platforms.txt`](../../scripts/codex-cli-platforms.txt)；Shell、
PowerShell 和 Docker 打包均读取该文件。正式 release 平台仍维护在
[`scripts/release-platforms.txt`](../../scripts/release-platforms.txt)。


| Target | 说明 |
|---|---|
| `make package` | 打包当前平台 |
| `make package-all` | 构建并打包当前平台产物 |
| `make desktop-package` | 在 macOS/Linux 构建当前平台的桌面安装包 |
| `make desktop-package-macos-signed VERSION=<version>` | 构建、签名、公证、验证并在本地归档 macOS 安装包；默认双架构。本机只打当前芯片时加 `DESKTOP_MACOS_TARGETS=arm64` 或 `amd64`；覆盖已有归档时加 `DESKTOP_MACOS_FORCE=1`。完整命令见 [Windows 与 macOS 发布指南](desktop/electron-desktop-signing.zh.md) |
| `scripts\build.cmd desktop-package` | 在 Windows 无需 `make` 构建桌面安装包 |
| `make desktop-package-oss VERSION=<version>` | 复用 `desktop-package` 构建并归档本机支持的 OSS 桌面产物 |
| `make desktop-oss-manifest VERSION=<version>` | 收齐三平台安装器后生成 `downloads.json` |
| `make desktop-oss-publish VERSION=<version>` | 严格检查三平台安装器并发布到 OSS |
| `make desktop-oss-upload-packages VERSION=<version> DESKTOP_OSS_TARGETS=<os-arch>` | 只上传指定桌面目标的不可变包，不修改 OSS channel JSON |
| `make release` | 构建配置的跨平台 release bundle |

发布 CI 使用 `.github/workflows/release.yml` 和 `.gitlab/ci.yml`。
GitHub tag 推送保持完整发布路径：将 Server/CLI bundle 和原生桌面安装包附加到对应的 GitHub Release，并把完整 Server/CLI 平台矩阵、两个 macOS DMG、Windows x64 安装器和 Electron 原生更新 feed 发布到 beta 或 release OSS channel。
未提供 `recovery_run_id` 时，手动运行 GitHub workflow 只接受 `vX.Y.Z-alpha.N`，并只填写一个 `desktop_target`；任务只构建该桌面目标并上传不可变包，不修改 `downloads.json`、`RELEASES` 或 `RELEASES.json`，下载地址会显示在 Actions Summary。
GitLab 保留原有上传到 `https://csgclaw.opencsg.com/releases/<tag>/` 的 SSH 发布链路，并继续发布 CSGClaw 产品镜像。
其桌面 job 是可选手动构建：成功的安装包作为 GitLab artifact 保留一天，不会上传到公开发布目录。
GitLab 的 macOS 和 Windows 桌面 job 需要提供并打上 `csgclaw-macos-arm64`、`csgclaw-macos-amd64`、`csgclaw-windows-amd64` tag 的原生 runner。

当 beta 发布只有一个桌面构建失败时，可手动运行同一 workflow，将已有 beta tag 填入 `version`，选择失败的 `desktop_target`，并填写原始 `recovery_run_id`。
恢复流程核对 tag 提交、成功 job 和尚未过期的 artifact ID，从原始提交重建该桌面目标，再合并已成功的包发布 GitHub Release 和 OSS channel。
原始产物保留一天，应在过期前执行恢复。
Windows 校验回归检查分别在 Windows PowerShell 和 PowerShell 7 中执行，CI 直接在其 PowerShell 7 宿主中调用打包脚本。

构建 Windows 官网安装程序需要 NSIS 3（`makensis`）。

桌面安装包采用如 `csgclaw-desktop_v0.4.3_darwin_arm64.dmg` 的命名。普通 `desktop-package` 在凭据缺失时仍保持 macOS ad-hoc、Windows 未签名的默认行为；严格本地 macOS target 在 Developer ID 或公证凭据不完整时会直接失败，不会产出半签名包。它复用 CI 已使用的 Forge 打包 target 和产物收集器，但不修改现有 GitHub workflow；只写入 `desktop/out/local/`，绝不上传 OSS。GitHub Release CI 会把桌面更新源配置到相互隔离的 `channels/<channel>/updates/`；桌面端后台检查并下载，只有下载完成后才提示用户安装。

OSS 桌面发布命令的完整说明见 [Electron Desktop OSS 发布](desktop/electron-desktop-oss-release.zh.md)。`desktop-package` 仍是单平台原子构建，OSS 上传只放在聚合命令中，避免并行 runner 使用不完整产物发布。

本地桌面构建文件统一维护在 `desktop/out/`：`input/` 是后端 bundle 中间件，`make/` 是 Forge 原始产物，`oss/` 是可上传版本、外部导入包和 channel manifest。仓库根 `dist/` 继续作为 Go release 与 CI runner 的临时平铺汇总目录。

GitHub `Release` 每次执行结束后，失败的 run 由 `.github/workflows/release-retry.yml` 自动处理：只重跑失败 job 及其依赖的后续 job，复用已经成功的平台构建和产物。每个发布 run 最多执行三次（首次执行加两次自动重试）；取消后不会自动重试，达到上限仍失败时保留失败状态供人工排查。手动重跑也计入同一上限。重试 workflow 合入默认分支后生效。

CI 和本地 macOS 签名打包共用 `scripts/macos-stapler.mjs` 处理 App/DMG 的贴票与票据验证。每条命令超时为三分钟；遇到临时网络错误时最多执行三次，两次等待分别为 30 秒、90 秒。重试复用现有产物，签名或票据错误立即失败，网络重试耗尽仍使 job 失败。命令级恢复失败后，继续由现有 workflow 级重试兜底。

## 相关文档

- [配置](config.zh.md)
- [架构](architecture.md)
- [Web 开发](web/development.zh.md)
- [Windows 与 macOS 发布指南](desktop/electron-desktop-signing.zh.md)
