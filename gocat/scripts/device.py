"""Run on the central host; pipe issue output directly to a private client file."""
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys


def main():
    if (len(sys.argv) != 3 or sys.argv[1] not in ("issue", "revoke")
            or not re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", sys.argv[2])):
        sys.exit("用法：python3 scripts/device.py issue|revoke 设备名")
    action, name = sys.argv[1:]
    binary = Path(__file__).resolve().parents[1] / "bin/gocat"
    cfg = json.loads(subprocess.check_output([binary, "memory", "plugin-config"]))
    directory = Path(cfg["dataDir"]) / "config/devices"
    path = directory / name
    if action == "revoke":
        path.unlink()
        return
    if sys.stdout.isatty():
        sys.exit("请将输出直接保存到设备上的私密文件")
    os.umask(0o077)
    directory.mkdir(mode=0o700, exist_ok=True)
    token = name + "." + secrets.token_hex(32)
    try:
        with path.open("x") as f:
            f.write(hashlib.sha256(token.encode()).hexdigest())
    except FileExistsError:
        sys.exit("设备已注册，请先撤销旧凭据或使用新名称")
    print(token)


if __name__ == "__main__":
    main()
