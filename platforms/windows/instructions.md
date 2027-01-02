本机使用 PowerShell、`git worktree`、`python` 和 `codegraph.cmd explore`。使用本机路径；容器的 `pw` 对应 `playwright.cmd cli`，先 `playwright.cmd cli attach --cdp=http://127.0.0.1:9222`。执行 ctx-flush 用 `python` 加已安装脚本的绝对路径。
查本机 MCP、插件、会话或调用 API 时复用 OpenChamber，例如 `opencode.cmd --server http://127.0.0.1:3000 mcp list`。自定义端口用实际 Web 端口；连接失败先查 `/health`，保留 `--server`，避免另起常驻服务。
查 Godot 官方文档时优先检索 `E:/code/github/godot-docs/` 下的 `en/`（英文 4.8）和 `zh-cn/`（简中 4.x），版本差异以对应版本的英文文档为准，本地资料不足时再联网。
