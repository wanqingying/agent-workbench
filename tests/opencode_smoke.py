"""Opt-in OpenCode v2 integration test. Uses a temporary home and loopback port."""
import base64
import json
import os
import secrets
import time
import urllib.request
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
cli = shutil.which("opencode")
if Path("/usr/bin/opencode").is_file():
    cli = "/usr/bin/opencode"

with tempfile.TemporaryDirectory() as d:
    env = {"PATH": os.environ["PATH"], "HOME": d, "XDG_CONFIG_HOME": d + "/config",
           "XDG_DATA_HOME": d + "/data", "XDG_CACHE_HOME": d + "/cache", "XDG_STATE_HOME": d + "/state"}
    env["OPENCODE_PASSWORD"] = env["OPENCODE_SERVER_PASSWORD"] = secrets.token_urlsafe(32)
    profile = os.environ.get("SMOKE_PROFILE", "docker")
    if profile not in ("docker", "railway"):
        raise ValueError("SMOKE_PROFILE must be docker or railway")
    subprocess.run([sys.executable, "agent/runtime/environment.py", "init", profile],
                   env=env, cwd=ROOT, check=True)
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = str(s.getsockname()[1])
    url = "http://127.0.0.1:" + port
    with tempfile.TemporaryFile() as log:
        launcher = Path(d) / "config/opencode/bin/agent-env"
        server = subprocess.Popen([launcher, "run", "--", cli, "serve", "--hostname", "127.0.0.1", "--port", port, "--print-logs"],
                                  env=env, cwd=d, stdout=log, stderr=log)
        try:
            for _ in range(100):
                if server.poll() is not None:
                    raise RuntimeError("OpenCode exited during startup")
                try:
                    with socket.create_connection(("127.0.0.1", int(port)), timeout=.2):
                        break
                except OSError:
                    time.sleep(.1)
            def run(*args):
                return subprocess.check_output([cli, "--server", url, *args], cwd=d, env=env, timeout=45, text=True)
            run("debug", "agents")
            pins = json.loads((ROOT / "agent/runtime/versions.json").read_text())
            package = "@cortexkit/opencode-magic-context@" + pins["magic_context"]
            for _ in range(45):
                plugins = run("plugin", "list")
                if package in plugins:
                    break
                time.sleep(1)
            if ("personal-knowledge-memory" in plugins) != (profile == "railway"):
                raise RuntimeError(f"incorrect memory plugin selection for {profile}")
            for name in [package, *(p.parent.name for p in (Path(d) / "config/opencode/plugins").glob("*/index.ts"))]:
                if name not in plugins:
                    raise RuntimeError(f"plugin missing: {name}")
            print(plugins)
            auth = base64.b64encode(("opencode:" + env["OPENCODE_PASSWORD"]).encode()).decode()
            req = urllib.request.Request(url + "/api/skill", headers={"Authorization": "Basic " + auth})
            with urllib.request.urlopen(req, timeout=10) as response:
                skills = json.load(response)["data"]
            expected = {p.parent.name for p in (ROOT / "agent/opencode/skills").glob("*/SKILL.md")}
            expected.remove("blender")  # Windows only
            expected.remove("clash-verge")  # Windows only
            visible = {s["id"] for s in skills if (s.get("description") or "").strip()}
            if expected - visible:
                raise RuntimeError(f"missing skills or descriptions: {expected - visible}")
            for skill in skills:
                if skill["id"] in expected:
                    source = ROOT / "agent/opencode/skills" / skill["id"] / "SKILL.md"
                    header = source.read_text(encoding="utf-8").split("---", 2)[1]
                    if skill["description"].strip() not in header:
                        raise RuntimeError(f"unexpected skill description: {skill['id']}")
            print(f"Discovered {len(expected)} repository skills with matching descriptions")
        finally:
            server.terminate()
            server.wait(timeout=10)
