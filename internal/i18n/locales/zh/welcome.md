欢迎来到 **Inbox** —— *AI Agent 的纯文本收件箱（Maildir for AI Agents）*。

工作区把**每日工作台**与**长期项目沉淀**自然分开：
- **工作视图**（`new.md`、`action/`、`doing/`、`done/`，有暂缓项时自动出现 `later/`；Windows 无软链模式可用 `inbox list` / `inbox show`）：在 `new.md` 写下需求保存，或运行 `inbox submit` 即可，不必提前选项目。
- **项目回顾视图**（`projects/`）：任务关闭后自动按项目与月份归档进 `projects/<project>/archive/`，并刷新 `INDEX.md` 总览，产出物（`artifacts/`）与知识（`knowledge/`）也集中保存在同一处。
- **隐藏底座**（`.inbox/`）：原始任务目录与 Inbox 状态留在后台，不打扰日常视野。

**30 秒上手**：
1. 启动 `inbox run` 后，在下方 `## 回复` 里随便写一句话保存（或运行 `inbox reply welcome "你好"`），体验原位继续。
2. 或者直接写 `close` 保存（或运行 `inbox close welcome`）——看它立刻离开工作视图，并自动归档到 `projects/{{.DefaultProject}}/` 与 `INDEX.md`。