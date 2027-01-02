"""Offline model replay with real OpenCode and Magic Context in a temporary home."""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Thread

ROOT = Path(__file__).resolve().parents[1]
PINS = json.loads((ROOT / "agent/runtime/versions.json").read_text())
MARKER = "reclaim-this-test-output"


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        tools = {t["function"]["name"]: t["function"] for t in body.get("tools", [])}
        msg = {"content": "done"}
        if "ctx_reduce" in tools:
            turns = self.server.turns
            turns.append(body)
            n = len(turns)
            history = json.dumps(body["messages"], ensure_ascii=False)
            if n == 1:
                call = "read", {"path": str(self.server.target)}
            elif n == 2:
                call = "ctx_reduce", {"drop": "9999999"}
            elif n == 3:
                tag = re.findall(r"\u00a7(\d+)\u00a7", history.split(MARKER)[0])[-1]
                self.server.tag = int(tag)
                call = "ctx_reduce", {"drop": tag}
            elif n == 4:
                call = "ctx_expand", {"tag": self.server.tag}
            elif n == 5:
                call = "read", {"path": str(self.server.target.with_name("other.txt"))}
            elif n == 6:
                tag = re.findall(r"\u00a7(\d+)\u00a7", history.split("second-marker")[0])[-1]
                call = "ctx_reduce", {"drop": tag}
            else:
                call = None
            if call:
                msg = {"tool_calls": [{"index": 0, "type": "function", "id": f"call_{n}",
                                       "function": {"name": call[0], "arguments": json.dumps(call[1])}}]}
        if body.get("stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            for delta, finish in [({"role": "assistant", **msg}, None),
                                  ({}, "tool_calls" if "tool_calls" in msg else "stop")]:
                event = {"id": "chatcmpl-local", "object": "chat.completion.chunk", "model": body["model"],
                         "created": 1, "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
                self.wfile.write(f"data: {json.dumps(event)}\n\n".encode())
            self.wfile.write(b"data: [DONE]\n\n")
        else:
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"model": body["model"], "choices": [
                {"index": 0, "message": {"role": "assistant", **msg}, "finish_reason": "stop"}]}).encode())


def main():
    cli = shutil.which("opencode")
    if os.name == "nt":
        launcher = shutil.which("opencode.cmd")
        if launcher:
            cli = str(Path(launcher).parent / "node_modules/@opencode/cli/bin/opencode.exe")
    elif Path("/usr/bin/opencode").is_file():
        cli = "/usr/bin/opencode"  # Bypass the container's shared-service wrapper.
    if not cli or not Path(cli).is_file():
        raise RuntimeError("OpenCode executable not found")
    with tempfile.TemporaryDirectory() as tmp, ThreadingHTTPServer(("127.0.0.1", 0), Provider) as server:
        root = Path(tmp)
        server.turns = []
        server.target = root / "target.txt"
        server.target.write_text((MARKER + "\n") * 120)
        (root / "other.txt").write_text("second-marker\n" * 120)
        env = {k: v for k, v in os.environ.items() if k.upper() in {
            "PATH", "SYSTEMROOT", "TEMP", "TMP", "PATHEXT", "COMSPEC", "WINDIR", "LANG"}}
        env.update(HOME=tmp, USERPROFILE=tmp, APPDATA=tmp, LOCALAPPDATA=tmp,
                   XDG_CONFIG_HOME=tmp + "/config", XDG_DATA_HOME=tmp + "/data",
                   XDG_STATE_HOME=tmp + "/state", XDG_CACHE_HOME=tmp + "/cache",
                   OPENCODE_DISABLE_AUTOUPDATE="1", MOCK_API_KEY="local")
        package = "@cortexkit/opencode-magic-context@" + PINS["magic_context"]
        cache = Path(os.environ.get("XDG_CACHE_HOME", Path.home() / ".cache")) / "opencode/npm" / package
        if cache.exists():
            shutil.copytree(cache, root / "cache/opencode/npm" / package)
        config = root / "config/opencode"
        for path in ["lib/context-reduce/index.ts", "lib/context-reduce.ts"]:
            (config / path).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(ROOT / "agent/opencode" / path, config / path)
        entry = config / "lib/context-reduce"
        (config.parent / "cortexkit").mkdir()
        (config.parent / "cortexkit/magic-context.jsonc").write_text(json.dumps({
            "auto_update": False, "memory": {"enabled": False}, "cache_ttl": {"default": "5m"}}))
        (config / "opencode.jsonc").write_text(json.dumps({
            "plugins": [package, entry.as_posix()], "model": "mock/replay", "compaction": {"auto": False, "prune": False},
            "providers": {"mock": {"package": "@opencode/ai/providers/openai-compatible",
                "env": ["MOCK_API_KEY"], "name": "Mock", "settings": {
                    "baseURL": f"http://127.0.0.1:{server.server_port}/v1"},
                "models": {"replay": {"name": "Replay", "capabilities": {"tools": True},
                                      "limit": {"context": 128000, "output": 4096}}}}}}))
        Thread(target=server.serve_forever, daemon=True).start()
        try:
            run = subprocess.run([cli, "--standalone", "run", "--auto", "--print-logs", "-m", "mock/replay",
                                  "Read the sample and reduce it."], env=env, cwd=tmp, capture_output=True,
                                 encoding="utf8", errors="replace", timeout=75)
        finally:
            server.shutdown()
        if run.returncode or len(server.turns) != 7:
            print(ascii(run.stderr[-1600:]))
        run.check_returncode()
        turns = server.turns
        assert len(turns) == 7
        for turn in turns:
            tools = {t["function"]["name"]: t["function"] for t in turn["tools"]}
            assert "ctx_flush" not in tools
            assert "Batch large" in tools["ctx_reduce"]["description"]
            assert "Stamp at most once" not in str(turn["messages"])
            assert "Batch large" in str(turn["messages"])
        messages = [str(turn["messages"]) for turn in turns]
        assert "Unknown tag" in messages[2] and "Requested immediate cleanup" not in messages[2]
        assert MARKER in messages[2] and MARKER not in messages[3]
        assert "Requested immediate cleanup" in messages[3]
        assert MARKER in messages[4]
        assert "second-marker" in messages[5] and "second-marker" not in messages[6]
        print("PASS: invalid tag, two immediate reductions, archive recovery and model instructions")


if __name__ == "__main__":
    main()
