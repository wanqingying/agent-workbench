# Bitwarden 个人密码库（Password Manager）

## 初始化一台机器

容器 `/usr/local/bin/agent-env` 运行镜像内 `/opt/environment/agent/opencode/bin/agent-env.py`，更新卷上的同名程序不会更新此命令。桌面先安装环境配置。macOS 用 `"${XDG_CONFIG_HOME:-$HOME/.config}/opencode/bin/agent-env"`，Windows 用 `python -I "$config\opencode\bin\agent-env.py"`（`$config` 见下文）替换以下命令名。

```sh
agent-env status
agent-env init
agent-env init GPTGE_API_KEY GITHUB_TOKEN
agent-env init MEMORY_DEVICE_TOKEN  # 仅在对应 Fly 应用执行
agent-env sync
agent-env lock
```

`init` 默认扫描整个 `agent-env` 文件夹，补齐环境和本机文件都没有的变量。`sync` 还会更新已有副本。两者都支持指定名称限制范围；指定名称的 `sync` 只更新已导入项。新增变量直接在该文件夹建立个人登录项，名称用大写环境变量名，值填密码字段。首次按需安装固定版本 CLI。已有登录或设置 `BW_CID`、`BW_SC` 时只需主密码。Go、Codex 用界面登录，初始化不改变模型。

只把可信开发配置放入此文件夹，导入的变量会影响程序及其子进程。批量读取跳过非个人登录项、需再次验证的条目、无效值、设备不匹配的令牌和保留变量（如 `BW_*`、`PATH`、`NODE_OPTIONS`、平台识别及工作台访问密码）。重名会中止。整批同步时若已有副本在库中缺失或不可用，保留原文件并提示，不自动删除。

`agent-env` 文件夹中的 `MEMORY_DEVICE_TOKEN` 专供 Fly。导入和同步时检查令牌设备名是否为 `fly-<FLY_APP_NAME>-bw`，避免其他机器误用。其他设备使用各自签发的环境变量。

也可登录模型后在 OpenChamber 说「初始化开发密钥」，由 Agent 通过私密卡片调用同一命令。只勾选本次使用。没有可用模型时用独立终端。`status` 只报告当前进程环境和本机文件，不验证账号或密钥有效性。可用 `status 变量名` 单独检查来源。

**解锁一次，使用两小时。** `init`、`sync` 和 `bw-personal run` 首次成功读库后，本机后台进程在内存里保留解锁会话。主密码只用于解锁。`status` 显示剩余秒数，读库不续期；到期、机器重启或 `agent-env lock` 后再次读库需要主密码。切换到独立的个人库交互终端前先锁定。Fly 休眠会结束会话。

**权限与持久化**：解锁期间，同一系统用户的其他进程也可以按名称取用 `agent-env` 文件夹内的普通登录项。只在可信机器使用。选中的值以明文放在配置根目录 `secrets/agent-env.json`（Unix 600；Windows 使用个人目录继承权限，勿用共享目录）。同一系统用户、管理员和卷快照可接触这些值。主密码和解锁会话不写入该文件。撤销时在源服务轮换密钥并清除本机副本。仅临时使用请选下方 `bw-personal run`。

容器下一次启动、Windows `start.ps1` 下次新启进程自动加载。macOS 用 `agent-env run -- opencode` 或 `agent-env run -- openchamber serve --host 127.0.0.1 --port 3001`。已有非空环境变量（Windows 含启动器已加载的 `.env`）优先。已运行的服务保持旧值，重新启动后再核对。启动不连接 Bitwarden。

## 个人库交互入口

Railway、Fly、Docker、macOS 和 Windows 共用 OpenCode 只读插件。先按 [README](../README.md) 在目标机器应用配置，用同一用户打开独立交互终端，不能在聊天命令面板运行。需要 Python 3.9+、Node 24.14+ 和 npm。无需 Secrets Manager。

首次执行 `setup`，按 [版本文件](../agent/runtime/versions.json) 安装官方 `@bitwarden/cli`。已有对应版本的 Railway 实例可跳过。之后可用 `run` 启动命令，或单独执行第二条命令开放个人库查询。两个入口不能同时解锁。

Linux / macOS：

```bash
"${XDG_CONFIG_HOME:-$HOME/.config}/opencode/bin/bw-personal" setup
"${XDG_CONFIG_HOME:-$HOME/.config}/opencode/bin/bw-personal"
```

Windows PowerShell：

```powershell
$config = if ($env:XDG_CONFIG_HOME) { $env:XDG_CONFIG_HOME } else { "$HOME\.config" }
python "$config\opencode\bin\bw-personal.py" setup
python "$config\opencode\bin\bw-personal.py"
```

首次按官方提示登录个人 API，随后本人手动解锁。不要把主密码或凭据写入聊天、参数或脚本。默认美区。容器以 `/workspace`、桌面以用户主目录为根，CLI 在 `.local/bitwarden-cli`，登录数据和加密缓存位于 `.opencode/bitwarden-personal`。插件不保存主密码或会话密钥文件。解锁终端保持前台，10 分钟后自动结束，也可 Ctrl+C 提前结束。正常退出会调用 `bw lock`；如需注销，在终端运行同一入口加 `logout`。

插件通过本机 Unix 套接字或 Windows 随机命名管道访问解锁终端。各开发机分别登录；不会通过知识库同步凭据，也不会为启动时的 MCP 自动注入令牌。需要无人值守的服务继续使用平台 Secrets 或本机环境变量。

`secret_search` 在解锁时可查全部普通登录项的名称和编号。官方 CLI 列表包含明文，终端程序仅输出名称和编号。`secret_read` 需通过宿主权限检查，且本人在解锁终端核对名称和编号，输入 `YES` 才允许返回单个登录密码。跳过已删除、要求再次验证以及非登录类型条目。没有写入、导出或管理操作。

**风险**：解锁期间同系统用户的其他会话可查询名称，终端确认只显示条目，无法验证请求者身份。只批准自己刚发起的请求。返回原值会进入模型、会话历史，后续锁定不会删除历史记录。容器内相同系统用户的其他程序也可能接触解锁信息，进程权限不隔离。强制终止时应重新锁定或注销。

测试：`node --test tests/bitwarden.test.ts`，使用虚构数据，不连接个人库。
## 启动命令时补齐变量

在个人库 `agent-env` 文件夹创建普通登录项，名称为大写变量名，密码字段为值。只列出这次需要的变量。例如在新机器上启动 CLI：

```sh
"${XDG_CONFIG_HOME:-$HOME/.config}/opencode/bin/bw-personal" run EMBEDDING_API_KEY,GPTGE_API_KEY -- opencode
```

Windows 在仓库根目录执行（`$config` 见上文）：

```powershell
python "$config\opencode\bin\bw-personal.py" run EMBEDDING_API_KEY,GPTGE_API_KEY -- powershell.exe -NoProfile -File .\platforms\windows\start.ps1 -Cli
```

进程已有非空值时保留，全部满足则跳过密码库。Windows `start.ps1` 在此之后加载 `.env`，只补剩余变量。需要查库时，未登录的机器可用 `BW_CID`、`BW_SC` 完成 API 登录。主密码通过终端输入，或由 OpenChamber `secret.run` 仅本次传入 `BW_MASTER_PASSWORD`。切勿长期配置主密码。登录缓存按机器保留，切换账户前先 `logout`。

每次读库先执行 `bw sync`，仅查询 `agent-env` 文件夹，按名称精确匹配。缺失、重复、需再次验证或同步失败时停止。不写 `.env`，不向目标命令传递 `BW_*` 或 `BITWARDENCLI_*`。子进程仍继承其他原有环境变量；只运行可信命令，注意程序的日志与子进程也可能接触值。锁库不会撤回已经注入的值。

Railway、Fly 等无人值守服务启动仍使用平台变量。`run` 不写回平台，也不会替换已有进程的环境。轮换密钥时同步更新使用它的平台，重启相应服务。不要把设备专属的知识库令牌跨机共用。
