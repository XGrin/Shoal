# Shoal iOS 构建

在仓库根目录运行。需要 macOS、完整 Xcode、Make、Git、go.mod 指定的 Go 和已有模块缓存。默认使用 /Applications/Xcode.app，可通过 DEVELOPER_DIR 指定其他安装。构建全程离线。一次指定多个目标时按顺序执行。

| 目标 | iOS 17+（默认） | iOS 16+（兼容） |
|---|---|---|
| arm64 未签名 IPA | `make ipa` | `make ipa-ios16` |
| 模拟器应用 | `make ios-simulator` | `make ios16-simulator` |

真机产物位于 `build/ios-arm64/{ios17,ios16}/`，模拟器产物位于 `build/ios-simulator/{ios17,ios16}/`。交付时核对同目录最新成功构建的 build-info.json 和产物摘要。IPA 需自行签名后安装。分别在对应系统上验证启动、连接和收起键盘后再点编辑框。

## 补丁维护

运行 `make mobile-check` 检查两个 SDK、两套补丁及键盘回归。脚本复制当前工作区源码和缓存中的 MyGo，在临时副本替换模块，同时检查 CLI 与 UI 的来源。源码摘要覆盖 cmd、internal、resources、go.mod、go.sum 和 mygo.json，包括本地修改。

在 `patches/mygo/<go.mod 中的版本>/` 中，每行登记一个补丁文件名。兼容构建先应用 ios16.series，随后两个版本均应用 common.series。键盘修复由 iPhone 和 iPad 共享。升级 MyGo 时按新版本重新核对补丁上下文和上游修复，更新清单及对应回归测试，运行预检和以上四个目标。构建失败时以当前命令错误为准，已有产物可能来自上一次构建。
