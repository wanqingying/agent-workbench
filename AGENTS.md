# 个人 Agent 开发环境 · 仓库维护规则

默认直接在 `main` 工作；沿用用户指定的分支，不自行建 worktree。

## 改源文件，避免覆盖当前会话

- 根 `AGENTS.md` 只管本仓库。全局规则改 `agent/opencode/AGENTS.md`，安装时会追加平台指引。切勿把根文件复制到全局。改提示词、Skill 或工具描述前读[设计手册](agent/docs/prompt-skill-tool-design.md)。
- `agent/opencode/opencode.jsonc` 是安装输入，只支持整行 `//` 注释。`agent/runtime/environment.py` 注入 Magic Context 版本、工作树和实例设置；直接复制 JSONC 会漏掉这些配置。手册只改 `agent/docs/`。
- 实例维护用 [agent-environment](agent/opencode/skills/agent-environment/SKILL.md)。`python3 agent/runtime/environment.py plan <profile>` 中的 profile 只选配置；`apply fly` 在 Railway 执行仍会写 Railway 本机。测试时显式隔离 `XDG_CONFIG_HOME`，只改 `HOME` 不够。
- 镜像 `init` 保留已有配置。先核对 `plan` 的 `target` 和 `conflicts`；`--replace` 接受全部覆盖冲突。改仓库不等于获准应用、部署或重载当前服务。

## 容易跨层失效的约定

- Railway 和 Fly 共用 `platforms/docker/entrypoint.sh` 和 Docker 指引，实例差异放各自的 `config.json`。只有 Railway 启动知识服务和飞书助手；第二个飞书长连接会抢事件。
- 保留 `tini -s` 回收孤儿进程。OpenChamber 托管 `/usr/bin/opencode`；容器 PATH 上的 `opencode` 是连接托管服务的包装器。独立验证用 `/usr/bin/opencode --standalone debug config`。
- 核心版本只改 `agent/runtime/versions.json`。升级 OpenChamber 要复核 `platforms/fly/fly_web.py` 对打包代码的匹配。版本取舍记入 [docs/versions/](docs/versions/README.md)，用户可见变化写 `CHANGELOG.md`。
- 改供应商时同时检查默认、标题、摘要模型。OpenCode 原生压缩关闭，由 `agent/cortexkit/magic-context.jsonc` 接管；两处一起验证。
- 改镜像安装层前读[镜像手册](docs/image-baking.md)，使用 Railway CLI 前读[命令手册](agent/docs/railway-cli.md)。新增镜像文件须同时核对 `.dockerignore` 和 `.railwayignore`。
- 个人知识服务的[需求](gocat/docs/personal-knowledge-memory.md)与[技术决策](gocat/docs/personal-knowledge-memory-technical-design.md)分开维护；跨两者的变化同步更新。业务代码在 `gocat/internal/memory/`，从 `gocat/` 执行 `go test ./...`。

## 从仓库根目录验证

- 单测示例：`python3 -m unittest discover -s tests -p test_environment.py -k test_legacy_volume_and_profile_isolation`。测 Fly 空闲关机改用 `-p test_fly_idle.py` 并去掉 `-k` 及其参数。
- 完整 Python 套件依赖 `lmfpd`：用 `sh agent/opencode/skills/model-fingerprint/scripts/fp.sh setup` 建环境，再跑 `"${XDG_DATA_HOME:-$HOME/.local/share}/model-fingerprint/venv/bin/python" -m unittest discover -s tests`。
- Node 24：`node --test tests/*.ts agent/opencode/lib/*.test.ts agent/opencode/skills/opencode-db/scripts/query.test.mjs`。最后一组含 30 秒超时测试。
- `python3 tests/opencode_smoke.py` 不在 unittest 自动发现范围内。它在 Linux 临时目录启动独立服务，联网安装插件并尝试连接 MCP，验证维护 Skill 和插件实际加载。进程额度紧张时单独运行。
