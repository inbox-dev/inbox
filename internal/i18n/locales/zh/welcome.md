欢迎来到 **Inbox** —— *AI Agent 的纯文本收件箱（Maildir for AI Agents）*。

### 你能用它做什么

- **异步多任务派发**：在 `new.md` 写下需求保存（或运行 `inbox submit`），Inbox 在后台调用你本机的 AI CLI 执行，随时可在顶部 YAML frontmatter 指定 `project`、`engine`、`model`、`effort`。
- **原生编辑器工作台**：`action/`、`doing/`、`done/`、`later/` 均为标准目录（硬链接指向 `.inbox/`），VS Code、Obsidian、Neovim 开箱即用；搭配可选编辑器插件还支持自动分屏、`.inbox/` 日志预览与粘图/长文本转附件。
- **自动按项目沉淀**：关闭的任务自动按月归档到 `projects/<project>/archive/` 并刷新 `INDEX.md`，与交付产物（`artifacts/`）和项目知识（`knowledge/`）集中管理。
- **定时任务与命令行**：在 `settings/schedules/` 放 Markdown 即可跑定时任务；终端可用 `inbox list`、`inbox search`、`inbox doctor`、`inbox service install`。

### 常用回复指令

在任意任务回执底部的 `## 回复` 下方写入并保存：

| 写入内容 | 效果 |
|---|---|
| *（任意文字）* | 在同一会话中继续追问（若当前轮次正在运行，会先打断再续跑） |
| `next: <内容>` | 不打断当前轮次，排队等本轮跑完后自动继续 |
| `stop` | 立刻停止当前正在运行的轮次 |
| `later` / `now` | 移入 `later/` 暂缓区 / 从暂缓区恢复 |
| `close` | 关闭并归档到 `projects/<project>/archive/` |
| `restore` | 将已归档任务重新打开 |

### 30 秒上手

1. 启动 `inbox run`，在下方 `## 回复` 随便写一句话并保存（或运行 `inbox reply welcome "你好"`），体验原位续聊。
2. 需要让 Agent 操作本地代码仓库时，随时运行 `inbox projects import`（从 Codex / VS Code / Cursor 一键迁移）或 `inbox projects add <仓库路径>`，之后发任务会自动路由到对应仓库并加载它的 `AGENTS.md`。
3. 或者直接写 `close` 保存（或运行 `inbox close welcome`）——看它立刻离开工作视图，自动归档到 `projects/{{.DefaultProject}}/` 与 `INDEX.md`。
