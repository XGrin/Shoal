# Shoal 构建

在仓库根目录运行 `make help` 查看目标。使用 GNU Make、go.mod 指定的 Go 版本和已缓存的 Go 模块。所有产物位于 `build/`。MyGo 首次构建可能下载平台原生库，Android 还需要 Gradle 及其依赖。按仓库约定在 Docker 中准备依赖。

## 独立 Engine

运行 `make engine` 构建本机版本，或按目标系统交叉编译。仅需 Go 工具链和已缓存的 Go 依赖，构建时关闭 CGO。

| 命令 | 默认架构 | 其他架构示例 |
|---|---|---|
| `make engine-macos` | arm64 | `make engine-macos MACOS_ARCH=amd64` |
| `make engine-windows` | amd64 | `make engine-windows WINDOWS_ARCH=arm64` |
| `make engine-linux` | amd64 | `make engine-linux LINUX_ARCH=arm64` |

每个目标在 `build/engine/<GOOS>-<GOARCH>/` 生成独立服务端 `shoald` 和管理工具 `shoalctl`。macOS 的 GOOS 为 `darwin`，Windows 文件带 `.exe` 后缀。

## 桌面与 Android

| 命令 | 默认目标 | 产物与要求 |
|---|---|---|
| `make macos` | Apple 芯片和 Intel 通用版 | 在 macOS 上生成 .app 和 DMG，默认使用临时签名 |
| `make windows` | amd64 | EXE 和安装程序，需要 NSIS 的 makensis |
| `make windows-portable` | amd64 | EXE 和配套资源，分发时保留同目录的 DLL 和资源 |
| `make linux` | amd64 | tar.gz、DEB、RPM 和 PKGBUILD |
| `make android` | arm64-v8a、armeabi-v7a、x86_64 | APK 和 AAB，需要 JDK、Android SDK 和 NDK |

用 `make macos MACOS_ARCH=arm64` 构建单架构应用。Windows 和 Linux 可分别指定 `WINDOWS_ARCH=arm64` 和 `LINUX_ARCH=arm64`。同平台同架构的两种 Windows 构建共用输出目录。

当前 Android 配置使用调试密钥签名。上架前需要配置正式签名。macOS 对外分发前需要完成 Developer ID 签名和公证。

## iOS

在仓库根目录运行。需要 macOS、完整 Xcode、Make、Git、go.mod 指定的 Go 和已有模块缓存。默认使用 /Applications/Xcode.app，可通过 DEVELOPER_DIR 指定其他安装。构建全程离线。一次指定多个目标时按顺序执行。

| 目标 | iOS 17+（默认） | iOS 16+（兼容） |
|---|---|---|
| arm64 未签名 IPA | `make ipa` | `make ipa-ios16` |
| 模拟器应用 | `make ios-simulator` | `make ios16-simulator` |

真机产物位于 `build/ios-arm64/{ios17,ios16}/`，模拟器产物位于 `build/ios-simulator/{ios17,ios16}/`。交付时核对同目录最新成功构建的 build-info.json 和产物摘要。IPA 需自行签名后安装。分别在对应系统上验证启动、连接和收起键盘后再点编辑框。

## 补丁维护

运行 `make mobile-check` 检查两个 SDK、两套补丁及键盘回归。脚本复制当前工作区源码和缓存中的 MyGo，在临时副本替换模块，同时检查 CLI 与 UI 的来源。源码摘要覆盖 cmd、internal、resources、go.mod、go.sum 和 mygo.json，包括本地修改。

在 `patches/mygo/<go.mod 中的版本>/` 中，每行登记一个补丁文件名。兼容构建先应用 ios16.series，随后两个版本均应用 common.series。键盘修复由 iPhone 和 iPad 共享。升级 MyGo 时按新版本重新核对补丁上下文和上游修复，更新清单及对应回归测试，运行预检和以上四个目标。构建失败时以当前命令错误为准，已有产物可能来自上一次构建。

## GitHub Actions

- **CI** 在 main 推送、面向 main 的 PR 和手动运行时执行。仅修改双语 README 或 docs 下 Markdown 的 PR 执行文档检查。其余变更执行三平台原生测试、Race、静态检查、依赖边界、Engine 双架构交叉编译、iOS 模拟器和 Android 构建。分支保护使用 `CI Gate`。
- **Distribution** 每天北京时间 02:23 检查 main。提交与上次成功的定时构建相同时跳过。也可以在 Actions 中手动运行。构建包和 SHA256SUMS 保留 7 天。
- 发行时先在 main 更新 mygo.json 的 version。推送与版本一致的标签（如 `v0.1.0`）后，流程检查提交归属、复用 CI 并生成 GitHub Release 草稿。当前签名状态见各平台说明，发布前人工核对安装和升级体验。

发行清单包括 macOS 通用 DMG、Windows 两种架构安装程序、Linux 两种架构 tar.gz、Android APK、两种最低系统版本的未签名 IPA 和六个独立 Engine 压缩包。Engine 与桌面端的双架构均为 amd64 和 arm64。下载全部产物到同一目录后，用 `shasum -a 256 -c SHA256SUMS` 验证。
