"""Issue a dedicated grant on the center; redirect stdout to a private file."""
import hashlib
import json
import os
from pathlib import Path, PurePosixPath, PureWindowsPath
import re
import secrets
import subprocess
import sys


def digest(value):
    return hashlib.sha256(value.encode()).hexdigest()


def main():
    args = sys.argv[1:]
    if not ((len(args) >= 2 and len(args) % 2 == 0 and args[0] == 'issue') or (len(args) == 2 and args[0] == 'revoke')):
        sys.exit('collector.py issue INSTANCE [PROJECT ABSOLUTE_DIRECTORY ...] | revoke INSTANCE')
    if any(not re.fullmatch(r'[a-zA-Z0-9_-]{1,64}', item) for item in [args[1], *args[2::2]]):
        sys.exit('Invalid instance or project ID')
    if len(set(args[2::2])) != len(args[2::2]) or len(set(args[3::2])) != len(args[3::2]):
        sys.exit('Duplicate project or directory')
    for item in args[3::2]:
        if not (PurePosixPath(item).is_absolute() or PureWindowsPath(item).is_absolute()):
            sys.exit('Expected absolute directory on client')
    binary = Path(__file__).resolve().parents[1] / 'bin/gocat'
    cfg = json.loads(subprocess.check_output([binary, 'memory', 'plugin-config']))
    directory = Path(cfg['dataDir']) / 'config/collectors'
    path = directory / (args[1] + '.json')
    if args[0] == 'revoke':
        path.unlink()
        return
    if sys.stdout.isatty():
        sys.exit('Redirect output directly to a private file')
    os.umask(0o077)
    directory.mkdir(parents=True, exist_ok=True, mode=0o700)
    token = args[1] + '.' + secrets.token_hex(32)
    grant = dict(Instance=args[1], Digest=digest(token))
    if len(args)==2:
        grant['Device'] = True
    else:
        grant.update(Project=args[2], DirectoryHash=digest(args[3]))
    if len(args)>4:
        grant['Projects'] = {digest(path): project for project,path in zip(args[4::2],args[5::2])}
    try:
        with path.open('x') as f:
            json.dump(grant, f)
    except FileExistsError:
        sys.exit('Instance already registered')
    print(token)


if __name__ == '__main__':
    main()
