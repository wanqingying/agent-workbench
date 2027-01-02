import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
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
  const commands = new Map();
  const sessionHooks = new Map();
  const messages: string[] = [];
  const dataDir = process.env.MEMORY_DATA_DIR;
  process.env.MEMORY_DATA_DIR = dir;
  t.after(() => {
    if (dataDir === undefined) delete process.env.MEMORY_DATA_DIR;
    else process.env.MEMORY_DATA_DIR = dataDir;
  });
  for (const name of ['codegraph', 'personal-knowledge-memory']) {
    const plugin = await import(`../agent/opencode/plugins/${name}/index.ts`);
    await plugin.default.setup({
      location: {directory: dir},
      command: {transform: fn => fn({add: command => commands.set(command.name, command.execute)})},
      session: {hook: (key,fn) => sessionHooks.set(key,fn), synthetic: ({text}) => messages.push(text)},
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
  const tags = {tags: [{tag: '动画', count: 2}], next_offset: 1};
  fetch.mock.mockImplementationOnce(async (url, options) => {
    assert.equal(new URL(url).pathname, '/api/tools/memory_tags');
    assert.equal(options.headers['x-memory-source-session-id'], 'test');
    assert.deepEqual(JSON.parse(options.body), {related_to: 'Godot', limit: 1});
    return Response.json(tags);
  });
  assert.deepEqual(JSON.parse((await tools.get('memory_tags')({related_to: 'Godot', limit: 1}, {sessionID: 'test'})).content), tags);
  const doc = {document_id: 'doc', record_type: 'document', version: 2, section: 'test'};
  const pending = {pending: true, sources: ['keep']};
  fetch.mock.mockImplementationOnce(async () => Response.json({results: [{...doc, sources: ['detail']}, pending]},
    {headers: {'x-memory-notice': 'read+notice'}}));
  assert.deepEqual(JSON.parse((await search()).content), {notice: 'read notice', result: {results: [doc, pending]}});

  await t.test('admin skill and capability follow the command session and expire without a timer', async t => {
    mkdirSync(join(dir,'config'));
    writeFileSync(join(dir,'config','admin-token'),'command-only');
    const command = (text: string) => commands.get('memory')({sessionID:'a', prompt:{text}});
    const edit = (sessionID: string) => tools.get('memory_admin')({action:'status'}, {sessionID,messageID:'msg'});
    const loaded = async (sessionID: string) => {
      const request = {sessionID,system:[],tools:{memory_admin:{}}};
      await sessionHooks.get('context')(request);
      assert.equal('memory_admin' in request.tools, request.system.length === 1);
      return JSON.stringify(request.system).includes('个人知识库管理员');
    };
    t.mock.timers.enable({apis:['Date'],now:Date.now()});
    fetch.mock.mockImplementation(async (url, options) => {
      assert.equal(options.headers['x-memory-source-session-id'],'a');
      const control = url.pathname.endsWith('/control');
      assert.equal(options.headers.authorization,control?'Bearer command-only':'Bearer temporary');
      return Response.json(control?{token:'temporary',until:new Date(Date.now()+1800000).toISOString()}:{ok:true});
    });
    assert.equal(await loaded('a'),false);
    await command('admin typo');
    await assert.rejects(edit('a'),/未开启/);
    await command('admin');
    assert.equal(await loaded('a'),true);
    assert.equal(await loaded('b'),false);
    await assert.rejects(edit('b'),/未开启/);
    assert.equal((await edit('a')).content,'{"ok":true}');
    fetch.mock.mockImplementationOnce(async () => { throw new Error('timeout'); });
    await command('admin status');
    assert.match(messages.at(-1), /暂时无法核验/);
    fetch.mock.mockImplementationOnce(async () => new Response('', {status:503}));
    assert.equal(await loaded('a'), false);
    await assert.rejects(edit('a'), /核验/);
    assert.equal(await loaded('a'), true);
    await command('admin status');
    fetch.mock.mockImplementationOnce(async () => new Response('', {status:403}));
    assert.equal(await loaded('a'), false);
    assert.equal(await loaded('a'), false);
    await command('admin');
    t.mock.timers.tick(1800000);
    assert.equal(await loaded('a'),false);
    await assert.rejects(edit('a'),/过期/);
    await command('/memory admin');
    await command('admin off');
    await assert.rejects(edit('a'),/未开启/);
    assert.doesNotMatch(messages.join(''),/temporary|command-only/);
  });
});
