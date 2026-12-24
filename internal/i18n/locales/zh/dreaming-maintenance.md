执行每日 Dreaming 知识与成果巩固：
1. 运行 `inbox plugin dreaming collect --require-clean --out TASK/scratch/dreaming-batch.json` 采集增量任务。
2. 运行 `inbox plugin dreaming audit-artifacts --out-json TASK/scratch/artifacts-audit.json --out-md TASK/scratch/artifacts-suggestions.md` 执行只读成果体检。
3. 参照 `inbox plugin dreaming prompts consolidate-topic` 按主题原位更新 `projects/<project>/knowledge/`（AI 整理内容须标明未经用户复核）。
4. 参照 `inbox plugin dreaming prompts maintain-ideas` 核对 `projects/ideas.md`（`ideas list|update|retire|prune`）与 `projects/pins.md`（仅允许 `pins list|update` 刷新进展，绝不自动删除置顶）。
5. 运行 `inbox plugin dreaming validate` 通过预算与断链校验后，执行 `inbox plugin dreaming commit --batch-json TASK/scratch/dreaming-batch.json` 完成原子提交。
