---
description: 标记可回收的上下文，保留当前提示缓存。
subagent: false
---

按 `ctx_reduce` 的规则一次标记不再需要的工具输出，保留任务要求、未解决的错误和后续需要的证据。只报告实际标记结果，不运行 `ctx-flush`。
