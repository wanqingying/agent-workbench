import json
import os
import sqlite3
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from platforms.fly import fly_idle as idle


class IdleTests(unittest.TestCase):
    @patch('platforms.fly.fly_idle.os.sync')
    def test_work_arriving_during_sync(self, sync):
        now = [0]
        def advance(seconds):
            now[0] += seconds
            if now[0] > 63:
                raise TimeoutError()

        def probe():
            if sync.call_count == 1 and now[0] == 30:
                return 'new work'

        idle.monitor(30, probe, lambda: now[0], advance, lambda: False)
        self.assertEqual(now[0], 63)
        self.assertEqual(sync.call_count, 2)

    def test_work(self):
        db = sqlite3.connect(':memory:')
        self.addCleanup(db.close)
        db.executescript("""
            CREATE TABLE session_v2(time_busy, time_idle, time_compacting);
            CREATE TABLE session_inbox(type, wake_on_restart);
            CREATE TABLE job(status);
            INSERT INTO session_v2 VALUES (1, 2, NULL);
        """)
        for query in [
            'INSERT INTO session_v2 VALUES (3, NULL, NULL)',
            'INSERT INTO session_v2 VALUES (3, 2, NULL)',
            'UPDATE session_v2 SET time_compacting=3',
            "INSERT INTO session_inbox VALUES ('user', 0)",
            "INSERT INTO job VALUES ('running')",
        ]:
            self.assertFalse(idle.work_pending(db))
            db.execute(query)
            self.assertTrue(idle.work_pending(db))
            db.rollback()

    @patch('platforms.fly.fly_idle.os.sync')
    def test_continuous_idle(self, sync):
        ticks = [0]

        def probe():
            if ticks[0] == 897:
                return 'connected'
            if ticks[0] == 903:
                raise sqlite3.OperationalError()
            self.assertLess(ticks[0], 1810)

        def advance(seconds):
            ticks[0] += seconds
            if ticks[0] > 1810:
                raise TimeoutError()

        idle.monitor(900, probe, lambda: ticks[0], advance, lambda: False)
        self.assertEqual(ticks[0], 1806)
        sync.assert_called_once()

    @patch('platforms.fly.fly_idle.os.sync')
    def test_outages(self, sync):
        for start, end, busy_until, expected, events in [
            (0, 15, 0, 600, []),
            (0, 45, 0, 645, ['warning', 'recovered']),
            (0, 9999, 0, 900, ['warning', 'stopping']),
            (597, 9999, 0, 1497, ['warning', 'stopping']),
            (0, 9999, 120, 1020, ['warning', 'stopping']),
        ]:
            now = [0]
            notices = []
            def database():
                if start <= now[0] < end:
                    raise sqlite3.OperationalError()
            def advance(seconds):
                now[0] += seconds
                if now[0] > 1600:
                    raise TimeoutError()
            idle.monitor(600, lambda: 'work' if now[0] < busy_until else None,
                         lambda: now[0], advance, database,
                         lambda state, *args: notices.append((state, now[0])))
            self.assertEqual(now[0], expected)
            self.assertEqual([state for state, _ in notices], events)
            if notices:
                self.assertEqual(notices[0][1], start + 30)

    @patch('platforms.fly.fly_idle.send_alert', side_effect=TimeoutError)
    def test_delivery_failure(self, send):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            idle.notice('warning', root=root)
            idle.notice('stopping', root=root)
            result = json.loads((root / '.fly-idle.json').read_text())
            self.assertEqual(result['state'], 'stopping')
            self.assertFalse(result['sent'])
            self.assertEqual(send.call_count, 2)

    @patch('platforms.fly.fly_idle.os.sync')
    def test_dynamic_wait(self, sync):
        for busy_until, resolve, expected in [(0, 2000, 900), (1200, 1200, 1500),
                                              (0, 660, 960), (0, 0, 300)]:
            now = [0]
            notices = []
            def advance(seconds):
                now[0] += seconds
                if now[0] > 1600:
                    raise TimeoutError()
            idle.monitor(300, lambda: None, lambda: now[0], advance,
                         lambda: (now[0] < busy_until, set()),
                         lambda state, *args: notices.append((state, now[0])),
                         lambda _: frozenset(['id']) if now[0] < resolve else frozenset())
            self.assertEqual(now[0], expected)
            self.assertEqual([t for s, t in notices if s == 'waiting'], [600] if resolve else [])

    def test_dev_group(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            processes = {}
            for pid, parent, args in [(1, 0, [b'npm run dev']), (2, 1, [b'sh', b'-c', b'vite']),
                                      (3, 2, [b'node', b'/bin/vite']), (4, 3, [b'/bin/esbuild']),
                                      (5, 3, [b'python', b'build.py'])]:
                p = root / str(pid)
                p.mkdir()
                (p / 'stat').write_text(f'{pid} (cmd) S {parent} 2')
                processes[p] = args
            (root / '3/fd').mkdir()
            (root / '3/fd/9').symlink_to('socket:[12]')
            self.assertEqual(idle.dev_group(processes, {'socket:[12]'}),
                             {root / str(i) for i in range(1, 5)})

    @patch('platforms.fly.fly_idle.os.sync')
    def test_busy_session(self, sync):
        now = [0]
        def advance(seconds):
            now[0] += seconds
            if now[0] > 1500:
                raise TimeoutError()
        idle.monitor(600, lambda: None, lambda: now[0], advance, lambda: now[0] < 900)
        self.assertEqual(now[0], 1500)

    def test_connections_and_processes(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / 'net').mkdir()
            (root / 'net/tcp').write_text('header\n0: A:0BB9 B 0A\n1: A:1000 B 0A\n')
            (root / 'net/tcp6').write_text('header\n')
            ports = {3001, 9222, 22}
            self.assertIsNone(idle.connections(root, ports))
            for port in ports:
                (root / 'net/tcp6').write_text(f'header\n0: A:{port:X} B 01\n')
                self.assertEqual(idle.connections(root, ports), 'connected')
            (root / '123456789').mkdir()
            cmd = root / '123456789/cmdline'
            cmd.write_bytes(b'/opt/ms-playwright/x/chrome --type=renderer\0')
            self.assertIsNone(idle.other_process(root))
            cmd.write_bytes(b'/usr/bin/python3\0-I\0/opt/environment/agent/opencode/bin/bw-personal.py\0--env-cache\0')
            self.assertIsNone(idle.other_process(root))
            cmd.write_bytes(b'node\0build.js\0')
            self.assertTrue(idle.other_process(root))

    def test_terminal_and_listener(self):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d)
            (path / 'fd').mkdir()
            (path / 'fd/0').symlink_to('/dev/pts/1')
            (path / 'stat').write_text('1 (bash) S 1 2 3 4 ' + '0 ' * 20)
            samples = {}
            def busy(args, n=0):
                (path / 'io').write_text(f'rchar: {n}\nwchar: 0\n')
                return idle.process_activity(path, args, {'socket:[12]'}, samples)
            self.assertTrue(busy([b'-bash']))
            self.assertFalse(busy([b'-bash']))
            self.assertTrue(busy([b'-bash'], 1))
            self.assertTrue(busy([b'sh', b'-c', b'sleep 900']))
            self.assertTrue(busy([b'sleep', b'900']))
            vite = [b'node', b'/project/vite.js']
            self.assertTrue(busy(vite))
            os.symlink('socket:[12]', path / 'fd/4')
            self.assertTrue(busy(vite, 100000))
            self.assertFalse(busy(vite, 100000))
