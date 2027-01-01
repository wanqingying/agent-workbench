"""Submit local files to the stateless remote knowledge MCP without sending paths."""
import argparse
import base64
import http.client
import json
import os
from pathlib import Path
import sys
from urllib.parse import urlsplit


def main():
    parser = argparse.ArgumentParser(description="把文件原件提交给远程个人知识库")
    parser.add_argument("files", nargs="+", type=Path)
    parser.add_argument("--content", required=True, help="用户原话")
    parser.add_argument("--context", help="可选背景和验证摘录")
    args = parser.parse_args()
    url = urlsplit(os.environ.get("MEMORY_MCP_URL", ""))
    token = os.environ.get("MEMORY_DEVICE_TOKEN")
    if not token or url.scheme != "https" or not url.hostname or url.username is not None or (
        url.path != "/mcp" or url.query or url.fragment
    ):
        parser.error("需要 MEMORY_DEVICE_TOKEN 和可信的 MEMORY_MCP_URL（https://主机/mcp）")
    if len(args.files) > 20:
        parser.error("最多提交 20 个文件")
    limit = int(os.environ.get("MEMORY_MAX_REQUEST_BYTES", 2 << 20))
    files = []
    remaining = limit
    for path in args.files:
        if not path.is_file() or path.stat().st_size > remaining:
            parser.error("只支持普通文件，文件合计须小于请求限制")
        with path.open("rb") as f:
            data = f.read(remaining + 1)
        remaining -= len(data)
        if remaining < 0:
            parser.error("文件超过请求限制")
        files.append({"name": path.name, "base64": base64.b64encode(data).decode("ascii")})
    payload = {"content": args.content, "attachments": files}
    if args.context:
        payload["context"] = args.context
    body = json.dumps({
        "jsonrpc": "2.0", "id": 1, "method": "tools/call",
        "params": {"name": "memory_submit", "arguments": payload},
    }, ensure_ascii=False).encode()
    if len(body) > limit:
        parser.error("Base64 编码后超过请求上限，请减少单次提交的文件")
    conn = http.client.HTTPSConnection(url.hostname, url.port, timeout=60)
    try:
        conn.request("POST", "/mcp", body, {
            "Authorization": "Bearer " + token,
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
            "MCP-Protocol-Version": "2025-06-18",
        })
        response = conn.getresponse()
        if response.status != 200:
            sys.exit(f"提交失败：HTTP {response.status}")
        if response.getheader("Content-Type", "").startswith("text/event-stream"):
            for line in response:
                if line.startswith(b"data:") and line[5:].strip():
                    reply = json.loads(line[5:])
                    if reply.get("id") == 1:
                        break
            else:
                sys.exit("未收到任务编号，请核实提交状态")
        else:
            reply = json.load(response)
        result = reply.get("result")
        if not result or result.get("isError"):
            sys.exit("服务拒绝提交，请检查文件名、大小、凭据内容及工具版本")
        task = json.loads(result["content"][0]["text"])
        print(json.dumps({"task_id": task["task_id"], "status": task["status"]}))
    finally:
        conn.close()


if __name__ == "__main__":
    try:
        main()
    except (OSError, http.client.HTTPException, ValueError, KeyError, IndexError):
        sys.exit("文件读取、网络或响应异常，请先核实提交状态")
