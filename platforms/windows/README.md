# Windows 10 · 从旧版切换

## 可选：现有 Godot 测试工程

仅在 Win10 桌面运行 `python platforms/windows/godot/install.py`。它向 `E:\APPS\godot\agent-lab\.opencode` 写入项目 MCP、技能和回归脚本，要求已有 Godot AI 4.6.8 插件、私有虚拟环境及 lab.tscn。重复安装保留相同文件，遇到陌生配置停止。旧 Native 技能备份在 `.packages/native-SKILL.md.bak`。不随全局环境同步，不将项目 `.opencode` 复制到其他系统。

按工程 `README-Agent.md` 启动编辑器，在 OpenChamber 打开该目录，核对项目命令 `godot-ai.exe attach --disable-telemetry` 后确认信任。用工程目录下的 `opencode.cmd --server http://127.0.0.1:3000 mcp list` 查连接。通过 `.packages/venv/Scripts/python.exe .opencode/playtest.py` 独立验证插件与游戏。

适用于 Windows x64、PowerShell 5.1 或 7。用平时运行 OpenCode 的普通用户，在新分支仓库根目录操作。切换分支本身不会安装配置，但旧的 `platform\win10\start.ps1` 路径会消失，记得更新快捷方式。

## 先预览

```powershell
git status -sb
python --version
node --version
npm.cmd prefix -g
.\platforms\windows\setup.ps1 plan
```

需要 Git、可用的 `python` 3.9+、Node.js 24.14+、npm。全局 npm 目录应可写且在 PATH 上。若 `python` 打开 Microsoft Store，先修正 PATH 或应用执行别名。

- `target` 默认是 `%USERPROFILE%\.config`，设置了 `XDG_CONFIG_HOME` 时以它为准。旧版固定写入前者。目标不一致时先停下，确保安装和启动使用相同目录。
- `conflicts` 是会被覆盖的本机差异。工作树沿用 `E:\code\github\worktrees`，其他机器先在 [config.json](config.json) 指定可用路径。按已安装程序加入 Argus、Windows MCP 和 Mister Download Manager，保留 PostHog 本机回调端口和 gpt.ge Opus 5.5 图片输入。知识库默认关闭，启用见[根说明](../../README.md#共享个人知识库)。
- `remove` 包含可清理的文件。首次接管只认旧分支 `db4a089` 的 `decide` 三个原文件，三者全部匹配才列出。`reviewOnly` 中的旧技能、插件或额外配置保留原样，即使加 `-Replace` 也不清理。检查是否仍被加载；不再需要的可自行移到配置目录外。

## 安装与启动

结束进行中的任务，退出旧 OpenCode 和 OpenChamber，确保数据库没有写入。**升级前自行保留原配置和数据目录的可恢复副本**。数据默认在 `%USERPROFILE%\.local\share\opencode`，设置了 `XDG_DATA_HOME` 时在其下的 `opencode`。旧版 OpenCode 2.4.3 升到 2.6.7 后可能迁移数据库，降级软件无法撤销迁移。

全新安装用 `.\platforms\windows\setup.ps1 install`。从旧版接管时，只有接受上面**全部**覆盖和清理项后才运行：

```powershell
.\platforms\windows\setup.ps1 install -Replace
```

安装会更新版本不符的全局 OpenCode、OpenChamber、CodeGraph 和 Playwright，同一 npm 前缀的其他项目也会用到新版本。飞书 CLI 按需另装。之后只更新配置用 `setup.ps1 apply`。任一步报错先排查，重新 `plan`，不要直接跳到启动。

```powershell
.\platforms\windows\setup.ps1 check
.\platforms\windows\start.ps1
```

`check` 退出码应为 0。启动默认访问 `http://127.0.0.1:3000`，核对 OpenChamber 版本并等待 OpenCode 就绪。已监听时不再启动第二个服务；变更环境变量或更新软件后应先退出旧服务。`-NoUi` 不打开页面，`-Port 端口号` 可换端口，`-SkipChrome` 跳过调试浏览器。只用终端时，从项目目录通过绝对路径执行 `start.ps1 -Cli`。旧登录项仍调用配置目录中的旧启动器，安装不会改写它。迁移登录项时使用仓库内 `platforms\windows\start.ps1 -SkipChrome -NoUi` 的绝对路径，去掉旧的 `-Foreground`。

## 密钥和验收

- 沿用配置根下的 `opencode\.env`（UTF-8，每行 `名称=值`，支持整行 `#` 注释和成对引号）。例如 `EMBEDDING_API_KEY` 用于向量检索。只在本机填写；启动器不执行文件内容，已有环境变量优先。新版不改 PowerShell 个人配置，旧脚本写入的 `opencode stack env (platform\win10)` 块仍可能提前加载变量。直接执行 `opencode` 会绕过启动器。
- 新开会话，确认能回答问题、能找到 `agent-environment`，再用 `opencode.cmd --server http://127.0.0.1:3000 mcp list` 检查需要的服务。模型未授权时运行 `opencode.cmd auth login`。请勿分享完整配置或环境变量。
- Chrome 可选，优先复用 `127.0.0.1:9222`；否则优先沿用已有的 `E:\chrome-debug`，新建时使用 `%LOCALAPPDATA%\chrome-debug`。执行 `playwright.cmd cli attach --cdp=http://127.0.0.1:9222` 和 `playwright.cmd cli tab-list` 验收，不要对已打开的标签执行 `open`。
- 回退时先停服务，恢复原软件版本、配置和升级前的数据副本，再使用旧入口。恢复旧数据会丢失副本之后的会话，先另存新增内容。
