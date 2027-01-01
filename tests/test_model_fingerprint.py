"""Offline: run with the model-fingerprint venv after fp.sh setup."""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] /
                       'opencode-config/opencode/skills/model-fingerprint/scripts'))
import fp


class FingerprintTest(unittest.TestCase):
    def setUp(self):
        self.model = dict(providerID='test', id='mock', variant='medium')
        self.requests = []

    def cli(self, cmd, **kwargs):
        if cmd[3] == '/openapi.json':
            return json.dumps({'paths': {fp.GENERATE: {'post': {}}}})
        if cmd[3] == '/api/session/ses_test':
            data = {'model': self.model}
        elif cmd[3] == '/api/model':
            self.assertEqual(cmd[4], '--header')
            self.assertTrue(cmd[5].startswith('x-opencode-directory:'))
            data = [dict(self.model, variants=[{'id': 'medium'}])]
        else:
            self.assertEqual(cmd[2:5], ['post', '/api/experimental/generate/text', '--data'])
            payload = json.loads(cmd[5])
            self.assertEqual(set(payload), {'prompt', 'model'})
            self.assertEqual(payload['model'], self.model)
            self.requests.append(payload['prompt'])
            # Deliberately identical synthetic fixture to exercise replay suppression.
            data = {'text': '359 ' + '1 355 48 274 ' * 85}
        return json.dumps({'data': data})

    def invoke(self, *args):
        buf = io.StringIO()
        with patch.dict(os.environ, OPENCODE_SESSION_ID='ses_test'), \
                patch.object(sys, 'argv', ['fp.py', 'auto', *args]), \
                patch.object(subprocess, 'check_output', side_effect=self.cli), \
                contextlib.redirect_stdout(buf):
            fp.main()
        return [json.loads(line) for line in buf.getvalue().splitlines()]

    def test_independent_prompts_and_replay(self):
        results = self.invoke('--rounds', '2')
        self.assertEqual(len(set(self.requests)), 6)
        self.assertEqual([r['round'] for r in results], [1, 2])
        for r in results:
            self.assertEqual(r['raw_counts'][0], {'total': 341, 'out_of_range': 1})
            self.assertEqual(len(r['warnings']['within_round_replay']), 3)
            self.assertIsNone(r['probability'])
            self.assertTrue(all(x['probability'] is None for x in r['top']))

    def test_preflight(self):
        self.assertEqual(self.invoke('--dry-run', '--rounds', '3')[0]['planned'], 9)
        with self.assertRaises(SystemExit):
            self.invoke('--model', 'test/mock#unknown')
        self.assertFalse(self.requests)

    def test_failure_stops(self):
        original = self.cli

        def fail_second(cmd, **kwargs):
            if len(self.requests) == 1:
                raise subprocess.TimeoutExpired(cmd, 180)
            return original(cmd, **kwargs)

        with patch.object(self, 'cli', side_effect=fail_second) as mock:
            with self.assertRaisesRegex(SystemExit, 'probe 2/3'):
                self.invoke('--rounds', '3')
            self.assertEqual(mock.call_count, 5)

    def test_missing_generation_api(self):
        with patch.object(self, 'cli', return_value='{"paths":{}}') as mock:
            with self.assertRaisesRegex(SystemExit, 'no probes sent'):
                self.invoke()
            self.assertEqual(mock.call_count, 1)

    def test_base_location_and_explicit_model(self):
        with patch.dict(os.environ, XDG_CONFIG_HOME='/tmp/config with spaces'), \
                patch.object(self, 'cli', wraps=self.cli) as mock:
            result, = self.invoke('--model', 'test/mock', '--dry-run')
            self.assertEqual(result['declared'], {'providerID': 'test', 'id': 'mock'})
            self.assertEqual(mock.call_args.args[0][-1], 'x-opencode-directory:/tmp/config with spaces/opencode')
            self.assertEqual(mock.call_count, 2)

    def test_near_replay(self):
        self.assertEqual(fp.prefix_edits([1, 3, 8, 9], [1, 2, 3, 8, 9, 10]), 1)

    def simulate_error(self, tag, status, persistent=False):
        original = self.cli
        attempts = []

        def cli(cmd, **kwargs):
            if cmd[2] == 'post':
                attempts.append(cmd)
                if persistent or len(attempts) == 1:
                    raise subprocess.CalledProcessError(
                        1, cmd, output=json.dumps({'_tag': tag, 'message': 'PRIVATE'}).encode(),
                        stderr=f'HTTP {status} Error\n'.encode())
            return original(cmd, **kwargs)

        self.cli = cli
        return attempts

    def test_cold_lookup_reuses_probe(self):
        attempts = self.simulate_error('ModelNotFoundError', 404)
        result, = self.invoke()
        self.assertEqual(attempts[0], attempts[1])
        self.assertEqual(len(attempts), 4)
        self.assertEqual(result['used_outputs'], 3)

    def test_persistent_lookup_stops_and_redacts(self):
        attempts = self.simulate_error('ProviderNotFoundError', 404, True)
        with self.assertRaisesRegex(SystemExit, 'HTTP 404 ProviderNotFoundError.*probe 1/3') as err:
            self.invoke()
        self.assertNotIn('PRIVATE', str(err.exception))
        self.assertEqual(len(attempts), 2)

    def test_provider_error_never_retried(self):
        attempts = self.simulate_error('ProviderRequestError', 502)
        with self.assertRaisesRegex(SystemExit, 'HTTP 502 ProviderRequestError'):
            self.invoke()
        self.assertEqual(len(attempts), 1)


if __name__ == '__main__':
    unittest.main()
