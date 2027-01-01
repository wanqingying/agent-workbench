# 环境定义如何落到一台机器

2027-01-01 · [需求](agent-environment-requirements.md) · [使用入口](../README.md)

`agent/opencode/` 与 `agent/cortexkit/` 是公共源文件。`agent/runtime/environment.py` 读取版本和对应实例的 `platforms/<profile>/config.json`，生成原生配置，再将手册放到 `opencode/docs/`。只安装这三组内容。`agent/tools/` 中的价格与用量工具在 Git 检出中按需运行。

## 配置与所有权

配置根为 `XDG_CONFIG_HOME`，默认 `~/.config`。仓库 JSONC 使用整行 `//` 注释，配置写入标准 JSON。应用前解析公共配置，合成 Magic Context 的精确包名、工作树路径和平台指引。`docker`、`fly`、`railway` 共用 Docker 指引。实例只填差异：

- `model`、`worktrees`：默认模型与工作树目录；标题和摘要有单独模型，修改供应商时一并核对。
- `exclude`：相对 `agent/opencode/` 的额外排除路径；`disableMcp`：去掉指定服务。桌面端用原生 CodeGraph CLI，跳过依赖 Linux `flock` 的工具。
- 技能默认共享，专属技能在自己的 `SKILL.md` 中[声明 `metadata.platforms`](../README.md#限定-skill-的安装平台)。安装器匹配实例名或底层平台名，按目录过滤，仍遵守 `exclude`。
- `posthogCallback`：仅 Railway 使用其公网 OAuth 回调。其他实例按设备授权。
- `knowledge`：默认继承公共远程 MCP，使用 `{env:MEMORY_DEVICE_TOKEN}`。Railway 设为 `local`，移除远程连接并由环境清单分发本机指令及插件，保留本机 settings.json。另设可信的 `https://…/mcp` 可覆盖地址；不接入时用 `disableMcp` 排除 `knowledge`。客户端设置不启动服务。

`plan` 不写文件。首次安装先列出变更；目标存在不同内容或受管文件曾被独立修改时暂停，明确 `--replace` 才覆盖。删除源文件只清理上次安装且内容未被改动的副本。已独立编辑的退役文件留在原处，需检查它是否仍被原生发现机制加载。不会整体清空配置目录，也不接管外部插件、账户、项目或会话库。原有 `opencode.json` 和项目级覆盖项可能参与合并，用 `opencode debug config` 在本机核对，输出可能包含隐私，不要整份转发。

每个文件先写同目录临时文件再替换，最后写 `agent-environment.json`，记录实例、基础与配置来源、文件摘要。多文件应用中断后先重新 `plan` 核对，再重跑。Docker 只给空卷初始化；已有卷未记录来源则显示未接管。首次初始化中断时，标记允许继续写完。配置未随镜像更新，因此升级基础软件前必须核对已应用配置的兼容性。

## 服务与平台

无人值守启动优先使用实例变量，其次加载 `secrets/agent-env.json`。`agent-env init` 和 `sync` 默认从个人库的同名文件夹发现变量，也可指定名称，原子替换本机文件，独立于配置安装清单。与 [bw-personal run](bitwarden.md) 共用两小时内存会话；本机 Unix 套接字或 Windows 随机命名管道支持状态、锁定、按名称或整批读取开发变量，不返回会话密钥。配置生成、部署和日常检查均不依赖密码库在线。

Dockerfile、fly.toml 留在根目录供部署工具发现。镜像用 `ENVIRONMENT_REVISION` 构建参数标识来源，Railway Git 构建可用 `RAILWAY_GIT_COMMIT_SHA`；未传入时显示 `unknown`，不要猜测。发布只用干净检出。本机 `install` 记录检出修订；`check` 查询 CLI 版本，不代表已运行进程版本。

Railway 独占飞书工作助手和本地知识服务。知识库在 [GoCat](../gocat/README.md) 下执行 `make build`，通过 `MEMORY_SERVICE_ROOT` 选择新程序或旧检出；启用 `MEMORY_SERVICE_ENABLE=1` 后监督卷上的二进制。更新按该仓库说明构建并在授权窗口重启，验证 `/health`、客户端加载和只读检索。飞书由 `platforms/docker/start-lark-assistant.sh` 管理，按其依赖戳安装，检查监督日志和真实事件。Fly 只负责按需唤醒和空闲关机。其他机器接入知识库前，按 [远程接入](../gocat/docs/remote/README.md) 逐设备授权。

## 迁移与撤回

Windows 首次接管有一项额外的[旧版清理规则](../platforms/windows/README.md)：仅当旧 `decide` 三个文件的内容摘要都与 `win10-compat` 一致且明确接受覆盖时，删除这三份文件。其他可能被加载的旧入口仅列入 `reviewOnly`。启动脚本读取实例 `.env`，不写 PowerShell 个人配置。

先在临时卷上跑[验收案例](../tests/README.md)，再选一台非主力实例显式应用。代码回退用已验证的 Git 修订重新生成配置；基础环境另选兼容镜像或重装本机版本。旧式镜像启动会覆盖卷上的配置，不能把它当成单纯的软件回退。OpenCode 数据库迁移可能不可逆，升级前另行确认数据恢复条件。此仓库不负责个人数据备份。
