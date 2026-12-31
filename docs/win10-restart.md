# Windows 10：重启后启动本地 agent 栈

适用场景：电脑重启 / 注销后 `http://127.0.0.1:3000` 打不开，或 `openchamber status` 显示
`stopped`。本机是 **原生 Windows 进程**（fnm 管理的 Node + npm 全局包），**不经过 Docker**；
仓库里的 `Dockerfile` 只用于 Railway 部署，本地不要用它启动。

本文只覆盖「把已经在用的服务重新拉起来」。首次安装、版本升级、配置同步见
[`win10-setup.md`](./win10-setup.md) 和 [`platform/win10/setup.ps1`](../platform/win10/setup.ps1)。
本机已装开机自启（登录时隐藏启动 OpenChamber，见「开机自动启动」），所以正常开关机不需要
跑本文的命令；本文用于自启被关掉、进程被手动杀掉之后。

## 最短路径

使用 PowerShell 7（`pwsh`）。启动脚本会初始化 fnm 并读取 `.env`，不依赖 profile。

```powershell
cd E:\code\github\debian-railway
pwsh -NoProfile -File platform\win10\start.ps1
```

`start.ps1` 一次做完：把 `.env` 载入当前进程 → 起 OpenChamber（3000，内含托管的 opencode）→
按需起 9222 的调试 Chrome → 等 `/health` 通过并逐项报告。幂等，重复跑只会报告"已在运行"。

不想用脚本时的手动等价三步：

```powershell
openchamber status      # 先确认是 stopped
openchamber serve       # 默认 daemon 模式，监听 127.0.0.1:3000
openchamber status      # 应显示 port 3000 + 1 running runtime(s)
```

然后浏览器打开 <http://127.0.0.1:3000/>。

`serve` 会自己拉起一个托管的 `opencode`（`opencode serve --stdio`，端口是动态分配的，
不要写死）。首次启动后 `status` 里出现 `mode: daemon; password: no` 是正常的——本机没有给
Web UI 设密码。

检查 MCP 用 `opencode --server http://127.0.0.1:3000 mcp list`，自定义端口时替换为实际 Web 端口。
CLI 默认可能另起 `opencode serve --service` 并常驻。`verify.ps1` 会提示这类进程；
先确认没有其他 CLI 客户端或终端任务在用，再用 `opencode service stop` 停止独立服务。

## 开机自动启动（已装好）

本机**不能用** `openchamber startup enable` 的原生方式：它要建计划任务
`dev.openchamber.web`，而本机 `schtasks /Create` 一律被拒绝（连一张 `notepad.exe` 的测试任务
都报「拒绝访问」，`whoami` 显示当前是 Medium 完整性、未提权）。所以自启走用户启动文件夹：

- `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\OpenChamber.vbs`
  用 `wscript` 隐藏启动 PowerShell 7，执行 `~\.config\openchamber\bin\win10\start.ps1 -Foreground -SkipChrome -NoUi`。
  `setup.ps1` 将脚本和 `OpenChamber.vbs` 模板安装在这个目录。恢复自启时，将模板复制到上面的启动文件夹。
- 登录后约 10–20 秒 `http://127.0.0.1:3000/health` 可用；实例是 `serve --foreground`，
  由 `pwsh.exe` 持有。
- 取消自启：删掉启动文件夹里那个 `OpenChamber.vbs`。`openchamber startup disable` 只管计划
  任务，删不掉它。
- 改了 `~\.config\opencode\.env` 后，下一次从启动文件夹启动时会重读，无需刷新快照。
- `openchamber startup status` 永远显示 `disabled`（它只查计划任务），不代表没装。
- 调试 Chrome（9222）不在自启里，需要浏览器自动化时仍用 `start.ps1` 或手动起 Chrome。

## 验证

```powershell
(Invoke-WebRequest http://127.0.0.1:3000/health -UseBasicParsing).Content |
    ConvertFrom-Json |
    Select-Object status, openCodeRunning, isOpenCodeReady, openCodePort
```

期望：

```
status            ok
openCodeRunning   True
isOpenCodeReady   True
openCodePort      <动态端口，如 60500>
```

`status` 为 `ok` 且两个布尔值都是 `True` 才算启动完成；只看 `openchamber status` 显示 running
不够，`opencode` 可能还没连上。

也可以查看日志确认没有报错：

```powershell
openchamber logs -p 3000
```

正常日志里会有 `OpenChamber server listening on 127.0.0.1:3000`、
`Detected OpenCode port <port>` 和 `[PushWatcher] connected`。

## 常用命令

| 目的 | 命令 |
|---|---|
| 看状态 / 端口 / PID | `openchamber status` |
| 启动（daemon，默认 3000） | `openchamber serve` |
| 重启（改完 `.env` 或配置后） | `openchamber restart` |
| 停止 | `openchamber stop` |
| 跟随日志 | `openchamber logs -p 3000` |
| 换端口启动 | `openchamber serve -p 3001` |
| 列出项目 / 当前项目 | `openchamber projects` |
| 检查版本 | `opencode --version`、`openchamber --version` |

当前版本固定：`@opencode/cli` 2.6.7、`@openchamber/web` 2.12.1、Node v24.22.2（fnm），见
`versions/BD-INDEX.md` 的 BD-010。不要用 `npm i -g` 随手升级，版本由
`platform/win10/versions.psd1` 的 BD pin 决定。

## 启动前检查（可选）

只有在怀疑安装被破坏、或刚升级过 Node 时才需要：

```powershell
cd E:\code\github\debian-railway
pwsh -NoProfile -File platform\win10\verify.ps1
```

项目级 `godot-ai` 未安装时仅提示 WARN。退出码非 0 时按具体 `FAIL` 行处理。

## 分支

服务本身与分支无关，`win10-compat` 上直接启动即可。只有要改仓库代码时才需要确认：

```powershell
git -C E:\code\github\debian-railway status -sb
git -C E:\code\github\debian-railway checkout win10-compat
```

`main` 是 Linux/Railway 容器版本；Windows 本地运行请保持在 `win10-compat`。

## 关键路径

| 内容 | 路径 |
|---|---|
| Web UI | <http://127.0.0.1:3000/> |
| 健康检查 | <http://127.0.0.1:3000/health> |
| OpenChamber 配置 / 数据 | `%USERPROFILE%\.config\openchamber\` |
| OpenChamber 日志 | `%USERPROFILE%\.config\openchamber\logs\openchamber-3000.log` |
| opencode 配置 | `%USERPROFILE%\.config\opencode\opencode.jsonc` |
| 密钥（进程环境） | `%USERPROFILE%\.config\opencode\.env` |
| opencode 数据 | `%USERPROFILE%\.local\share\opencode\` |
| 全局 CLI | `%APPDATA%\fnm\aliases\default\` |

## 排障

| 现象 | 原因 | 处理 |
|---|---|---|
| `openchamber` 不是命令 | 当前 shell 没加载 fnm profile | 在仓库根目录执行 `. .\platform\win10\node-path.ps1` |
| `status` 显示 `stopped`，浏览器打不开 | 重启后没有自启 | 手动运行 `start.ps1`，检查启动文件夹里的 `OpenChamber.vbs` |
| `status` running 但 UI 一直转 / 会话不回复 | 托管 `opencode` 没起来 | 看 `/health` 的 `isOpenCodeReady`；`openchamber restart`，再不行看日志 |
| `HTTP 200` 但 `isOpenCodeReady: false` | opencode 启动失败 / 版本不匹配 | `verify.ps1`；按 BD pin 重装 `@opencode/cli@2.6.7` |
| 端口 3000 被占用 | 旧实例残留或其他程序 | `openchamber stop`；或 `openchamber serve -p 3001` |
| 改了 `.env` 但服务看不到新 key | 进程是改之前从旧 shell 启动的 | 新终端里 `openchamber restart` |
| `OPENCHAMBER_UI_PASSWORD is not set` 告警 | 本机没给 UI 设密码 | 正常；需要时 `openchamber serve --ui-password` |
| 升级 Node 后命令全部消失 | npm 全局包装在 Node 版本目录里 | 重跑 `platform\win10\setup.ps1`，`aliases\default` 会跟随默认版本 |
| `verify.ps1` 报当前终端缺少密钥 | 终端与服务环境独立 | `start.ps1` 在服务启动时读取 `.env`，已有环境变量优先 |

**不要**用 `docker compose up` / 启动 Docker Desktop 来恢复这个服务；本地栈与容器是两套环境。
托管 `opencode` 也不要手动 kill，统一用 `openchamber stop` / `restart`，否则 OpenChamber 会认为
实例仍在运行。
