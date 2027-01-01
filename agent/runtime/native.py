"""Install only missing or mismatched npm CLIs on personal machines."""
import os
import shutil
import subprocess

PACKAGES = {"opencode": "@opencode/cli", "openchamber": "@openchamber/web",
            "codegraph": "@colbymchenry/codegraph", "playwright": "playwright"}


def install(pins, probe):
    node = subprocess.check_output(["node", "-p", "process.versions.node"], text=True)
    if tuple(map(int, node.split("."))) < (24, 14, 0):
        raise SystemExit("OpenChamber requires Node >=24.14.0")
    before = probe()
    missing = [f"{pkg}@{pins[name]}" for name, pkg in PACKAGES.items() if before[name] != pins[name]]
    if missing:
        npm = "npm.cmd" if os.name == "nt" else "npm"
        subprocess.run([shutil.which(npm) or npm, "install", "-g",
                        "--allow-scripts=@opencode/cli", *missing], check=True)
    for name, version in probe().items():
        if version != pins[name]:
            raise SystemExit(f"Check PATH: {name} expected {pins[name]}, got {version}")
