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
bw = runpy.run_path(str(Path(__file__).resolve().with_name("bw-personal.py")))
vault = bw["vault"]
importable = bw["importable"]


def read_store():
    if STORE.is_symlink() or STORE.parent.is_symlink():
        sys.exit("拒绝使用链接作为密钥文件或目录。")
    if not STORE.exists():
        return {}
    if os.name != "nt" and (STORE.stat().st_mode & 0o077 or STORE.stat().st_uid != os.getuid()):
        sys.exit("请检查 agent-env.json 的所有者与权限（600）。")
    values = json.loads(STORE.read_text(encoding="utf-8"))
    if not isinstance(values, dict) or not all(map(importable, values)) or any(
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
        if k == "MEMORY_DEVICE_TOKEN" and not bw["device_matches"](v):
            continue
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
    if args.action == "lock":
        return vault(["lock"])
    if args.action == "status":
        vault(["status"])
        for name in sorted(args.keys or values.keys() | {k for k in os.environ if importable(k)
                           and k.endswith(("_KEY", "_TOKEN", "_SECRET", "_USER_ID", "_PASSWORD"))}
                           | {"BW_CID", "BW_SC", "OPENCHAMBER_UI_PASSWORD", "OPENCODE_SERVER_PASSWORD",
                              "EMBEDDING_API_KEY", "MEMORY_DEVICE_TOKEN"}):
            source = "环境" if os.getenv(name) else "缺失"
            if name in values:
                source = "环境优先，本机有副本" if os.getenv(name) else "本机"
            print(f"{name}: {source}")
        return
    if not all(map(importable, args.keys)):
        sys.exit("变量名无效或属于保留的启动控制项。")
    if not args.keys:
        found = vault(["init"], "*")
        if args.action == "sync" and values.keys() - found.keys():
            sys.exit("已导入项缺失或不可用，保留原文件：" + " ".join(sorted(values.keys() - found.keys())))
        updates = {k: v for k, v in found.items()
                   if (k in values and args.action == "sync" and values[k] != v)
                   or (k not in values and not os.getenv(k))}
    elif args.action == "sync":
        if set(args.keys) - values.keys():
            sys.exit("sync 只更新已导入的变量，请先 init。")
        updates = vault(["init"], args.keys)
    else:
        keys = [k for k in args.keys if k not in values and not os.getenv(k)]
        updates = vault(["init"], keys) if keys else {}
    if updates:
        print("将从 agent-env 写入本机私有文件：", *sorted(updates), flush=True)
        values.update(updates)
        save(values)
        print("已保存；重新启动目标进程后加载。")
    else:
        print("无需导入。")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError):
        sys.exit("初始化或加载失败，请检查配置、目录权限和命令。")
