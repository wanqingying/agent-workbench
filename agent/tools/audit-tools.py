"""Read-only OpenCode V2 custom tool counts. No prompts, inputs or results in reports."""
import argparse
from collections import Counter, defaultdict
import json
import os
from pathlib import Path
import subprocess
import time
from urllib.parse import quote

QUERY = Path(__file__).resolve().parents[1] / 'opencode/skills/opencode-db/scripts/query.mjs'
TOOLS = set('memory_search memory_read memory_submit memory_activity memory_status memory_hint '
            'codegraph_explore codegraph.codegraph_explore search_sessions sysinfo '
            'image_generate secret_search secret_read'.split())


def sessions(start, end):
    sql = f"""select s.id, count(*) from session_v2 s join session_part p on s.id=p.session_id
        where p.type='tool' and p.time_created >= {start} and p.time_created < {end}
        and s.directory not like '/tmp/%' and s.directory not like '%/.memory-%'
        group by s.id order by s.fork_session_id is not null, s.id"""
    offset = 0
    while True:
        page = json.loads(subprocess.check_output(['node', QUERY, 'query',
                          f'{sql} limit 100 offset {offset}'], timeout=40))
        if page['truncated']:
            raise RuntimeError('Session metadata truncated; shorten the window')
        yield from page['rows']
        if len(page['rows']) < 100:
            return
        offset += 100


def parts(sid, start, end, expected):
    url = f'/api/session/{sid}/message?type=assistant&limit=160&'
    params = 'order=desc'
    found = 0
    while found < expected:
        page = json.loads(subprocess.check_output(['opencode', 'api', 'get', url + params], timeout=45))
        for message in page['data']:
            for part in message['content']:
                if part['type'] == 'tool' and start <= part['time']['created'] < end:
                    found += 1
                    yield part
        cursor = (page.get('cursor') or {}).get('next')
        if not cursor or not page['data']:
            break
        params = 'cursor=' + quote(cursor, safe='')
    if found != expected:
        raise RuntimeError(f'Incomplete session coverage: {found}/{expected}; check API and database scope')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--days', type=int, default=7)
    days = parser.parse_args().days
    if days < 1:
        parser.error('--days must be positive')
    end = time.time_ns() // 1_000_000
    start = end - days * 86_400_000
    seen, active = set(), defaultdict(set)
    counts = defaultdict(Counter)
    scanned = 0
    for sid, expected in sessions(start, end):
        if sid == os.getenv('OPENCODE_SESSION_ID'):
            continue
        scanned += 1
        for part in parts(sid, start, end, expected):
            if part['id'] in seen:
                continue
            seen.add(part['id'])
            state = part['state']
            meta = state.get('metadata') or {}
            calls = meta.get('toolCalls', []) if part['name'] == 'execute' else [
                {'tool': part['name'], 'status': state['status']}]
            for call in calls:
                name = call['tool']
                if name not in TOOLS:
                    continue
                active[name].add(sid)
                counts[name][call['status']] += 1
                if len(calls) == 1 and meta.get('truncated'):
                    counts[name]['single_output_truncated'] += 1
    print(json.dumps({'days': days, 'sessions': scanned, 'unique_outer_calls': len(seen),
                      'tools': {k: {'sessions': len(active[k]), **counts[k]} for k in sorted(TOOLS)}}, indent=2))


if __name__ == '__main__':
    main()
