<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
  <img src="assets/inbox-logo.svg" alt="Inbox" width="84">
</picture>

# Inbox

[English](README.en.md) · [Brand Assets](assets/README.md)

**Maildir for AI Agents — 纯文本驱动的极轻 AI 任务后台 Watcher，双视图信息架构 + 标准多端客户端接口。**

写下一份 Markdown 需求，由后台 Watcher 驱动 Codex、agy、Grok 或 pi 执行并原子交回回执；**不装任何编辑器插件就能用**，也可以通过 **Client Interface v1**（本地 Unix Socket / HTTP+SSE + `inbox api` JSON）接入 VS Code、Obsidian、Web UI 或任意自定义客户端。

为什么选择纯文本文件驱动与双视图架构？参见 [docs/why-files.md](docs/why-files.md)。

## 设计原则

1. **双视图 + 隐藏底座**：原始任务数据、状态与队列收进隐藏目录 `.inbox/`；顶层按天然字母序 **`action` → `doing` → `done` → `later` → `projects` → `settings`** 展开：**工作视图**（`new.md`、`action/`、`doing/`、`done/`、空时自动隐藏的 `later/`，零 `0/1/2/3` 前缀）与**项目回顾视图**（`projects/<project>/{INDEX.md, archive/, artifacts/, knowledge/}`）。
2. **零负担投递，自动项目治理**：在 `new.md` 写需求时不用提前选项目；任务闭环后自动按项目与月份归档进 `projects/<project>/archive/` 并刷新 `INDEX.md`，改一行 frontmatter 的 `project:` 即可无损重分类。
3. **单一静态 Go 二进制**：核心 Watcher 零第三方 Go 依赖、零 Node 运行时依赖，支持 macOS / Linux / Windows。
4. **客户端即薄适配器**：VS Code（`inbox-dev.inbox`，工作视图 + 项目与归档双面板 + 全局搜索 + 虚拟日志防炸树，零应用包补丁）与 Obsidian 插件位于 `clients/`，统一经由 [Client Protocol v1](docs/client-protocol.md) 与后台交互。

## 快速开始

需要 Go 1.26+（仅编译核心；构建编辑器插件需要 Node.js 22+），并另行安装登录你要使用的 AI 执行器（`codex` / `agy` / `grok` / `pi`）。

```sh
git clone https://github.com/inbox-dev/inbox.git
cd inbox
go build -o ~/.local/bin/inbox ./cmd/inbox

inbox --workspace ~/inbox init
inbox --workspace ~/inbox run
```

或者使用一键安装脚本：

```sh
curl -fsSL https://raw.githubusercontent.com/inbox-dev/inbox/main/install.sh | sh
```

## 工作流

1. 运行 `inbox --workspace ~/inbox init` 后，打开 `action/welcome.md` 30 秒上手；在 `~/inbox/new.md` 写下需求并保存（或运行 `inbox submit "解释登录错误的原因"`），不必提前选项目。
2. Watcher 收到任务后自动调度执行器处理，并将结果原子写入 `.inbox/tasks/<id>/receipt.md`，同时在顶层 `action/`、`doing/`、`done/` 投影可读链接。
3. 用任意编辑器打开回执，在 `## 你的答复` 下继续回复并保存（或运行 `inbox reply TASK_ID "按建议继续"`），即可在原会话续聊或中断改向。
4. 输入 `close` 归档后，任务立刻离开工作视图，自动出现在 `projects/<project>/archive/YYYY-MM/` 与 `INDEX.md` 中；也可随时用 `inbox projects`、`inbox archive` 或 `inbox search` 回顾历史。

## Client Interface v1（面向可视化客户端与外部扩展）

运行 `inbox run` 时，后台会在 `.inbox/state/api.json` 发布本地安全接口（Unix Socket 或带 Bearer Token 的 `127.0.0.1` HTTP+SSE）；后台未运行时也可用等价的 `inbox api` JSON 子命令：

```sh
inbox api workspace
inbox api projects
inbox api list
inbox api receipt TASK_ID
inbox api reply TASK_ID --expected-version <sha256> "继续实现"
inbox api action TASK_ID later
inbox api attach --task TASK_ID --name note.txt --file /path/to/note.txt
inbox api resolve-link --source /path/to/receipt.md --href attachments/note.txt#L1-L20
inbox api events
```

完整接口规范见 [docs/client-protocol.md](docs/client-protocol.md)，插件契约与内置 **Dreaming** 知识/成果巩固插件见 [docs/plugins.md](docs/plugins.md)，系统架构见 [docs/architecture.md](docs/architecture.md)。

## 可视化客户端（可选）

`clients/` 目录提供基于 TypeScript + pnpm + tsdown + Vitest + Biome 构建的薄客户端：

- **VS Code / Cursor 扩展**（`clients/vscode/`，ID `inbox-dev.inbox`）：使用官方 `DocumentLinkProvider` 与 `DocumentPasteEditProvider`、实时 SSE 刷新，**零应用包补丁**。
- **Obsidian 桌面插件**（`clients/obsidian/`）：独立任务视图、草稿保护与外部文件预览。
- **SDK**（`clients/sdk/`）：零运行时依赖 TypeScript 客户端与协议类型源，方便构建 Web UI、菜单栏工具或自定义集成。

打包与测试：

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## 开源许可

[MIT](LICENSE)
