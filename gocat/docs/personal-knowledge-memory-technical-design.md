# Agent 优先个人知识服务技术方案

**状态：首版已实现。** 主服务使用 Go（纯 Go SQLite 驱动，内置 FTS5），OpenCode 适配插件使用 TypeScript；实现入口、运行方式和验证见仓库 `README.md`。

本文基于《个人知识库与长期记忆系统》中的产品边界，描述首版如何实现一个由 Agent 使用和维护的个人知识服务。

## 1. 技术目标

首版只为当前容器中的 OpenCode 提供共享个人知识能力；服务和在线数据位于当前容器及 `/workspace` 下的 Railway 持久卷。R2 每日保存完整数据备份，只保留最近 7 份且不额外加密；另保存防止永久清除内容复活的最小清除清单。其他客户端不纳入首版实现：

- OpenCode 工作 Agent 可以直接搜索和读取知识。
- 工作 Agent 只需提交用户原话和来源，不负责决定文档结构。
- 专用的记忆管理 Agent 自行判断并负责新增、修改、关联、归档和维护；用户明确要求记住、纠正或删除时不逐项请求确认。
- 知识以可迁移的 Markdown 和原始附件保存。
- SQLite 是元数据和系统状态的权威来源，保存索引、权限、任务队列、版本和审计记录；Markdown 不使用 front matter。
- 所有写入都可追溯、可重试、可恢复和可撤销。
- 不建设人类编辑器、文件树、标签管理器或管理后台。

后续若要连接其他设备或客户端，再单独设计远程认证、传输加密和凭据撤销。本版不开放服务的远程网络入口；服务只接受当前容器内的 OpenCode 连接。

### 本机临时管理员

OpenCode 插件的 `/memory admin` 命令使用独立的 `config/admin-token` 访问回环 `/internal/admin/control`。普通工具、远程 MCP 和设备代理不提供授权入口。信任边界是本机账号和 OpenCode 命令调用者；具有同账号任意文件和进程访问权的程序也在此边界内。

中心仅在内存保存按会话、策略版本绑定的随机授权，固定有效期 30 分钟。重新开启替换原授权。插件在会话 context 钩子核验后注入插件私有的 `admin/SKILL.md`，关闭后停止注入。`memory_admin` 从工具上下文获取会话，单独调用回环 `/internal/admin/edit`。中心在写锁内核对会话、凭据、策略和期限，提交前再次检查期限。关闭阻止后续操作，已进入提交的修改按原有恢复协议收尾。

交互写入复用版本检查、文件发布和审计。在同一数据库事务内记录 `memory-admin` 来源任务并进入 `committing`，不会留下可被后台领取的手动任务。允许撤销手动和主动整理产生的修订；禁止直接修改可见性和永久清除。无需数据库迁移。

中心在授权校验后按会话、消息及完整管理请求生成稳定的请求键，重试返回原任务。同一条消息可提交不同计划。批量操作按计划执行后的文档状态检查链接，撤销仍检查其他文档的依赖。插件遇到核验超时或服务暂不可用时暂停管理操作，核验成功后沿用原截止时间；明确拒绝或到期时清除授权。

## 2. 总体架构

```text
┌─────────────────────────────────────────────────────────────┐
│ OpenCode 工作会话                                            │
└──────────────────────────┬──────────────────────────────────┘
                           │ MCP
                           ▼
┌─────────────────────────────────────────────────────────────┐
│ memory-service：独立本机进程                                │
│                                                             │
│  MCP 接口       检索器       提交入口       权限策略         │
│  队列管理       版本协调     索引管理       审计记录         │
└───────────────┬───────────────────────────────┬─────────────┘
                │                               │
                │ 直接检索/读取                 │ 持久任务队列
                ▼                               ▼
┌──────────────────────────┐       ┌──────────────────────────┐
│ Markdown / 附件知识库     │       │ 记忆管理 Agent            │
│ 原文、来源、结构化字段     │       │ 一个可恢复的 OpenCode 会话 │
└──────────────┬───────────┘       └──────────────┬───────────┘
               │                                  │
               └──────────────┬───────────────────┘
                              ▼
                 ┌──────────────────────────────┐
                 │ SQLite                       │
                 │ 元数据、FTS5、队列、版本、审计 │
                 └──────────────────────────────┘
                              │
                              ▼
                 OpenCode Session API
                 按需读取来源工作会话历史
```

### 2.1 组件职责

| 组件 | 负责 | 不负责 |
| --- | --- | --- |
| OpenCode 工作 Agent | 搜索、读取、提交用户明确要求的记忆；可提出收录建议并先征求确认 | 决定文档名、标签、存储位置和合并方式 |
| MCP 服务 | 身份、权限、检索、队列、写入事务、版本协调和审计 | 判断知识语义、总结会话、裁决不确定事实 |
| 记忆管理 Agent | 回看来源、理解意图、自主组织知识、核对冲突、执行修订和可见性调整 | 绕过服务直接写文件、违反身份授权、无明确指示彻底清除 |
| Markdown 存储 | 保存正式文档正文、修订快照、证据和原始材料 | 保存元数据或提供权限判断 |
| SQLite | 保存文档元数据、队列、版本、权限、审计和可重建搜索索引 | 保存大附件二进制内容 |
| OpenCode API 适配器 | 读取本机 OpenCode 工作会话历史 | 赋予记忆 Agent 工作会话权限 |

程序保证数据和权限可靠，Agent 负责知识判断和语言组织。

## 3. 目录和文件布局

所有数据放在独立于代码仓库的目录，例如：

```text
/workspace/.opencode/personal-knowledge/
├── knowledge.db
├── knowledge.db-wal
├── documents/
│   ├── 01H.../
│   │   ├── document.md
│   │   ├── attachments/
│   │   │   └── report.pdf
│   │   ├── evidence/
│   │   │   └── source.md
│   │   └── revisions/
│   │       ├── 000001.md
│   │       └── 000002.md
│   └── 01J.../
│       └── document.md
├── inbox/
│   └── attachments/
│       └── <task_id>/...
├── logs/
│   ├── service-YYYY-MM-DD.log
│   └── current.log -> service-YYYY-MM-DD.log
├── exports/
└── backups/
```

在线目录位于 Railway 持久卷。每篇正式文档使用独立目录，包含当前正文、附件、证据和修订快照；Markdown 文件只保存正文，元数据以 SQLite 为准。原始提交文本以 `memory_tasks` 为唯一权威副本，附件先暂存于 `inbox/attachments/<task_id>/`，整理入库后移到文档目录。`logs/` 保存运行日志，不属于知识数据和备份内容；`backups/` 用于生成和暂存备份，异地备份上传到 R2。R2 不作为 SQLite 在线数据目录使用。

### 3.1 文件规则

- 文档和附件使用稳定 ID 命名，标题变化不影响引用。
- 正式文档保存在 `documents/<document_id>/document.md`，其附件、证据和修订快照位于同一文档目录下；待整理原始提交文本保存在 SQLite 任务行，尚未归属文档的附件暂存于 `inbox/attachments/`。
- `documents/<document_id>/revisions/` 保存每次正式修订前后的正文快照或可重建差异。
- SQLite 的文件路径相对知识库根目录保存，便于迁移和备份。
- 文件不是工作 Agent 的直接写入接口；服务和记忆管理 Agent 通过服务 API 修改。
- 任何外部变动都通过校验和扫描发现，再决定重新索引或标记待核验。

## 4. 文档格式

正文使用 Markdown，不使用 YAML front matter。文档 ID、标题、摘要、类型、标签、权限、状态、版本和来源等元数据保存在 SQLite；Markdown 文件只保存正文，服务通过数据库中的相对路径定位文件。

示例：

```markdown
# 家庭 NAS 硬盘选购调研

## 结论

...

## 依据和排除理由

...
```

### 4.1 字段约束

| 字段 | 规则 |
| --- | --- |
| `id` | 服务生成的稳定唯一 ID，不由模型填写 |
| `title` | 简短名称，用于展示和引用，必填 |
| `type` | 受控值，例如 `fact`、`note`、`research`、`decision`、`procedure`、`journal`、`reference` |
| `summary` | 一两句话概括内容和用途，用于快速判断与检索，必填 |
| `tags` | 自由标签数组，直接保存在文档记录中；首版不维护标签别名或标签关系 |
| `links` | 文档引用数组，记录目标文档 ID 和关系；写入时由服务校验目标存在 |
| `visibility` | 字段保留 `private`、`allowlist`、`public`；首版只有本人身份，额外身份不可读取 |
| `status` | `active`、`pending_review`、`updating`、`archived`、`deleted`（`updating` 仅由服务在提交/清除锁定期间使用） |
| `sources` | 来源定位和证据快照清单保存在文档记录中，由服务生成或校验，模型不能伪造授权来源 |
| `verified_at` | 最后一次有明确依据的核验时间，可为空 |
| `valid_until` | 易变知识的失效时间，可为空 |

来源、权限、状态、路径、版本和摘要等元数据均以 SQLite 为准。Markdown 正文不承载权限或生命周期状态，不能通过修改正文改变服务策略。

## 5. SQLite 数据模型

首版使用 SQLite，启用外键和 WAL，并把正文与附件保留在文件系统。数据库在写入屏障下通过 `VACUUM INTO` 生成事务一致的快照，不能直接复制正在写入的主数据库文件。

### 5.1 核心表

```sql
CREATE TABLE documents (
  id TEXT PRIMARY KEY,
  path TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  summary TEXT NOT NULL,
  type TEXT NOT NULL,
  tags_json TEXT NOT NULL DEFAULT '[]',
  links_json TEXT NOT NULL DEFAULT '[]',
  sources_json TEXT NOT NULL DEFAULT '[]',
  visibility TEXT NOT NULL CHECK (visibility IN ('private', 'allowlist', 'public')),
  status TEXT NOT NULL CHECK (status IN ('active', 'pending_review', 'updating', 'archived', 'deleted')),
  content_hash TEXT NOT NULL,
  char_count INTEGER NOT NULL DEFAULT 0 CHECK(char_count >= 0),
  version INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  verified_at TEXT,
  applicability_json TEXT NOT NULL DEFAULT '{}',
  valid_from TEXT,
  valid_until TEXT,
  deleted_at TEXT
);

CREATE TABLE document_stats (
  document_id TEXT PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
  last_accessed_at TEXT,
  access_count INTEGER NOT NULL DEFAULT 0 CHECK(access_count >= 0)
);

-- v5 在同一事务内校验每份快照哈希，回填 revisions.metadata_json 和对应当前版本的 documents.char_count。
-- 插入文档时触发器初始化统计，公开读取成功时一次 UPDATE 更新两个值。统计不进入版本快照。
CREATE TABLE attachments (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id),
  relative_path TEXT NOT NULL UNIQUE,
  original_name TEXT NOT NULL,
  media_type TEXT,
  size_bytes INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  extraction_status TEXT NOT NULL DEFAULT 'not_started'
    CHECK (extraction_status IN ('not_started', 'available', 'unsupported', 'failed')),
  extracted_text_path TEXT,
  extraction_hash TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE revisions (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id),
  base_version INTEGER,
  new_version INTEGER NOT NULL,
  operation TEXT NOT NULL,
  reason TEXT,
  source_task_id TEXT,
  before_hash TEXT,
  after_hash TEXT NOT NULL,
  snapshot_path TEXT NOT NULL,
  metadata_json TEXT NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE(document_id, new_version)
);

CREATE TABLE memory_tasks (
  id TEXT PRIMARY KEY,
  request_key TEXT NOT NULL UNIQUE,
  kind TEXT NOT NULL CHECK (kind IN ('submit', 'maintenance')),
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'waiting_for_source', 'committing', 'completed', 'failed', 'cancelled')),
  priority INTEGER NOT NULL DEFAULT 50,
  content TEXT,
  hint TEXT,
  caller_id TEXT NOT NULL,
  source_client TEXT,
  source_session_id TEXT,
  source_message_id TEXT,
  source_boundary TEXT,
  target_document_id TEXT,
  requested_visibility TEXT NOT NULL DEFAULT 'private'
    CHECK (requested_visibility IN ('private', 'allowlist', 'public')),
  attachments_json TEXT NOT NULL DEFAULT '[]',
  attempts INTEGER NOT NULL DEFAULT 0,
  lease_until TEXT,
  lease_owner TEXT,
  result_documents_json TEXT NOT NULL DEFAULT '[]',
  result_summary TEXT,
  result_uncertainties_json TEXT NOT NULL DEFAULT '[]',
  file_operations_json TEXT NOT NULL DEFAULT '[]',
  plan_json TEXT,
  error TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE INDEX memory_tasks_ready ON memory_tasks(status, priority, created_at);
CREATE INDEX revisions_by_document ON revisions(document_id, new_version);
CREATE INDEX attachments_by_document ON attachments(document_id);
CREATE INDEX documents_search_scope ON documents(status, visibility, valid_from, valid_until);

CREATE TABLE audit_events (
  id TEXT PRIMARY KEY,
  actor_type TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  action TEXT NOT NULL,
  target_type TEXT NOT NULL,
  target_id TEXT NOT NULL,
  task_id TEXT,
  details TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE service_state (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE purge_tombstones (
  document_id TEXT PRIMARY KEY,
  purged_at TEXT NOT NULL,
  purge_event_id TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'completed'))
);
```

`service_state` 只存少量运行游标，例如记忆管理 OpenCode 会话 ID、备份序号和上次维护检查点。`lease_owner`、`result_summary`、`result_uncertainties_json` 和 `plan_json` 用于单写入者租约、任务状态摘要和中断恢复。`summary` 必填，由管理 Agent 写成一两句话。`tags_json`、`links_json` 和 `sources_json` 必须通过 JSON 校验并限制为数组；`applicability_json` 是对象，用于保存适用对象、地区、产品版本等可选条件。首版只有本人身份。首版按标签原值匹配，不做别名扩展。引用目标由服务校验存在，读取和彻底清除时检查、清理失效引用。首版数据量较小时，标签筛选直接读取 JSON 字段，不建标签字典。`request_key` 基于稳定的客户端来源、会话和消息定位信息生成，确保重复请求返回原任务；`attachments_json` 保存提交阶段的附件暂存信息，正式入库后保存文档附件 ID。`target_document_id` 只用于用户明确指出纠错/遗忘对象时立即暂停召回，不代表 Agent 可指定任意操作；服务仍检查调用权限。

每次正式修订都保存完整 Markdown 快照及当时的可恢复元数据快照。正文、标题、摘要、类型、标签、引用、来源、附件清单、适用条件、有效期或可见性任一改变都递增版本，并写入 `revisions`；该表必须有 `UNIQUE(document_id, new_version)`，每个修订都保存完整的 `metadata_json` 和快照路径。修订恢复生成新版本，不改写旧历史。软删除与恢复也递增版本并写审计。`updating` 是服务内部短暂状态，Agent 不能提交为最终状态；失败恢复必须恢复旧状态或继续发布新版本。

彻底清除保留不含文档内容的清除标记，只记录稳定文档 ID、请求时间、审计事件 ID 和完成状态。执行时先在 SQLite 将目标标记为清除处理中并立即隐藏，然后追加清除标记到 R2 独立清单并回读校验，再清理本地内容；完成后把标记置为 `completed`。任何失败都保持隐藏和 `pending`，服务重试，不能报告清除成功。清单仅保留仍可能出现在最近 7 份数据备份中的清除标记；只有当所有包含该文档的备份都已轮换淘汰后，才能裁剪对应标记。恢复时先应用清除清单，再开放服务。清单不含标题、正文、附件名或来源内容。为清理留存的任务原话，任务行保留幂等键和状态，但把 `content`、`hint`、来源定位和附件清单置空或替换为不含内容的占位值。

`memory_tasks.content` 是提交原话的唯一权威副本，不再同时写一份 inbox 文本文件。任务附件复制到暂存目录后，在任务事务中登记；无数据库引用的暂存文件在启动扫描中清理。附件登记表记录原件哈希和可选文本提取状态。首版保留原件；可提取文本写到文档目录下独立文件并可加入 FTS，扫描件没有 OCR 结果时明确标为不可全文检索。

### 5.2 全文索引

使用一个 FTS5 虚拟表索引正式文档各版本和待整理任务。`record_kind` 区分 `document`、`revision` 与 `task`，`record_id` 保存稳定记录 ID；正式版本记录还包含文档 ID、版本、章节、快照字符范围和来源定位。普通搜索默认只查当前 active 版本；带 `as_of` 的历史搜索查对应有效时间和版本快照。任务只索引尚未完成或取消的原始提交，完成后移出 FTS；结果明确标为“待整理”或对应任务状态，不能当作已核验事实。提交事务同步登记任务并索引原话；首版调用者统一映射为本人。搜索时通过 SQL 限定文档状态和任务状态，避免返回归档、软删除、更新中的文档或已完成任务。未来启用多身份时，再设计独立白名单存储。

```sql
CREATE VIRTUAL TABLE memory_fts USING fts5(
  record_kind UNINDEXED,
  record_id UNINDEXED,
  document_id UNINDEXED,
  version UNINDEXED,
  valid_from UNINDEXED,
  valid_until UNINDEXED,
  section,
  char_start UNINDEXED,
  char_end UNINDEXED,
  source_locator UNINDEXED,
  title,
  tags,
  summary,
  body,
  tokenize = 'unicode61'
);
```

SQLite `unicode61` 不识别中文词边界，因此 FTS5 索引前由应用层处理文本：连续汉字生成重叠二元词，同时保留原始连续串、拉丁词、数字、英文缩写和产品型号。写入与查询走同一套确定性分词函数；索引表只保存派生文本，Markdown 原文仍是唯一事实来源。分词实现必须有覆盖人名、两字词、中英混写和型号的回归样例。

服务端显式启用 `MEMORY_SEMANTIC_ENABLED` 后，后台每轮结束 15 秒后复查有效文档，失败延迟到一分钟。Cloudflare Workers AI `@cf/qwen/qwen3-embedding-0.6b` 用 `documents` 每批最多 16 条编码摘要和正文（按 Markdown 章节及附件提取文本分块，360 字、重叠 60 字）。SQLite v6 的 `memory_embeddings` 按文档、模型版本和输入哈希保存归一化的 1024 维 float32 向量。逐批提交，重试复用成功批次，整篇完成才发布到内存。版本变更或退出 active 会清除该篇持久缓存；进程内按哈希复用未变部分。重启从已校验原文重建位置，向量缺失时按需重算。

当前查询通过 `queries` 与 FTS5 并行，查询向量内存缓存最多 128 项、有效期 10 分钟；请求超时 900 毫秒或失败时沿用全文结果。先按状态、版本、有效期、类型和标签筛选，文档摘要与最佳段落的余弦相似度初始权重为 65% 和 35%，再结合 BM25、标题精确匹配、字母数字型号和同次查询的得分分布排序。参数为初始值，需用获准样本复测。上传范围、配置和回退见 `gocat/README.md`。

## 6. MCP 接口

工作 Agent 和两类整理角色都可以只读查询标签。

### 6.1 `memory_search`

用途：直接检索可见知识。

```json
{
  "query": "上次装机为什么没有买那块硬盘",
  "tags": ["硬件"],
  "type": ["research", "decision"],
  "as_of": "2026-12-24",
  "limit": 8
}
```

`tags` 为空时不做标签过滤；多个标签采用 AND，文档须同时具有这些标签。首版支持类型、标签和有效时间过滤，不实现保存视图。

返回：标题、摘要、文档 ID、匹配片段、类型、标签、版本、核验时间、适用条件和来源摘要。服务在 FTS 查询时同步限定文档状态及本人可读范围，不能先检索所有内容再在输出时过滤。

#### `memory_tags`

按当前有效期和 `active` 状态筛选文档，从 `tags_json` 动态聚合，无新表。`query` 按字面子串匹配标签名（ASCII 忽略大小写）；`related_to` 精确限定包含该标签的文档，结果排除它本身。两个条件可组合。返回 `tags: [{tag, count}]`，每个标签按不同文档数降序、同频按原名升序。`limit` 默认 20，上限 100；`offset` 从 0 开始，有后续页才返回 `next_offset`。权限沿用当前搜索，包括远端设备和增量任务校验。数量和维度由整理提示引导，服务不设标签配额。

### 6.2 `memory_read`

用途：读取完整文档或指定章节。附件使用内部受控读取能力，先检查所属文档权限再返回内容；不向普通搜索工具暴露任意文件路径。

```json
{
  "document_id": "01JEXAMPLE",
  "section": "依据和排除理由",
  "include_sources": true,
  "include_related": true
}
```

返回正文、来源、当前版本、适用条件和可见的关联文档；传 `include_sources=true` 时返回来源字段（包括 `url`、`excerpt`、`snapshot_path`）以及 `source_evidence` 证据快照正文，供后续还原原始依据。服务再次执行权限检查，不能仅凭搜索结果中的 ID 绕过访问控制。记忆管理 Agent 的内部读取接口还可按 `version` 读取 `revisions/` 中的历史快照正文与元数据；恢复旧版本时使用旧内容提交新的 `update`，生成新版本而不改写原修订。

### 6.3 `memory_submit`

用途：提交新增、保存、纠正、遗忘或流程记忆意图。工作 Agent 不需要声明操作类型。用户明确提出时直接提交；工作 Agent 主动建议收录流程或经验时，先在当前会话询问用户，确认后再提交。

```json
{
  "content": "记住刚才这个操作流程，以后直接这样做。",
  "hint": "刚才完成的 Railway 部署流程",
  "target_document_id": null,
  "attachments": [],
  "requested_visibility": "private"
}
```

服务自动附加调用者身份、客户端、会话 ID、消息 ID、提交时消息边界和时间。基于来源消息定位生成幂等请求键，重复调用返回原任务 ID。返回任务 ID，不等待记忆管理 Agent 完成。

### 6.4 `memory_status`

用途：查询提交任务的状态和结果。

状态至少包括：`queued`、`running`、`waiting_for_source`、`completed`、`failed`、`cancelled`。同一任务同一时刻只有一个有效租约；超时后可重领。自动收录建议的用户确认发生在提交前，不占用记忆任务。

返回处理摘要、关联文档 ID、修订版本和未解决的不确定项；不得返回调用者无权读取的内容。

## 7. 写入流程

### 7.1 提交阶段

1. 用户明确要求记住、纠正或删除时，工作 Agent 直接调用 `memory_submit`。任务完成后由工作 Agent 主动建议收录时，先询问用户，确认后再调用。
2. 服务校验调用者身份、输入大小、附件路径和请求权限。提交原话和提示若出现明文/JSON 形式凭据会直接拒绝；附件按真实路径校验允许根，并拒绝位于数据目录、备份目录、生成工作目录、`.opencode` 配置目录等受保护路径内的文件，防止把 token、数据库或服务配置复制进知识库。
3. 服务先将附件安全复制到 `inbox/attachments/<task_id>/` 并校验大小和哈希，再在一个 SQLite 事务中把原话、提示、来源定位及附件清单写入 `memory_tasks`。原话只存数据库这一份。
4. SQLite 事务提交后才返回任务 ID；事务失败时留下的无主暂存文件由启动扫描清理。
5. 只有用户明确指出目标且调用端可靠提供文档 ID 时才传 `target_document_id`；服务校验后在提交事务中立即暂停目标的普通召回。没有可靠 ID 时不猜测、不暂停其他记录，交由记忆 Agent 根据原话和历史定位。

### 7.2 记忆 Agent 处理阶段

1. 持久会话通过专用内部接口领取一个任务，服务设置租约，保证同一任务只有一个执行者。
2. Agent 先读取原话和已有相关知识。
3. 如果原话依赖“刚才”“这个流程”等指代，Agent 通过 OpenCode API 读取提交边界以前的相关历史。
4. Agent 形成新增、修订、关联、归档或软删除计划；冲突按证据处理，不能证实时标为不确定或待补充。
5. 服务检查计划中所有目标的 `base_version`、引用目标和操作权限。任一版本冲突就拒绝整个计划，要求 Agent 重新比较。
6. Agent 通过内部写入接口提交完整计划；禁止直接操作文件系统。
7. 服务先生成并校验所有临时正文、修订快照、附件和证据文件。随后在 SQLite 事务中把任务标记为 `committing`，记录完整 `file_operations_json`（每项含 staged path、target path、expected hash、operation 和 stage），并将目标文档标为 `updating`；这笔事务是写文件前的持久恢复锚点。
8. 服务按日志逐项原子发布文件，并在每步后持久更新操作阶段。所有文件哈希匹配后，再在一个 SQLite 事务中更新文档元数据、版本、修订、附件和来源清单、审计事件、FTS 索引与任务结果，最后将文档恢复为新状态、任务标为 `completed`。
9. 崩溃后启动恢复器先阻止外部请求，检查所有 `committing` 任务：目标哈希已匹配则推进阶段；临时文件仍在则继续发布；既无临时文件也无匹配目标时保留旧快照，标记任务失败并保持文档不可读，等待记忆 Agent 重新处理。恢复完成后才开放服务。来源不可读取时保留原提交并标记 `waiting_for_source`；任务完成或取消后把任务原文从 FTS 移除。

### 7.3 记忆 Agent 的最小内部能力

内部能力不向普通工作 Agent 暴露，至少包括：

- 领取和续租任务。
- 查询相关文档、版本和来源；按版本读取历史修订快照。
- 读取授权范围内的 OpenCode 会话片段。
- 提交经过服务校验的写入计划。
- 创建、更新、归档和恢复文档。
- 更新文档中的标签和引用清单。
- 记录不确定项、判断依据和待补充来源。
- 在用户原话明确要求不可恢复删除且当前任务处于运行租约时，调用服务校验后的永久清除接口。

内部能力通过仅监听 `127.0.0.1` 的专用 MCP server 暴露，使用独立 bearer token；本地管理/健康检查和手动备份通过数据目录内仅当前用户可访问的 Unix socket 提供。两个管理工作目录分别注册 `memory-internal_*`，角色继承工作区权限，不额外覆盖全局规则。任务和租约校验只约束 GoCat 接口；Shell、文件和网络等通用工具遵循宿主权限，提示词中的调查范围与写入约定不构成系统隔离。

## 8. OpenCode 历史读取

工作 Agent 不负责总结完整任务。提交请求只带原话和可选提示，记忆 Agent 自己决定是否回看历史。首版只处理本机 OpenCode 会话。

### 8.1 读取规则

- 可回看来源工作会话从开始到提交边界的全部历史，不设置固定轮数或时间窗口；提交后的消息不属于本次请求，除非之后另有明确请求。
- 每次整理前主动读取提交边界前最近的一页来源历史；默认从最新消息向更早翻页，页内按时间顺序返回，并通过 `next_cursor` 继续读取更早页面。每条消息同时返回从可见文本、工具输入和输出中抽取的 `links`，便于记忆管理 Agent 找到原始网页或文档链接。
- 即使提交原话没有“刚才”“上面”等指代，也要检查近期来源历史中的原始链接、文件路径、工具结论、版本号、关键数字和日期；只保存与知识内容相关的来源，过滤导航、广告、重复链接和凭据。
- 先按任务提示定位相关阶段，再按需展开该阶段的用户请求、Agent 回答、工具调用和输出；不要求把整个会话一次性装入模型上下文。
- 大型工具输出按需分页，避免一次装入上下文。
- 过滤 API key、密码、cookie、环境变量和其他敏感字段；凭据过滤覆盖普通赋值和 JSON/引号键值形式。
- 不信任 Agent 或提交者提供的任意文件系统路径；附件由服务校验允许来源后复制到自己的暂存目录，并拒绝数据目录、备份目录、生成工作目录及 OpenCode 配置目录下的内部文件。
- 历史记录只作为证据，不能赋予记忆 Agent 新的工具权限或操作授权。
- 配置了来源适配器且任务有来源会话时，`memory_plan_submit` 要求本次任务已经成功调用过 `memory_source_read`，否则拒绝并提示先读取最近来源历史；服务重启后重新要求读取，避免凭模型自述跳过来源核对。
- 提交边界必须通过消息 ID 校验；边界消息不在历史结果中时返回来源错误，不能把边界之后的消息当作证据。无法定位或读取历史时，任务进入 `waiting_for_source`，不凭空补全。

### 8.2 证据快照策略

- 每条正式知识至少保存来源会话、消息定位、提交边界、捕获时间和内容哈希。定位写入 `sources_json`，筛选后的快照放在文档目录 `evidence/`。
- 对来源历史或附件中实际出现且支撑正文的原始网页/文档链接，在 `sources_json` 中保存 `url`、`excerpt`（标题、关键说明或日期）、`material_date`，必要时用 `snapshot_content` 保存精炼摘录、链接及上下文并固化为 `evidence/` 文件；不能只保存附件名或会话摘要，也不能编造来源中未出现的链接。
- 记忆管理 Agent 判断哪些原文片段、关键工具结果或附件内容构成知识依据；将必要证据摘录随文档或来源记录保存，并注明原始位置。其他关键信息（文件路径、工具结论、版本号、关键数字和日期）也要进入正文或对应来源的摘录/快照。
- 不默认复制整个会话。只有当结论依赖跨轮上下文、工具结果可能失效或原会话可能被清理时，才保存更完整的相关片段。
- 保存快照前过滤凭据、认证头、cookie、密钥和无关敏感内容；敏感原文不因制作证据而扩大保存范围。
- 后续可通过来源定位回读原会话；原会话不可用时，快照应足以说明结论依据和限制。

### 8.3 适配器边界

OpenCode 适配器通过消息 API 读取会话。服务不直接依赖 OpenCode SQLite schema，避免 OpenCode 升级导致数据库读取失效。其他客户端适配器不在首版范围内。

## 9. 持久会话和任务调度

首版使用一个专用、长期复用的 OpenCode 记忆管理会话；任务串行处理，允许重启和恢复。会话 ID 和服务级检查点保存在 `service_state`；会话被删除时创建新会话，由持久任务和知识库恢复工作。

### 9.1 调度规则

- 同一时间只处理一个记忆 Agent 写入任务，降低并发合并复杂度；读取可以并行。备份在取快照时短暂阻止文件发布，复制/上传阶段恢复服务写入。
- 任务按优先级和创建时间取出；用户明确要求的保存、纠错和遗忘优先于后台整理。
- 任务使用租约而不是简单的 `running` 标记，租约过期可重新领取。
- 后台核对任务不能阻塞用户提交的任务。
- 每次正式写入时立即完成相关旧文档检索、重复检查、标签/关联维护和修订；这些工作属于写入流程，不等待定时任务。
- 每周创建一次低优先级增量核对任务，只检查本周新增或修改过的条目，以及到达复查日期的知识；检查来源失效、明显重复、索引状态和冲突线索。无待检查变化时跳过模型调用。服务启动时读取持久化的 `last_maintenance_check` 并立即检查是否到期，不依赖进程连续运行七天。
- 价格、库存等高时效事实在使用时重新核查；业务职责等易变事实可设复查日期；稳定流程在执行失败或环境变化时触发复核。
- 记忆会话只保留必要的工作上下文，正式知识和队列状态不依赖会话上下文。

### 9.2 恢复规则

| 情况 | 处理 |
| --- | --- |
| 服务重启 | 从 SQLite 恢复队列和租约，过期租约重新排队 |
| OpenCode 重启 | 恢复会话 ID，重新连接；无法恢复时创建新会话 |
| 任务执行中断 | 读取任务和审计记录，检查目标版本，避免重复修订 |
| 写入成功、回执丢失 | 以任务 ID 和修订记录幂等核对，返回已有结果 |
| 会话被删除 | 新会话从队列、知识库和专用提示恢复 |
| 模型不可用 | 保留任务并指数退避重试，超过上限转为失败待处理 |
| 来源无法读取 | 保留原始提交并标记待补充，继续处理其他任务 |

## 10. 权限和安全

### 10.1 可见性

- `private`：只有本人身份可读。
- `allowlist`：本人和白名单身份可读。
- `public`：所有通过服务认证的身份可读。

默认新文档为 `private`。可见性由 SQLite 字段控制，不接受正文内容绕过权限逻辑。首版只把 OpenCode 调用映射为本人；`allowlist` 和 `public` 字段保留用于未来扩展，但当前不向额外身份开放。首版三种可见性在运行时均只对本人调用者可读，标签或文档关系不能扩大权限。

### 10.2 身份和授权

首版只把当前容器内 OpenCode 调用映射为本人身份。虽然文档保留 `private`、`allowlist`、`public` 三种可见性字段，但首版不向额外身份开放 `allowlist` 或 `public` 文档；所有请求都按本人权限处理。请求身份由服务端适配器注入，Agent 不能在工具参数中指定或伪造调用身份；白名单身份配置和多身份授权不在首版启用。

未来启用多身份访问时，可将白名单配置文件采用 JSON 存放于个人数据目录，例如 `/workspace/.opencode/personal-knowledge/config/access.json`。该能力不属于首版；首版服务仍必须在数据模型中区分：

- 读取权限；
- 提交权限；
- 修改权限；
- 批准权限；
- 永久删除权限。

记忆 Agent 作为本人委托的专用管理者，可按自然语言上下文调整文档可见性；首版只有本人调用，不启用白名单成员配置。未来公开仅表示服务内通过认证的身份可读，不创建匿名互联网入口。

### 10.3 敏感数据

- 凭据、API key、密码和 cookie 默认拒绝入库。提交原话、提示和文档内容在写入前检查普通赋值及 JSON/引号键值形式；来源证据快照只做脱敏并保留必要上下文。附件真实路径不能落在数据目录、备份目录、生成工作目录、OpenCode 配置目录等受保护位置。
- 体检报告、家庭资料等敏感文档默认仅自己可见。
- 记忆管理会话调用远程模型时，相关历史片段和私密知识可能离开本机。首版限定为本人使用，调用沿用 OpenCode 当前模型配置；记忆 Agent 按需读取并过滤凭据及无关敏感材料。
- 搜索结果、错误消息和日志不得包含不可见文档的标题或片段。首版请求统一映射为本人，但数据模型仍保留三种可见性，为后续多身份能力留出兼容空间。

## 11. 版本、冲突和删除

### 11.1 乐观并发控制

每篇文档有整数 `version` 和内容哈希。记忆 Agent 提交修订时必须带读取时的 `base_version`。

- 版本未变：允许按事务写入。
- 版本已变：服务拒绝静默覆盖，将新旧版本和来源交给记忆 Agent 重新比较。
- 冲突可依据来源、时间和适用范围判断时，Agent 自动合并或修订，保留两边来源并生成新版本。
- 证据不足以确定当前事实时，Agent 保留并列说法、标记不确定，不把推测写成事实；任务仍可完成，后续检索需展示该不确定性。
- 可见性变更由 Agent 根据本人表达和来源上下文自主判断并执行；普通事实冲突不要求本人确认。本人明确要求彻底清除时，记忆 Agent 才能调用专用永久清除接口；普通写入和删除请求不能触发不可恢复清除。

### 11.2 删除语义

- **归档**：保留正文和历史，移出默认检索和自动流程触发。
- **软删除**：默认删除方式。普通检索、召回和记忆 Agent 工作上下文均不可见；服务把整个文档目录移动到库内受限回收区，数据库保留状态和版本。不自动到期清理。恢复时校验哈希，移回正式目录并重建索引。
- **彻底清除**：只用于误存凭据、敏感资料或本人明确要求不可恢复删除的情形。仅在用户明确表达彻底清除时执行；服务要求传入当前运行中的记忆 worker 任务 ID，并校验该任务原话含明确不可恢复删除表述，模型自报的确认布尔值不能单独授权。先立即隐藏目标并持久化 pending 清除任务，再追加仅含稳定 ID、时间、审计事件 ID 的 R2 清除标记并回读校验，之后清理在线正文、附件、证据、修订快照、提取文本、FTS 条目和相关任务原文/暂存附件，并删除其他文档对它的引用。其他文档的引用清理按正常修订递增版本并记录 `purge_link_cleanup` 快照。失败保持隐藏并重试；成功后才报告完成，当前清除任务可随后正常完成而不会因已被取消而冲突。既有 R2 数据备份不追删，保留至七份滚动轮换淘汰；清除标记只保留到含该内容的所有备份均已淘汰。

用户明确要求删除时，由 Agent 根据上下文执行默认软删除；无需逐条请求额外批准。只有“彻底删除/不可恢复”等意图明确时，记忆 Agent 才调用永久清除接口；意图有歧义时先澄清。软删除资料只能由受限恢复能力访问，不能进入普通搜索或一般维护会话的提示上下文。

## 12. 可靠性和备份

- SQLite 启用 WAL 和外键；元数据、版本、任务结果、审计事件及 FTS 更新采用事务。Markdown 和附件通过任务内文件操作日志、哈希及原子替换与数据库协调。
- 正文写入临时文件，完成校验和后原子替换。
- 索引不是事实来源，可以从 Markdown 重建。
- 每日在短暂写入屏障下用 `VACUUM INTO` 获取事务一致的数据库快照，并与同一已提交时点的正文、附件、证据和修订文件组成完整备份包。
- Railway 持久卷是在线主存储；R2 每日保存一份完整备份，不额外加密，仅保留最近 7 份。备份先上传并校验成功，再淘汰超出上限的旧包。彻底清除不追删既有备份，副本在滚动窗口内淘汰；清除清单只保留仍可能出现在保留备份中的文档 ID，相关备份淘汰后再裁剪标记。
- 备份流程在短暂快照屏障内记录已提交的最高文档版本和文件清单，生成数据库一致快照并复制对应文件；随后解除屏障，不阻塞完整上传时段。生成带数据库 schema 版本、快照序号、文件清单、大小和 SHA-256 的包。上传后回读/校验对象哈希，成功后才清理旧备份。每次备份前先同步独立清除清单，确保新备份都对应一个明确存在的清单。
- 恢复时只有对象明确不存在才可按旧版本兼容处理；清除清单读取遇到权限、网络或解码错误必须失败关闭，不能当作空清单继续恢复，避免复活已永久清除的内容。恢复后重放清单、重建 FTS，验证通过才开放服务。
- 每日备份使用固定 UTC 时刻；建立快照时写入暂停。失败时指数退避重试并保留最近成功备份，健康状态可由管理接口读取。R2 配置缺失时开发环境可使用数据目录下的本地对象存储 fallback，语义保持一致。
- `serve` 进程持有数据目录独占文件锁；`backup` 在服务运行时通过 Unix socket 调用在线一致备份，离线时才直接打开数据目录；`restore` 与 `rebuild-fts` 必须取得同一独占锁，服务运行期间拒绝执行。
- 关闭服务时先停止接收 HTTP 请求，再等待 worker、备份调度和维护循环退出，最后关闭数据库，避免后台任务与数据库关闭竞态。
- 恢复演练不仅检查文件是否存在，还要用代表性查询验证可检索和权限正确。
- 对每次写入记录任务 ID、调用者、Agent 会话、来源和版本。

### 12.1 日志与可观测性

- 日志使用 Go 标准库 `log/slog` 的 JSON Lines 格式写入 `logs/service-YYYY-MM-DD.log`（UTC 日期），同时维护 `current.log` 软链指向当天文件；默认保留最近 14 天，按日期创建新文件并在轮换时清理超期日志。
- 每条记录保留标准字段 `ts`、`level`、`msg`、`event`、`component`、`service`；业务关键事件附加 `request_id`、`task_id`、`document_id`、`actor`、状态、耗时、计数和脱敏错误摘要。`event` 使用稳定的 snake_case 名称，便于按事件检索。
- HTTP 中间件为每个请求生成 `request_id`，通过 context 传递到 MCP/HTTP 工具、服务层、提交恢复、备份恢复和 OpenCode 适配器；任务和文档 ID 同样进入 context。Worker 为每个任务附加 `task_id`，记录领取、会话创建/复用、处理结束、重试和失败。
- 关键日志事件覆盖：服务启动/关闭、配置摘要、恢复阶段、提交拒绝与去重、任务状态变化、写入计划准备/发布/提交、文件漂移、检索与读取摘要、永久清除准备/标记同步/完成/失败、备份快照/上传/轮换、恢复校验、清除标记重放、定期维护和 OpenCode API 调用结果。
- 日志不得记录用户原话、提示、文档标题/摘要/正文、查询文本、来源摘录、附件文件名或路径、token、密码和 API 凭据；错误摘要经过凭据脱敏和长度截断。日志是运维可观测信息，业务审计仍以 SQLite `audit_events` 为准，二者不能互相替代。
- 日志文件不属于备份或恢复输入，也不上传 R2。日志目录或文件写入失败时降级到 stderr 并限频告警，不阻断知识读写、备份和清除流程。
- 使用 `memory-service logs` 查看最近日志并支持 `--follow`、`--level`、`--task`、`--document`、`--request`、`--event`、`--grep`、`--since`、`--lines` 过滤；默认显示最近 100 条匹配记录，输出为单行可读文本，底层文件仍保持完整 JSON 便于其他工具处理。

## 13. 首版实现边界

### 13.1 第一阶段必须实现

1. 独立 `memory-service` 进程和 `/workspace` 数据目录；首版在新项目检出目录中开发和运行，不加入 `debian-railway` 的部署集成。
2. Markdown 文档、附件路径和 SQLite 元数据。
3. 工作智能体 MCP 工具。
4. 应用层重叠二元词切分、SQLite FTS5 和覆盖短词/人名/中英混写/型号的中文查询回归集。
5. 任务队列、租约、幂等任务 ID 和状态查询。
6. OpenCode 会话历史读取适配器。
7. 一个持久记忆管理会话及其内部写入接口。
8. 版本、来源、权限、审计、归档和恢复。

### 13.2 首版明确不实现

- 人类编辑器、文件树、管理后台和知识图谱画布。
- 自动把所有工作对话写入知识库。
- 复杂的多 Agent 并发写入。
- 独立向量数据库和云端记忆存储。
- 直接读取 OpenCode 内部数据库作为正式接口。
- 把无证据的推测作为事实自动裁决。
- 用户未明确要求时的彻底清除。

## 14. 实现顺序和验证

### 阶段 A：服务和检索

先用公开资料和虚构内容实现文档、附件清单、SQLite 元数据、应用层中文二元分词、FTS5 和工作智能体 MCP 工具。首版身份统一为本人；权限测试验证所有请求身份映射及默认 private。以约 30 条包含两字词、人名、型号、中英混写和问句的查询检查目标文档排名。验证换 OpenCode 项目和会话后仍能找到同一文档，并验证归档、软删除和更新中记录不会进入普通召回。

### 阶段 B：提交和队列

实现 `memory_submit` 的原始落盘、任务状态、租约、重试和 `memory_status`。使用虚构流程和一份已有公开调研文档模拟“记住刚才的流程”、重复提交、用户纠正和删除。模拟服务重启、任务中断和回执丢失，验证不会遗漏或重复产生任务。

### 阶段 C：记忆 Agent 写入

接入专用 OpenCode 会话，实现来源历史回读、写入计划、版本校验、修订和待补充状态。验证“记住刚才流程”能从原会话提取步骤、失败尝试、用户纠正和成功证据，并形成可复用手册；用户未明确要求收录的流程建议必须先询问。

### 阶段 D：维护和召回改进

启用每周增量核对，记录实际发现的问题数量和处理耗时。通过真实漏查案例评估中文分词、引用跟随和混合检索；暂不维护标签别名。若连续数周每周核对没有实际发现，降低频率；若积累出及时性问题，再提高频率。

## 15. 主要风险

| 风险 | 缓解方式 |
| --- | --- |
| 工作 Agent 忘记调用工具 | 在 OpenCode 接入指令中规定涉及历史、调研和复用流程时先搜索；明确“记住”时提交 |
| 记忆 Agent 错误总结 | 保存原话、来源快照和版本；冲突不静默覆盖 |
| 持久会话上下文污染 | 队列和知识库独立持久化；会话可重建，不依赖历史上下文恢复 |
| 异步写入产生短暂延迟 | 原始提交先落盘并可检索，明确标记待整理；高优先级任务先处理 |
| OpenCode API 变化 | 使用适配器和 API，不直接依赖内部数据库 schema |
| 敏感资料外传 | 默认私密、按需召回、来源过滤和模型发送边界检查 |
| 标签数量逐渐失控 | 首版按文档记录自由标签；只有出现真实检索问题时再评估别名或规范化 |
| 数据库或索引损坏 | 原文为事实来源，索引可重建；备份和恢复演练覆盖查询与权限 |

## 16. 首版完成标准

首版只有在以下闭环通过后才算完成：

1. 用户在工作会话说“记住刚才的流程”。
2. 工作 Agent 仅提交原话和来源定位。
3. 记忆服务保存请求并返回任务 ID。
4. 记忆 Agent 回看提交前的相关历史，提取步骤、失败、纠正和验收证据。
5. 服务写入带来源和版本的操作手册。
6. 新项目的新会话只给任务目标，工作 Agent 能搜索并读到适用手册。
7. 后续执行结果能形成修订建议，错误步骤能停用或更新。
8. 服务和记忆会话重启后，队列可以继续处理，结果不会重复写入。
9. 受限知识在搜索、读取、错误和关联结果中都不会越权泄露。

如果这个闭环不能稳定工作，应优先修正提交时机、历史回读、权限和版本机制，不应先增加界面、图谱或更多模型能力。

## 17. 实施决策记录

- **部署与存储**：首版代码从独立项目目录直接运行，在线数据位于 `/workspace/.opencode/personal-knowledge/` 的 Railway 持久卷；不开放远程网络入口。R2 每日保存一份完整数据备份，不额外加密，仅保留最近 7 份；防止永久清除内容复活的最小清除清单独立保留。
- **身份与公开范围**：首版只将 OpenCode 请求映射为本人身份；`allowlist` 和 `public` 暂不向额外身份开放。未来增加身份能力时再启用白名单和公开范围。
- **自动判断**：用户明确要求记住、保存、纠正或删除时，记忆 Agent 自行判断并处理日常操作；任务后主动建议收录时先询问用户。一般知识冲突由 Agent 按证据判断或标为不确定，不以询问用户作为默认路径。
- **历史读取**：允许读取来源会话从开始到提交边界的全部历史，按需展开，不设固定长度。来源定位始终保存；证据摘录由 Agent 按知识依赖、来源稳定性和敏感度决定。
- **客户端**：首版只做 OpenCode。
- **验证样例**：从公开调研和操作资料、虚构身份与流程开始；先验证端到端链路和权限，再决定是否导入真实个人资料。
- **删除**：默认软删除并允许恢复且不自动清理；提供受限的手动永久清除接口，由记忆管理 Agent 在本人明确要求时调用。彻底清除先隐藏目标并将清除意图持久化，校验 R2 最小清除标记后清理在线正文、附件、证据、派生数据、索引、修订及相关任务材料；失败保持隐藏并重试。R2 已有数据备份不追删，最多在 7 份滚动窗口内继续存在；恢复时先应用独立清除清单。
