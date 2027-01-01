import assert from 'node:assert/strict';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { registerHooks } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

// The real SDK is supplied by OpenCode (covered separately by opencode_smoke.py).
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier === '@opencode/plugin') return {
      shortCircuit: true, url: 'data:text/javascript,export const Plugin={define:x=>x}',
    };
    return next(specifier, context);
  },
});

test('local tools distinguish unavailable resources from empty searches', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'local-tools-'));
  const token = join(dir, 'dummy');
  const previous = process.env.MEMORY_TOOL_TOKEN_PATH;
  process.env.MEMORY_TOOL_TOKEN_PATH = token;
  t.after(() => {
    hooks.deregister();
    if (previous === undefined) delete process.env.MEMORY_TOOL_TOKEN_PATH;
    else process.env.MEMORY_TOOL_TOKEN_PATH = previous;
    rmSync(dir, {recursive: true, force: true});
  });
  const tools = new Map();
  for (const name of ['codegraph', 'personal-knowledge-memory']) {
    const plugin = await import(`../agent/opencode/plugins/${name}/index.ts`);
    await plugin.default.setup({
      location: {directory: dir}, command: {transform() {}},
      tool: {transform: fn => fn({add: tool => tools.set(tool.name, tool.execute)})},
    });
  }
  const graph = await tools.get('codegraph_explore')({query: 'example'});
  assert.match(graph.content, /没有 CodeGraph 索引/);
  const search = () => tools.get('memory_search')({query: 'example'}, {sessionID: 'test'});
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response('{}', {status: 404}));
  await assert.rejects(search, /凭据/);
  writeFileSync(token, 'dummy');
  await assert.rejects(search, /HTTP 404/);
  fetch.mock.mockImplementationOnce(async () => { throw new Error('offline'); });
  await assert.rejects(search, /无法连接/);
  fetch.mock.mockImplementationOnce(async () => Response.json({results: [], count: 0}));
  assert.deepEqual(JSON.parse((await search()).content), {results: [], count: 0});
  const doc = {document_id: 'doc', record_type: 'document', version: 2, section: 'test'};
  const pending = {pending: true, sources: ['keep']};
  fetch.mock.mockImplementationOnce(async () => Response.json({results: [{...doc, sources: ['detail']}, pending]},
    {headers: {'x-memory-notice': 'read+notice'}}));
  assert.deepEqual(JSON.parse((await search()).content), {notice: 'read notice', result: {results: [doc, pending]}});
});
