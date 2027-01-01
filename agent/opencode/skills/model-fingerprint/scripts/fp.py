"""Local Dubias scoring; auto samples through OpenCode, live contacts a provider."""
import argparse
import base64
import hashlib
import io
from itertools import combinations
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.request
from urllib.parse import urlsplit

import lmfpd

VERSION = '0.0.1798712267501'
SRI = 'KyeFnGjz011DPlNiO+g7HacFzUWxHDmAnkxAIgE2LqfiMMCelauDZxW8L9vJJb5dhMfX6Blo5akORKBB6bzyvQ=='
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


GENERATE = '/api/experimental/generate/text'
LOOKUP_ERRORS = ('ModelNotFoundError', 'ProviderNotFoundError', 'LocationNotFoundError')


def api(path, payload=None, *, retry_lookup=False):
    cmd = ['opencode']
    if sys.platform == 'win32':
        port = os.environ.get('OPENCHAMBER_PORT') or '3000'
        if not port.isdecimal() or not 1 <= int(port) <= 65535:
            sys.exit('Invalid OPENCHAMBER_PORT')
        cmd = [os.environ.get('OPENCODE_BINARY') or 'opencode.exe',
               '--server', f'http://127.0.0.1:{port}']
    cmd.extend(['api', 'get' if payload is None else 'post', path])
    if path == '/api/model':
        # Stateless generation uses the base location, not the CLI's default project.
        root = Path(os.environ.get('XDG_CONFIG_HOME') or Path.home() / '.config')
        directory = (root / 'opencode').absolute()
        cmd.extend(['--header', f'x-opencode-directory:{directory}'])
    if payload is not None:
        cmd.extend(['--data', json.dumps(payload, ensure_ascii=False)])
    try:
        raw = subprocess.check_output(cmd, stderr=subprocess.PIPE, timeout=30 if payload is None else 180)
        result = json.loads(raw)
        if path == '/openapi.json':
            return result.get('data', result)
        if path == '/api/model':
            actual = result.get('location', {}).get('directory')
            if actual and Path(actual).resolve() != directory.resolve():
                sys.exit('OpenCode model lookup used a different location; check server and XDG_CONFIG_HOME')
        return result['data']
    except subprocess.CalledProcessError as exc:
        # CLI emits the structured error on stdout and HTTP status on stderr.
        status = re.search(rb'(?m)^HTTP ([45]\d\d)\b', exc.stderr or b'')
        try:
            body = json.loads(exc.output or b'{}')
        except ValueError:
            body = None
        tag = body.get('_tag') if isinstance(body, dict) else None
        if tag not in (*LOOKUP_ERRORS, 'InvalidRequestError', 'UnauthorizedError',
                       'UnsupportedModelError', 'ProviderRequestError', 'ServiceUnavailableError'):
            tag = 'UnknownError'
        code = status[1].decode() if status else None
        if sys.platform == 'win32' and path == '/openapi.json' and code == '404':
            # OpenChamber proxies /api/* but may not expose the root schema.
            print('OpenChamber: /openapi.json unavailable; generation support unverified', file=sys.stderr)
            return None
        detail = f'HTTP {code} {tag}' if code else f'CLI exit {exc.returncode} {tag}'
        if retry_lookup and path == GENERATE and code == '404' and tag in LOOKUP_ERRORS:
            print(f'{detail}: rechecking model and retrying same probe once', file=sys.stderr)
            time.sleep(1)
            model = payload['model']
            ref = f"{model['providerID']}/{model['id']}#{model.get('variant', '')}".rstrip('#')
            target(ref)
            return api(path, payload)
        raise SystemExit(f'OpenCode {path}: {detail}') from None
    except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError) as exc:
        # Provider error bodies can contain credentials or request details.
        raise SystemExit(f'OpenCode {path}: {type(exc).__name__}') from None


def target(model):
    if model:
        provider, _, name = model.partition('/')
        name, _, variant = name.partition('#')
        config = {'providerID': provider, 'id': name}
        if variant:
            config['variant'] = variant
        if not provider or not name or model.endswith('#'):
            sys.exit('Expected provider/model or provider/model#variant')
    else:
        sid = os.environ.get('OPENCODE_SESSION_ID')
        if not sid:
            sys.exit('No current session; specify --model provider/model')
        config = api(f'/api/session/{sid}').get('model')
        if not config:
            sys.exit('No selected model; specify --model provider/model')
    for item in api('/api/model'):
        if (item['providerID'], item['id']) == (config['providerID'], config['id']):
            variants = {v['id'] for v in item.get('variants', [])}
            if config.get('variant') == 'default' and 'default' not in variants:
                config.pop('variant')
            if config.get('variant') and config['variant'] not in variants:
                sys.exit('Variant unavailable; check /api/model')
            return config
    sys.exit('Model unavailable in OpenCode base configuration; project-only models cannot use stateless generation')


def sample_opencode(config, count):
    outputs = []
    for probe in lmfpd.generate_challenges(count):
        try:
            data = api(GENERATE, {'model': config, 'prompt': probe['prompt']}, retry_lookup=True)
            text = data.get('text') if isinstance(data, dict) else None
            if not isinstance(text, str) or not text.strip():
                sys.exit('Empty or invalid generation response')
        except SystemExit as exc:
            sys.exit(f'{exc}; stopped at probe {len(outputs)+1}/{count}, no further requests; usage may be billed')
        outputs.append({'text': text, 'expected_count': probe['expected_count']})
    return outputs


def session(rows):
    sid = os.environ['OPENCODE_SESSION_ID']
    matches = {}
    for msg in api(f'/api/session/{sid}/message?limit=100'):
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


def prefix_edits(a, b):
    """Dubias replay check: ignore the unmatched tail of either sequence."""
    prev = list(range(len(b) + 1))
    best = prev[-1]
    for i, x in enumerate(a, 1):
        row = [i]
        for j, y in enumerate(b, 1):
            row.append(min(prev[j]+1, row[-1]+1, prev[j-1]+(x != y)))
        best = min(best, row[-1])
        prev = row
    return min(best, min(prev))


def report(analysis, outputs, **details):
    counts, raw_counts, valid, replay = [], [], {}, []
    for i, (x, diag) in enumerate(zip(outputs, analysis['diagnostics'], strict=True), 1):
        parsed = lmfpd.parse_numbers(x['text'])
        counts.append((x['expected_count'], len(parsed)))
        numbers = re.findall(r'[+-]?\d+', x['text'])
        raw_counts.append(dict(total=len(numbers), out_of_range=sum(
            not 1 <= int(n) <= 355 for n in numbers)))
        if diag['accepted']:
            valid[i] = parsed[:x['expected_count']]
    for (i, a), (j, b) in combinations(valid.items(), 2):
        n = min(len(a), len(b))
        if n >= 80 and (edits := prefix_edits(a, b)) <= n // 50:
            replay.append(dict(pair=[i, j], edits=edits))
    abnormal = [i for i, seq in valid.items() if seq and min(seq) >= 200]
    if abnormal or any(r['edits'] == 0 for r in replay):
        analysis = dict(analysis, probability=None, probability_status='unavailable',
                        probability_scope=None, results=[dict(r, probability=None) for r in analysis['results']])
    warnings = dict(within_round_replay=replay, anomalous_samples=abnormal,
                    low_confidence=analysis['probability'] is not None and analysis['probability'] < .75)
    declared = details.get('declared')
    if declared:
        bank = json.loads((BANK / 'unified_bank.json').read_bytes())
        details['exact_id_in_bank'] = any(m['id'] == declared['id'] for m in bank['models'])
    fields = ('decision', 'prediction', 'family_prediction', 'used_outputs', 'probability', 'probability_status', 'probability_scope', 'diagnostics')
    result = dict(bank=VERSION, **details, expected_parsed=counts, raw_counts=raw_counts,
                  warnings=warnings, **{k: analysis[k] for k in fields}, top=analysis['results'][:3])
    print(json.dumps(result, ensure_ascii=False), flush=True)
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
    auto = sub.add_parser('auto', help='Sample via OpenCode (may incur charges)')
    auto.add_argument('--model', help='provider/model[#variant]; defaults to current session')
    auto.add_argument('--dry-run', action='store_true', help='Validate target without generation')
    auto.add_argument('--rounds', type=int, choices=[1, 2, 3], default=1)
    for p in (auto, live, sub.add_parser('prompts')):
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
        outputs = [dict(text=s['raw_text'], expected_count=s['expected_count']) for s in result['samples']]
        return report(result['analysis'], outputs, host=u.hostname, model=args.model, effort=args.effort, api=args.api)
    config = None
    if args.cmd == 'auto':
        schema = api('/openapi.json')
        if schema is not None and 'post' not in schema.get('paths', {}).get(GENERATE, {}):
            sys.exit(f'OpenCode server does not advertise POST {GENERATE}; no probes sent')
        config = target(args.model)
        if args.dry_run:
            print(json.dumps(dict(bank=VERSION, declared=config, planned=args.count*args.rounds, sent=0)))
            return
        for index in range(1, args.rounds + 1):
            print(f'Round {index}/{args.rounds}: {args.count} probes, {config}', file=sys.stderr)
            outputs = sample_opencode(config, args.count)
            report(detector.analyze(outputs), outputs, declared=config, round=index, rounds=args.rounds)
        return
    elif args.cmd == 'session':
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
    report(detector.analyze(outputs), outputs, declared=config)


if __name__ == '__main__':
    try:
        main()
    except (ValueError, KeyError, lmfpd.LmfpdError, subprocess.SubprocessError) as exc:
        sys.exit(f'Check input, session access or local setup: {type(exc).__name__}')
