<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
  <img src="assets/inbox-logo.svg" alt="Inbox" width="84">
</picture>

# Inbox

[English](README.en.md) · [Brand Assets](assets/README.md) · [为什么用文件？](docs/why-files.md)

**Maildir for AI Agents — 极轻的纯文本 AI 任务后台 Watcher。**

<!-- 15 秒演示 GIF 预留位：录制完成后放到 assets/demo.gif 并取消下方注释
<p align="center">
  <img src="assets/demo.gif" alt="Inbox 15-second demo: init, submit, receipt, reply, archive" width="760">
</p>
-->

> **当前版本定位（`v0.1` 自用开源）**
> Inbox 目前是作者高频自用并持续打磨的开源 `v0.1` 版本，**纯命令行 / 任意文本编辑器开箱即用，不强制装任何插件**。
> 当前内置支持 **`codex`**、**`agy`**、**`grok`**、**`pi`** 四个本机 AI CLI（**Claude Code 支持计划后续补齐**）。

## 30 秒快速开始

前置条件：本机已安装并登录至少一个受支持的 AI CLI（`codex` / `agy` / `grok` / `pi`）。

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
<summary>从源码编译 / 指定自定义工作区目录</summary>

需要 Go 1.26+：

```sh
git clone https://github.com/inbox-dev/inbox.git && cd inbox
sh install.sh --from-source
```

默认工作区为 `~/inbox`，可通过环境变量 `INBOX_HOME=/path/to/ws` 或全局参数 `inbox --workspace /path/to/ws <cmd>` 隔离任意工作区。

</details>

## 纯 CLI 与纯文本工作流

`inbox init` 会自动探测本机已安装的 AI CLI，一路回车即可在 `~/inbox` 建立工作区并生成引导任务 `welcome`：

1. **检查环境**：`inbox doctor`
2. **启动监听**：`inbox run`（单次批处理可用 `inbox run --once`；常驻后台可用 `inbox service install`）
3. **提交任务**：运行 `inbox submit "总结这个仓库的结构"`，或直接编辑并保存 `~/inbox/new.md`
4. **查看与续聊**：
   ```sh
   inbox list                      # 查看活跃任务
   inbox show <TASK_ID>            # 直接在终端阅读回执
   inbox reply <TASK_ID> "按方案 A 继续"
   inbox close <TASK_ID>           # 关闭并自动按项目归档
   ```
   也可以用任意编辑器打开回执（macOS/Linux 在 `action/`、`doing/`、`done/`；Windows 免软链无需管理员权限，直接用 `inbox list` / `inbox show` / `projects/INDEX.md`），在 `## 你的答复` 下输入文字并保存。
5. **回顾历史**：`inbox projects` · `inbox archive` · `inbox search <关键词>`

## 设计原则

1. **双视图 + 隐藏底座**：原始任务数据、状态与队列收进 `.inbox/`；顶层按天然字母序展开**工作视图**（`new.md`、`action/`、`doing/`、`done/`、空时隐藏的 `later/`）与**项目回顾视图**（`projects/<project>/{INDEX.md, archive/, artifacts/, knowledge/}`）。
2. **零负担投递，自动项目治理**：写需求时不必先选项目；任务关闭后自动按项目与月份归档进 `projects/<project>/archive/` 并刷新 `INDEX.md`，改一行 frontmatter 的 `project:` 即可无损重分类。
3. **单一静态 Go 二进制**：核心 Watcher 零第三方 Go 依赖、零 Node 运行时依赖，支持 macOS / Linux / Windows（`amd64` / `arm64`）。
4. **薄客户端接口**：不装插件即可完成全流程；需要侧边栏或富媒体预览时，可通过 [Client Interface v1](docs/client-protocol.md)（Unix Socket / 带 Token 的 `127.0.0.1` HTTP+SSE + `inbox api` JSON）接入 `clients/` 下的可选 VS Code / Obsidian 插件或自建客户端。

## 文档与扩展

- 为什么选择文件驱动：[docs/why-files.md](docs/why-files.md)
- 系统架构：[docs/architecture.md](docs/architecture.md)
- Client Interface v1 协议：[docs/client-protocol.md](docs/client-protocol.md)
- 插件契约与内置 Dreaming：[docs/plugins.md](docs/plugins.md)
- Homebrew Tap 发布说明：[docs/homebrew-tap.md](docs/homebrew-tap.md)
- 可选可视化客户端（VS Code / Obsidian / TypeScript SDK）：[clients/README.md](clients/README.md)

## 开发与测试

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## 开源许可

[MIT](LICENSE)
