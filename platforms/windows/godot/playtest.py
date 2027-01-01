"""Exercise the existing lab.gd probe through the project's Godot AI client."""
import asyncio
import json
import os
from pathlib import Path
import time

from fastmcp import Client
from fastmcp.client.transports import StdioTransport

ROOT = Path(__file__).resolve().parents[1]
LOG = Path(os.environ['APPDATA']) / 'Godot/app_userdata/SurvivorAgentLab109/lab.jsonl'


def require(condition, detail):
    if not condition:
        raise RuntimeError(detail)


async def main():
    out = ROOT / '.packages' / f'physics-{time.time_ns()}'
    out.mkdir()
    print(out, flush=True)
    exe = ROOT / '.packages/venv/Scripts/godot-ai.exe'
    async with Client(StdioTransport(str(exe), ['attach', '--disable-telemetry']), timeout=20) as client:
        async def call(name, **args):
            response = await client.call_tool(name, args)
            obj = response.structured_content
            require(obj and not obj.get('error') and obj.get('ok', True), (name, obj))
            return obj

        sessions = (await call('session_manage', op='list'))['sessions']
        matches = [s for s in sessions if Path(s['project_path']).resolve() == ROOT]
        require(len(matches) == 1 and matches[0]['readiness'] == 'ready', 'Expected one ready lab editor')
        sid = matches[0]['session_id']

        async def state():
            return await call('editor_state', session_id=sid)

        before = await state()
        require(not before['is_playing'] and before['project_name'] == 'SurvivorAgentLab109', 'Wrong project or busy')
        offset = LOG.stat().st_size if LOG.exists() else 0
        run = await call('project_run', session_id=sid, mode='custom', scene='res://lab.tscn', autosave=False)
        token = run['game_status']['run_token']
        require(token and not run['was_already_running'], 'Cannot establish ownership')

        async def owned():
            current = await state()
            return current['is_playing'] and current['game_status']['run_token'] == token

        async def sample(index, phase):
            for _ in range(100):
                if LOG.exists():
                    with LOG.open('rb') as f:
                        f.seek(offset)
                        chunk = f.read()
                    (out / 'frames.jsonl').write_bytes(chunk)
                    lines = chunk.split(b'\n')[:-1]
                    if len(lines) > index:
                        row = json.loads(lines[index])
                        require(row['phase'] == phase, row)
                        return row
                await asyncio.sleep(.05)
            raise TimeoutError(phase)

        try:
            require(run['helper_live'] and not run['current_run_errors'], run)
            initial = await sample(0, 'ready')
            x = initial['x']
            for i in range(4):
                require(await owned(), 'Run changed')
                await call('game_manage', session_id=sid, op='input_action', params={'action':'move_right', 'pressed':True})
                moving = await sample(2*i+1, 'moving')
                end = await sample(2*i+2, 'released')
                for row in (moving, end):
                    require(row['pid'] == initial['pid'] and row['trial'] == i and row['frames'] == 60, row)
                require(moving['pressed'] and not end['pressed'] and end['vx'] == 0, end)
                dx = end['x'] - x
                require((moving['speed'] == 0 and dx == 0) if i == 0 else
                        (moving['speed'] > 0 and moving['vx'] > 0 and dx > 0), moving)
                print(i, '60 ticks, dx =', round(dx, 4))
                x = end['x']
        finally:
            if await owned():
                await call('project_manage', session_id=sid, op='stop', params={})
                require(not await owned(), 'Game still running')


if __name__ == '__main__':
    asyncio.run(main())
