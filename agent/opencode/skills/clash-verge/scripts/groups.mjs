import fs from 'node:fs'
import { join } from 'node:path'
import { check, cli, discover, field } from './core.mjs'

// Verge executes this function again on subscription refresh. Keep it self-contained.
export function main(config, profileName) {
  const name = '自动选择-定制版'
  const groups = config['proxy-groups'] || []
  const auto = groups.find(g => g.name === '自动选择' && g.type === 'url-test')
  const parents = groups.filter(g => g.type === 'select' && (g.proxies || []).includes('自动选择'))
  if (!auto || parents.length !== 1 || groups.some(g => g.name === name)) return config
  const names = (config.proxies || []).map(p => p.name)
  const nodes = (auto.proxies || []).filter(n => names.includes(n) && !/剩余|流量|套餐|到期|官网|网址|http|重置|更新|过期/i.test(n))
  if (!nodes.length || names.includes(name)) return config
  groups.push({ name, type: 'select', proxies: nodes })
  parents[0].proxies.push(name)
  return config
}

export const group = '自动选择-定制版'
const source = `// clash-verge selector v1\n${main.toString().replaceAll('\r\n','\n')}\n`
const template = /^\/\/ Define main function \(script entry\)\s+function main\(config, profileName\)\s*\{\s*return config;\s*\}\s*$/
const read = file => fs.readFileSync(file,'utf8')

export function manage(dir, action, ids) {
  check(['plan','add','remove'].includes(action) && ids.length, 'plan|add|remove 订阅ID ...')
  const index = read(join(dir,'profiles.yaml'))
  const items = index.split(/^- uid: /m).slice(1)
  function item(id, type) {
    const hits = items.filter(s => s.split(/\r?\n/,1)[0] === id)
    check(/^[\w-]+$/.test(id) && hits.length === 1 && field(hits[0],'  type') === type, '订阅或脚本映射异常')
    return hits[0]
  }
  const plans = [...new Set(ids)].map(id => {
    const sub = item(id,'remote'), script = field(sub,'    script')
    check(items.filter(s => s.split(/\r?\n/).includes(`    script: ${script}`)).length === 1, '拒绝改写共享脚本')
    check(field(item(script,'script'),'  file') === `${script}.js`, '脚本路径异常')
    const file = join(dir,'profiles',`${script}.js`), backup = `${file}.selector-original`
    check(fs.realpathSync(file) === file, '拒绝链接路径')
    const old = read(file), installed = old === source
    check(installed || template.test(old), '已有自定义脚本，停止覆盖')
    return { id, file, backup, old, installed }
  })
  for (const {id,file,backup,old,installed} of plans) {
    console.log(JSON.stringify({id,installed,action}))
    if (action === 'plan' || installed === (action === 'add')) continue
    if (!installed && !fs.existsSync(backup)) fs.writeFileSync(backup,old,{flag:'wx'})
    const original = read(backup)
    check(template.test(original) && (installed || original === old) && fs.realpathSync(backup) === backup, '备份异常')
    const tmp = `${file}.${process.pid}.tmp`
    fs.writeFileSync(tmp,installed ? original : source,{flag:'wx'})
    try {
      check(read(file) === old && read(join(dir,'profiles.yaml')) === index,'订阅已改变')
      fs.renameSync(tmp,file)
    } finally { fs.rmSync(tmp,{force:true}) }
  }
}

cli(import.meta.url, async () => manage(discover().dir,process.argv[2],process.argv.slice(3)))
