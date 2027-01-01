---
name: agent-environment
description: 维护个人 OpenCode 与 OpenChamber 开发机，比较安装与仓库、同步全局技能、调整插件和模型配置、处理平台差异或初始化 Bitwarden 开发密钥。只查本机资源用 sysinfo；业务项目依赖更新跳过。
---

`profile` 只选配置，命令始终作用于本机。先核对目标机器。只处理开发密钥时直接看下节，无需检出仓库。只查版本或差异时完成前两步即停；只改仓库时用隔离验证，保留当前实例。

1. 读配置根目录（`XDG_CONFIG_HOME`，默认 `~/.config`）的 `agent-environment.json`，核对 `profile` 和 `source.checkout`。没有清单或检出路径时查 `/workspace/agent-workbench` 或指定的本机检出，核对 `agent/runtime/environment.py` 和 Git 分支。不要修改 `/opt/environment`。
2. 在仓库运行 `python3 agent/runtime/environment.py check <profile>`（Windows 用 `python`）。先区分仓库定义、已安装文件和进程实际加载；非零退出时检查差异。再用当前会话可用工具、`opencode mcp list` 或实际任务验证。知识库本机插件随 local 配置安装；远端检查 `knowledge`、设备授权和一次只读检索。避免输出凭据和检索正文。
3. 读仓库 `AGENTS.md`、`README.md`；改提示词或技能前看 `agent/docs/prompt-skill-tool-design.md`。重复失败先记录复现条件和证据到 `docs/improvements.md`。只在授权范围内修改。
4. 仓库验证用 `python3 -m unittest discover -s tests -p test_environment.py`，技能与插件发现用 `python3 tests/opencode_smoke.py`（隔离、联网）。手工测试同时隔离 `HOME` 和各 `XDG_*_HOME`。对照 `plan <profile>` 的 `target`、`replace`、`remove` 和 `conflicts`，保留独立编辑。获准应用才执行 `apply <profile>`；`--replace` 需要明确接受全部冲突。试用可带未提交改动。基础软件变更走平台安装或构建。
5. 再执行 `check`，用新会话重跑原任务。说明仓库修订、本机已应用来源、实测结果与未验证范围。重要变化写 `CHANGELOG.md`；升级原因、兼容性取舍和暂缓条件写 `docs/versions/`。

## 初始化或同步开发密钥

先执行 `status`，不读密钥文件。容器 `/usr/local/bin/agent-env` 使用镜像里的程序，`apply` 只更新卷上的副本；行为不符时核对两份版本。桌面用 `python3 -I`（Windows 用 `python -I`）执行配置根下的 `opencode/bin/agent-env.py`。

`init` 从 Bitwarden 的 `agent-env` 文件夹补齐缺失变量，`sync` 还刷新已有副本。两者默认扫描整个文件夹并将选中值以明文保存到本机私有文件。只要求部分变量时显式列名；指定名称的 `sync` 只更新已导入项。仅临时传值用 `bw-personal run`。平台非空值优先。Go 和 Codex 可在界面登录。

`status` 显示剩余秒数时直接执行，无需再索取密码。已锁定且需要读库时，在 OpenChamber 先 `secret.list`，再用 `secret.run` 单次传入 `BW_MASTER_PASSWORD`，首次未登录且环境没有 `BW_CID`、`BW_SC` 时在同一卡片补齐。不要让用户把凭据发到聊天中。解锁会话 2 小时后失效，`agent-env lock` 可提前结束。操作后用 `status` 核对来源；已运行服务须重新启动才能加载，重启需另行授权。
