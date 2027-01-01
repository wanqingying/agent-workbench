# Agent Workbench · 个人 AI 环境与工具

[GoCat](gocat/README.md) 统一构建个人知识服务和 Windows Clash 选优。环境配置与常驻程序分别更新；应用配置不会替换正在运行的程序。

用同一份 OpenCode + OpenChamber 定义维护多台独立开发机。日常更新只复制到选定实例，切分支和重启都不会发布新配置。

[需求与验收](docs/agent-environment-requirements.md) · [架构与迁移](docs/architecture.md) · [更新日志](CHANGELOG.md) · [版本决策](docs/versions/README.md) · [改进清单](docs/improvements.md)

## 已有实例：看差异、应用、验证

在**目标机器**上的仓库根目录操作。以下以 Railway 为例，其他实例使用 `docker`、`fly`、`macos` 或 `windows`。名字只选择配置，命令不会连接远程机器。

```sh
python3 agent/runtime/environment.py plan railway
python3 agent/runtime/environment.py apply railway
python3 agent/runtime/environment.py check railway
```

- 先看 `target`、`source` 和 `conflicts`。旧卷首次接管、OpenChamber 写回的设置和手工编辑都可能冲突。先把希望保留的差异并入源文件，确认整份清单后才给 `apply` 或 `install` 加 `--replace`。本机账号、会话和知识插件的 settings.json 独立保留。
- `check` 比较定义、已安装文件和 PATH 上的程序。退出码 1 表示未接管、有差异或依赖缺失。`source` 是当前检出，`applied` 是上次应用来源，`base` 是基础环境来源。文件一致不代表服务已启用。打开新会话，确认技能可见并重跑目标任务；必要时在没有进行中任务时执行 `/reload`。
- 可试用未提交修改，`dirty: true` 表示仅凭提交号无法重建。正式复现时用干净检出再次应用。新增 Skill 直接放 `agent/opencode/skills/<名称>/SKILL.md`。手册只改 `agent/docs/`。

### 限定 Skill 的安装平台

`agent/opencode/skills/<名称>/SKILL.md` 默认全平台共享。专属技能在文件开头的 `---` 之间加入以下声明；已有 `metadata` 时直接追加子项：

```yaml
metadata:
  platforms: [windows, macos]
```

安装器按声明选择整个技能目录，包括脚本和参考文件。`docker` 覆盖 Docker、Railway 和 Fly；只给某个实例时写 `[railway]` 或 `[fly]`。也可在 `  platforms:` 下一行起用四个空格缩进的 `- windows` 逐项列出。请沿用示例格式，安装器只解析这两种列表写法。空列表、未知平台或重复声明会中止安装。用 `plan` 检查将新增和移除的文件。

## 个人密码库

五个平台都安装 [Bitwarden 只读插件和初始化命令](docs/bitwarden.md)。Go、Codex 可在界面登录。容器终端执行 `agent-env init` 或在 OpenChamber 会话中要求「初始化开发密钥」，自动从同名文件夹补齐全部可用变量。`agent-env sync` 同时发现新增项、更新本机副本，`agent-env status` 检查来源。容器启动和 Windows `start.ps1` 会加载本机副本，macOS 使用 `agent-env run -- <命令>`，平台变量优先。仅给一次命令传值可用 `bw-personal run`。桌面命令、明文存储位置和授权边界见手册。

## 共享个人知识库

Docker、Fly、macOS 和 Windows 默认连接公共 `knowledge` MCP。每台机器需由知识库中心单独签发设备令牌，启动前注入 `MEMORY_DEVICE_TOKEN`。Windows 也可将该变量写入用户配置目录的 `opencode/.env`，由 `start.ps1` 在启动时加载。仓库不保存令牌。缺少令牌时 `check` 会报告。Railway 使用本机插件。

用 `opencode mcp list` 确认 `knowledge` 已连接，再让 Agent 检索已知文档。文件检查不能验证令牌有效性。

## 新机器

### Docker

在干净检出构建 Linux x86-64 镜像。准备两个不同的随机密码并通过环境注入。仅开放 OpenChamber；`/workspace` 必须挂持久卷。

```sh
docker build --build-arg ENVIRONMENT_REVISION="$(git rev-parse HEAD)" -t agent-dev .
docker run --rm -p 127.0.0.1:3001:3001 -v agent-work:/workspace \
  -e OPENCHAMBER_UI_PASSWORD -e OPENCODE_SERVER_PASSWORD agent-dev
```

新卷由镜像初始化。已有配置的卷沿用原文件，按上面的步骤显式接管。容器端口、代理、服务授权和部署验证见 [Railway](docs/railway-dev.md) 与 [Fly.io](docs/fly-dev.md)。日常编辑使用卷上的 Git 检出。容器的 `agent-env` 和启动流程执行镜像 `/opt/environment` 中的程序，更新它们需要重新构建并部署；`apply` 只更新配置卷。

### macOS / Windows 10

准备 Git、Python 3.9+、Node.js 24.14+ 与 npm，确认全局 npm 目录可写且在 PATH 上。选择对应的一组命令；首次安装先检查清单。`install` 只安装缺失或版本不同的四个全局 CLI，随后复制配置。后续仅改能力时用 `apply`。PowerShell 用 `-Replace` 明确接受冲突。

```sh
platforms/macos/setup.sh plan
platforms/macos/setup.sh install
platforms/macos/setup.sh check
```

Windows 10 从 `win10-compat` 切换前，先看[首次接管、密钥与回退](platforms/windows/README.md)。以下命令逐条执行，先核对预览：

```powershell
.\platforms\windows\setup.ps1 plan
.\platforms\windows\setup.ps1 install
.\platforms\windows\setup.ps1 check
.\platforms\windows\start.ps1
```

Windows 用 `start.ps1 -Cli` 启动命令行，两个入口都读取本机 `opencode/.env`。macOS 在同一用户和配置目录下运行 `opencode` 或 `openchamber serve --host 127.0.0.1 --port 3001`。若已导入本机密钥，在命令前加 `"${XDG_CONFIG_HOME:-$HOME/.config}/opencode/bin/agent-env" run --`。按需用 `opencode auth login` 授权模型，给进程注入 `EMBEDDING_API_KEY` 等必要变量。OpenChamber 自行管理服务端。初次联网需能安装所选插件。仅在受信任的个人环境使用：公共配置允许工具执行，接入前审查权限与 MCP 列表。

可选浏览器：安装 Chrome，执行 `platforms/macos/browser.sh` 或 `.\platforms\windows\browser.ps1`，再 `playwright cli attach --cdp=http://127.0.0.1:9222` 和 `playwright cli tab-list`。使用独立资料目录，避免控制日常浏览标签页。容器使用 `pw tab-list`。

## 修改与验证

[开发环境手册索引](agent/docs/README.md)按问题定位操作说明。改全局规则、技能或插件工具描述时，先读[指令设计指南](agent/docs/prompt-skill-tool-design.md)。[GPT-6.3 迁移调研](docs/research/instructions-2027-01-01/report.md)记录来源和适用范围。

实例选配见 [配置说明](docs/architecture.md)。软件版本统一改 [versions.json](agent/runtime/versions.json)，升级前查[版本决策](docs/versions/README.md)。从仓库根目录复测：

```sh
python3 -m unittest discover -s tests -p test_environment.py
python3 -m unittest discover -s tests -p test_fly_idle.py
node --test tests/*.ts agent/opencode/lib/*.test.ts agent/opencode/skills/opencode-db/scripts/query.test.mjs
```

模型指纹离线测试另需 `lmfpd`，用该 Skill 已建立的虚拟环境运行 `python -m unittest discover -s tests`。具体验收见 [测试场景](tests/README.md)。
