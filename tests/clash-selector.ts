import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import { join } from 'node:path'
import { main, group, manage } from '../agent/opencode/skills/clash-verge/scripts/groups.mjs'

test('refresh preserves choices and filters informational entries',()=>{
  const parent = {name:'P',type:'select',proxies:['自动选择','故障转移']}
  const auto = {name:'自动选择',type:'url-test',proxies:['剩余流量','B','A','unknown']}
  const config = {'proxy-groups':[parent,auto],proxies:['A','B','剩余流量'].map(name=>({name}))}
  main(main(config))
  assert.deepEqual(parent.proxies,['自动选择','故障转移',group])
  assert.deepEqual(config['proxy-groups'][2].proxies,['B','A'])
})

test('persist and restore only pristine Verge script',t=>{
  const dir = fs.realpathSync(fs.mkdtempSync(join(os.tmpdir(),'selector-')))
  t.after(()=>fs.rmSync(dir,{recursive:true,force:true}))
  fs.mkdirSync(join(dir,'profiles'))
  fs.writeFileSync(join(dir,'profiles.yaml'),`current: test
- uid: test
  type: remote
    script: s
- uid: s
  type: script
  file: s.js
`)
  const file = join(dir,'profiles','s.js')
  const original = '// Define main function (script entry)\nfunction main(config, profileName) { return config; }\n'
  fs.writeFileSync(file,original)
  manage(dir,'add',['test']); manage(dir,'add',['test'])
  assert.ok(fs.readFileSync(file,'utf8').includes(group))
  manage(dir,'remove',['test'])
  assert.equal(fs.readFileSync(file,'utf8'),original)
  fs.writeFileSync(file,'custom')
  assert.throws(()=>manage(dir,'add',['test']))
})
