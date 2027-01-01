---
name: agent-environment
description: 维护个人 OpenCode + OpenChamber 环境。初始化或同步 Bitwarden 开发密钥、查询本机能力、比较已应用版本、试用全局 Skill、更新插件与模型配置、排查平台差异或升级开发机时使用。业务项目内的普通依赖更新不需要此技能。
---

1. 读配置根目录（`XDG_CONFIG_HOME`，默认 `~/.config`）的 `agent-environment.json`。用 `profile` 确认目标，用 `source.checkout` 定位仓库。镜像初始化或旧卷没有检出路径时查 `/workspace/debian-railway` 或用户指定的本机检出，核对 `agent/runtime/environment.py` 和 Git 分支。不要修改 `/opt/environment`。
2. 在仓库运行 `python3 agent/runtime/environment.py check <profile>`（Windows 用 `python`）。先区分仓库定义、已安装文件和进程实际加载；非零退出时检查差异。再用当前会话可用工具、`opencode mcp list` 或实际任务验证。知识库本机插件由服务仓库安装；远端检查 `knowledge`、设备授权和一次只读检索。避免输出凭据和检索正文。
3. 读仓库 `AGENTS.md`、`README.md`；改提示词或技能前看 `agent/docs/prompt-skill-tool-design.md`。重复失败先记录复现条件和证据到 `docs/improvements.md`。只在授权范围内修改。
4. 对照 `plan <profile>` 的目标、覆盖和删除清单，先核对运行目录里的独立编辑。明确获准才 `apply <profile>`。试用可以带未提交改动；不要顺带更新其他实例、发布或重启服务。基础软件变更走平台安装或构建。
5. 再执行 `check`，用新会话重跑原任务。说明仓库修订、本机已应用来源、实测结果与未验证范围。重要变化写 `CHANGELOG.md`；升级原因、兼容性取舍和暂缓条件写 `docs/versions/`。

## 初始化或同步开发密钥

容器用 `/usr/local/bin/agent-env`，桌面用 Python `-I` 执行配置目录下 `opencode/bin/agent-env.py`。先执行 `status`，不要读取密钥文件。`init` 默认从同名文件夹补齐所有可用变量，`sync` 还更新已有副本。用户只要求部分变量时显式列名。Go 和 Codex 在界面登录，无需导入。

`status` 显示剩余秒数时直接执行，无需再索取密码。已锁定且需要读库时，在 OpenChamber 先 `secret.list`，再用 `secret.run` 单次传入 `BW_MASTER_PASSWORD`，首次未登录且环境没有 `BW_CID`、`BW_SC` 时在同一卡片补齐。不要让用户把凭据发到聊天中。解锁会话 2 小时后失效，`agent-env lock` 可提前结束。操作后用 `status` 核对来源；已运行服务须重新启动才能加载，重启需另行授权。
