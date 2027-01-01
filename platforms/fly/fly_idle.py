"""Fly-only idle shutdown. SQLite outages have a separate warning/grace period."""
from contextlib import closing
import base64
import json
import os
from pathlib import Path
import sqlite3
import tempfile
import time
import urllib.request
import urllib.parse
import uuid


def work_pending(db):
    return db.execute("""
        SELECT EXISTS(SELECT 1 FROM session_v2 WHERE time_compacting IS NOT NULL
          OR time_busy > coalesce(time_idle, 0))
        OR EXISTS(SELECT 1 FROM session_inbox WHERE type='user' OR wake_on_restart)
        OR EXISTS(SELECT 1 FROM job WHERE status NOT IN ('completed','failed','cancelled'))
    """).fetchone()[0]


def connections(proc, ports):
    listeners = set()
    for name in ('tcp', 'tcp6'):
        for row in (proc / 'net' / name).read_text().splitlines()[1:]:
            fields = row.split()
            port = int(fields[1].split(':')[1], 16)
            if fields[3] == '0A':
                listeners.add(port)
            elif fields[3] == '01' and port in ports:
                return 'connected'
    if not {3001, 4096} <= listeners:
        return 'service unavailable'


def listeners(proc):
    sockets = set()
    for name in ('tcp', 'tcp6'):
        for row in (proc / 'net' / name).read_text().splitlines()[1:]:
            fields = row.split()
            if fields[3] == '0A' and len(fields) > 9:
                sockets.add('socket:[' + fields[9] + ']')
    return sockets


def dev_server(args):
    exe = args[0].split(b' ', 1)[0].split(b'/')[-1]
    return (exe == b'next-server' or
            (exe in (b'node', b'nodejs', b'bun') and
             any(a.split(b'/')[-1] in (b'vite', b'vite.js', b'next', b'webpack-dev-server')
                 for a in args)) or
            (exe.startswith(b'python') and args[1:3] == [b'-m', b'http.server']))


def dev_group(processes, sockets):
    """Only follow known wrappers/children of a confirmed listening server."""
    parents = {}
    servers = set()
    for path, args in processes.items():
        try:
            parents[path] = path.parent / (path / 'stat').read_text().rsplit(')', 1)[1].split()[1]
            if dev_server(args) and any(os.readlink(fd) in sockets for fd in (path / 'fd').iterdir()):
                servers.add(path)
        except (FileNotFoundError, ProcessLookupError):
            continue
    group = servers.copy()
    for server in servers:
        parent = parents.get(server)
        while parent in processes and parent not in group:
            args = processes[parent]
            name = args[0].split(b' ', 1)[0].split(b'/')[-1]
            if not (name in (b'npm', b'pnpm', b'yarn', b'bun') or
                    (name in (b'sh', b'bash', b'dash') and args[1:2] == [b'-c']
                     and args[2].split()[0] in (b'next', b'vite', b'webpack-dev-server')) or
                    (name == b'node' and len(args) > 1 and args[1].split(b'/')[-1] in
                     (b'npm-cli.js', b'pnpm.cjs', b'pnpm', b'yarn.js', b'next'))):
                break
            group.add(parent)
            parent = parents.get(parent)
    for child, parent in parents.items():
        if parent in servers and processes[child][0].endswith(b'/esbuild'):
            group.add(child)
    return group


def process_activity(path, args, sockets, samples, managed=False):
    """Only interactive shells and known listening dev servers may go idle."""
    exe = args[0].split(b' ', 1)[0].split(b'/')[-1].lstrip(b'-')
    shell = not managed and exe in (b'bash', b'sh', b'dash', b'zsh', b'fish')
    if not shell and not managed and not dev_server(args):
        return True
    stat = (path / 'stat').read_text().rsplit(')', 1)[1].split()
    if shell:
        if not (stat[4] != '0' and os.readlink(path / 'fd/0').startswith('/dev/pts/')
                and all(a in (b'-i', b'-l', b'--login', b'--norc', b'--noprofile') for a in args[1:])):
            return True
    elif not managed and not any(os.readlink(fd) in sockets for fd in (path / 'fd').iterdir()):
        return True
    io = dict(line.split(': ') for line in (path / 'io').read_text().splitlines())
    key = (path.name, stat[19])
    current = (int(stat[11]) + int(stat[12]), int(io['rchar']), int(io['wchar']))
    previous = samples.get(key)
    samples[key] = current
    if not previous:
        return True
    cpu, read, written = (v - p for v, p in zip(current, previous))
    if shell:
        return stat[0] != 'S' or cpu > 0 or read > 0 or written > 0
    return cpu > os.sysconf('SC_CLK_TCK') * .15 or read + written > 65536


def other_process(proc, samples=None):
    if samples is None:
        samples = {}
    sockets = listeners(proc)
    processes = {}
    reason = None
    # Fly init, SSH daemon (not its children), tini and the two managed servers.
    # Unknown processes include terminals, detached builds and SSH commands.
    for path in proc.iterdir():
        if not path.name.isdecimal() or int(path.name) == os.getpid():
            continue
        try:
            args = (path / 'cmdline').read_bytes().rstrip(b'\0').split(b'\0')
        except FileNotFoundError:
            continue
        if not args[0]:  # kernel thread or zombie
            continue
        if args[0] in (b'/fly/init', b'/.fly/hallpass', b'/usr/bin/tini'):
            continue
        if args[0] == b'/usr/bin/node' and b'/usr/lib/node_modules/@openchamber/web/build/server/index.js' in args:
            continue
        if args[0] == b'/usr/bin/opencode' and b'serve' in args:
            continue
        if (len(args) == 4 and args[1] == b'-I' and args[2].endswith(b'/opencode/bin/bw-personal.py')
                and args[3] == b'--env-cache'):
            continue
        # Chromium rewrites argv[0] with the whole command line for renderers.
        exe = args[0].split(b' ', 1)[0]
        if exe.startswith(b'/opt/ms-playwright/') and exe.split(b'/')[-1] in (b'chrome', b'chrome_crashpad_handler'):
            continue
        processes[path] = args
    group = dev_group(processes, sockets)
    for path, args in processes.items():
        try:
            if process_activity(path, args, sockets, samples, path in group):
                reason = 'background process ' + path.name
        except (FileNotFoundError, ProcessLookupError):
            if path.exists():
                reason = 'process changing'
    for key in list(samples):
        if not (proc / key[0]).exists():
            del samples[key]
    return reason


def activity(samples):
    proc = Path('/proc')
    if Path('/workspace/.keep-awake').exists():
        return 'manual hold'
    # Web input is reported separately; SSH shells use process counters.
    ports = {9222}
    reason = connections(proc, ports)
    if reason == 'connected':
        time.sleep(0.3)
        reason = connections(proc, ports)
    reason = reason or other_process(proc, samples)
    if reason:
        return reason
    web = Path('/run/fly-activity')
    if web.exists() and time.time() - web.stat().st_mtime < 12:
        return 'web input'


def database_busy():
    db = Path(os.environ['XDG_DATA_HOME']) / 'opencode/opencode.db'
    with closing(sqlite3.connect(db.as_uri() + '?mode=ro', uri=True, timeout=1)) as conn:
        busy = work_pending(conn)
        directories = {row[0] for row in conn.execute(
            'SELECT DISTINCT directory FROM session_v2 WHERE time_busy > coalesce(time_idle,0)')}
    return busy, directories


def requests_pending(directories):
    auth = os.getenv('OPENCODE_SERVER_USERNAME', 'opencode') + ':' + os.environ['OPENCODE_SERVER_PASSWORD']
    headers = {'Authorization': 'Basic ' + base64.b64encode(auth.encode()).decode()}
    pending = set()
    for directory in directories or {None}:
        query = '?' + urllib.parse.urlencode({'location[directory]': directory}) if directory else ''
        for route in ('form', 'permission/request'):
            req = urllib.request.Request('http://127.0.0.1:4096/api/' + route + query, headers=headers)
            with urllib.request.urlopen(req, timeout=2) as response:
                for item in json.load(response)['data']:
                    pending.add((item['sessionID'], item['id']))
    return frozenset(pending)


def send_alert(message, message_id=None):
    def post(route, data, token=None):
        headers = {'Content-Type': 'application/json'}
        if token:
            headers['Authorization'] = 'Bearer ' + token
        request = urllib.request.Request('https://open.feishu.cn/open-apis/' + route,
                                         json.dumps(data).encode(), headers)
        with urllib.request.urlopen(request, timeout=4) as response:
            result = json.load(response)
        if result['code'] != 0:
            raise ValueError('Feishu rejected the request')
        return result
    target = os.environ['FLY_ALERT_OPEN_ID']
    token = post('auth/v3/tenant_access_token/internal', {
        'app_id': os.environ['FLY_ALERT_APP_ID'],
        'app_secret': os.environ['FLY_ALERT_APP_SECRET'],
    })['tenant_access_token']
    post('im/v1/messages?receive_id_type=open_id', {
        'receive_id': target, 'msg_type': 'text', 'content': json.dumps({'text': message}),
        'uuid': message_id or str(uuid.uuid4())
    }, token)


def notice(state, seconds=60, root=Path('/workspace')):
    sent = None
    if state not in ('stopping', 'expired'):
        message = ('Fly 开发机：OpenCode 任务数据库读取已恢复。' if state == 'recovered' else
                   f'Fly 开发机：连续 30 秒无法确认 AI 任务状态。若无其他活动，最早 {seconds} 秒后'
                   '关机，可能中断任务。临时保活请在开发机执行 touch /workspace/.keep-awake')
        if state == 'waiting':
            message = ('Fly 开发机：审批或问答等待处理。若没有运行中的任务，'
                       f'最早 {seconds} 秒后关机。请回到会话确认。')
        message_id = str(uuid.uuid4())
        for attempt in range(2):
            try:
                send_alert(message, message_id)
                sent = True
                break
            except Exception as error:
                print('[fly-idle] alert unavailable:', type(error).__name__)
                sent = False
                if isinstance(error, KeyError):
                    break
    target = root / '.fly-idle.json'
    try:
        if state in ('stopping', 'expired') and target.exists():
            sent = json.loads(target.read_text()).get('sent')
        with tempfile.NamedTemporaryFile('w', dir=root, delete=False) as f:
            json.dump(dict(state=state, at=time.time_ns() // 1000000, sent=sent), f)
            f.flush()
            os.fsync(f.fileno())
        os.replace(f.name, target)
    except (OSError, ValueError, AttributeError) as error:
        print('[fly-idle] notice write failed:', type(error).__name__)
    print('[fly-idle] notice', state)


def monitor(seconds, probe=None, clock=time.monotonic, sleep=time.sleep, database=database_busy,
            notify=notice, pending=requests_pending, waiting=900, alert=600, outage=900):
    if seconds < 30:
        raise ValueError('FLY_IDLE_SECONDS must be at least 30 or disabled with 0')
    since = previous = None
    synced = False
    failed = warned = None
    queued = frozenset()
    queued_at = None
    reminded = False
    directories = set()
    next_lookup = 0
    mode = None
    samples = {}
    if probe is None:
        probe = lambda: activity(samples)
    while True:
        try:
            reason = probe()
            try:
                result = database()
                busy, active = result if isinstance(result, tuple) else (result, None)
            except sqlite3.Error as error:
                if failed is None:
                    failed = clock()
                    print('[fly-idle] database probe failed:', type(error).__name__)
                if warned is None and clock() - failed >= 30:
                    elapsed = int(clock() - since) if since is not None and not reason else 0
                    notify('warning', max(60, outage - elapsed))
                    warned = clock()
                busy = False
            else:
                if warned is not None:
                    notify('recovered')
                    since = clock()
                    synced = False
                failed = warned = None
                if active is not None and (synced or clock() >= next_lookup or not active <= directories):
                    directories = active | (directories if queued else set())
                    current = pending(directories)
                    next_lookup = clock() + 15
                    if current != queued:
                        queued, queued_at, reminded = current, clock(), False
                        since = None
                        synced = False
                    if queued and not reminded and clock() - queued_at >= alert:
                        notify('waiting', max(60, waiting - int(clock() - queued_at)))
                        reminded = True
            if busy:
                reason = 'OpenCode work'
        except Exception as error:
            reason = 'probe failed: ' + type(error).__name__
        now = clock()
        new_mode = 'outage' if failed is not None else 'waiting' if queued else 'idle'
        if mode != new_mode:
            if new_mode != 'idle' or mode == 'waiting':
                since = None
            mode = new_mode
            synced = False
        limit = outage if failed is not None else waiting if queued else seconds
        if reason != previous or since is None and not reason:
            print('[fly-idle]', reason or f'{mode}, waiting {limit}s')
        previous = reason
        if reason:
            since = None
            synced = False
        elif since is None:
            since = now
        elif now - since >= limit and (failed is None or
                                        (warned is not None and now - warned >= 60)):
            if synced:
                if failed is not None:
                    notify('stopping')
                elif queued:
                    notify('expired')
                print('[fly-idle] idle timeout; stopping')
                return
            os.sync()
            synced = True
            continue  # recheck connections, work and manual hold after flushing
        sleep(3)


if __name__ == '__main__':
    monitor(int(os.environ['FLY_IDLE_SECONDS']),
            waiting=int(os.getenv('FLY_WAITING_SECONDS', '900')),
            alert=int(os.getenv('FLY_WAITING_ALERT_SECONDS', '600')),
            outage=int(os.getenv('FLY_DB_ERROR_SECONDS', '900')))
