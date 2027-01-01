"""Interactive Bitwarden launcher. Never read the master password or session key here."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", nargs="?", choices=("setup", "unlock", "logout"), default="unlock")
    action = parser.parse_args().action
    base = Path(__file__).resolve().parent
    config = json.loads((base / "bitwarden.json").read_text())
    home = Path("/workspace") if config["container"] else Path.home()
    prefix = home / ".local/bitwarden-cli"
    package = prefix / "node_modules/@bitwarden/cli"
    data = home / ".opencode/bitwarden-personal"
    os.umask(0o077)
    data.mkdir(parents=True, exist_ok=True)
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
        version = config["version"]
        if action == "setup":
            npm = "npm.cmd" if os.name == "nt" else "npm"
            subprocess.run([shutil.which(npm) or npm, "install", "--prefix", str(prefix),
                            "--save-exact", f"@bitwarden/cli@{version}"], check=True)
        entry = package / "build/bw.js"
        if not entry.is_file() or json.loads((package / "package.json").read_text(encoding="utf-8"))["version"] != version:
            sys.exit("请先运行本入口的 setup 安装指定版本的 Bitwarden CLI。")
        env = {k: v for k, v in os.environ.items() if k.upper() in {
            "HOME", "PATH", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT",
            "TEMP", "TMP", "TMPDIR", "LANG", "LC_ALL", "TERM", "PATHEXT", "COMSPEC"}}
        env["BITWARDENCLI_APPDATA_DIR"] = str(data)
        bw = [shutil.which("node") or "node", str(entry)]
        if action == "setup":
            return subprocess.call([*bw, "--version"], env=env)
        if not (sys.stdin.isatty() and sys.stdout.isatty() and sys.stderr.isatty()):
            sys.exit("请在独立交互终端中运行。")
        if action == "logout":
            return subprocess.call([*bw, "logout"], env=env)
        if subprocess.call([*bw, "login", "--check"], env=env,
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL):
            print("首次登录：按官方提示输入个人 API 的 client_id 和 client_secret。")
            if subprocess.call([*bw, "login", "--apikey"], env=env):
                return 1
        try:
            return subprocess.call([bw[0], str(base.parent / "plugins/bitwarden/terminal.ts"), str(entry)], env=env)
        except KeyboardInterrupt:
            return 130
        finally:
            if subprocess.call([*bw, "lock"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL):
                sys.exit("锁定失败，请手动检查。")


if __name__ == "__main__":
    sys.exit(main())
