"""Run the installed launcher and real IPC against a fake CLI in a private home."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


@unittest.skipUnless(os.name == "posix", "requires a Unix pseudo-terminal")
class BitwardenTerminalTest(unittest.TestCase):
    def test_unlock_approval_and_lock(self):
        import pty
        import select
        import signal
        import time

        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            env = {"HOME": d, "PATH": os.environ["PATH"], "XDG_CONFIG_HOME": d + "/config"}
            subprocess.run([sys.executable, "agent/runtime/environment.py", "init", "macos"],
                           env=env, check=True, capture_output=True)
            oc = root / "config/opencode"
            cli = root / ".local/bitwarden-cli/node_modules/@bitwarden/cli"
            (cli / "build").mkdir(parents=True)
            (cli / "package.json").write_bytes((oc / "bin/bitwarden.json").read_bytes())
            (cli / "build/bw.js").write_text("""
const item = {type:1, id:"00000000-0000-4000-8000-000000000001", name:"Demo", login:{password:"fake"}}
switch (process.argv[2]) {
  case "login": break
  case "unlock": console.log("test-session"); break
  case "lock": require("fs").writeFileSync(process.env.HOME+"/locked","yes"); break
  case "list": case "get":
    if (process.env.BW_SESSION !== "test-session") process.exit(1)
    console.log(JSON.stringify(process.argv[2] === "list" ? [item] : item)); break
  default: process.exit(1)
}
""")
            client = """import {request} from './plugins/bitwarden/vault.ts'
const [action, arg] = process.argv.slice(1)
console.log(await request(JSON.parse(arg), AbortSignal.timeout(5000), action))"""

            def call(action, **args):
                return subprocess.check_output(["node", "--input-type=module", "-e", client,
                                                action, json.dumps(args)], env=env, cwd=oc, text=True, timeout=8)

            self.assertIn("未解锁", call("search", query=""))
            master, slave = pty.openpty()
            self.addCleanup(os.close, master)
            self.addCleanup(os.close, slave)

            def expect(text):
                buf = b""
                end = time.monotonic() + 6
                while text.encode() not in buf:
                    self.assertTrue(select.select([master], [], [], max(0, end - time.monotonic()))[0], text)
                    buf += os.read(master, 4096)

            p = subprocess.Popen([oc / "bin/bw-personal"], env=env, stdin=slave, stdout=slave,
                                 stderr=slave, start_new_session=True)
            try:
                expect("10 分钟")
                rows = json.loads(call("search", query="demo"))
                self.assertEqual(list(rows[0]), ["id", "name"])
                for answer in ("NO", "YES"):
                    with subprocess.Popen(["node", "--input-type=module", "-e", client, "read",
                                           json.dumps({"id": rows[0]["id"]})], cwd=oc, env=env,
                                          stdout=subprocess.PIPE, text=True) as reader:
                        expect("输入 YES")
                        os.write(master, (answer + "\n").encode())
                        result = reader.communicate(timeout=6)[0]
                        self.assertEqual("fake" in result, answer == "YES")
                        if answer == "NO":
                            self.assertIn("未获批准", result)
                os.killpg(p.pid, signal.SIGINT)
                p.wait(timeout=6)
                self.assertTrue((root / "locked").exists())
                self.assertIn("未解锁", call("search", query=""))
            finally:
                if p.poll() is None:
                    os.killpg(p.pid, signal.SIGKILL)
                    p.wait()
