"""Render an instance into the native config tree. Python 3.9+, stdlib only."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
AGENT = ROOT / "agent"
PROFILES = ("docker", "railway", "fly", "macos", "windows")
PINS = json.loads((AGENT / "runtime/versions.json").read_text())
HOME = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config").resolve()
STATE = HOME / "agent-environment.json"
CONFIG = "opencode/opencode.jsonc"


def read_json(path):
    # Repository convention: JSON with whole-line // comments.
    text = path.read_text(encoding="utf-8-sig")
    return json.loads(re.sub(r"^[ \t]*//.*$", "", text, flags=re.M))


def encode(value):
    return (json.dumps(value, ensure_ascii=False, indent=2) + "\n").encode()


def source(profile, base=False):
    if not (ROOT / ".git").exists():
        return {"image": os.getenv("RAILWAY_GIT_COMMIT_SHA") or os.getenv("ENVIRONMENT_REVISION") or "unknown"}
    def git(*args):
        return subprocess.check_output(["git", *args], cwd=ROOT, text=True, encoding="utf-8").strip()
    paths = (["Dockerfile", "fly.toml", "agent/runtime", "platforms"] if base else
             ["agent/opencode", "agent/docs", "agent/cortexkit", "agent/runtime",
              f"platforms/{profile}/config.json", f"platforms/{platform(profile)}/instructions.md"])
    return {"commit": git("rev-parse", "HEAD"), "dirty": bool(git("status", "--porcelain", "--", *paths)),
            "checkout": str(ROOT)}


def platform(profile):
    return profile if profile in ("macos", "windows") else "docker"


def settings(profile, options):
    cfg = read_json(AGENT / CONFIG)
    cfg.setdefault("plugins", []).append("@cortexkit/opencode-magic-context@" + PINS["magic_context"])
    # Run after MC injects its per-model tool descriptions and system guidance.
    cfg["plugins"].append((HOME / "opencode/lib/context-reduce").as_posix())
    default = "/workspace/worktrees" if platform(profile) == "docker" else "~/worktrees"
    cfg["worktree"] = {"directory": options.get("worktrees", default)}
    if "model" in options:
        cfg["model"] = options["model"]
    servers = cfg["mcp"]["servers"]
    if profile == "windows":
        from windows_migration import desktop_settings
        desktop_settings(cfg)
    if "posthogCallback" in options:
        servers["posthog"]["oauth"] = {"callback_port": 34569, "redirect_uri": options["posthogCallback"]}
    knowledge = options.get("knowledge")
    if knowledge == "local":
        servers.pop("knowledge", None)
    elif knowledge:
        if not knowledge.startswith("https://"):
            raise ValueError("knowledge must be local or an HTTPS MCP endpoint")
        servers["knowledge"]["url"] = knowledge
    for name in options.get("disableMcp", []):
        servers.pop(name, None)
    if knowledge == "local" or "knowledge" in servers:
        cfg.setdefault("instructions", []).append((HOME / "opencode/instructions/personal-knowledge-memory.md").as_posix())
    return cfg


def skill_platforms(path):
    # Only the repository's metadata.platforms list; leave other YAML to OpenCode.
    lines = path.read_text(encoding="utf-8-sig").splitlines()
    if not lines or lines[0].strip() != "---":
        return PROFILES
    metadata = False
    targets = None
    block = False
    for raw in lines[1:]:
        line = re.sub(r"(^|\s)#.*", "", raw).rstrip()
        if not line:
            continue
        if line == "---":
            if targets is None:
                return PROFILES
            names = [t[1:-1] if len(t) >= 2 and t[0] in "\"'" and t[-1] == t[0] else t for t in targets]
            if names and all(t in PROFILES for t in names):
                return names
            break
        if block and line.startswith("    "):
            if not line.startswith("    - "):
                break
            targets.append(line[6:].strip())
            continue
        block = False
        if not line[0].isspace():
            metadata = line == "metadata:"
        if not re.match(r'''(?:\s*|metadata:\s*\{.*)["']?platforms["']?\s*:''', line):
            continue
        if not metadata or targets is not None or not line.startswith("  platforms:"):
            break
        value = line.split(":", 1)[1].strip()
        if not value:
            targets = []
            block = True
        elif value.startswith("[") and value.endswith("]"):
            targets = [item.strip() for item in value[1:-1].split(",")]
        else:
            break
    raise ValueError(f"{path}: expected closed frontmatter and metadata.platforms as a nonempty list of {PROFILES}")


def files(profile):
    options = read_json(ROOT / "platforms" / profile / "config.json")
    if set(options) - {"model", "worktrees", "knowledge", "posthogCallback", "exclude", "disableMcp"}:
        raise ValueError("unknown instance option")
    excluded = list(options.get("exclude", []))
    if options.get("knowledge") != "local":
        excluded.append("plugins/personal-knowledge-memory")
        if "knowledge" in options.get("disableMcp", []):
            excluded.append("instructions/personal-knowledge-memory.md")
    for entry in (AGENT / "opencode/skills").glob("*/SKILL.md"):
        if entry.is_symlink() or entry.parent.is_symlink():
            raise ValueError(f"symlink in source: {entry}")
        if not {profile, platform(profile)}.intersection(skill_platforms(entry)):
            excluded.append(entry.parent.relative_to(AGENT / "opencode"))
    result = {}
    for tree, prefix in (("opencode", "opencode"), ("cortexkit", "cortexkit"), ("docs", "opencode/docs")):
        for path in (AGENT / tree).rglob("*"):
            rel = path.relative_to(AGENT / tree)
            if path.is_symlink():
                raise ValueError(f"symlink in source: {path}")
            if not path.is_file() or any(x in ("node_modules", "__pycache__", "secrets", ".git") for x in rel.parts):
                continue
            if rel.as_posix() == "plugins/personal-knowledge-memory/settings.json":
                continue
            if path.name in ("auth.json", "account.json") or path.name.startswith(".env") or path.suffix in (".db", ".pyc", ".key", ".pem"):
                continue
            if tree == "opencode" and any(rel.is_relative_to(x) for x in excluded):
                continue
            result[f"{prefix}/{rel.as_posix()}"] = path.read_bytes()
    result[CONFIG] = encode(settings(profile, options))
    if "opencode/plugins/bitwarden/index.ts" in result:
        result["opencode/bin/bitwarden.json"] = encode({
            "version": PINS["bitwarden_cli"], "container": platform(profile) == "docker"
        })
    read_json(AGENT / "cortexkit/magic-context.jsonc")
    instructions = ROOT / "platforms" / platform(profile) / "instructions.md"
    prompt = result["opencode/AGENTS.md"].decode().replace("$XDG_CONFIG_HOME/opencode/docs/", (HOME / "opencode/docs").as_posix() + "/")
    result["opencode/AGENTS.md"] = prompt.encode() + b"\n" + instructions.read_bytes()
    return result


def target(name):
    p = HOME / name
    if not p.is_relative_to(HOME) or p.resolve() != p or ".." in p.parts or not name.startswith(("opencode/", "cortexkit/")):
        raise ValueError(f"unsafe managed path: {name}")
    return p


def digest(data):
    return hashlib.sha256(data).hexdigest()


def write(path, data, executable=False):
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(data)
    try:
        if executable:
            os.chmod(f.name, 0o700)
        os.replace(f.name, path)
    finally:
        Path(f.name).unlink(missing_ok=True)


def installed():
    result = {}
    for name in ("opencode", "openchamber", "codegraph", "playwright"):
        cmd = shutil.which(name + ".cmd") if os.name == "nt" else None
        cmd = cmd or shutil.which(name)
        result[name] = None
        if cmd:
            try:
                out = subprocess.check_output([cmd, "--version"], timeout=10, text=True, encoding="utf-8",
                                              errors="replace", stderr=subprocess.DEVNULL)
                result[name] = re.search(r"\d+\.\d+\.\d+", out)[0]
            except (subprocess.SubprocessError, OSError, TypeError):
                pass
    return result


def inventory(paths, cfg):
    def names(folder, entry):
        return sorted(p.parent.name for p in paths if p.match(f"opencode/{folder}/*/{entry}"))
    return {"skills": names("skills", "SKILL.md"), "plugins": names("plugins", "index.ts"),
            "packages": cfg.get("plugins", []), "mcp": sorted(cfg.get("mcp", {}).get("servers", {}))}


def missing_clients(wanted, profile):
    cfg = json.loads(wanted[CONFIG])
    missing = []
    for path in ("instructions/personal-knowledge-memory.md", "plugins/personal-knowledge-memory/index.ts"):
        if f"opencode/{path}" in wanted and not (HOME / "opencode" / path).is_file():
            missing.append(path)
    if "knowledge" in cfg["mcp"]["servers"] and not os.getenv("MEMORY_DEVICE_TOKEN"):
        # Windows start.ps1 also reads its private .env at launch.
        dotenv = HOME / "opencode/.env"
        if not (profile == "windows" and dotenv.is_file() and re.search(
                r"""(?m)^[ \t]*MEMORY_DEVICE_TOKEN[ \t]*=[ \t]*['"]?[^'"\s]""",
                dotenv.read_text(encoding="utf-8-sig"))):
            missing.append("MEMORY_DEVICE_TOKEN")
    return missing


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["init", "plan", "apply", "check", "install"])
    parser.add_argument("profile", choices=PROFILES)
    parser.add_argument("--replace", action="store_true", help="accept listed local file conflicts")
    args = parser.parse_args()
    action, profile = args.action, args.profile
    state = read_json(STATE) if STATE.exists() else {}
    if action == "init" and state and not state.get("initializing"):
        print("Keeping existing configuration", state.get("source", "unmanaged; review plan before apply"))
        return
    if state and state["profile"] != profile:
        parser.error(f"this config directory belongs to {state['profile']}")
    wanted = files(profile)
    previous = state.get("files", {})
    changes, removed, drift, conflicts = [], [], [], []
    for name in sorted(previous.keys() | wanted.keys()):
        path = target(name)
        current = path.read_bytes() if path.exists() else None
        if name in previous and (current is None or digest(current) != previous[name]):
            drift.append(name)
        if name not in wanted:
            if current is not None and name not in drift:
                removed.append(name)
        elif wanted[name] != current:
            changes.append(name)
            if name in drift or (name not in previous and current is not None):
                conflicts.append(name)
    cleanup = []
    if profile == "windows":
        from windows_migration import retired
        cleanup, review = retired(target)
        if any(name in wanted for name in cleanup):
            cleanup = []
        removed.extend(name for name in cleanup if name not in removed)
    if action == "init" and not state and (conflicts or (HOME / "opencode/opencode.json").exists()
                                           or (HOME / CONFIG).exists()):
        print("Existing unmanaged configuration; keeping it. Review plan before apply.")
        return
    info = {"profile": profile, "target": str(HOME), "source": source(profile),
            "replace": changes, "remove": removed, "modifiedOnDisk": drift,
            "conflicts": conflicts, "missingClients": missing_clients(wanted, profile)}
    if profile == "windows":
        info["reviewOnly"] = review
    if action == "check":
        actual = installed()
        disk = [p.relative_to(HOME) for pattern in ("skills/*/SKILL.md", "plugins/*/index.ts")
                for p in (HOME / "opencode").glob(pattern)]
        info.update(applied=state.get("source"), base=image_base() or state.get("base"), targetVersions=PINS,
                    installed=actual, defined=inventory(list(map(Path, wanted)), json.loads(wanted[CONFIG])),
                    onDisk=inventory(disk, read_json(HOME / CONFIG) if (HOME / CONFIG).exists() else {}))
        print(encode(info).decode())
        if (not state or state.get("initializing") or changes or removed or drift or info["missingClients"]
                or any(PINS[k] != v for k, v in actual.items())):
            raise SystemExit(1)
        return
    if action != "init":
        print(encode(info).decode(), flush=True)
    if action == "plan":
        return
    if conflicts and (action == "init" or not args.replace):
        parser.error("local files differ; reconcile conflicts or authorize --replace after review")
    if cleanup and not args.replace:
        parser.error("review retired Windows files in remove before accepting with --replace")
    if action == "init":
        write(STATE, encode({"profile": profile, "initializing": True}))
    if action == "install":
        if platform(profile) == "docker":
            parser.error("build the Docker image for base changes")
        from native import install
        install(PINS, installed)
    # Write the main config last. Only retire files still matching our last copy.
    for name in sorted(changes, key=lambda n: n == CONFIG):
        src = AGENT / name
        write(target(name), wanted[name], src.exists() and src.stat().st_mode & 0o111)
    for name in removed:
        target(name).unlink()
    base = source(profile, base=True) if action in ("init", "install") else state.get("base")
    write(STATE, encode({"profile": profile, "source": info["source"], "base": image_base() or base,
                         "files": {k: digest(v) for k,v in wanted.items()}}))
    print(f"Applied {len(changes)} files, removed {len(removed)}. Verify in OpenCode.")


def image_base():
    if os.getenv("ENVIRONMENT_REVISION"):
        return {"image": os.getenv("RAILWAY_GIT_COMMIT_SHA") or os.environ["ENVIRONMENT_REVISION"]}


if __name__ == "__main__":
    main()
