# Bitwarden 个人密码库（Password Manager）

插件使用官方 `@bitwarden/cli` 2026.11.2（`/workspace/.local/bitwarden-cli/node_modules/.bin/bw`）。无需 Secrets Manager。启动入口为 `$XDG_CONFIG_HOME/opencode/bin/bw-personal`。在独立交互终端运行，不能在聊天命令面板运行。

首次按官方提示登录个人 API，随后本人手动解锁。不要把主密码或凭据写入聊天、参数或脚本。默认美区。登录数据和加密缓存位于 `/workspace/.opencode/bitwarden-personal`；插件不保存主密码或会话密钥文件。解锁终端保持前台，10 分钟后自动结束，也可 Ctrl+C 提前结束。正常退出会调用 `bw lock`；如需注销，在终端运行同一入口加 `logout`。

`secret_search` 在解锁时可查全部普通登录项的名称和编号。官方 CLI 列表包含明文，终端程序仅输出名称和编号。`secret_read` 需通过宿主权限检查，且本人在解锁终端核对名称和编号，输入 `YES` 才允许返回单个登录密码。跳过已删除、要求再次验证以及非登录类型条目。没有写入、导出或管理操作。

**风险**：解锁期间同系统用户的其他会话可查询名称，终端确认只显示条目，无法验证请求者身份。只批准自己刚发起的请求。返回原值会进入模型、会话历史，后续锁定不会删除历史记录。容器内相同系统用户的其他程序也可能接触解锁信息，进程权限不隔离。强制终止时应重新锁定或注销。

测试：`node --test tests/bitwarden.test.ts`，使用虚构数据，不连接个人库。
