"""Keep Fly web access independent of the optional development credentials."""
import json
import os
from pathlib import Path
import sys
import tempfile


def main():
    path = Path(os.environ["XDG_CONFIG_HOME"]) / "secrets/fly-access.json"
    names = ("OPENCHAMBER_UI_PASSWORD", "OPENCODE_SERVER_PASSWORD")
    if path.parent.is_symlink() or path.is_symlink():
        sys.exit("Refusing a symlink for Fly access credentials")
    if sys.argv[1:] == ["save"]:
        values = {k: os.getenv(k) for k in names}
        if not all(values.values()) or len(values[names[1]]) < 24 or len(set(values.values())) != 2:
            sys.exit("Set both distinct Fly access passwords before migration")
        path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
            f.write(json.dumps(values).encode())
        try:
            os.link(f.name, path)
        finally:
            Path(f.name).unlink()
        print("Saved Fly access credentials on this volume")
        return
    if path.exists():
        if path.stat().st_mode & 0o077 or path.stat().st_uid != os.getuid():
            sys.exit("Unsafe Fly access file permissions")
        values = json.loads(path.read_text())
        for key in names:
            if not os.getenv(key):
                os.environ[key] = values[key]
    os.execv(sys.argv[1], sys.argv[1:])


if __name__ == "__main__":
    main()
