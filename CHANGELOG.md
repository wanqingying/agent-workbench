# 更新日志

## 未发布 · 2027-01-02

- `ctx_reduce` 成功标记后自动请求清理本会话全部待处理项，下一次请求生效。可按工作阶段批量调用，使用 `ctx_expand` 恢复原文。显式清理也会影响最新输出和提示缓存。

- `playwright-cli` 技能同步 Playwright 1.66.1 命令和参考文档，另附共享标签页定向读取、PowerShell 引号和中文乱码处理示例。

- GoCat 中心的记忆管理和主动整理默认使用 GPT-6.3 Astra。已有 `MEMORY_AGENT_MODEL` 设置优先，远端客户端默认行为不变。

- GoCat 中心可用 `MEMORY_PROACTIVE_DIRECTORY=*` 巡检本机所有项目，也可用 `gocat memory trigger <会话ID>` 立即检查指定会话，返回任务编号或跳过原因。

- GoCat 新增 `memory_tags`，可浏览当前有效笔记的标签、使用篇数和共现标签。整理时优先沿用已有名称，从多个检索角度选标签，数量只作参考。

- GoCat 可选择 Cloudflare Workers AI Qwen3 混合检索，默认关闭；启用后会发送查询及当前有效笔记与附件提取文本。SQLite v6 新增向量缓存。搜索默认返回 5 条，当前笔记的来源详情改由 `memory_read` 获取。

- GoCat 搜索和读取返回笔记全文字符数。SQLite v5 自动回填现有笔记与历史版本，并从升级起记录公开读取次数和最近访问时间。

- GoCat 显式记忆管理与主动整理会话继承工作区工具权限，可使用上下文管理、技能和通用调查工具。

- 本机 GoCat 中心支持 `/memory admin` 临时整理笔记，仅授权当前会话 30 分钟。用 `/memory admin status` 查看期限，`/memory admin off` 提前关闭。
- 修复 GoCat 软删除和恢复时历史快照、附件路径缺少分隔符的问题。批量撤销合并时可以恢复同批笔记间的引用。

- GoCat 主动整理可沿本轮线索关联已有知识，提炼排查经验、决策变化和偏好的适用条件。显式保存单独遵循用户指定的内容与形式。
- 各平台统一优先查询 GoCat 个人长期记忆。关闭 Magic Context 项目记忆、自动检索与定期记忆整理，保留上下文压缩和历史恢复。OpenChamber 自带记忆沿用默认关闭状态。

## 未发布 · 2027-01-01

- CodeGraph 无索引时直接提示查文件；历史搜索零命中时跳过已同步的未变会话。Railway 本机记忆插件将请求失败标为工具错误，文档来源改用 `memory_read(include_sources: true)` 按需读取。
- `python3 agent/tools/audit-tools.py --days 7` 按需汇总本机工具调用，排除当前会话、临时目录和默认记忆后台目录，按外层调用 ID 去重。仅输出计数；`completed` 只表示执行状态，旧版文本错误仍可能包含在内。

- 主动记忆默认跳过普通 Git 进度和运行快照，优先保留会影响后续判断的决策与经验，只修订直接受影响的知识。显式保存不受影响。

- GoCat 修复 Windows 知识库盘符解析和跟踪日志时的轮转冲突。管理接口改用限当前用户的本机命名管道，工作区配置、设备状态、令牌和服务日志使用 Windows 文件访问控制。

- 未指定服务目录且没有旧服务目录时，容器按本机安装清单的 `source.checkout` 定位 GoCat，并解析软链接。

- 容器从 GoCat 启动中心时，两个管理会话默认位于 `gocat/.memory-opencode/` 和 `gocat/.memory-opencode-increment/`，可独立沿用旧配置和数据目录。工作区含本机凭据，禁止提交。

- GoCat 的 Clash 定制选优将正常切换门槛从 10 分降至 5 分，仍需连续两轮领先。慢请求按耗时渐进扣分，单目标成功不足 5 次时用中位数代替 P95，切换前复测超过 2 分钟的候选结果。

- GoCat 按设备复用增量管理会话，分离发现与串行执行，支持纠错优先、离线关闭、按设备提醒和巡检健康状态。材料变化作废旧范围；按引用轮次遗忘，逐条核验成功证据。
- **升级前备份**：知识库升级到 SQLite v4，按实例和会话保留跨目录开关。旧版本回退必须恢复升级前备份，详见[升级步骤](gocat/docs/remote/proactive-memory.md)。

- GoCat 远端客户端在未配置目录时默认发现本机 OpenCode 各项目。`MEMORY_AUTO_DISCOVER=false` 配合目录清单可限制范围，原清单授权保持不变。

- 同一台电脑的多个授权项目可共用一个 GoCat 客户端、一份设备凭据和一个本机端口，进度及离线关闭记录跟随会话。手动启动即可。

- GoCat 支持可选的多环境主动记忆客户端。授权工作机就地整理，中心统一保存进度与证据；普通 MCP 设备权限不变。接入条件和回退见[多环境主动记忆](gocat/docs/remote/proactive-memory.md)。

- `gocat status` 查看运行中进程的各模块状态，`gocat logs` 查看各次启动的模块事件，均可指定模块过滤。

- 仓库更名为 `agent-workbench`。新增统一 Go 工程 `gocat`，整合个人知识服务与 Windows Clash 选优，按模块启动。Railway 配置包含本机知识插件，其他平台沿用远程 MCP。旧服务切换方式见 [GoCat](gocat/README.md)。

- Clash 定制选优支持双节点并发、高负载降速、首次直接选优和综合排名查询；全量测试中不可达的动态目标不再阻止切换。

- Windows `clash-verge` 新增可选的「自动选择-定制版」，按当前订阅的 HTTPS 探测历史选节点。登录时启动单个无窗口 Go 进程，沿用 SQLite 历史。默认不启用，切回原策略即停止接管。

- Windows `blender` 技能新增生物造型指南。静态资产回读时可用 `--wide` 补拍全身和侧面，用 `--detail` 对照局部，默认输出保持不变。

- 专属技能可在 `SKILL.md` 的 `metadata.platforms` 中声明安装平台。`blender` 和 `clash-verge` 已迁移，仍仅安装到 Windows。通用技能无需声明。

- Windows 增加 `clash-verge` 技能，支持检查 Mihomo 线路、对照直连和代理、为当前订阅添加精确域名直连规则并回滚。

- Windows 10 开发环境新增 `blender` 技能和分模块游戏资产指南，附静态道具生成、GLB 回读与多角度预览脚本。

- Windows 10 的 `agent-lab` 可单独安装 Godot AI MCP、项目技能和物理帧回归测试，其他项目和实例不加载。

- 网络搜索默认使用 Parallel，应用配置后无需再次选择供应商。

- Windows 模型指纹检测可通过 PowerShell 7 调用本机 OpenChamber；代理未提供 OpenAPI 文档时仍可核对模型并采样。

- 重写指令设计指南和全局工作约定，按使用场景整理技能、工具说明和手册入口。需求讨论默认只读，开发按委托的交付阶段结束；书籍转换、技能评测与浏览器的长示例改为按需读取。既有实例需另行应用。

- Windows 接管 `win10-compat` 时沿用 3000 端口、工作树路径、Chrome 资料目录和三个已安装的桌面 MCP；无 PowerShell 配置时支持 fnm。默认启用知识库 MCP，需提供本机专属的 `MEMORY_DEVICE_TOKEN`。

- `check` 按实例合成后的技能、插件及 MCP 展示目标清单。修正飞书和浏览器指引、OpenCode V2 会话计价和 Command Code 配置生成。

- `agent-env init` 和 `sync` 默认发现 Bitwarden 同名文件夹中的全部可用变量。新增开发变量无需改代码，仍可按名称限制范围。

- 增加 `agent-env init / sync / status / lock`，支持无模型初始化或会话内私密输入。开发密钥解锁会话可复用两小时，支持显式导入 Fly 知识库设备令牌。选中的变量保存在本机私有文件，重启无需再次解锁。Fly 支持将访问密码单独保存在持久卷。

- `bw-personal run` 支持按命令从 `agent-env` 补齐缺失变量，仅向目标程序补齐指定值，开发密钥解锁会话可复用。

- Bitwarden 个人密码库插件扩展至 Fly、Docker、macOS 和 Windows。CLI 按需安装，每机独立解锁，读取单条登录密码仍需本人确认。

- 公共配置新增个人知识库 `knowledge` MCP，各客户端独立授权。Railway 沿用本机插件。

- Windows 10 恢复[一键启动与旧版迁移](platforms/windows/README.md)：支持 `.env`、命令行、可选 Chrome、服务就绪检查和已知旧技能清理。新版不改 PowerShell 个人配置。

- 全局规则、技能、插件和手册可以独立试用。配置按实例复制，重启不再覆盖；第一次接管旧卷需要核对差异。
- 新增 macOS 与 Windows 10 原生入口，Railway 和 Fly 共用 Docker 启动环境。各机独立持有账号和工作数据，知识库可用设备授权远程接入。
- 增加环境维护 Skill 和配置检查。软件版本集中定义，升级取舍见[版本决策](docs/versions/README.md)。清理重复手册、退役飞书桥和独立业务样本，旧资料可从 Git 历史查阅。
- 已在隔离 Linux 目录验证安装和 OpenCode 配置解析。未在目标云平台或桌面系统发布验证。
