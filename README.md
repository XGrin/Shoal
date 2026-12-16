# Shoal

[![CI](https://github.com/XGrin/Shoal/actions/workflows/ci.yml/badge.svg)](https://github.com/XGrin/Shoal/actions/workflows/ci.yml)

Shoal is a native workspace for Claude Code, Codex, and Pi across macOS, Windows, Linux, iOS, and Android.

*English | [简体中文](README.zh-CN.md)*

## Desktop app

Visit [GitHub Releases](https://github.com/XGrin/Shoal/releases/latest) and choose the desktop package for your platform (macOS, Windows, or Linux).

Open a project folder and choose an agent to start a conversation. Give parallel tasks separate Git worktrees, review diffs and run terminal commands alongside your chat, or start a session directly from a GitHub issue or pull request.

## Mobile app

Connect your iPhone, iPad, or Android device to a computer or server running Shoal Engine. Check progress, review changes, and handle approval requests from your phone or tablet. Your agents keep running on the host.

Shoal is a native app built with Go and [MyGo](https://github.com/egoist/mygo). It runs locally by default and keeps session history on your machine. No Shoal account is required.

## Headless mode

[Shoal Engine](https://github.com/XGrin/Shoal/releases/latest) runs independently of the desktop app on macOS, Windows, and Linux. Run it on an always-on computer or server so your agents can keep working when you disconnect. Reconnect from any device to pick up the same session.

## Multi-device access (optional)

In the desktop app, open **Settings → Remote access** and generate a pairing code. On the other device, choose **Add remote host**, paste the code, and enter the host address if needed. Sessions from all your hosts appear together in one sidebar.

Devices connect directly over a LAN or a private network such as Tailscale. Pairing codes contain access credentials. Use them only on trusted devices. You can revoke access at any time in Settings.
