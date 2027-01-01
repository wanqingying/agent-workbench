"""Run the installed launcher and real IPC against a fake CLI in a private home."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class BitwardenRunTest(unittest.TestCase):
    def test_expiry_locks_without_clients(self):
        import time
        with tempfile.TemporaryDirectory() as d:
            env = dict(PATH=os.environ["PATH"], HOME=d, BITWARDENCLI_APPDATA_DIR=d)
            cli = [sys.executable, "-c", "import pathlib,sys;pathlib.Path(sys.argv[1]).touch()"]
            proc = subprocess.run([sys.executable, "-I", str(Path("agent/opencode/bin/bw-personal.py").resolve()),
                                   "--env-cache"], cwd=d, env=env, capture_output=True, timeout=6,
                                  input=json.dumps([cli, "fake-session", time.time()+1]).encode())
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertTrue((Path(d) / "lock").exists())
            self.assertFalse((Path(d) / "env.sock").exists())

    def test_installed_run(self):
        with tempfile.TemporaryDirectory() as d:
            home = Path(d)
            env = {"HOME": d, "USERPROFILE": d, "PATH": os.environ["PATH"], "XDG_CONFIG_HOME": d + "/config",
                   "BW_CID": "id", "BW_SC": "secret", "BW_MASTER_PASSWORD": "mock", "LOCAL": "preferred"}
            subprocess.run([sys.executable, "agent/runtime/environment.py", "init", "macos"],
                           env=env, check=True, capture_output=True)
            folder = home / "config/opencode/bin"
            marker = home / "started"
            def launch(keys):
                marker.unlink(missing_ok=True)
                return subprocess.run([sys.executable, folder / "bw-personal.py", "run", keys, "--",
                                       sys.executable, "-c", """
import os,pathlib
pathlib.Path('started').touch()
assert not any(k.startswith('BW_') for k in os.environ)
assert os.environ['LOCAL']=='preferred'
if 'DEMO' in os.environ:
    assert not pathlib.Path('locked').exists()
    assert os.environ['DEMO']=='mock-value' and 'OTHER' not in os.environ
"""], env=env, cwd=d, capture_output=True, timeout=15)
            self.assertEqual(launch("LOCAL").returncode, 0)
            cli = home / ".local/bitwarden-cli/node_modules/@bitwarden/cli"
            (cli / "build").mkdir(parents=True)
            (cli / "package.json").write_bytes((folder / "bitwarden.json").read_bytes())
            (cli / "build/bw.js").write_text("""
const [action, arg, ...rest] = process.argv.slice(2), e = process.env
if (action !== 'unlock' && e.BW_MASTER_PASSWORD) process.exit(2)
switch(action) {
 case 'login': if (arg==='--check'||e.BW_CLIENTID!=='id'||e.BW_CLIENTSECRET!=='secret') process.exit(1); break
 case 'unlock': if(e.BW_MASTER_PASSWORD!=='mock') process.exit(1); require('fs').appendFileSync('unlocks','1'); console.log('session'); break
 case 'sync': require('fs').writeFileSync('synced','ok'); break
 case 'list':
    if(!require('fs').existsSync('synced')||e.BW_SESSION!=='session') process.exit(1)
    const item={type:1,folderId:'a',name:'DEMO',login:{password:'mock-value'}}
    if(arg==='folders') console.log(JSON.stringify([{name:'agent-env',id:'a'}]))
    else if(rest[0]==='--folderid' && rest[1]==='a') console.log(JSON.stringify([
      item,{...item,name:'EMBEDDING_API_KEY',login:{password:require('fs').existsSync('rotate')?'rotated':item.login.password}},
      {...item,name:'MEMORY_DEVICE_TOKEN',login:{password:'fly-test-app-bw.'+(require('fs').existsSync('rotate')?'rotated':'mock-value')}},
      {...item,name:'OTHER'},{...item,name:'LOCAL'},{...item,name:'DUP'},
      ...(require('fs').existsSync('duplicate')?[{...item,name:'DUP'}]:[]),
      ...(require('fs').existsSync('rotate')?[{...item,name:'NEW_SETTING'}]:[]),
      ...(require('fs').existsSync('added')?[{...item,name:'SYNC_ONLY'}]:[]),
      ...['NODE_OPTIONS','BW_SESSION','bad-key','PATH','BASH_ENV','BW_CID','OPENCODE_CONFIG_CONTENT','GITHUB_HOST'].map(name=>({...item,name})),
      {...item,name:'REMOVED',deletedDate:'yesterday'},{...item,name:'TEAM',organizationId:'team'},
      {...item,folderId:'other',name:'PRIVATE'},{...item,name:'PROTECTED',reprompt:1}]))
    else process.exit(1)
    break
 case 'lock': require('fs').writeFileSync('locked','yes'); break
 default: process.exit(1)
}
""")
            result = launch("LOCAL,DEMO")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertNotIn(b"mock-value", result.stdout + result.stderr)
            del env["BW_MASTER_PASSWORD"]
            self.assertEqual(launch("DEMO").returncode, 0)
            self.assertEqual((home / "unlocks").read_text(), "1")
            (home / "duplicate").touch()
            for key in ("DUP", "PRIVATE", "PROTECTED", "MISSING", "BW_SESSION", "bad-key"):
                self.assertNotEqual(launch("DEMO," + key).returncode, 0)
                self.assertFalse(marker.exists())
            subprocess.run([folder / "agent-env", "lock"], env=env, cwd=d, check=True)
            self.assertTrue((home / "locked").exists())
            env["BW_MASTER_PASSWORD"] = "wrong"
            self.assertNotEqual(launch("DEMO").returncode, 0)
            self.assertFalse(marker.exists())

            def agent(*args, ok=True):
                result = subprocess.run([folder / "agent-env", *args], cwd=d, env=env,
                                        capture_output=True, timeout=15)
                self.assertEqual(result.returncode == 0, ok, result.stderr)
                for v in (b"mock-value", b"rotated"):
                    self.assertNotIn(v, result.stdout + result.stderr)
                return result.stdout

            store = home / "config/secrets/agent-env.json"
            self.assertIn("缺失".encode(), agent("status", "EMBEDDING_API_KEY"))
            agent("init", "NODE_OPTIONS", ok=False)
            agent("init", ok=False)
            self.assertFalse(store.exists())
            env["BW_MASTER_PASSWORD"] = "mock"
            agent("init", ok=False)
            self.assertFalse(store.exists())
            (home / "duplicate").unlink()
            agent("init", "DEMO")
            self.assertEqual(json.loads(store.read_text()), {"DEMO": "mock-value"})
            del env["BW_MASTER_PASSWORD"]
            agent("init")
            self.assertEqual(set(json.loads(store.read_text())), {"EMBEDDING_API_KEY", "DEMO", "OTHER", "DUP"})
            self.assertEqual(store.stat().st_mode & 0o777, 0o600)
            self.assertIn("本机".encode(), agent("status", "EMBEDDING_API_KEY"))
            key = "MEMORY_DEVICE_TOKEN"
            self.assertIn("剩余".encode(), agent("status"))
            agent("init", key, ok=False)
            agent("lock")
            env["BW_MASTER_PASSWORD"] = "mock"
            env["FLY_APP_NAME"] = "test-app"
            agent("init")
            self.assertIn("本机".encode(), agent("status", key))
            (home / "rotate").touch()
            agent("init")
            self.assertEqual(json.loads(store.read_text())["EMBEDDING_API_KEY"], "mock-value")
            self.assertIn("NEW_SETTING", json.loads(store.read_text()))
            (home / "rotate").unlink()
            before = store.read_bytes()
            agent("sync", ok=False)
            self.assertEqual(store.read_bytes(), before)
            (home / "rotate").touch()
            agent("init", "GITHUB_HOST", ok=False)
            agent("lock")
            env["FLY_APP_NAME"] = "other"
            agent("sync", key, ok=False)
            self.assertEqual(json.loads(store.read_text())[key], "fly-test-app-bw.mock-value")
            env["FLY_APP_NAME"] = "test-app"
            env["BW_MASTER_PASSWORD"] = "wrong"
            agent("init", key)
            agent("sync", ok=False)
            self.assertEqual(json.loads(store.read_text())["EMBEDDING_API_KEY"], "mock-value")
            env["BW_MASTER_PASSWORD"] = "mock"
            (home / "added").touch()
            agent("sync")
            self.assertIn("SYNC_ONLY", json.loads(store.read_text()))
            self.assertIn(b"NEW_SETTING", agent("status"))
            del env["BW_MASTER_PASSWORD"]
            agent("sync", key)
            agent("lock")
            self.assertIn("已锁定".encode(), agent("status"))
            agent("sync", ok=False)
            agent("run", "--", sys.executable, "-c",
                  "import os; assert os.environ['MEMORY_DEVICE_TOKEN']=='fly-test-app-bw.rotated' and os.environ['NEW_SETTING']=='mock-value'")
            (cli / "build/bw.js").unlink()
            for k in ("BW_CID", "BW_SC"):
                del env[k]
            for source in ("rotated", "platform"):
                if source == "platform":
                    env["EMBEDDING_API_KEY"] = source
                agent("run", "--", sys.executable, "-c",
                      "import os,sys;sys.exit(int(os.environ['EMBEDDING_API_KEY'] != sys.argv[1] "
                      "or 'OPENCODE_CONFIG_CONTENT' in os.environ))", source)
            store.write_text('{"NODE_OPTIONS":"unsafe"}')
            agent("run", "--", sys.executable, "-c", "pass", ok=False)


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
