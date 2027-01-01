本机使用 PowerShell、`git worktree`、`python` 和 `codegraph.cmd explore`。使用本机路径；容器的 `pw` 对应 `playwright.cmd cli`，先 `playwright.cmd cli attach --cdp=http://127.0.0.1:9222`。执行 ctx-flush 用 `python` 加已安装脚本的绝对路径。
查本机 MCP、插件、会话或调用 API 时复用 OpenChamber，例如 `opencode.cmd --server http://127.0.0.1:3000 mcp list`。自定义端口用实际 Web 端口；连接失败先查 `/health`，保留 `--server`，避免另起常驻服务。
