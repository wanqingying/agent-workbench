"""Local Dubias inference. Only setup and live require external network access."""
import argparse
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import urllib.request
from urllib.parse import urlsplit

import lmfpd

VERSION = '0.0.1798611345159'
SRI = 'RQnZ2Hxwrxfw+L7Ug7txKk2k3/di/siVZI4Tnqyr60zXowuk5fvv7mrORqEpdQwIUz0ZsesgVm+IF6MN1LUA8g=='
BANK = Path(sys.prefix).parent / VERSION


def setup():
    if not BANK.exists():
        if sys.version_info >= (3, 14):
            from compression import zstd
        else:
            import zstandard as zstd
        url = f'https://registry.npmjs.org/lmfpd-data/-/lmfpd-data-{VERSION}.tgz'
        with urllib.request.urlopen(url, timeout=60) as response:
            data = response.read()
        if hashlib.sha512(data).digest() != base64.b64decode(SRI):
            sys.exit('lmfpd-data integrity mismatch')
        with tarfile.open(fileobj=io.BytesIO(data)) as archive, tempfile.TemporaryDirectory(dir=BANK.parent) as tmp:
            def read(name):
                return archive.extractfile('package/' + name).read()
            manifest = read('bundle.json')
            parts = json.loads(manifest)['files']['shared_detector.bin']['parts']
            packed = b''.join(read('chunks/' + p) for p in parts)
            # SDK reads only the model metadata shared by bundle and unified_bank.
            Path(tmp, 'unified_bank.json').write_bytes(manifest)
            Path(tmp, 'shared_detector.bin').write_bytes(zstd.decompress(packed))
            Path(tmp, 'LICENSE').write_bytes(read('LICENSE'))
            lmfpd.load(tmp)
            Path(tmp).rename(BANK)
    print(lmfpd.load(str(BANK)).built_at, len(json.loads((BANK / 'unified_bank.json').read_bytes())['models']), 'models')


def session(rows):
    sid = os.environ['OPENCODE_SESSION_ID']
    cli = [os.environ.get('OPENCODE_BINARY') or 'opencode']
    if os.name == 'nt':
        port = int(os.environ.get('WIN10_OPENCHAMBER_PORT', '3000'))
        cli.extend(['--server', f'http://127.0.0.1:{port}'])
    raw = subprocess.check_output([*cli, 'api', 'get', f'/api/session/{sid}/message?limit=100'], timeout=30)
    matches = {}
    for msg in json.loads(raw)['data']:
        if msg['type'] != 'assistant':
            continue
        for part in msg['content']:
            if part['type'] != 'text':
                continue
            text = re.sub(r'^\s*\u00a7\d+\u00a7\s*', '', part['text'])
            if re.fullmatch(r'[\d,，\s]+', text):
                prefix = '-'.join(re.findall(r'\d+', text)[:3])
                if prefix in rows:
                    if prefix in matches:
                        sys.exit('Ambiguous reply prefix; use score instead')
                    matches[prefix] = (text, msg['model'])
    if matches.keys() != rows.keys():
        sys.exit('Numeric reply missing from recent session messages; use score')
    models = [m for _, m in matches.values()]
    if any(m != models[0] for m in models):
        sys.exit('Different declared configurations; score separately')
    return [{'text': matches[k][0], 'expected_count': n} for k, n in rows.items()], models[0]


def report(analysis, **details):
    fields = ('decision', 'prediction', 'family_prediction', 'used_outputs', 'probability', 'probability_status', 'probability_scope', 'diagnostics')
    print(json.dumps(dict(bank=VERSION, **details, **{k: analysis[k] for k in fields}, top=analysis['results'][:3]), ensure_ascii=False))
    if not analysis['used_outputs']:
        sys.exit(2)


def main():
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest='cmd', required=True)
    sub.add_parser('setup')
    sub.add_parser('score', help='stdin: JSON array of {text, expected_count}')
    sub.add_parser('session').add_argument('samples', nargs='+', metavar='COUNT:FIRST-SECOND-THIRD')
    live = sub.add_parser('live')
    live.add_argument('url')
    live.add_argument('model')
    live.add_argument('--api', choices=['responses', 'chat_completions', 'messages'], default='responses')
    live.add_argument('--effort', default='')
    for p in (live, sub.add_parser('prompts')):
        p.add_argument('--count', type=int, choices=[1, 2, 3], default=3)
    args = parser.parse_args()
    if args.cmd == 'setup':
        return setup()
    if args.cmd == 'prompts':
        print(json.dumps(lmfpd.generate_challenges(args.count), ensure_ascii=False))
        return
    detector = lmfpd.load(str(BANK))
    if args.cmd == 'live':
        u = urlsplit(args.url)
        if u.scheme != 'https' or not u.hostname or u.username is not None or u.query or u.fragment:
            parser.error('Use a trusted HTTPS base URL without credentials or query')
        key = os.environ.get('FP_API_KEY')
        if not key:
            parser.error('FP_API_KEY required')
        try:
            result = detector.detect(args.url, key, args.model, api=args.api, effort=args.effort, count=args.count, parallel=1)
        except Exception as exc:
            sys.exit(f'Provider request failed: {type(exc).__name__}')
        if result.get('error') or not result.get('analysis'):
            sys.exit('Incomplete provider run; check endpoint, protocol and quota before retrying')
        return report(result['analysis'], host=u.hostname, model=args.model, effort=args.effort, api=args.api)
    config = None
    if args.cmd == 'session':
        rows = {}
        for sample in args.samples:
            count, prefix = sample.split(':', 1)
            if prefix in rows or not re.fullmatch(r'\d+-\d+-\d+', prefix):
                parser.error('Use unique COUNT:FIRST-SECOND-THIRD selectors')
            rows[prefix] = int(count)
        outputs, config = session(rows)
    else:
        outputs = json.load(sys.stdin)
    if not isinstance(outputs, list) or not 1 <= len(outputs) <= 3 or any(
        not isinstance(x, dict) or not isinstance(x.get('text'), str) or
        type(x.get('expected_count')) is not int or x['expected_count'] <= 0 for x in outputs
    ):
        parser.error('Expected 1–3 replies with text and positive expected_count')
    counts = [(x['expected_count'], len(lmfpd.parse_numbers(x['text']))) for x in outputs]
    report(detector.analyze(outputs), declared=config, expected_parsed=counts)


if __name__ == '__main__':
    try:
        main()
    except (ValueError, KeyError, lmfpd.LmfpdError, subprocess.SubprocessError) as exc:
        sys.exit(f'Check input, session access or local setup: {type(exc).__name__}')
