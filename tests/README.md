# 代表性任务验收

`python3 tests/opencode_smoke.py` 在 Linux 临时目录里启动带随机密码的回环服务，按仓库清单验证 Docker 实例的技能 ID 和描述、本地插件和指定版本的 Magic Context。首次安装需联网访问 npm，启动会尝试连接已配置的 MCP，未注入账号时需要授权属预期。此测试不调用模型。

1. **试用与重启**：临时配置目录中 `init docker`，新增试用 Skill 后 `plan`、`apply`。用 `opencode --standalone debug config` 核对模型和插件，再开会话验证能找到技能。恢复源文件并再次 `init`，试用副本仍在；显式 `apply` 后才消失。验证来源中的 `dirty` 与基础修订分离。
2. **接管旧卷**：放入自定义提示词、模拟授权文件和外部插件。启动不改文件。`plan` 列出冲突；普通 `apply` 停止。核对后用 `--replace`，检查授权与外部插件保持原样。仅在测试目录使用模拟凭据。
3. **知识库**：对照 `check`、实际工具列表和一次无敏感内容的 `memory_search`。记录请求成功或缺失依赖，不记录返回正文。远端停用设备凭据后应不能查询，不得在客户机启动服务。
4. **桌面**：先 `plan`，再 `install`，复跑验证无需重复安装；CLI 与本机 Web 新会话都能发现 `agent-environment`。独立 Chrome 启动后列出标签页，不导航已有页面。
5. **容器**：空卷启动、鉴权访问 3001，核对只有一个托管 OpenCode，执行 `pw tab-list`。挂同一卷换镜像验证配置不变；Fly 实测休眠和唤醒，Railway 核对唯一飞书消费者。
