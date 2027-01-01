"""Exercise the actual PowerShell launcher without installing or starting desktop apps."""
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parents[1]
PS = shutil.which("pwsh") or shutil.which("powershell")
VERSION = json.loads((ROOT / "agent/runtime/versions.json").read_text())["openchamber"]


@unittest.skipUnless(PS, "PowerShell required")
class WindowsLauncher(unittest.TestCase):
    def run_ps(self, code, success=True):
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / "test config"
            (config / "opencode").mkdir(parents=True)
            (config / "opencode/.env").write_text(
                '# test\nEMBEDDING_API_KEY="dummy=key"\nTEST_KEEP=file\n', encoding="utf-8-sig")
            env = {k: os.environ[k] for k in ("PATH", "SystemRoot", "TEMP", "TMP", "PATHEXT") if k in os.environ}
            env.update(HOME=tmp, USERPROFILE=tmp, XDG_CONFIG_HOME=str(config), TEST_KEEP="parent",
                       POWERSHELL_TELEMETRY_OPTOUT="1", DOTNET_PROCESSOR_COUNT="2")
            result = subprocess.run([PS, "-NoProfile", "-NonInteractive", "-Command",
                                     "$ErrorActionPreference='Stop'\n" + code],
                                    env=env, cwd=ROOT, capture_output=True, timeout=20)
            self.assertNotIn(b"dummy=key", result.stdout + result.stderr)
            self.assertEqual(result.returncode == 0, success, result.stderr)
            return result.stdout

    def test_cli_environment_is_temporary(self):
        self.run_ps("""
function opencode.cmd {
    if ($env:EMBEDDING_API_KEY -ne 'dummy=key' -or $env:TEST_KEEP -ne 'parent') { throw 'env' }
    $global:LASTEXITCODE = 0
}
& ./platforms/windows/start.ps1 -SkipChrome -Cli
if ($env:EMBEDDING_API_KEY) { throw 'leaked env' }
""")

    @unittest.skipIf(os.name == "nt", "uses a POSIX stand-in for the Windows command shim")
    def test_persisted_cli_environment(self):
        self.run_ps("""
& python3 agent/runtime/environment.py init windows
if ($LASTEXITCODE) { throw 'install' }
$dir = New-Item -Type Directory "$env:XDG_CONFIG_HOME/secrets"
& ln -s (Get-Command python3).Source "$dir/python"
$file = "$dir/agent-env.json"
[IO.File]::WriteAllText($file, '{"GPTGE_API_KEY":"fixture","EMBEDDING_API_KEY":"unused"}')
& chmod 600 $file
$cmd = "$dir/opencode.cmd"
[IO.File]::WriteAllText($cmd, "#!/bin/sh`n" + 'test "$GPTGE_API_KEY" = fixture && test "$EMBEDDING_API_KEY" = dummy=key')
& chmod +x $cmd
$env:PATH = "$dir" + [IO.Path]::PathSeparator + $env:PATH
& ./platforms/windows/start.ps1 -SkipChrome -Cli
if ($env:GPTGE_API_KEY -or $env:EMBEDDING_API_KEY) { throw 'leaked env' }
""")

    def test_web_launch_and_reuse(self):
        class Health(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps({"isOpenCodeReady": True, "openCodeRunning": True,
                                             "openchamberVersion": self.server.version}).encode())

        with HTTPServer(("127.0.0.1", 0), Health) as server:
            server.version = VERSION
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                code = f"""
function openchamber.cmd {{ throw 'duplicate launch' }}
& ./platforms/windows/start.ps1 -SkipChrome -NoUi -Port {server.server_port}
"""
                self.assertIn(b"OpenCode ready", self.run_ps(code))
                server.version = "0.0.1"
                self.run_ps(code, success=False)
            finally:
                server.shutdown()
                thread.join()

    def test_start_on_free_port(self):
        with HTTPServer(("127.0.0.1", 0), BaseHTTPRequestHandler) as server:
            port = server.server_port
        output = self.run_ps(f"""
function openchamber.cmd {{
    if ($env:EMBEDDING_API_KEY -ne 'dummy=key') {{ throw 'missing env' }}
    Write-Output ($args -join ' ')
    $global:LASTEXITCODE = 0
}}
function Invoke-RestMethod {{
    return @{{openchamberVersion='{VERSION}'; isOpenCodeReady=$true; openCodeRunning=$true}}
}}
& ./platforms/windows/start.ps1 -SkipChrome -NoUi -Port {port}
""")
        self.assertIn(f"serve --host 127.0.0.1 --port {port}".encode(), output)
