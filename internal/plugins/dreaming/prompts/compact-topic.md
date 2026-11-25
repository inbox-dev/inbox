# Dreaming · Topic Compaction Guide

When `inbox plugin dreaming validate` reports `budget exceeded`, compact the oversized page back below 85% of its character limit:

1. **Remove stale entries**: Drop completed or >14-day-old transient items and rules superseded by newer decisions (keeping a single changelog line for major shifts).
2. **Merge duplicate clauses**: Combine scattered notes about the same subsystem into one concise active rule with the latest evidence link.
3. **Trim narrative**: Strip chronological narration and retain actionable rules, boundaries, and evidence links.
4. **Split if still oversized**: Divide into two focused topic pages, update `<project>/README.md`, and re-run `inbox plugin dreaming validate`.
