import assert from 'node:assert/strict';
import test from 'node:test';
import { reduceAfter, updateGuidance } from './context-reduce.ts';

test('only positive Magic Context receipts dispatch a command', async () => {
  let calls = 0;
  const flush = async () => { calls++; };
  for (const content of [
    'Error: Unknown tag(s) 1 tag stamped.', 'Nothing stamped: ctx_reduce calls are cleaned up automatically.',
    'Skipped: provider framing', '0 tags stamped.', [], undefined,
  ]) {
    const result = { content };
    await reduceAfter(result, flush);
    assert.deepEqual(result, { content });
  }
  assert.equal(calls, 0);
  const result = { content: [{ type: 'text', text: '2 tags stamped. Skipped: framing.' }] };
  await reduceAfter(result, flush);
  assert.equal(calls, 1);
  assert.match(result.content[0].text, /Skipped: framing\. Requested immediate cleanup/);
});

test('ambiguous command failure preserves the receipt without retrying or leaking errors', async () => {
  let calls = 0;
  const result = { content: '1 tag stamped.' };
  await reduceAfter(result, async () => { calls++; throw new Error('private'); });
  assert.equal(calls, 1);
  assert.match(result.content, /^1 tag stamped\. Immediate cleanup unconfirmed/);
  assert.doesNotMatch(result.content, /private/);
});

test('full and light instructions change only with the tool available', () => {
  for (const [location, verb] of [['on the desk ', ':'], ['', ':'], ['', ' with']]) {
    const text = `Before. When an item no longer needs to stay ${location}for the work ahead, stamp it${verb} `
      + '`ctx_reduce` with its tag. Stamp at most once per turn, at the end.\nKeep this.';
    const system = [{ text }, { text: 'Unrelated.' }];
    updateGuidance({ system, tools: {} });
    assert.equal(system[0].text, text);
    const tools = { ctx_reduce: { description: 'old' } };
    updateGuidance({ system, tools });
    assert.match(system[0].text, /^Before\. Use `ctx_reduce`.*\nKeep this\.$/);
    assert.equal(system[1].text, 'Unrelated.');
    assert.match(tools.ctx_reduce.description, /prompt cache/);
  }
});
