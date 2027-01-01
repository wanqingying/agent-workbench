# 本仓库维护规则

这是个人 Agent 环境仓库。默认在 `main` 工作；用户指定分支时沿用指定分支。先读 [README](README.md) 和[需求](docs/agent-environment-requirements.md)，按影响范围验证。

- 本文件只约束仓库维护。全局提示词源文件是 `agent/opencode/AGENTS.md`，平台补充在 `platforms/<平台>/instructions.md`。不要把仓库入口复制到全局。改提示词、Skill 或工具描述前读 `agent/docs/prompt-skill-tool-design.md`。
- 维护流程见 `agent/opencode/skills/agent-environment/SKILL.md`。编辑代码不代表获准应用、提交、发布或重载当前会话。开发测试使用临时 HOME 和 XDG 目录。`apply` 只作用于运行命令的机器。
- 核心版本只改 `agent/runtime/versions.json`。重要变化写 `CHANGELOG.md`，选版原因、暂缓条件、验证与回退限制记入 `docs/versions/`。镜像安装前读 `docs/image-baking.md`，Railway CLI 前读 `agent/docs/railway-cli.md`。
- 保持 `tini -s` 为 PID 1、入口脚本可执行且遇错停止。OpenChamber 托管 OpenCode，避免重复启动。共享服务只在指定实例运行，尤其飞书长连接只允许一个消费者。
- 保留 OpenCode 原生能力发现。默认模型、标题与摘要模型都要引用启用的供应商。原生压缩关闭，Magic Context 接管；更改其中之一需联合验证。
- 个人知识服务需求与实现决策分别维护在 `docs/personal-knowledge-memory.md` 和 `docs/personal-knowledge-memory-technical-design.md`，两者变化时同步更新。业务代码归服务仓库。
