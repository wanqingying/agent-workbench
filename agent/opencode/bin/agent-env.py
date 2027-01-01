#!/usr/bin/env python3
"""Bootstrap a single machine without a model, server or shell interpolation."""
import argparse
import json
import os
from pathlib import Path
import runpy
import sys
import tempfile


ROOT = Path(os.getenv("XDG_CONFIG_HOME") or Path.home() / ".config")
STORE = ROOT / "secrets/agent-env.json"
DEFAULT = ("EMBEDDING_API_KEY",)
ALLOWED = set(DEFAULT) | {
    "A6API_API_KEY", "GPTGE_API_KEY", "MEMORY_DEVICE_TOKEN",
    "GITHUB_TOKEN", "VERCEL_TOKEN", "NEON_API_KEY", "POSTHOG_KEY",
    "DOPPLER_TOKEN", "DEEPSEEK_API_KEY", "COMMANDCODE_API_KEY",
    "A6API_ACCESS_TOKEN", "A6API_USER_ID", "GPTGE_ACCESS_TOKEN", "GPTGE_USER_ID",
}


def read_store():
    if STORE.is_symlink() or STORE.parent.is_symlink():
        sys.exit("拒绝使用链接作为密钥文件或目录。")
    if not STORE.exists():
        return {}
    if os.name != "nt" and (STORE.stat().st_mode & 0o077 or STORE.stat().st_uid != os.getuid()):
        sys.exit("请检查 agent-env.json 的所有者与权限（600）。")
    values = json.loads(STORE.read_text(encoding="utf-8"))
    if not isinstance(values, dict) or set(values) - ALLOWED or any(
            not isinstance(v, str) or not v or "\0" in v for v in values.values()):
        sys.exit("本机密钥文件格式无效。")
    return values


def save(values):
    STORE.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    f = tempfile.NamedTemporaryFile(dir=STORE.parent, delete=False)
    try:
        with f:
            f.write(json.dumps(values).encode())
        Path(f.name).replace(STORE)
    finally:
        Path(f.name).unlink(missing_ok=True)


def launch(command, values):
    for k, v in values.items():
        if not os.getenv(k):
            os.environ[k] = v
    for k in ("BW_MASTER_PASSWORD", "BW_SESSION"):
        os.environ.pop(k, None)
    if os.name == "nt":
        import subprocess
        sys.exit(subprocess.call(command))
    os.execvp(command[0], command)


def main():
    values = read_store()
    if sys.argv[1:3] == ["run", "--"] and len(sys.argv) > 3:
        launch(sys.argv[3:], values)
    parser = argparse.ArgumentParser(prog="agent-env", epilog="agent-env run -- COMMAND [ARG...]")
    parser.add_argument("action", choices=("init", "sync", "status", "lock"))
    parser.add_argument("keys", nargs="*", help="以空格分隔的变量名")
    args = parser.parse_args()
    if set(args.keys) - ALLOWED:
        sys.exit("包含未允许的变量；可选：" + " ".join(sorted(ALLOWED)))
    vault = runpy.run_path(str(Path(__file__).resolve().with_name("bw-personal.py")))["vault"]
    if args.action == "lock":
        return vault(["lock"])
    if args.action == "status":
        vault(["status"])
        for name in sorted(args.keys or ALLOWED | {"BW_CID", "BW_SC",
                                                    "OPENCHAMBER_UI_PASSWORD", "OPENCODE_SERVER_PASSWORD"}):
            source = "环境" if os.getenv(name) else "缺失"
            if name in values:
                source = "环境优先，本机有副本" if os.getenv(name) else "本机"
            print(f"{name}: {source}")
        return
    if args.action == "sync":
        keys = args.keys or list(values)
        if not keys or set(keys) - values.keys():
            sys.exit("sync 只更新已导入的变量，请先 init。")
    else:
        keys = [k for k in args.keys or DEFAULT if k not in values and not os.getenv(k)]
    if keys:
        print("将从 agent-env 写入本机私有文件：", *keys, flush=True)
        values.update(vault(["init"], keys))
        save(values)
        print("已保存；重新启动目标进程后加载。")
    else:
        print("无需导入。")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError):
        sys.exit("初始化或加载失败，请检查配置、目录权限和命令。")
