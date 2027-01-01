import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import { join } from 'node:path'
import { hosts } from '../agent/opencode/skills/clash-verge/scripts/core.mjs'
import { run, prepend } from '../agent/opencode/skills/clash-verge/scripts/rules.mjs'

const original = '# rules\r\nprepend: []\r\nappend: []\r\ndelete: []\r\n'
const probe = {
  delay: async () => 123,
  route: async (_, payload) => ({ chains:['DIRECT'], rule:'Domain', payload })
}

function fixture(t) {
  const dir = fs.realpathSync(fs.mkdtempSync(join(os.tmpdir(),'verge-')))
  t.after(() => fs.rmSync(dir,{recursive:true,force:true}))
  const pipe = 'test-production-abc'
  fs.mkdirSync(join(dir,'profiles'))
  const file = join(dir,'profiles','rules1.yaml')
  fs.writeFileSync(file,original)
  fs.writeFileSync(join(dir,'profiles.yaml'),`current: sub1
items:
- uid: sub1
  type: remote
  option:
    rules: rules1
- uid: rules1
  type: rules
  file: rules1.yaml
`)
  fs.writeFileSync(join(dir,'clash-verge.yaml'),`mode: rule
mixed-port: 7897
allow-lan: false
log-level: warning
ipv6: true
tun:
  enable: true
external-controller-pipe: test-sidecar-release-abc
rules:
- MATCH,Proxy
`)
  const state = { lines:['MATCH,Proxy'], writes:0, timeout:false }
  const api = async (path, payload) => {
    if (path === '/configs') return {mode:'rule',tun:{enable:true},'mixed-port':7897,'allow-lan':false,ipv6:true,'log-level':'warning'}
    if (path === '/rules') return { rules:state.lines.map(line => {
      const [type,value,target] = line.split(',')
      return {type,payload:target ? value : '',proxy:target || value}
    }) }
    assert.equal(path,'/configs?force=false')
    assert.ok(payload.includes('external-controller-pipe: '+pipe))
    state.lines = payload.split('rules:\n')[1].trimEnd().split('\n').map(l => l.slice(2))
    state.writes++
    if (state.timeout && state.writes === 1) throw Error('timeout')
  }
  return {state,file,read:()=>fs.readFileSync(file,'utf8'), call:(args,p=probe)=>run({dir,pipe,api},args,p)}
}

test('reject malformed hosts and preserve Verge block formatting', () => {
  for (const h of ['*','https://x.example','example.org,DIRECT','../file','127.0.0.1','a.example\n']) assert.throws(()=>hosts([h]))
  assert.equal(prepend('prepend:\n- OLD\n',['NEW']),"prepend:\n- 'NEW'\n- OLD\n")
  assert.throws(()=>prepend('prepend: [OLD]', ['NEW']))
})

test('preview, multiple hot loads, deduplication and LIFO rollback', async t => {
  const {call,read,state} = fixture(t)
  const plan = await call(['plan','Example.org','example.org'])
  assert.deepEqual(plan.added,['example.org'])
  assert.equal(read(),original)
  assert.equal(state.writes,0)
  const first = await call(['apply','sub1','example.org'])
  assert.equal(read(),original.replace('prepend: []',"prepend:\r\n  - 'DOMAIN,example.org,DIRECT'"))
  assert.equal((await call(['apply','sub1','example.org'])).written,false)
  const second = await call(['apply','sub1','example.net'])
  await assert.rejects(call(['rollback','sub1',first.backup]),/不符/)
  for (const row of [second,first]) await call(['rollback','sub1',row.backup])
  assert.equal(read(),original)
  assert.deepEqual(state.lines,['MATCH,Proxy'])
})

test('subscription change, failed direct test and runtime drift stop before writing', async t => {
  const {call,read,state} = fixture(t)
  await assert.rejects(call(['apply','sub2','example.org']),/已变化/)
  await assert.rejects(call(['apply','sub1','example.org'],{...probe,delay:async()=>null}),/直连失败/)
  state.lines = ['MATCH,DIRECT']
  await assert.rejects(call(['apply','sub1','example.org']),/不一致/)
  assert.equal(state.writes,0)
  assert.equal(read(),original)
})

for (const timeout of [true,false]) test(timeout ? 'PUT timed out after commit' : 'wrong route after reload',async t => {
  const {call,read,state} = fixture(t)
  state.timeout = timeout
  await assert.rejects(call(['apply','sub1','example.org'],{...probe,route:async()=>({chains:['Proxy']})}),/已恢复原规则/)
  assert.equal(state.writes,2)
  assert.equal(read(),original)
  assert.deepEqual(state.lines,['MATCH,Proxy'])
})
