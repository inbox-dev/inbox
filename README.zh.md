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

在 Markdown 文件里写下任务并保存，Inbox 在后台调用你本机的 AI CLI（`codex`、`agy`、`grok` 或 `pi`）执行，把结果写回同一个文件；要继续就直接在末尾回复，做完自动按项目归档。

单个 Go 二进制文件，无第三方 Go 依赖，任意文本编辑器或纯命令行开箱即用。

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

> 前置条件：本机先装好并登录至少一个受支持的 CLI（`codex`、`agy`、`grok` 或 `pi`）。

### 升级

```sh
inbox update --check   # 检查最新版本并查看升级说明
inbox update           # 自动升级 CLI（Homebrew 或二进制）、已装插件与后台服务
```

## 快速开始

初始化工作区（默认 `~/inbox`，可通过 `INBOX_HOME` 修改）并启动监听：

```sh
inbox init
inbox config set unattended true
inbox run
```

之后直接改文件或敲命令都可以：

**用编辑器** — 在 `~/inbox/new.md` 写下需求保存，跑完的结果会出现在 `~/inbox/done/`。想追问就在文件底部 `## Reply`（中文工作区为 `## 回复`）下面接着写并保存：任务运行中直接回复会打断续跑，以 `next:` 开头则排队到本轮结束后自动继续；写 `close` 保存即归档。

**用命令行** — 新开一个终端直接操作（不常驻监听时可用 `inbox run --once` 跑完当前队列，`inbox close` 后再跑一次 `--once` 即可完成归档）：

```sh
inbox doctor
TASK=$(inbox submit "总结这个仓库的结构")
inbox list
inbox show "$TASK"
inbox reply "$TASK" "精简成 3 条要点"
inbox close "$TASK"
inbox projects && inbox search "仓库"
```

## 目录结构

```text
~/inbox/
├── new.md              # 写下需求保存即派发
├── action/             # 需要你处理、拍板或出错的任务
├── doing/              # 后台正在执行
├── done/               # 已完成待查看
├── later/              # 暂缓任务（为空时自动隐藏）
├── projects/           # 按项目整理的归档、产物与知识库
├── settings/           # config.json、contract.md、schedules
└── .inbox/             # 内部任务数据与运行状态
```

`action/`、`doing/`、`done/`、`later/` 与 `projects/*/archive/` 下的任务条目默认使用指向 `.inbox/tasks/<id>/receipt.md` 的硬链接（跨分区自动回退软链），因此 VS Code、Obsidian、Neovim 以及 Windows（无需管理员权限或开发者模式）都能直接使用原生文件目录浏览和回复。

## 支持的 Harness

| Harness | 命令 | 状态 | 说明 |
|---|---|---|---|
| **Codex** | `codex` | 已支持 | 会话续聊、流式进度、额度快照、沙箱控制 |
| **Antigravity** | `agy` | 已支持 | 原生 Hook 协议、会话续聊、断线重试 |
| **Grok Build** | `grok` | 已支持 | 流式 JSON、会话续聊、沙箱配置 |
| **Pi** | `pi` | 已支持 | JSON 模式、会话续聊、思考强度配置 |
| **Claude Code** | `claude` | 不支持 | 作者已经被封号了，礼尚往来，不准备支持 |

> 各 Harness 适配器在 `internal/harness/` 下解耦实现，欢迎社区提 PR 新增或维护其他本地 CLI。

## 常用命令

| 命令 | 说明 |
|---|---|
| `inbox init` | 检测本机已装 CLI，初始化工作区并生成 `welcome` 示例任务 |
| `inbox doctor` | 检查 CLI 命令、项目目录与本机环境 |
| `inbox run [--once]` | 启动后台监听（`--once` 跑完当前队列后退出） |
| `inbox submit [TEXT]` | 提交新任务（支持 `--id`、`--project`、`--model`、`--plugin`） |
| `inbox list [--all] [--json]` | 查看活跃任务（`--all` 包含已归档） |
| `inbox show [--path] ID` | 打印任务回执（`--path` 输出文件路径） |
| `inbox reply ID [TEXT]` | 继续对话或发控制指令（`stop` / `later` / `now` / `close` / `restore`） |
| `inbox close ID` | 关闭并归档任务 |
| `inbox projects [add\|import\|rm]` | 管理已注册仓库（支持从 Codex / VS Code / Cursor 一键导入或扫描目录）与项目总览 |
| `inbox archive` / `search` | 浏览按月归档和全文历史搜索 |
| `inbox service plan\|install\|uninstall` | 注册系统后台服务（`launchd` / `systemd` / Task Scheduler） |
| `inbox api <subcommand>` | Client Interface v1（`internal/api/types.go`）JSON 命令 |

## 编辑器插件（可选）

不装插件也能正常使用。需要自动分屏、`.inbox/` 日志预览或快捷粘贴附件时，[`clients/`](clients/) 提供了可选插件，每次 [GitHub Release](https://github.com/inbox-dev/inbox/releases) 也会附带打包好的 `inbox-vscode.vsix` 和 `inbox-obsidian.zip`：

- **VS Code / Cursor 扩展**（`inbox-dev.inbox`）— 轻量原生增强：自动分屏（左回执右产物）、右侧开链接与 `.inbox/` 日志预览、粘图/长文本转附件。从 Release 下载后执行 `code --install-extension inbox-vscode.vsix`（Cursor 用 `cursor`）即可安装。
- **Obsidian 插件**（`inbox-agents`，自动同步分发仓 [`inbox-dev/inbox-obsidian`](https://github.com/inbox-dev/inbox-obsidian)）— 同款轻量原生增强（自动分屏、日志预览、粘贴附件、工作区隐藏/排序对齐与彩色语义图标，无独立侧边栏），支持 BRAT（填 `inbox-dev/inbox-obsidian`）或解压 `inbox-obsidian.zip` 到 `<Vault>/.obsidian/plugins/inbox-agents/`。
- **TypeScript SDK** — 基于 [`clients/sdk/`](clients/sdk/) 自建客户端

## 文档

- [Why Files? — Maildir for AI Agents](docs/design/why-files.md)

## 开发

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## 开源许可

由 [Novice (@Nov1c444)](https://github.com/Nov1c444) 维护 · [Issues](https://github.com/inbox-dev/inbox/issues) · [Discussions](https://github.com/inbox-dev/inbox/discussions) · [贡献指南](CONTRIBUTING.md)

[MIT](LICENSE)
