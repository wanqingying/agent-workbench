# 开发环境手册索引

按问题进入。这里的路径相对安装后的 `opencode/docs/`；文中的 `agent/`、`platforms/`、`tests/` 以环境仓库根为起点。仓库检出和安装来源查配置根的 `agent-environment.json`。

| 要解决的问题 | 先看哪里 | 如何确认 |
|---|---|---|
| Windows 10 用 Blender 制作和验收 3D 游戏资产 | `blender` 技能目录的 `GUIDE.md` | 对照回读预览、三角形预算和引擎实例 |
| 改规则、技能或工具，选择错误或执行漏步 | [指令设计](prompt-skill-tool-design.md) | 比较任务结果、调用和副作用；安装诊断用 `agent-environment` |
| 浏览器连不上、无页面、实例异常 | [容器自检](browser-self-check.md) | 在独立页面验证真实交互，再考虑恢复 |
| 登录、配对、截图，用户看不到容器 | [无头浏览器](interactive-browser.md) | 回读页面状态，验证操作结果 |
| 选择网页读取方式或迁移 Reddit 数据读取 | [网页访问](agent-web-access.md)、[Reddit 记录](reddit-data-access.md) | 历史实验只作参考，先核对当前许可、接口和登录状态 |
| 飞书身份、授权及命令错误 | [飞书 CLI](lark-cli.md) | 对照本机命令帮助、身份和响应信封 |
| 在容器创建或恢复工作树 | [工作树](worktrees.md) | 核对持久卷、分支和会话路径 |
| 调用 Railway CLI | [命令手册](railway-cli.md) | 先核对当前 CLI 版本、项目、服务和环境 |
| 估算模型成本或检查 Go 额度 | [计价方法](ai-model-pricing.md)、[Go 额度](go-allowance.md) | 同口径核对实际用量、当前价格和账单 |
| 查网关差异、旧版行为 | [a6api](a6api.md)、[gpt.ge](gptge.md)、[兼容性记录](internals.md) | 查记录日期，重新确认实际部署和配置；历史权限、余额、价格不能直接沿用 |
