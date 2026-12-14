<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
    <img src="assets/inbox-logo.svg" alt="Inbox" width="84">
  </picture>
</p>

<h1 align="center">Inbox</h1>

<p align="center">
  本地 AI 编程代理的 <a href="https://cr.yp.to/proto/maildir.html">Maildir</a> 纯文本收件箱。
</p>

<p align="center">
  <a href="https://github.com/inbox-dev/inbox/actions/workflows/check.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/inbox-dev/inbox/check.yml?branch=main&style=flat-square&label=CI"></a>
  <a href="https://github.com/inbox-dev/inbox/releases"><img alt="Release" src="https://img.shields.io/github/v/release/inbox-dev/inbox?style=flat-square&label=release&color=2563EB"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-111827?style=flat-square"></a>
</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh.md">简体中文</a>
</p>

在 Markdown 文件里写下任务并保存，Inbox 在后台调用本机 AI CLI（`codex`、`agy`、`grok` 或 `pi`）执行，把结果写回同一个文件；做完按项目归档。

<p align="center">
  <img src="assets/inbox-flow.svg" alt="Inbox 流程：new.md 到 doing/ 到 action/ 或 done/，经 close 归档至 projects/，底部 ## Reply 回到 doing/" width="880">
</p>

## 安装

```sh
# macOS / Linux (Homebrew)
brew install inbox-dev/tap/inbox

# macOS / Linux (安装脚本)
curl -fsSL https://raw.githubusercontent.com/inbox-dev/inbox/main/install.sh | sh

# Windows (PowerShell)
irm https://raw.githubusercontent.com/inbox-dev/inbox/main/install.ps1 | iex
```

<details>
<summary>从源码编译（需要 Go 1.26+）</summary>

```sh
git clone https://github.com/inbox-dev/inbox.git && cd inbox
sh install.sh --from-source
```

</details>

需要本机先安装并登录至少一个受支持的 CLI；后续升级直接运行 `inbox update`。

## 快速开始

```sh
inbox init
inbox run
```

用任意编辑器打开 `~/inbox`：在 `new.md` 写下任务并保存，跑完的结果会出现在 `done/`。想继续聊就在文件底部 `## 回复` 下续写保存，写 `close` 即归档。

也可以直接用命令行操作：

```sh
TASK=$(inbox submit "总结这个仓库的结构")
inbox list
inbox reply "$TASK" "精简成 3 条要点"
inbox close "$TASK"
```

更多命令见 `inbox --help`（`doctor`、`projects`、`search`、`service`、`update`、`api`）。

## 目录结构

```text
~/inbox/
├── new.md       # 写下任务保存即派发
├── action/      # 需要你处理、拍板或出错
├── doing/       # 后台执行中
├── done/        # 已完成待查看
├── later/       # 暂缓（为空时自动隐藏）
├── projects/    # 按项目归档的任务、产物与知识
├── settings/    # config.json、contract.md、schedules
└── .inbox/      # 内部任务数据与运行状态
```

`action/`、`doing/`、`done/`、`later/` 和 `projects/*/archive/` 下的任务文件都是指向 `.inbox/tasks/<id>/receipt.md` 的硬链接，任意编辑器和命令行操作的都是同一份文件。

## 支持的 CLI

| Harness | 命令 | 状态 |
|---|---|---|
| **Codex** | `codex` | 已支持 |
| **Antigravity** | `agy` | 已支持 |
| **Grok Build** | `grok` | 已支持 |
| **Pi** | `pi` | 已支持 |
| **Claude Code** | `claude` | 不支持 — 作者已经被封号了，礼尚往来，不准备支持 |

## 编辑器插件（可选）

不装也能直接用。需要自动分屏、`.inbox/` 日志预览和粘贴附件时，可安装可选插件（打包产物同样附在 [GitHub Releases](https://github.com/inbox-dev/inbox/releases)）：

```sh
inbox client install vscode    # VS Code / Cursor
inbox client install obsidian  # Obsidian（也支持 BRAT：inbox-dev/inbox-obsidian）
```

自建客户端见 [`clients/sdk/`](clients/sdk/)。

## 开源许可

由 [Novice (@Nov1c444)](https://github.com/Nov1c444) 维护 · [Issues](https://github.com/inbox-dev/inbox/issues) · [Discussions](https://github.com/inbox-dev/inbox/discussions) · [贡献指南](CONTRIBUTING.md)

[MIT](LICENSE)
