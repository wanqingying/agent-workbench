# 更新日志

## 未发布 · 2027-01-01

- Bitwarden 个人密码库插件扩展至 Fly、Docker、macOS 和 Windows。CLI 按需安装，每机独立解锁，读取单条登录密码仍需本人确认。

- 公共配置新增个人知识库 `knowledge` MCP，各客户端独立授权。Railway 沿用本机插件。

- Windows 10 恢复[一键启动与旧版迁移](platforms/windows/README.md)：支持 `.env`、命令行、可选 Chrome、服务就绪检查和已知旧技能清理。新版不改 PowerShell 个人配置。

- 全局规则、技能、插件和手册可以独立试用。配置按实例复制，重启不再覆盖；第一次接管旧卷需要核对差异。
- 新增 macOS 与 Windows 10 原生入口，Railway 和 Fly 共用 Docker 启动环境。各机独立持有账号和工作数据，知识库可用设备授权远程接入。
- 增加环境维护 Skill 和配置检查。软件版本集中定义，升级取舍见[版本决策](docs/versions/README.md)。清理重复手册、退役飞书桥和独立业务样本，旧资料可从 Git 历史查阅。
- 已在隔离 Linux 目录验证安装和 OpenCode 配置解析。未在目标云平台或桌面系统发布验证。
