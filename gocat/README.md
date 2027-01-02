# GoCat · 个人后台工具

在本目录使用 Go 1.27.5+ 执行 `make build`、`make test`。Windows 用 `go build -o bin/gocat.exe ./cmd/gocat`。`gocat version` 显示构建版本。每个进程显式选择模块：

- `gocat serve memory` 启动知识中心；`gocat memory status` 查询状态。
- 远端电脑使用 `MEMORY_MODE=client` 和设备授权，启动一次 `gocat serve memory`，默认发现本机 OpenCode 的新项目。要限定目录，设置 `MEMORY_AUTO_DISCOVER=false` 并配置项目清单。详见[设备接入](docs/remote/proactive-memory.md)。
- `gocat status` 输出仍持有运行锁的进程及各模块最新状态。`running` 表示初始化完成，不代表外部依赖可用或 Clash 正在接管。`gocat logs` 查看各次启动的模块事件，两个命令都可追加模块名，例如 `gocat logs memory`。记忆任务详情用 `gocat memory logs`。
- Windows 的 `gocat serve clash` 运行[自动选优](../agent/opencode/skills/clash-verge/references/selector.md)，沿用原数据库及单实例锁。
- `gocat serve` 从 `GOCAT_MODULES` 读取逗号分隔的模块名，显式参数优先。Windows 可用 `gocat serve memory clash` 同时运行记忆和选优。记忆模块默认运行中心；长期设备可选 [客户端模式](docs/remote/proactive-memory.md)，临时设备继续使用纯 MCP。

宿主校验模块名并共享退出信号。模块启动失败会记录日志，其他已运行的模块继续工作；失败模块需要重启恢复。未捕获的崩溃和进程资源耗尽仍会影响所有模块。内存软限制统一通过进程环境 `GOMEMLIMIT` 设置。各模块保留自己的数据与业务日志。

模块事件按进程保存，启动时清理最近 30 次以外已结束的记录。默认使用 `XDG_STATE_HOME/gocat/runs`，未设置时使用用户配置目录下的 `gocat/runs`。可用 `GOCAT_STATE_DIR` 指定专用目录。查询和启动应使用同一用户和目录。目录不可写时退回标准错误，查询可能看不到该进程。异常退出后历史中可能没有停止事件，当前状态以运行锁为准。

**旧实例切换**：先备份，核对 `.env`、`MEMORY_DATA_DIR` 和服务地址。监督脚本优先使用显式 `MEMORY_SERVICE_ROOT`，未指定时保留存在的旧目录，只有旧目录不存在才根据本机 `agent-environment.json` 的 `source.checkout` 解析 `<检出目录>/gocat`（清单没有检出路径时需显式指定）。镜像不打包 GoCat，须先在卷上构建。采用新版监督脚本后，在获准的维护窗口停旧进程，将 `MEMORY_SERVICE_ROOT` 指向本机检出的 `gocat` 绝对目录；如需沿用旧 `.env`，显式设置 `MEMORY_PROJECT_DIR` 为原目录。验证 `/health`、只读检索与插件加载。

Windows 先检查并移除已授权替换的旧登录任务，再按选优说明安装。不要同时启动两套任务。Windows 手动和登录启动可共用 `%LOCALAPPDATA%\GoCat\gocat.exe`。需要合并任务时对 `task.ps1` 的 Plan、Install、Remove 都使用 `-WithMemory`，预先配置用户级 `MEMORY_MODE=client` 和客户端环境。模块就绪后异常返回时宿主独立重试三次（1、2、4 秒），初始配置失败及重复启动不会重试。

## 个人知识服务

Agent 优先的个人知识服务：记忆模块管理 SQLite（元数据、FTS5、任务、审计、备份状态）和 Markdown/附件文件；OpenCode 通过 TypeScript 插件检索与提交，专用 `memory-manager` 会话负责整理写入。

SQLite v6 升级前请完成在途提交、停服务并备份数据库和正文目录。跨过 v5 时会逐份校验历史快照并回填字符数；快照缺失或哈希不符会回滚此次迁移，修复快照后重试。v6 增加可重建的向量缓存，即使关闭语义搜索也会升级。回退旧程序需恢复升级前备份。

### 可选的中英混合检索

服务端从进程环境或 `gocat/.env` 读取 `CLOUDFLARE_ACCOUNT_ID` 和 `CF_API_TOKEN_WORKERAI`（Workers AI 调用权限）。仅提供凭据不会启用外发。确认资料可交由 Cloudflare 处理、账户用量和预算允许后，设置 `MEMORY_SEMANTIC_ENABLED=true` 并重启服务。无需部署 Worker 或安装本地模型。

首次启用会将当前有效笔记（包括 private）的标题、摘要、标签、章节、正文分块及附件名和提取文本提交给 [Workers AI Qwen3 Embedding](https://developers.cloudflare.com/workers-ai/models/qwen3-embedding-0.6b/)，后续按需发送增量及普通搜索词，可能产生费用。服务会过滤常见凭据，无法识别所有隐私内容。原始二进制附件、来源快照、历史版本和待整理任务不参与建向量。日志 `semantic_refreshed` 表示本轮完成；`semantic_unavailable` 或 `semantic_refresh_failed` 时检查配置、网络和额度。关闭开关并重启即可停止请求，SQLite 和备份中的已有向量仍需按私人数据保护。

## 目录

```text
cmd/gocat/        Go 服务入口（serve/backup/restore/status/rebuild-fts/logs）
internal/memory/config/           环境配置与数据目录初始化
internal/memory/logging/          slog JSONL 日志、每日轮转、保留清理与日志查询过滤
internal/memory/store/            SQLite schema 与迁移
internal/memory/service/          文档、检索、任务、版本、恢复、清除、备份、权限
internal/memory/tokenizer/        中文重叠二元分词与 FTS5 查询构造
internal/memory/markdown/         Markdown 章节解析
internal/memory/opencode/         OpenCode HTTP API 适配器、专用会话 worker、memory-manager 工作区
internal/memory/api/              公共 MCP、内部 MCP、HTTP 工具 API、本机管理接口
internal/memory/runlock/         数据目录独占锁与单实例保护
../agent/opencode/     OpenCode TypeScript 插件和工作指令
tests/                   真实 HTTP/MCP 端到端验收（可用专用测试目录/数据库）
docs/                      产品需求与技术方案
```

## 快速启动

需要 Go 1.27.5+ 和可访问的 OpenCode server。首次在 `gocat/` 目录执行：

```bash
cp .env.example .env
chmod 600 .env
# 按本机实际情况修改数据目录、附件目录和 OpenCode 连接配置
make run
```

默认数据目录是 `/workspace/.opencode/personal-knowledge/`，服务默认监听 `127.0.0.1:4100`。内部管理接口在 Unix 上使用数据目录下的 `run/internal.sock`，在 Windows 上使用按当前用户和套接字绝对路径区分的本机命名管道，仅允许当前用户访问。Windows 运行中心时请将 `MEMORY_DATA_DIR` 设为用户私有的本地目录。工作区配置、令牌和日志使用受保护的用户 ACL；无法创建符号链接时，`current.log` 使用同目录硬链接。

`make run` 会构建并前台启动服务。也可以 `make build` 后直接运行 `./bin/gocat memory serve`。所有子命令按 **进程环境变量 > 项目根目录的 `.env` > 默认值** 加载配置。`.env` 可省略，已被 Git 忽略。默认使用 `bin/gocat` 的上一级项目目录；`go run` 使用当前目录。可在进程环境中设置 `MEMORY_PROJECT_DIR` 指定配置所在目录。

Linux 下从 OpenCode 终端启动时，服务会从祖先进程 `opencode serve --port …` 识别本机端口。独立终端、其他系统或非默认端口无法识别时，在 `.env` 中指定 `OPENCODE_URL`。认证密码优先从启动环境继承；如需手填，含 `$` 的值用单引号包裹。OpenCode 端口或凭据更换后需重启记忆服务。

### OpenCode 插件

Railway 的本机插件及指令由仓库根目录的 `agent/runtime/environment.py` 管理，使用默认路径和地址时无需额外安装。仅在独立安装时使用 `make install-opencode-plugin`，该命令直接写入插件、指令和本机连接设置。自定义连接可通过 `MEMORY_DATA_DIR`、`MEMORY_SERVICE_URL` 向插件进程提供。

脚本把插件及其私有的 `admin/SKILL.md` 安装到 `${XDG_CONFIG_HOME:-$HOME/.config}/opencode/plugins/personal-knowledge-memory/`，并放置工作指令片段到 `${XDG_CONFIG_HOME:-$HOME/.config}/opencode/instructions/personal-knowledge-memory.md`。将该指令文件加入 OpenCode 全局 `instructions` 配置（或现有全局提示词）后，工作 Agent 会在涉及历史、调研或复用流程时主动搜索知识库。

在中心本机的工作会话中使用 `/memory admin` 临时开启笔记管理，30 分钟后自动关闭。`/memory admin status` 查截止时间，`/memory admin off` 立即关闭。命令通知进会话收件箱，下一轮投递，不主动唤醒模型。需要同时更新中心程序和插件。详见[管理员模式](docs/personal-knowledge-memory.md#在工作会话中整理笔记)。

安装脚本把解析后的数据目录和服务 URL 写入插件旁的 `settings.json`。更改目录或地址后重新运行 `make install-opencode-plugin` 并重启服务。插件从 `<data>/config/tool-token` 读取凭据；OpenCode 进程中的 `MEMORY_DATA_DIR`、`MEMORY_SERVICE_URL`、`MEMORY_TOOL_TOKEN_PATH` 可覆盖安装配置。

## 工作 Agent 工具

- `memory_search`：检索当前有效文档和尚未整理的提交；待整理结果明确标记 `pending=true`。
- `memory_tags`：传 `{}` 按使用篇数浏览当前有效标签；`{"query":"建模"}` 查包含该文字的标签；`{"related_to":"Godot"}` 查与该标签同篇出现的其他标签及共现篇数。条件可组合。每页默认 20 条，最多 100 条，返回 `next_offset` 时传给下一次的 `offset`。
- `memory_read`：按稳定 `document_id` 读取全文或章节；传 `include_sources=true` 可附带来源元数据、原始链接和 `source_evidence` 证据快照正文，并可附带关联文档摘要。
- `memory_submit`：`content` 保留用户原话，`hint` 可辅助定位。原话依赖当前会话时，用 `context` 附必要背景、步骤和验证摘录，例如 `{"content":"记住刚才的部署流程","context":"测试环境，先构建再发布。工具结果：健康检查返回 200。"}`。三项合计最多 256 KiB。材料随任务保存，不进入待整理搜索或公开状态；整理后的知识可按原有规则检索。插件仍绑定会话和消息编号用于补证。保留目标文档 ID 与本地附件支持。
- `memory_status`：查询任务状态、处理摘要、结果文档和修订记录。
- 历史搜索返回的 `version` 可直接传给 `memory_read`。找不到快照时返回错误，不跳到最新版。
- 本机插件额外提供 `memory_hint`（纠错或阶段成果定位）和 `memory_activity`（最近 30 次整理、修订与用量）。用户可用 `/memory` 开关当前会话，关闭期间插件停止读写。开关不限制其他会话与独立 MCP 客户端。

### 主动记忆试用

中心默认关闭本机巡检。开启 `MEMORY_WORKER_ENABLED=true` 后，`MEMORY_PROACTIVE_DIRECTORY` 填绝对路径限定单个项目，填 `*` 允许整理该 OpenCode 服务下所有本机项目（含以后新增的项目）。客户端沿用 `MEMORY_AUTO_DISCOVER`。切换前先等旧范围的增量任务完成，修改配置后重启；首次启用新范围跳过此前的历史。清空配置并重启会暂停本机巡检和已有增量任务，保留排除记录。

服务每 5 分钟检查一次 `build` 根会话，排除子会话、fork 和管理会话。空闲 30 分钟或持续活跃 2 小时后整理完整轮次。增量任务及重试复用「个人知识主动整理」会话，每次尝试独立授权。

调试时，在中心使用相同配置执行 `gocat memory trigger <ses_...>`（当前 OpenCode 终端可用 `gocat memory trigger "$OPENCODE_SESSION_ID"`）。命令通过本机管理通道立即检查一个会话，跳过常规等待，沿用原有范围、隐私限制、检查点与预算。当前未结束的轮次不会入队。`queued` 附带 `task_id`，仅表示已入队，用 `gocat memory logs -task <任务编号>` 跟踪后续处理。`pending` 表示已有任务，`before_activation` 表示早于启用时间，`no_messages` 表示没有可整理的完整消息，`out_of_scope` 表示不在授权范围。不会触发远端设备采集。

`MEMORY_DAILY_TOKENS` 为每日 UTC 输入、输出合计软预算（不含缓存；默认 0，仅统计）。达到阈值后普通增量及周维护延期，明确请求和重要纠错优先。未取得用量时活动记录返回 `usage: null`。失败或待补证会话保留检查点，有新活动后重试。关闭前后跨界的整轮跳过；遗忘时保守排除已知来源会话截至遗忘时的历史，可能同时跳过该会话未整理的其他内容。

自动整理支持单条或整次无冲突撤销。明确请求由 `memory_submit` 接收，管理端核对后生成补偿版本；后续版本冲突时停止。历史批量回顾、跨范围撤销和复杂附件解析尚未开放。详见[需求](docs/proactive-memory-requirements.md)和[技术方案](docs/proactive-memory-technical-design.md)。

公共 MCP 入口位于 `http://127.0.0.1:4100/mcp`，使用 `Authorization: Bearer <tool-token>`。插件使用等价的本机 HTTP 工具入口 `/api/tools/<name>`。

## 家庭和办公设备接入

使用同一份中心数据和 R2 备份。远程入口默认关闭。[部署、签发与回滚](docs/remote/README.md)。
每个设备独立认证，均有本人知识库的完整读写申请权限，包括提出删除请求。远程可提交文字和[文件原件](docs/remote/README.md#远程提交文件)，不能回看客户端历史或指定服务器路径。

## 记忆管理 Agent 与 worker

启用 `MEMORY_WORKER_ENABLED=true` 后，服务会：

1. 按需创建两个持久 OpenCode 会话运行 `memory-manager`，继承工作区工具权限，另接入各自的 `memory-internal_*` 工具。显式提交和普通维护使用「个人知识记忆管理」（默认 `.memory-opencode/`），增量整理使用「个人知识主动整理」（工作目录名追加 `-increment`）。服务重启后复用同一授权范围内的会话。
2. 按任务优先级领取队列任务，设置租约并发送任务提示。
3. 记忆 Agent 每次处理任务时先调用内部 MCP 工具读取任务，并主动从提交边界向前读取最近的来源会话历史（页内按时间顺序、附带每条消息抽取的 `links`，可用 `next_cursor` 继续读取更早页面）；有来源会话时未先成功读取历史不允许提交写入计划。再搜索/读取已有文档，把重要原始链接、摘录和证据快照写入 `sources` 并提交完整写入计划。
4. 服务在写屏障下准备文件，记录恢复日志，原子发布文件，并在事务中更新元数据、修订、FTS5 与任务状态。
5. 支持启动恢复提交中断的任务；无法确定现场时保持文档不可读并保留错误记录。

内部 MCP 仅接受回环请求。`/internal/mcp` 使用 `config/internal-token`；`/internal/increment` 使用按实例和授权目录派生的独立凭据。凭据分别写入两个工作目录的 `opencode.jsonc`，不得提交到仓库。增量工具参数统一为 `{"attempt_id":"本次尝试编号","input":{...}}`，服务逐次核对任务和租约。重试更换编号，旧编号失效。

遗忘或永久删除文档、关闭某个来源会话的记忆、切换 OpenCode 实例或授权目录后，两类管理会话均在下次使用时重新创建。已归档、删除、移动或切换 Agent 的管理会话也会被替换。旧聊天记录保留在 OpenCode，知识库遗忘不会删除这些记录。

## 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MEMORY_DATA_DIR` | `/workspace/.opencode/personal-knowledge` | 在线数据目录 |
| `MEMORY_PROJECT_DIR` | 自动识别 | 项目目录，用于定位 `.env` 和生成隔离工作目录 |
| `MEMORY_PUBLIC_ADDR` | `127.0.0.1:4100` | HTTP/MCP 监听地址 |
| `MEMORY_PUBLIC_URL` | 由监听地址推导 | 生成 OpenCode 内部 MCP 配置时使用的回环 URL |
| `MEMORY_OPENCODE_WORKDIR` | `<project>/.memory-opencode` | 中心管理工作区。容器从 GoCat 目录启动时默认跟随程序目录，显式配置优先。 |
| `OPENCODE_URL` | 自动发现，回退 `http://127.0.0.1:4096` | 显式配置优先 |
| `OPENCODE_SERVER_USERNAME` / `OPENCODE_SERVER_PASSWORD` | `opencode` / 空 | OpenCode Basic auth |
| `MEMORY_WORKER_ENABLED` | `false` | 启用记忆管理 worker |
| `MEMORY_WORKER_LEASE_SECONDS` | `900` | 任务租约秒数 |
| `MEMORY_WORKER_MAX_ATTEMPTS` | `3` | 任务最大尝试次数 |
| `MEMORY_WORKER_POLL_MS` | `1500` | 无任务时轮询间隔 |
| `MEMORY_AGENT_MODEL` | 中心 `openai/gpt-6.3-astra`；客户端继承本机默认模型 | 中心的记忆管理和主动整理共用此设置，可用 `provider/model` 覆盖 |
| `MEMORY_ATTACHMENT_ROOTS` | `/workspace,/tmp/opencode` | 允许作为附件来源的本地真实路径根目录，逗号分隔；受保护的数据/备份/生成工作目录和 `.opencode` 配置目录始终拒绝 |
| `MEMORY_MAX_REQUEST_BYTES` | `2097152` | 单次 JSON 请求上限 |
| `MEMORY_MAX_ATTACHMENT_BYTES` | `33554432` | 单个附件上限 |
| `MEMORY_BACKUP_ENABLED` | `false` | 启用每日定时备份 |
| `MEMORY_BACKUP_DAILY_UTC` | `02:00` | UTC 每日备份时刻 |
| `MEMORY_BACKUP_RETAIN` | `7` | 保留的数据备份份数 |
| `MEMORY_BACKUP_DIR` | `<data>/backups` | 本地备份与本地对象存储目录 |
| `R2_SECRET_ACCESS_KEY` | 空 | R2 机密访问密钥；endpoint、bucket、region 和 access key ID 已内置 |
| `MEMORY_MAINTENANCE_ENABLED` | `false` | 启用每周增量维护任务创建 |
| `MEMORY_MAINTENANCE_SECONDS` | `300` | 后台恢复/清除重试检查间隔上限（默认实际 60 秒） |
| `MEMORY_LOG_DIR` | `<data>/logs` | 运行日志目录 |
| `MEMORY_LOG_LEVEL` | `info` | 日志级别：`debug` / `info` / `warn` / `error` |
| `MEMORY_LOG_RETENTION_DAYS` | `14` | 按 UTC 日期轮转保留的日志天数（含当天） |
| `MEMORY_LOG_CONSOLE` | `true` | 同时把 JSON 日志输出到进程 stderr；`false` 时仅文件故障回退到 stderr |

如果配置了 R2，备份、清除清单校验和恢复使用 R2；否则使用 `<data>/backups/objects` 的本地对象存储作为开发环境 fallback，便于测试备份与恢复语义。

## 备份与恢复

完整备份包含一致的 `knowledge.db` 快照（`VACUUM INTO`）、`documents/`、`trash/`、`inbox/`，以及 manifest（schema 版本、备份 ID、时间、序号、文档 ID 列表、每个文件的大小和 SHA-256）。备份对象位于：

```text
backups/<backup_id>/backup.tar.gz
backups/<backup_id>/manifest.json
purge/tombstones.json
```

`purge/tombstones.json` 是独立的最小永久清除清单，只保存文档稳定 ID、清除时间和审计事件 ID。每次备份前先同步该清单；新备份上传并回读校验成功后，才淘汰超过保留份数的旧备份；永久清除完成前先写入并校验清单，然后才清理在线文件。旧备份不含内容过滤，不逐份追删；恢复时先校验归档和文件哈希，再读取并重放清除清单。除明确的“对象不存在”外，清单读取、权限或解码失败都会使恢复失败关闭，不会当作空清单继续复活已清除文档；重放清单、重建 FTS 后才开放服务。

手动操作：

```bash
./bin/gocat memory backup
./bin/gocat memory restore --backup <backup_id> --to <new_data_dir>
./bin/gocat memory status
./bin/gocat memory rebuild-fts
```

升级前先备份；数据库自动升级至 v2，旧程序不能直接打开。恢复前停止服务，`--to` 使用隔离空目录。恢复程序会重建索引并设置启动限制。先人工核对备份生成后的遗忘、关闭区间和待处理任务，缺失时先补齐限制并重建索引。确认后使用 `MEMORY_DATA_DIR=<new_data_dir>` 及一次性的 `MEMORY_REVIEWED_BACKUP=<backup_id>` 启动服务。该确认不会自动同步备份之外的限制。

`./bin/gocat memory backup` 在服务运行时自动通过本机管理接口 `/backup` 让在线进程在写入屏障内生成一致备份；服务未运行时才离线获取数据目录独占锁再备份。`serve` 持有同一独占锁，`restore` 与 `rebuild-fts` 在服务运行时拒绝执行，避免并发修改 SQLite 和文档树。

## 内部管理接口

Unix socket 仅同用户可访问：

```bash
curl --unix-socket /workspace/.opencode/personal-knowledge/run/internal.sock http://unix/status
curl -X POST --unix-socket /workspace/.opencode/personal-knowledge/run/internal.sock http://unix/backup
curl -X POST --unix-socket /workspace/.opencode/personal-knowledge/run/internal.sock http://unix/retry-purges
```

## 日志

服务使用 Go 标准库 `log/slog` 输出 JSON Lines。默认在 `<data>/logs` 按 UTC 日期写入 `service-YYYY-MM-DD.log`，`current.log` 指向当天文件。启动和跨日写入时清理超期日志，默认保留含当天在内的 14 天。文件写入失败时，即使 `MEMORY_LOG_CONSOLE=false`，也会将事件发往 stderr，每分钟最多告警一次 `log_file_error`，后续写入自动重试。守护进程另存的 stderr 不在此轮转范围内。请将自定义日志目录放在文档、回收站和收件箱之外，避免进入备份。

每条服务事件包含 `ts`、`level`、`msg`、`event`、`component`、`service`。用固定事件名和结构化字段定位问题：错误记录 `error_kind`、阶段或状态码，避免输出底层错误原文、请求地址、查询、会话内容与凭据。HTTP 响应头 `X-Request-ID` 可关联工具事件。正常 HTTP 访问记在 `debug`，耗时达到 2 秒的成功请求保留在 `info`，4xx / 5xx 分别为 `warn` / `error`。业务审计仍以数据库为准。

主动记忆每轮检查记录 `discovery_completed` 或 `discovery_failed`。`listed` 是返回的会话数，`checked` 是符合项目和会话条件的检查次数，`queued` 是实际创建的任务数，`failed` 是检查失败的会话数。`queued=0` 时可开启 `debug` 查看 `session_skipped.reason`。从 `increment_queued` 取 `task_id`，按编号追踪领取、模型调用、提交或无写入完成、重试与最终状态。`task_usage` 按尝试记录输入、输出及两者之和；`usage_unknown` 表示无法确认用量，不能按零计。软预算导致普通任务延后时记录 `budget_deferred`。

常用查看方式：

```bash
# 最近 100 条，转为单行可读文本
./bin/gocat memory logs

# 实时跟踪某个任务或文档
./bin/gocat memory logs --follow --task tsk_xxx
./bin/gocat memory logs --document doc_xxx --since 30m

# 只查看错误或某个事件
./bin/gocat memory logs --level error
./bin/gocat memory logs --event plan_committed --lines 50

# 查看扫描与模型用量；跟踪插件报错返回的请求编号
./bin/gocat memory logs --component discovery --since 2h
./bin/gocat memory logs --session ses_xxx
./bin/gocat memory logs --event task_usage --json
./bin/gocat memory logs --request req_xxx

# 实时查看新写入的 JSONL
./bin/gocat memory logs --json --follow --lines 0
```

可通过 `MEMORY_LOG_LEVEL=debug` 增加 OpenCode 请求和提交文件操作等调试事件；默认 `info` 保留业务关键事件。

## 测试

```bash
go test ./... -count=1
```

这些测试覆盖：中文二元分词与中英混写、标签 AND 过滤、待整理提交检索、文档读取/章节读取、来源证据凭据过滤、JSON 引号键值脱敏、附件路径隔离、版本冲突、历史修订读取、纠偏暂停召回、归档、软删除与恢复、搜索中的外部文件漂移检测、附件提取文本定位、历史有效期搜索、备份轮换、永久清除标记读取失败关闭、恢复防复活、永久清除原话授权、关联引用版本化、提交中断恢复、来源边界分页、单实例锁、启动时每周维护检查、日志字段/级别/轮转/保留与日志过滤、MCP/公共 HTTP/内部 MCP 全链路。

在专用测试目录和数据库中运行真实 HTTP/MCP 端到端验收：

```bash
MEMORY_ACCEPTANCE_DIR="$PWD/.test-acceptance" \
  go test ./tests -run TestAcceptanceEndToEndWithDedicatedDirectory -count=1 -v
```

测试数据目录已加入 `.gitignore`。验收流程使用独立 SQLite、文档目录、本地对象存储和 Unix socket，不触碰 `/workspace/.opencode/personal-knowledge/` 下的正式数据。
