"""Launch the interactive vault or supply selected agent-env values to one command."""
import argparse
import getpass
import json
from multiprocessing.connection import Client, Listener
import os
import re
from pathlib import Path
import shutil
import subprocess
import sys
import threading
import time

TTL = 2 * 60 * 60


def importable(name):
    # Folder entries are trusted application settings, not bootstrap controls.
    return (isinstance(name, str) and bool(re.fullmatch("[A-Z_][A-Z0-9_]*", name))
            and not name.startswith(("BW_", "BITWARDENCLI_", "LD_", "DYLD_", "XDG_",
                                     "PYTHON", "OPENCODE_CONFIG", "BASH_FUNC_"))
            and name not in {"PATH", "HOME", "USERPROFILE", "SHELL", "COMSPEC", "PATHEXT",
                             "ENV", "BASH_ENV", "SHELLOPTS", "BASHOPTS", "NODE_OPTIONS", "NODE_PATH",
                             "FLY_APP_NAME", "RAILWAY_PROJECT_ID", "TTYD_PORT", "BROWSER_BIND", "GITHUB_HOST",
                             "OPENCHAMBER_UI_PASSWORD", "OPENCODE_SERVER_PASSWORD"})


def device_matches(value):
    app = os.getenv("FLY_APP_NAME")
    return bool(app and value.startswith(f"fly-{app}-bw."))


def endpoint(data):
    if os.name != "nt":
        return str(data / "env.sock")
    token = (data / "env.pipe").read_text()
    if not re.fullmatch("[0-9a-f]{64}", token):
        raise ValueError()
    return rf"\\.\pipe\agent-env-{token}"


def cached(data, request):
    try:
        conn = Client(endpoint(data))
    except (FileNotFoundError, ConnectionRefusedError):
        return None
    with conn:
        conn.send_bytes(json.dumps(request).encode())
        if not conn.poll(260):
            sys.exit("密码库请求超时。")
        try:
            result = json.loads(conn.recv_bytes())
        except EOFError:
            sys.exit("解锁会话已结束，请重试。")
        if isinstance(result, str):
            sys.exit(result)
        return result


def serve():
    # Only the anonymous stdin pipe carries the session into this process.
    data = Path(os.environ["BITWARDENCLI_APPDATA_DIR"])
    bw, session, expires = json.loads(sys.stdin.buffer.readline())
    env = dict(os.environ)
    stop = threading.Event()
    closing = []
    if os.name == "nt":
        (data / "env.pipe").write_text(os.urandom(32).hex())
    else:
        (data / "env.sock").unlink(missing_ok=True)
    listener = Listener(endpoint(data))
    def worker():
        while not stop.is_set():
            try:
                conn = listener.accept()
                try:
                    if not conn.poll(3):
                        continue
                    req = json.loads(conn.recv_bytes(8192))
                    if time.time() >= expires:
                        return
                    if req == "lock":
                        closing.append(conn)
                        stop.set()
                        return
                    if req == "status":
                        reply = max(1, int(expires - time.time()))
                    elif req == "*" or (isinstance(req, list) and req and all(
                            isinstance(k, str) and re.fullmatch("[A-Z_][A-Z0-9_]*", k)
                            and not k.startswith(("BW_", "BITWARDENCLI_")) for k in req)):
                        try:
                            reply = load_values(bw, env, req, session)
                        except SystemExit as exc:
                            reply = str(exc)
                    else:
                        continue
                    if time.time() >= expires:
                        return
                    conn.send_bytes(json.dumps(reply).encode())
                finally:
                    if not closing:
                        conn.close()
            except (OSError, EOFError, ValueError, subprocess.TimeoutExpired):
                continue
    threading.Thread(target=worker, daemon=True).start()
    print("ready", flush=True)
    sys.stdout.close()
    deadline = time.monotonic() + TTL
    while not stop.wait(max(0, min(5, expires-time.time(), deadline-time.monotonic()))):
        if time.time() >= expires or time.monotonic() >= deadline:
            break
    listener.close()
    if os.name == "nt":
        (data / "env.pipe").unlink(missing_ok=True)
    subprocess.run([*bw, "lock"], env=env, stdout=subprocess.DEVNULL, timeout=30, check=True)
    if closing:
        closing[0].send_bytes(b"true")
        closing[0].close()


def remember(bw, env, session, expires):
    options = ({"creationflags": subprocess.DETACHED_PROCESS | subprocess.CREATE_NEW_PROCESS_GROUP}
               if os.name == "nt" else {"start_new_session": True})
    proc = subprocess.Popen([sys.executable, "-I", str(Path(__file__).resolve()), "--env-cache"],
                            env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL, **options)
    with proc.stdin:
        proc.stdin.write((json.dumps([bw, session, expires]) + "\n").encode())
    with proc.stdout:
        if proc.stdout.readline() != b"ready\n":
            sys.exit("无法启动密码库内存会话。")


def query(bw, env, *args, **extra):
    result = subprocess.run([*bw, *args], env={**env, **extra}, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL, timeout=60)
    if result.returncode:
        sys.exit(f"Bitwarden {args[0]} 失败，未启动命令。")
    return result.stdout


def load_values(bw, env, missing, session):
    auth = {"BW_SESSION": session}
    query(bw, env, "sync", "--nointeraction", **auth)
    folders = json.loads(query(bw, env, "list", "folders", "--nointeraction", **auth))
    ids = [f["id"] for f in folders if f.get("id") and f.get("name") == "agent-env"]
    if len(ids) != 1:
        sys.exit("需要唯一的 agent-env 文件夹。")
    items = json.loads(query(bw, env, "list", "items", "--folderid", ids[0], "--nointeraction", **auth))
    bulk = missing == "*"
    entries = {}
    for item in items:
        name = item.get("name")
        if (item.get("folderId") != ids[0] or item.get("deletedDate") or item.get("organizationId")
                or not isinstance(name, str) or (bulk and not importable(name))):
            continue
        entries.setdefault(name, []).append(item)
    values = {}
    for name in entries if bulk else missing:
        matches = entries.get(name, [])
        if len(matches) != 1:
            sys.exit(f"agent-env 中缺少或重名：{name}")
        item = matches[0]
        value = (item.get("login") or {}).get("password")
        if (item.get("type") != 1 or item.get("reprompt")
                or not isinstance(value, str) or not value or "\0" in value):
            if bulk:
                continue
            sys.exit(f"agent-env 中不可用：{name}")
        if name == "MEMORY_DEVICE_TOKEN" and not device_matches(value):
            if bulk:
                continue
            sys.exit("知识库令牌与当前 Fly 应用不匹配，请为本机单独签发。")
        values[name] = value
    return values


def main():
    if sys.argv[1:] == ["--env-cache"]:
        return serve()
    if sys.argv[1:2] != ["run"]:
        return vault(sys.argv[1:])
    if len(sys.argv) < 5 or sys.argv[3] != "--":
        sys.exit("用法：bw-personal run KEY1,KEY2 -- command [args...]")
    names = sys.argv[2].split(",")
    if any(not re.fullmatch(r"[A-Z_][A-Z0-9_]*", k) or k.startswith(("BW_", "BITWARDENCLI_")) for k in names):
        sys.exit("需要大写环境变量名，不能传递 Bitwarden 控制变量。")
    child = {k: v for k, v in os.environ.items() if not k.upper().startswith(("BW_", "BITWARDENCLI_"))}
    missing = [k for k in names if not os.environ.get(k)]
    if missing:
        mask = os.umask(0o077)
        try:
            child.update(vault(["run"], missing))
        finally:
            os.umask(mask)
    return subprocess.call(sys.argv[4:], env=child)


def vault(argv, missing=None):
    parser = argparse.ArgumentParser()
    parser.add_argument("action", nargs="?", choices=("setup", "unlock", "logout", "run", "init", "status", "lock"), default="unlock",
                        help="run KEY1,KEY2 -- command [args...]")
    action = parser.parse_args(argv).action
    base = Path(__file__).resolve().parent
    if base == Path("/opt/environment/agent/opencode/bin"):
        pins = json.loads((base.parents[1] / "runtime/versions.json").read_text())
        config = {"container": True, "version": pins["bitwarden_cli"]}
    else:
        config = json.loads((base / "bitwarden.json").read_text())
    home = Path("/workspace") if config["container"] else Path.home()
    prefix = home / ".local/bitwarden-cli"
    package = prefix / "node_modules/@bitwarden/cli"
    data = home / ".opencode/bitwarden-personal"
    os.umask(0o077)
    data.mkdir(parents=True, exist_ok=True, mode=0o700)
    if data.is_symlink() or (os.name != "nt" and (data.stat().st_uid != os.getuid() or data.stat().st_mode & 0o077)):
        sys.exit("请检查密码库目录所有者和权限（700）。")
    with (data / "terminal.lock").open("a+b") as lock:
        try:
            if os.name == "nt":
                import msvcrt
                lock.seek(0)
                msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError:
            sys.exit("无法锁定密码库，请检查是否已有解锁终端。")
        seconds = cached(data, "status")
        if action == "status":
            print(f"Bitwarden agent-env: 剩余 {seconds} 秒" if seconds else "Bitwarden agent-env: 已锁定")
            return
        if action == "lock":
            if seconds:
                cached(data, "lock")
            print("Bitwarden agent-env: 已锁定")
            return
        if seconds:
            if missing:
                values = cached(data, missing)
                if values is None:
                    sys.exit("解锁会话已结束，请重试。")
                return values
            sys.exit("请先执行 agent-env lock 结束开发密钥会话。")
        version = config["version"]
        entry = package / "build/bw.js"
        env = {k: v for k, v in os.environ.items() if k.upper() in {
            "HOME", "PATH", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT",
            "TEMP", "TMP", "TMPDIR", "LANG", "LC_ALL", "TERM", "PATHEXT", "COMSPEC", "FLY_APP_NAME"}}
        if action == "setup" or (action == "init" and not entry.exists()):
            npm = "npm.cmd" if os.name == "nt" else "npm"
            subprocess.run([shutil.which(npm) or npm, "install", "--prefix", str(prefix),
                            "--save-exact", f"@bitwarden/cli@{version}"], check=True, env=env)
        if not entry.is_file() or json.loads((package / "package.json").read_text(encoding="utf-8"))["version"] != version:
            sys.exit("请先运行本入口的 setup 安装指定版本的 Bitwarden CLI。")
        env["BITWARDENCLI_APPDATA_DIR"] = str(data)
        bw = [shutil.which("node") or "node", str(entry)]
        if action == "setup":
            return subprocess.call([*bw, "--version"], env=env)
        password = os.environ.pop("BW_MASTER_PASSWORD", None) if missing else None
        if not password and not (sys.stdin.isatty() and sys.stdout.isatty() and sys.stderr.isatty()):
            sys.exit("请在独立交互终端中运行。")
        if action == "logout":
            return subprocess.call([*bw, "logout"], env=env)
        if subprocess.call([*bw, "login", "--check"], env=env,
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL):
            login = env.copy()
            if os.getenv("BW_CID") and os.getenv("BW_SC"):
                login.update(BW_CLIENTID=os.environ["BW_CID"], BW_CLIENTSECRET=os.environ["BW_SC"])
            elif password:
                sys.exit("请先在终端登录，或提供 BW_CID、BW_SC。")
            else:
                print("首次登录：按官方提示输入个人 API 的 client_id 和 client_secret。")
            args = [*bw, "login", "--apikey"]
            if password:
                args.append("--nointeraction")
            if subprocess.call(args, env=login):
                sys.exit("Bitwarden 登录失败。")
        retained = False
        try:
            if missing:
                password = password or getpass.getpass("Bitwarden 主密码：")
                session = query(bw, env, "unlock", "--passwordenv", "BW_MASTER_PASSWORD", "--raw",
                                "--nointeraction", BW_MASTER_PASSWORD=password).decode().strip()
                del password
                if not session or re.search(r"\s", session):
                    sys.exit("解锁失败。")
                expires = time.time() + TTL
                values = load_values(bw, env, missing, session)
                remember(bw, env, session, expires)
                retained = True
                return values
            return subprocess.call([bw[0], str(base.parent / "plugins/bitwarden/terminal.ts"), str(entry)], env=env)
        except KeyboardInterrupt:
            sys.exit(130)
        finally:
            if not retained and subprocess.call([*bw, "lock"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL):
                sys.exit("锁定失败，请手动检查。")


if __name__ == "__main__":
    sys.exit(main())
