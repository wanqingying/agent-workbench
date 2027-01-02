# 公网 MCP 运维（2026-12-30）

本页针对[纯 MCP 接入](design.md)。需要在工作机自动整理会话时，另见[多环境主动记忆](proactive-memory.md)。

1. 在中心目录构建 `make build`，确认持久卷上已有 `.env` 和插件。Railway 在原服务新增专用 HTTPS 域名，目标端口 4101；保留 OpenChamber 的 3001 路由。不要公开 4100。
2. `.env` 设置 `MEMORY_REMOTE_MCP_HOST` 为小写域名（不带协议、端口、路径），`MEMORY_REMOTE_MCP_PORT=4101`，保留 `MEMORY_PUBLIC_ADDR=127.0.0.1:4100`。在包含新入口脚本的容器镜像中设置 Railway 变量 `MEMORY_SERVICE_ENABLE=1`。监督进程使用卷上的二进制，退出后按 5 至 300 秒退避重启；日志在 `$XDG_DATA_HOME/memory-supervisor.log`。不要同时启动旧进程。
3. 先试家庭设备。通过已配置的可信 SSH 别名 `central` 在客户机运行以下命令。每台设备单独签发，办公端将 `home` 换为 `office`。避免在共享终端、聊天、仓库中保存明文。没有 SSH 权限的设备由管理员通过安全渠道交付凭据，无需授予服务器登录权限。

```sh
umask 077
mkdir -p ~/.config/knowledge
ssh -T central 'cd /workspace/agent-workbench/gocat && python3 scripts/device.py issue home' > ~/.config/knowledge/home.new &&
  mv ~/.config/knowledge/home.new ~/.config/knowledge/home
```

4. 在客户端启动 OpenCode 前将文件内容载入 `MEMORY_DEVICE_TOKEN` 环境变量。将下面的配置合并到客户端 `opencode.jsonc`，替换示例域名。无需安装中心主机插件。其他 MCP 客户端使用相同地址和 Authorization 请求头。

```json
{
  "mcp": {
    "servers": {
      "knowledge": {
        "type": "remote",
        "url": "https://memory.example.org/mcp",
        "oauth": false,
        "headers": {"Authorization": "Bearer {env:MEMORY_DEVICE_TOKEN}"}
      }
    }
  }
}
```

5. 确认无凭据请求返回 401，带凭据只列出搜索、标签查询、读取、提交和状态查询五个工具，检索已知文档成功，再接入第二台设备。若返回 403，核对 Railway 传入的 Host 和 X-Forwarded-Proto。遇到“记住上面内容”，保留原话并用 `context` 提供相关摘录。旧客户端若看不到此字段，重新连接以刷新工具定义。
6. 中心目录执行 `python3 scripts/device.py revoke home` 即可撤销，重新签发即可轮换。若交付失败也要撤销。出现误路由或鉴权异常时先移除专用域名，清空两个远程配置项后重启服务；若监督脚本异常，关闭 `MEMORY_SERVICE_ENABLE` 并重新部署，恢复原本机进程。保留数据目录和 R2 配置。

本地验收：隔离数据库、TLS 测试网关和两个 MCP 客户端验证跨设备检索待整理文字、授权与撤销、附件上传、路径拒绝及限流。独立进程验证凭据脚本和退出重启。上线后另验 Railway 转发、实际客户端、后台整理和容器重部署。

## 远程提交文件

工作端调用 `memory_submit`。`content` 保留用户原话，每个附件传文件名 `name`，再选 `text`（完整 UTF-8 原文）或 `base64`（标准 Base64，无 data URI 前缀）。不要把凭据、目录路径或整段会话当作附件。

```json
{
  "content": "保存这份报告和验收结果",
  "attachments": [
    {"name": "report.md", "text": "# 验收报告\n测试全部通过。\n"},
    {"name": "result.json", "text": "{\"passed\":true}"}
  ]
}
```

上传已有磁盘文件时，建议在工作设备用 Python 3 脚本直接编码，避免模型改写原文。预先配置 `MEMORY_DEVICE_TOKEN` 和可信的 `MEMORY_MCP_URL`（完整 HTTPS `/mcp` 地址）。脚本只发送文件名与内容，不跟随重定向。

```sh
python3 scripts/submit-files.py --content '保存这份报告和验收结果' report.md result.json
```

一次最多 20 个文件。默认整个 MCP 请求上限 2 MiB，含 JSON 与编码开销，Base64 上传原件合计须略小于 1.5 MiB。另受单文件上限和四倍单文件总量限制。文件按原始字节去重，其他参数、文件顺序和文件名也须一致。返回 `task_id` 后用 `memory_status` 查看处理结果。管理端可分段阅读 Markdown、JSON 等 UTF-8 文本；二进制只保存原件，不承诺解析。敏感信息检查无法识别所有格式，请在上传前检查原件。
