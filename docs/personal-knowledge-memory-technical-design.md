> 此页保留迁移前的设计记录。后续维护见 [GoCat 文档](../gocat/docs/personal-knowledge-memory-technical-design.md)。

# Agent 优先个人知识服务技术方案

**状态：技术方案草案，尚未实现。**

本文基于《个人知识库与长期记忆系统》中的产品边界，描述首版如何实现一个由 Agent 使用和维护的个人知识服务。

## 1. 技术目标

首版只为当前容器中的 OpenCode 提供共享个人知识能力；服务和在线数据位于当前容器及 `/workspace` 下的 Railway 持久卷。R2 保存最近有限份备份，不额外加密；其他客户端不纳入首版实现：

- OpenCode 工作 Agent 可以直接搜索和读取知识。
- 工作 Agent 只需提交用户原话和来源，不负责决定文档结构。
- 专用的记忆管理 Agent 自行判断并负责新增、修改、关联、归档和维护；用户明确要求记住、纠正或删除时不逐项请求确认。
- 知识以可迁移的 Markdown 和原始附件保存。
- SQLite 保存索引、权限、任务队列、版本和审计记录。
- 所有写入都可追溯、可重试、可恢复和可撤销。
- 不建设人类编辑器、文件树、标签管理器或管理后台。

后续若要连接其他设备或客户端，再单独设计远程认证、传输加密和凭据撤销。本版不开放服务的远程网络入口；服务只接受当前容器内的 OpenCode 连接。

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
| Markdown 存储 | 保存可读的正式知识和原始材料 | 提供权限判断和队列状态 |
| SQLite | 保存索引和系统状态 | 作为唯一的正文存储 |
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
│   └── 2026-12-24-01H....md
├── exports/
└── backups/
```

在线目录位于 Railway 持久卷。每篇正式文档使用独立目录，包含当前正文、该文档的附件、证据快照和修订快照；`inbox/` 保留尚未整理的原始提交，`backups/` 可用于生成和暂存备份，异地备份上传到 R2。R2 不作为 SQLite 在线数据目录使用。

### 3.1 文件规则

- 文档和附件使用稳定 ID 命名，标题变化不影响引用。
- 正式文档保存在 `documents/<document_id>/document.md`，其附件、证据和修订快照位于同一文档目录下；待整理原始提交保存在 `inbox/`。
- `documents/<document_id>/revisions/` 保存每次正式修订前后的正文快照或可重建差异。
- SQLite 的文件路径相对知识库根目录保存，便于迁移和备份。
- 文件不是工作 Agent 的直接写入接口；服务和记忆管理 Agent 通过服务 API 修改。
- 任何外部变动都通过校验和扫描发现，再决定重新索引或标记待核验。

## 4. 文档格式

正文使用 Markdown，文件头使用 YAML front matter。示例：

```markdown
---
id: 01JEXAMPLE
title: 家庭 NAS 硬盘选购调研
type: research
tags:
  - 家庭
  - 硬件
  - NAS
visibility: private
status: active
created_at: 2026-12-24T10:00:00+08:00
updated_at: 2026-12-24T11:30:00+08:00
verified_at: 2026-12-24T11:30:00+08:00
valid_from: 2026-12-24
valid_until:
sources:
  - kind: opencode_message
    client: opencode
    session_id: ses_example
    message_id: msg_example
---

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
| `type` | 受控值，例如 `fact`、`note`、`research`、`decision`、`procedure`、`journal`、`reference` |
| `tags` | 自由标签；服务保留原值，别名和建议关系单独存储 |
| `visibility` | `private`、`allowlist`、`public` |
| `status` | `active`、`pending_review`、`archived`、`deleted` |
| `sources` | 由服务根据提交请求生成或校验，模型不能伪造授权来源 |
| `verified_at` | 最后一次有明确依据的核验时间，可为空 |
| `valid_until` | 易变知识的失效时间，可为空 |

文档正文可以有模型整理内容，但来源、权限、状态和版本由服务控制。模型不能通过 Markdown 内容修改可见性、批准状态或删除状态。

## 5. SQLite 数据模型

首版使用 SQLite，开启 WAL，并把正文与附件保留在文件系统。

### 5.1 核心表

```sql
CREATE TABLE documents (
  id TEXT PRIMARY KEY,
  path TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  type TEXT NOT NULL,
  visibility TEXT NOT NULL CHECK (visibility IN ('private', 'allowlist', 'public')),
  status TEXT NOT NULL CHECK (status IN ('active', 'pending_review', 'archived', 'deleted')),
  content_hash TEXT NOT NULL,
  version INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  verified_at TEXT,
  valid_from TEXT,
  valid_until TEXT
);

CREATE TABLE tags (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  normalized_name TEXT NOT NULL UNIQUE
);

CREATE TABLE document_tags (
  document_id TEXT NOT NULL REFERENCES documents(id),
  tag_id INTEGER NOT NULL REFERENCES tags(id),
  source TEXT NOT NULL,
  PRIMARY KEY (document_id, tag_id)
);

CREATE TABLE tag_relations (
  source_tag_id INTEGER NOT NULL REFERENCES tags(id),
  target_tag_id INTEGER NOT NULL REFERENCES tags(id),
  relation TEXT NOT NULL CHECK (relation IN ('alias', 'broader', 'narrower', 'related')),
  status TEXT NOT NULL CHECK (status IN ('suggested', 'active', 'rejected')),
  source_revision_id TEXT,
  PRIMARY KEY (source_tag_id, target_tag_id, relation)
);

CREATE TABLE document_links (
  source_document_id TEXT NOT NULL REFERENCES documents(id),
  target_document_id TEXT NOT NULL REFERENCES documents(id),
  relation TEXT NOT NULL CHECK (relation IN ('references', 'supports', 'supplements', 'supersedes', 'contradicts', 'derived_from')),
  status TEXT NOT NULL CHECK (status IN ('suggested', 'active', 'rejected')),
  source_revision_id TEXT,
  PRIMARY KEY (source_document_id, target_document_id, relation)
);

CREATE TABLE sources (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id),
  kind TEXT NOT NULL,
  locator TEXT NOT NULL,
  captured_text TEXT,
  captured_at TEXT NOT NULL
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
  created_at TEXT NOT NULL
);

CREATE TABLE memory_tasks (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  status TEXT NOT NULL,
  priority INTEGER NOT NULL DEFAULT 50,
  content TEXT NOT NULL,
  hint TEXT,
  caller_id TEXT NOT NULL,
  source_client TEXT,
  source_session_id TEXT,
  source_message_id TEXT,
  source_boundary TEXT,
  requested_visibility TEXT,
  attempts INTEGER NOT NULL DEFAULT 0,
  lease_until TEXT,
  result_document_ids TEXT,
  error TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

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
```

### 5.2 全文索引

使用 FTS5 保存标题、标签、摘要和正文片段的搜索索引。索引记录文档 ID、版本、章节标题和原文字符范围，搜索结果必须经过权限过滤后才返回。

```sql
CREATE VIRTUAL TABLE document_fts USING fts5(
  document_id UNINDEXED,
  version UNINDEXED,
  title,
  tags,
  summary,
  body,
  tokenize = 'unicode61'
);
```

SQLite `unicode61` 不识别中文词边界，因此 FTS5 索引前由应用层处理文本：连续汉字生成重叠二元词，同时保留原始连续串、拉丁词、数字、英文缩写和产品型号。写入与查询走同一套确定性分词函数；索引表只保存派生文本，Markdown 原文仍是唯一事实来源。分词实现必须有覆盖人名、两字词、中英混写和型号的回归样例。

首版不生成向量、不运行嵌入模型，也不增加向量扩展。保留检索候选合并的内部边界；若真实查询集显示词面检索漏掉了语义相近的文档，再评估本机嵌入和混合召回。引入前需比较前 5 条命中、误召回、漏召回、耗时、索引体积、模型依赖和隐私影响；向量索引必须可从正文重建并记录模型版本。

## 6. MCP 接口

首版只提供四个面向工作 Agent 的工具。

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

返回：标题、文档 ID、匹配片段、类型、标签、版本、核验时间、适用条件和来源摘要。服务先按调用者身份过滤权限，再执行全文检索；不可见文档的标题、计数和关联都不得泄露。

### 6.2 `memory_read`

用途：读取完整文档或指定章节。

```json
{
  "document_id": "01JEXAMPLE",
  "section": "依据和排除理由",
  "include_sources": true,
  "include_related": true
}
```

返回正文、来源、当前版本、适用条件和可见的关联文档。服务再次执行权限检查，不能仅凭搜索结果中的 ID 绕过访问控制。

### 6.3 `memory_submit`

用途：提交新增、保存、纠正、遗忘或流程记忆意图。工作 Agent 不需要声明操作类型。用户明确提出时直接提交；工作 Agent 主动建议收录流程或经验时，先在当前会话询问用户，确认后再提交。

```json
{
  "content": "记住刚才这个操作流程，以后直接这样做。",
  "hint": "刚才完成的 Railway 部署流程",
  "attachments": [],
  "requested_visibility": "private"
}
```

服务自动附加调用者身份、客户端、会话 ID、消息 ID、提交时消息边界和时间。返回任务 ID，不等待记忆管理 Agent 完成。

### 6.4 `memory_status`

用途：查询提交任务的状态和结果。

状态至少包括：`queued`、`running`、`waiting_for_source`、`completed`、`failed`、`cancelled`。自动收录建议的用户确认发生在提交前，不占用记忆任务。

返回处理摘要、关联文档 ID、修订版本和未解决的不确定项；不得返回调用者无权读取的内容。

## 7. 写入流程

### 7.1 提交阶段

1. 用户明确要求记住、纠正或删除时，工作 Agent 直接调用 `memory_submit`。任务完成后由工作 Agent 主动建议收录时，先询问用户，确认后再调用。
2. 服务校验调用者身份、输入大小、附件路径和请求权限。
3. 服务把原话、提示、来源定位和材料写入 `memory_tasks` 与 `inbox/`。
4. 服务立即返回任务 ID；此时原始提交已经持久化。
5. 对明确指向的纠错或遗忘请求，服务可以先把目标文档从默认自动召回中暂停，等待后续处理。

### 7.2 记忆 Agent 处理阶段

1. 持久会话通过专用内部接口领取一个任务，服务设置租约，保证同一任务只有一个执行者。
2. Agent 先读取原话和已有相关知识。
3. 如果原话依赖“刚才”“这个流程”等指代，Agent 通过 OpenCode API 读取提交边界以前的相关历史。
4. Agent 形成结构化写入计划：新增、补充、修订、合并、关联、归档或软删除。它根据来源、时间、适用范围和可信度自主处理一般冲突；无法证实的内容标为不确定或待补充，不把问题转交用户作为默认处理。
5. 服务检查写入计划中的文档版本、可见性和操作权限。
6. Agent 通过内部写入接口提交正文和元数据；禁止直接操作文件系统。
7. 服务在一个事务中写入新正文、修订记录、来源、关系、审计事件和索引。
8. 成功后标记任务完成；来源材料无法读取时标记 `waiting_for_source`，并保留原始提交。

### 7.3 记忆 Agent 的最小内部能力

内部能力不向普通工作 Agent 暴露，至少包括：

- 领取和续租任务。
- 查询相关文档、版本和来源。
- 读取授权范围内的 OpenCode 会话片段。
- 提交经过服务校验的写入计划。
- 创建、更新、归档和恢复文档。
- 建立标签关系和文档关系。
- 记录不确定项、判断依据和待补充来源。

内部接口可以是本机 HTTP/Unix socket，或由专用 MCP server 暴露。首版优先使用 Unix socket 或仅监听 `127.0.0.1`，避免把内部写入能力暴露给远程客户端。

## 8. OpenCode 历史读取

工作 Agent 不负责总结完整任务。提交请求只带原话和可选提示，记忆 Agent 自己决定是否回看历史。首版只处理本机 OpenCode 会话。

### 8.1 读取规则

- 可回看来源工作会话从开始到提交边界的全部历史，不设置固定轮数或时间窗口；提交后的消息不属于本次请求，除非之后另有明确请求。
- 先按任务提示定位相关阶段，再按需展开该阶段的用户请求、Agent 回答、工具调用和输出；不要求把整个会话一次性装入模型上下文。
- 大型工具输出按需分页，避免一次装入上下文。
- 过滤 API key、密码、cookie、环境变量和其他敏感字段。
- 历史记录只作为证据，不能赋予记忆 Agent 新的工具权限或操作授权。
- 无法定位或读取历史时，任务进入 `waiting_for_source`，不凭空补全。

### 8.2 证据快照策略

- 每条正式知识至少保存来源会话、消息定位、提交边界、捕获时间和内容哈希。
- 记忆管理 Agent 判断哪些原文片段、关键工具结果或附件内容构成知识依据；将必要证据摘录随文档或来源记录保存，并注明原始位置。
- 不默认复制整个会话。只有当结论依赖跨轮上下文、工具结果可能失效或原会话可能被清理时，才保存更完整的相关片段。
- 保存快照前过滤凭据、认证头、cookie、密钥和无关敏感内容；敏感原文不因制作证据而扩大保存范围。
- 后续可通过来源定位回读原会话；原会话不可用时，快照应足以说明结论依据和限制。

### 8.3 适配器边界

OpenCode 适配器通过消息 API 读取会话。服务不直接依赖 OpenCode SQLite schema，避免 OpenCode 升级导致数据库读取失效。其他客户端适配器不在首版范围内。

## 9. 持久会话和任务调度

首版使用一个专用、长期复用的 OpenCode 记忆管理会话；任务串行处理，允许重启和恢复。

### 9.1 调度规则

- 同一时间只处理一个写入任务，降低并发合并复杂度。
- 任务按优先级和创建时间取出；用户明确要求的保存、纠错和遗忘优先于后台整理。
- 任务使用租约而不是简单的 `running` 标记，租约过期可重新领取。
- 后台核对任务不能阻塞用户提交的任务。
- 每次正式写入时立即完成相关旧文档检索、重复检查、标签/关联维护和修订；这些工作属于写入流程，不等待定时任务。
- 每周创建一次低优先级增量核对任务，只检查本周新增或修改过的条目，以及到达复查日期的知识；检查来源失效、明显重复、索引状态和冲突线索。无待检查变化时跳过模型调用。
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

默认新文档为 `private`。记忆管理 Agent 根据用户表达和来源上下文自行决定是否改为 `allowlist` 或 `public`，将变更提交服务校验并记录理由。可见性由服务字段控制，不接受正文 front matter 绕过权限逻辑。`public` 仅面向能连接本机服务且通过认证的调用者，不代表匿名互联网公开。

### 10.2 身份和授权

首版只把当前容器内 OpenCode 调用映射为本人身份。白名单成员标识存放在个人数据目录的独立配置文件（如 `config/access.json`），不写入仓库。服务根据可获得的账号或调用者身份与此列表匹配；如果当前 OpenCode 无法可靠区分其他人，白名单文档暂时只对本人开放，待远程身份能力确定后启用。

白名单配置文件采用 JSON，存放于个人数据目录，例如 `/workspace/.opencode/personal-knowledge/config/access.json`。记忆 Agent 可通过受校验的服务接口维护身份条目；服务加载配置并强制执行。服务必须区分：

- 读取权限；
- 提交权限；
- 修改权限；
- 批准权限；
- 永久删除权限。

记忆 Agent 作为本人委托的专用管理者，可按自然语言上下文自主调整文档可见性和白名单；服务确保变更遵循身份格式、三级可见性和本机连接边界。公开仅表示服务内可读，不创建匿名互联网入口。

### 10.3 敏感数据

- 凭据、API key、密码和 cookie 默认拒绝入库。
- 体检报告、家庭资料等敏感文档默认仅自己可见。
- 记忆管理会话调用远程模型时，相关历史片段和私密知识可能离开本机。首版限定为本人使用，调用沿用 OpenCode 当前模型配置；记忆 Agent 按需读取并过滤凭据及无关敏感材料。
- 搜索结果、错误消息和日志不得包含不可见文档的标题或片段。

## 11. 版本、冲突和删除

### 11.1 乐观并发控制

每篇文档有整数 `version` 和内容哈希。记忆 Agent 提交修订时必须带读取时的 `base_version`。

- 版本未变：允许按事务写入。
- 版本已变：服务拒绝静默覆盖，将新旧版本和来源交给记忆 Agent 重新比较。
- 冲突可依据来源、时间和适用范围判断时，Agent 自动合并或修订，保留两边来源并生成新版本。
- 证据不足以确定当前事实时，Agent 保留并列说法、标记不确定，不把推测写成事实；任务仍可完成，后续检索需展示该不确定性。
- 可见性变更由 Agent 根据本人表达和来源上下文自主判断并执行；普通事实冲突不要求本人确认。超出本人授权或无明确指示的不可恢复清除仍由服务拒绝。

### 11.2 删除语义

- **归档**：保留正文和历史，移出默认检索和自动流程触发。
- **软删除**：默认删除方式。普通检索、召回和记忆 Agent 工作上下文均不可见；正文与来源进入受限恢复区，保留恢复期限和审计记录。
- **彻底清除**：只用于误存凭据、敏感资料或本人明确要求不可恢复删除的情形。仅在用户明确表达彻底清除时执行；清除正文、附件、派生文本、索引和修订快照，并按备份轮换策略清除副本；审计仅保留不含内容的事件。

用户明确要求删除时，由 Agent 根据上下文执行默认软删除；无需逐条请求额外批准。永久清除意图不明确时，Agent 通过当前对话澄清。软删除资料只能由受限恢复接口访问，不能进入一般维护会话的提示上下文。

## 12. 可靠性和备份

- SQLite 使用 WAL；写入正文、修订、任务结果和审计事件采用事务。
- 正文写入临时文件，完成校验和后原子替换。
- 索引不是事实来源，可以从 Markdown 重建。
- 定期备份 SQLite、正文、附件、证据和修订目录。
- Railway 持久卷是在线主存储；R2 保存完整备份，不额外加密。R2 仅保留最近有限份备份，上传新备份时淘汰超出保留上限的旧备份。备份频率与保留数量作为部署配置确定，首版不要求保留全部历史备份。
- 通过 `MEMORY_SERVICE_ENABLE=1` 启用卷上预构建服务。守护脚本使用 `plugin-config` 解析有效地址并探测 `/health`，进程退出后退避重启。服务配置按环境变量、可选 `.env`、默认值解析。具体步骤见仓库 README。
- 永久清除前写入并校验独立的 `purge/tombstones.json`（只存文档 ID、清除时间、审计事件 ID）。新备份上传并回读校验成功后才淘汰旧备份；备份中断会延长旧副本留存时间。恢复时先校验归档和文件哈希，再重放清除清单、重建全文索引；除明确的对象不存在外，清单读取或解析失败必须停止恢复。
- 恢复演练用代表性查询验证检索和权限，并确认旧备份中已清除的资料不会再次出现。
- 对每次写入记录任务 ID、调用者、Agent 会话、来源和版本。

## 13. 首版实现边界

### 13.1 第一阶段必须实现

1. 独立 `memory-service` 进程和 `/workspace` 数据目录。
2. Markdown 文档、附件路径和 SQLite 元数据。
3. 四个 MCP 工具。
4. 应用层重叠二元词切分、SQLite FTS5 和覆盖短词/人名/中英混写/型号的中文查询回归集。
5. 任务队列、租约、幂等任务 ID 和状态查询。
6. OpenCode 会话历史读取适配器。
7. 一个持久记忆管理会话及其内部写入接口。
8. 版本、来源、权限、审计、归档和恢复。

### 13.2 首版明确不实现

- 人类编辑器、文件树、管理后台和知识图谱画布。
- 自动把所有工作对话写入知识库。
- 复杂的多 Agent 并发写入。
- 向量/嵌入索引、独立向量数据库和云端记忆服务。
- 直接读取 OpenCode 内部数据库作为正式接口。
- 把无证据的推测作为事实自动裁决。
- 用户未明确要求时的彻底清除。

## 14. 实现顺序和验证

### 阶段 A：服务和检索

先用仓库已有公开调研文档、公开网页链接和虚构联系人样例实现文档扫描、SQLite 元数据、应用层中文二元分词、FTS5、本人/白名单/公开三种权限过滤和四个 MCP 工具。以约 30 条包含两字词、人名、型号、中英混写和问句的查询测前 5 条命中。优先使用公开调研和操作文档，不复制真实个人或业务敏感内容。验证换 OpenCode 项目和会话后仍能找到同一文档，并且受限文档不会从标题、摘要或统计中泄露。

### 阶段 B：提交和队列

实现 `memory_submit` 的原始落盘、任务状态、租约、重试和 `memory_status`。使用虚构流程和一份已有公开调研文档模拟“记住刚才的流程”、重复提交、用户纠正和删除。模拟服务重启、任务中断和回执丢失，验证不会遗漏或重复产生任务。

### 阶段 C：记忆 Agent 写入

接入专用 OpenCode 会话，实现来源历史回读、写入计划、版本校验、修订和待补充状态。验证“记住刚才流程”能从原会话提取步骤、失败尝试、用户纠正和成功证据，并形成可复用手册；用户未明确要求收录的流程建议必须先询问。

### 阶段 D：维护和召回改进

启用每周增量核对，记录实际发现的问题数量和处理耗时。通过真实漏查案例评估别名、分词和关系检索；只有词面搜索确实无法找回语义相近内容时，才启动向量检索评估。若连续数周每周核对没有实际发现，降低频率；若积累出及时性问题，再提高频率。

## 15. 主要风险

| 风险 | 缓解方式 |
| --- | --- |
| 工作 Agent 忘记调用工具 | 在 OpenCode 接入指令中规定涉及历史、调研和复用流程时先搜索；明确“记住”时提交 |
| 记忆 Agent 错误总结 | 保存原话、来源快照和版本；冲突不静默覆盖 |
| 持久会话上下文污染 | 队列和知识库独立持久化；会话可重建，不依赖历史上下文恢复 |
| 异步写入产生短暂延迟 | 原始提交先落盘并可检索，明确标记待整理；高优先级任务先处理 |
| OpenCode API 变化 | 使用适配器和 API，不直接依赖内部数据库 schema |
| 敏感资料外传 | 默认私密、按需召回、来源过滤和模型发送边界检查 |
| 标签数量逐渐失控 | 允许 Agent 自由写入；后台 Agent 以建议、别名和可撤销关系进行整理 |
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

- **部署与存储**：首版只运行在当前容器，在线数据位于 `/workspace` 下的 Railway 持久卷；不开放远程网络入口。R2 仅用于保存最近有限份完整备份，备份不额外加密；具体备份频率和保留数量由实现配置确定。
- **身份与公开范围**：公开是通过服务认证的连接者可读；白名单成员写入个人数据目录的独立配置文件。若本机无法可靠识别白名单成员，白名单内容在远程身份能力确定前不开放。
- **自动判断**：用户明确要求记住、保存、纠正或删除时，记忆 Agent 自行判断并处理日常操作；任务后主动建议收录时先询问用户。一般知识冲突由 Agent 按证据判断或标为不确定，不以询问用户作为默认路径。
- **历史读取**：允许读取来源会话从开始到提交边界的全部历史，按需展开，不设固定长度。来源定位始终保存；证据摘录由 Agent 按知识依赖、来源稳定性和敏感度决定。
- **客户端**：首版只做 OpenCode。
- **验证样例**：从公开调研和操作资料、虚构身份与流程开始；先验证端到端链路和权限，再决定是否导入真实个人资料。
- **删除**：默认软删除并允许恢复。仅在本人明确要求彻底清除时清除在线数据。已有 R2 副本随轮换淘汰，恢复时重放清除清单，详见第 12 节。
