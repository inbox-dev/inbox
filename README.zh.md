<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
  <img src="assets/inbox-logo.svg" alt="Inbox" width="88">
</picture>

# Inbox

**[Maildir](https://cr.yp.to/proto/maildir.html) for AI Agents — 纯文本驱动的极轻 AI 任务后台 Watcher。**

写下一份 Markdown 需求，由单一静态 Go 守护进程驱动本地 AI Harness 异步执行并原子交回回执，在同一份文件里继续对话或一键归档。

[![CI](https://img.shields.io/github/actions/workflow/status/inbox-dev/inbox/check.yml?branch=main&style=flat-square&label=CI)](https://github.com/inbox-dev/inbox/actions/workflows/check.yml)
[![Release](https://img.shields.io/github/v/release/inbox-dev/inbox?style=flat-square&label=release&color=2563EB)](https://github.com/inbox-dev/inbox/releases)
[![Go 1.26 · Zero Deps](https://img.shields.io/badge/Go-1.26%20%C2%B7%200%20deps-2563EB?style=flat-square)](go.mod)
[![Platforms](https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-111827?style=flat-square)](#30-秒快速开始)
[![License: MIT](https://img.shields.io/badge/license-MIT-111827?style=flat-square)](LICENSE)

[English](README.md) · [快速开始](#30-秒快速开始) · [工作区视图](#双视图工作区结构) · [设计笔记](docs/design/README.md)

</div>

<!-- 15 秒演示 GIF 预留位：录制完成后放到 assets/demo.gif 并取消下方注释
<p align="center">
  <img src="assets/demo.gif" alt="Inbox 15-second demo: init, submit, receipt, reply, archive" width="760">
</p>
-->

> [!NOTE]
> **当前版本定位（`v0.1` 自用开源）**
> Inbox 目前是作者高频自用并持续打磨的 `v0.1` 开源版本，**纯命令行 / 任意文本编辑器开箱即用，不强制装任何插件**。
> 当前内置支持 **`codex`**、**`agy`**、**`grok`**、**`pi`** 四个本机 AI Harness。

---

## 30 秒快速开始

> 前置条件：本机已安装并登录至少一个受支持的 Harness（`codex` / `agy` / `grok` / `pi`）。

### macOS / Linux（Homebrew）

```sh
brew install inbox-dev/tap/inbox
inbox init
inbox run
```

### macOS / Linux（一键安装脚本）

```sh
curl -fsSL https://raw.githubusercontent.com/inbox-dev/inbox/main/install.sh | sh
inbox init
inbox run
```

### Windows（PowerShell）

```powershell
irm https://raw.githubusercontent.com/inbox-dev/inbox/main/install.ps1 | iex
inbox init
inbox run
```

<details>
<summary>从源码编译 / 使用自定义工作区目录</summary>

需要 Go 1.26+（零第三方 Go 依赖）：

```sh
git clone https://github.com/inbox-dev/inbox.git && cd inbox
sh install.sh --from-source
```

默认工作区为 `~/inbox`，可通过环境变量 `INBOX_HOME=/path/to/ws` 或全局参数 `inbox --workspace /path/to/ws <cmd>` 隔离任意工作区。

</details>

---

## 10 秒看懂纯 CLI 闭环

`inbox init` 会自动探测本机已安装的 Harness，一路回车 30 秒建好工作区；不装任何编辑器插件即可完成全流程：

```sh
$ inbox doctor                                # 1. 检查 Harness 与工作区状态
$ TASK=$(inbox submit "总结当前仓库的架构")    # 2. 投递一条任务（或直接保存 ~/inbox/new.md）
$ inbox run --once                            # 3. 执行一轮（常驻监听用 inbox run）
$ inbox list                                  # 4. 查看活跃任务状态
$ inbox show "$TASK"                          # 5. 在终端直接阅读回执
$ inbox reply "$TASK" "补充成 3 条要点"        # 6. 原会话续聊（或在回执 ## 你的答复 下保存）
$ inbox close "$TASK" && inbox run --once     # 7. 关闭并自动按项目与月份归档
$ inbox projects && inbox search "架构"       # 8. 按项目回顾或全文检索历史
```

---

## 双视图工作区结构

原始任务与状态收进隐藏目录 `.inbox/`；顶层按天然字母序展开**工作视图**与**项目回顾视图**（零 `0-/1-/2-` 编号前缀）：

```text
~/inbox/
├── new.md                      # 随手写下需求保存即派发，不必提前选项目
├── action/                     # [工作视图] 待你拍板、待你动手或异常任务
├── doing/                      # [工作视图] 正在后台执行
├── done/                       # [工作视图] 已完成待验收
├── later/                      # [工作视图] 暂缓任务（空时自动隐藏）
├── projects/                   # [回顾视图] 按项目沉淀的归档、产出与知识
│   ├── INDEX.md                #   跨项目总览与最近 30 条归档
│   └── <project>/
│       ├── INDEX.md            #   单项目活跃任务、资产与时间线
│       ├── archive/YYYY-MM/    #   已关闭任务的按月归档链接
│       ├── artifacts/          #   长期交付产物
│       └── knowledge/          #   内置 Dreaming 插件巩固的知识库（可选）
├── settings/                   # config.json、contract.md、schedules/、skills/
└── .inbox/                     # 隐藏底座（queue/、tasks/<id>/、state/api.json）
```

> **Windows 兼容说明**：Windows 默认免符号链接运行（无需管理员或开发者模式），通过 `inbox list`、`inbox show`、`projects/INDEX.md` 或可选编辑器插件浏览任务，零权限报错。

---

## 支持的 Harness

| Harness | 命令 | 状态 | 备注 |
|---|---|---|---|
| **Codex** | `codex` | 已支持 | 原生会话续聊、流式进度、配额快照、沙箱控制 |
| **Antigravity** | `agy` | 已支持 | 原生 Hook 协议、会话续聊、瞬态连接退避重试 |
| **Grok Build** | `grok` | 已支持 | 流式 JSON 解析、会话续聊、沙箱配置 |
| **Pi** | `pi` | 已支持 | JSON 模式、会话续聊、思考强度配置 |
| **Claude Code** | `claude` | 不支持 | 作者已经被封号了，礼尚往来，不准备支持 |

---

## 常用命令速查

| 命令 | 用途 |
|---|---|
| `inbox init` | 自动探测本机 Harness，交互式建立工作区并生成 `welcome` 引导任务 |
| `inbox doctor` | 检查 Harness 命令、项目目录与跨平台运行提示 |
| `inbox run [--once]` | 启动后台 Watcher（加 `--once` 跑完当前队列即退出） |
| `inbox submit [TEXT]` | 通过命令行提交新任务（支持 `--id`、`--project`、`--model`） |
| `inbox list [--all] [--json]` | 查看工作视图活跃任务（`--all` 包含归档） |
| `inbox show [--path] ID` | 在终端打印指定任务的回执正文（`--path` 输出文件路径） |
| `inbox reply ID [TEXT]` | 向指定任务续聊或发送控制词（`stop` / `later` / `now` / `close` / `restore`） |
| `inbox close ID` | 排队关闭并归档指定任务 |
| `inbox projects` / `archive` / `search` | 查看项目总览、按项目浏览归档、全文检索（含历史轮次） |
| `inbox service plan\|install\|uninstall` | 注册系统后台服务（macOS launchd / Linux systemd / Windows Task Scheduler） |
| `inbox api <subcommand>` | Client Interface v1 离线 JSON 命令（`workspace`、`list`、`receipt`、`events` 等） |

---

## 核心特性与可选客户端

- **单一静态二进制**：核心 Watcher 零第三方 Go 依赖、零 Node.js 依赖，支持 macOS / Linux / Windows（`amd64` / `arm64`）。
- **原子交回与原位续聊**：Harness 只写 `.run/next-receipt.md`，由 Watcher 原子发布并保留你正在编辑的草稿；任务还在跑时直接回复即可中断并带新指令续跑原会话。
- **零侵入默认设置**：`native_config_mode` 默认为 `"inherit"`，绝不擅自改写你的全局 Harness 配置。
- **薄客户端接口（[Client Interface v1](docs/client-protocol.md)）**：不装插件即可用；需要侧边栏或粘贴附件体验时，可在 [`clients/`](clients/README.md) 选用零应用包补丁的 **VS Code / Cursor 扩展**（`inbox-dev.inbox`）、**Obsidian 插件**或零依赖 **TypeScript SDK**（[GitHub Releases](https://github.com/inbox-dev/inbox/releases) 亦随版附带预打包 `.vsix` 与 Obsidian `.zip`）。

---

## 文档导航

| 文档 | 内容 |
|---|---|
| [docs/design/](docs/design/README.md) | 设计笔记与架构取舍（先看 [Why Files?](docs/design/why-files.md)） |
| [docs/architecture.md](docs/architecture.md) | 仓库结构、磁盘格式与核心不变量 |
| [docs/client-protocol.md](docs/client-protocol.md) | Client Interface v1（Unix Socket / HTTP+SSE / `inbox api`） |
| [docs/plugins.md](docs/plugins.md) | Plugin Contract v1 与内置纯 Go **Dreaming** 插件 |
| [docs/homebrew-tap.md](docs/homebrew-tap.md) | Homebrew Tap 发布与自动更新说明 |
| [clients/README.md](clients/README.md) | VS Code / Obsidian / TypeScript SDK 构建与打包 |

## 开发与测试

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## 作者与开源许可

由 [Novice (@Nov1c444)](https://github.com/Nov1c444) 构建并自用维护 · [novice1218.xyz](https://novice1218.xyz) · [Issues](https://github.com/inbox-dev/inbox/issues) · [Discussions](https://github.com/inbox-dev/inbox/discussions) · [贡献指南](CONTRIBUTING.md)

基于 [MIT License](LICENSE) 开源。
