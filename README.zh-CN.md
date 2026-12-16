# Shoal

[![CI](https://github.com/XGrin/Shoal/actions/workflows/ci.yml/badge.svg)](https://github.com/XGrin/Shoal/actions/workflows/ci.yml)

Shoal 是一款跨平台原生编程智能体工作台，让你在 macOS、Windows、Linux、iOS 和 Android 上管理 Claude Code、Codex 和 Pi。

*[English](README.md) | 简体中文*

## 桌面应用

前往 [GitHub Releases](https://github.com/XGrin/Shoal/releases/latest)，选择与你的系统对应的桌面安装包（macOS、Windows 或 Linux）。

打开项目目录，选一个智能体就能开始对话。你可以为并行任务创建独立的 Git 工作树，在对话旁查看代码差异、运行终端命令，或直接从 GitHub Issue 和 PR 发起新会话。

## 移动应用

从 iPhone、iPad 或 Android 设备连接运行 Shoal Engine 的电脑或服务器。智能体在主机上执行任务，你可以随时用手机或平板查看进度、检查代码改动、回复消息和处理审批请求。

Shoal 是使用 Go 和 [MyGo](https://github.com/egoist/mygo) 构建的原生应用。默认在本机运行，会话记录保存在本机，无需注册 Shoal 账号。

## 无界面运行

[Shoal Engine](https://github.com/XGrin/Shoal/releases/latest) 可以在 macOS、Windows 和 Linux 上独立运行，无需启动桌面应用。把它部署在常开的电脑或服务器上，断开连接后智能体仍会继续工作。换一台设备连回来，就能接着处理同一个任务。

## 多设备访问（可选）

在桌面应用的「设置 → 远程访问」中生成配对码，然后在另一台设备上选择「添加远程主机」，粘贴配对码并按需填写主机地址。配对后，所有主机的会话都会出现在同一个侧边栏里。

设备通过局域网或 Tailscale 等私有网络直连。配对码包含访问凭据，请只在信任的设备上使用。你可以随时在设置中撤销授权。
