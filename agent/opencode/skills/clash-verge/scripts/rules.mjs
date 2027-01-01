import fs from 'node:fs'
import { join } from 'node:path'
import { randomUUID } from 'node:crypto'
import { check, cli, discover, profile, field, hosts, delay, route } from './core.mjs'

const read = path => fs.readFileSync(path, 'utf8')
const direct = h => `DOMAIN,${h},DIRECT`
const equal = (a,b) => JSON.stringify(a) === JSON.stringify(b)

export function prepend(text, additions) {
  const header = /^prepend:(?: \[\])?\r?$/gm
  check(text.match(header)?.length === 1 && text.match(/^prepend:/gm)?.length === 1, '不支持此增强模板')
  const eol = text.includes('\r\n') ? '\r\n' : '\n'
  const indent = /^prepend:\r?\n- /m.test(text) ? '' : '  '
  return text.replace(header, ['prepend:', ...additions.map(r => `${indent}- '${r}'`)].join(eol) + (eol === '\r\n' ? '\r' : ''))
}

function signature(line) {
  const [type, value, target, flag, extra] = line.split(',')
  check(/^(DOMAIN(-KEYWORD|-SUFFIX)?|GEOIP|IP-CIDR6?|MATCH)$/.test(type) && !extra &&
    (type === 'MATCH' ? value && !target : target && (!flag || flag === 'no-resolve')), '遇到不支持的规则格式，停止热加载')
  return [type.replaceAll('-','').replace('CIDR6','CIDR').toLowerCase(), type === 'MATCH' ? '' : value.toLowerCase(), target || value]
}

async function live(api) {
  return (await api('/rules')).rules.map(r => {
    check(!r.extra?.disabled, '存在临时禁用规则')
    return [r.type.toLowerCase(), r.payload.toLowerCase(), r.proxy]
  })
}

async function settings(api) {
  const c = await api('/configs')
  return { mode:c.mode, tun:c.tun?.enable, 'mixed-port':c['mixed-port'], 'allow-lan':c['allow-lan'],
    ipv6:c.ipv6, 'log-level':c['log-level'] }
}

async function snapshot({dir, pipe, api}) {
  const p = profile(dir)
  check(!p.shared, '多个订阅共用规则文件')
  const text = read(p.file)
  const raw = read(join(dir, 'clash-verge.yaml'))
  const cfg = await settings(api)
  check(cfg.mode === 'rule' && cfg.tun === true, '需要已经启用规则模式和 TUN')
  for (const [key, value] of Object.entries(cfg)) {
    const source = key === 'tun' ? field(raw.split(/^tun:\r?$/m)[1]?.split(/^\S/m)[0] ?? '', '  enable') : field(raw,key)
    check(source === String(value), `运行设置与生成文件不一致：${key}`)
  }
  const oldPipe = field(raw, 'external-controller-pipe')
  check(oldPipe.replace('sidecar-release-', 'production-') === pipe, '控制管道不匹配')
  const parts = raw.replace(/^external-controller-pipe: .+$/m, () => `external-controller-pipe: ${pipe}`).split(/^rules:\r?\n/m)
  check(parts.length === 2, '生成文件缺少唯一规则段')
  const lines = parts[1].trimEnd().split(/\r?\n/).map(l => {
    check(l.startsWith('- '), '仅支持末尾的简单规则列表')
    return l.slice(2)
  })
  const running = await live(api)
  // A previous hot load can leave a DIRECT prefix absent from Verge's generated cache.
  const count = running.length - lines.length
  check(count >= 0 && equal(running.slice(count),lines.map(signature)), '运行规则与缓存不一致')
  const prefix = running.slice(0,count).map(([type,h,target]) => {
    check(type === 'domain' && target === 'DIRECT', '未知运行规则')
    return direct(hosts([h])[0])
  })
  if (prefix.length) {
    const rows = text.split(/^prepend:\r?\n/m)[1]?.split(/\r?\n/) ?? []
    check(prefix.every((r,i) => rows[i]?.trim() === `- '${r}'`), '前置规则与订阅不一致')
  }
  return { ...p, text, cfg, head:parts[0], lines:[...prefix,...lines] }
}

function replace(file, expected, next) {
  const tmp = `${file}.${randomUUID()}.tmp`
  fs.writeFileSync(tmp,next,{flag:'wx'})
  try {
    check(read(file) === expected, '规则文件已被其他程序修改')
    fs.renameSync(tmp,file)
  } finally { fs.rmSync(tmp,{force:true}) }
}

async function reload(ctx, before, lines) {
  const payload = before.head + 'rules:\n' + lines.map(l => `- ${l}\n`).join('')
  await ctx.api('/configs?force=false', payload)
  check(equal(await live(ctx.api),lines.map(signature)) && equal(await settings(ctx.api),before.cfg), '热加载验收失败')
}

export async function run(ctx, args, probe = {delay,route}) {
  const [action, ...values] = args
  check(['plan','apply','rollback'].includes(action), '用法：plan 域名… | apply 当前订阅ID 域名… | rollback 当前订阅ID 备份ID')
  const old = await snapshot(ctx)
  if (action !== 'plan') check(values.shift() === old.current, '当前订阅已变化')
  const folder = join(ctx.dir,'skill-rule-backups')
  let lines, text, added = []
  if (action === 'rollback') {
    check(values.length === 1 && /^[a-f0-9-]{36}$/.test(values[0]), '需要备份 ID')
    const b = JSON.parse(read(join(folder,values[0]+'.json')))
    check(b.action === 'apply', '仅可撤回添加规则操作')
    added = hosts(b.added)
    check(old.current === b.current && old.uid === b.uid && old.text === prepend(b.before,added.map(direct)) &&
      equal(old.lines.slice(0,added.length),added.map(direct)), '备份与当前订阅或规则不符')
    lines = old.lines.slice(added.length)
    text = b.before
  } else {
    for (const h of hosts(values)) {
      const exact = old.lines.filter(l => l.toLowerCase().startsWith(`domain,${h},`))
      if (exact.length === 1 && exact[0] === direct(h)) continue
      check(!exact.length && !old.text.toLowerCase().includes(`domain,${h},`), `已有冲突或未加载规则：${h}`)
      added.push(h)
    }
    lines = [...added.map(direct),...old.lines]
    text = prepend(old.text,added.map(direct))
    if (action === 'plan' || !added.length) return {current:old.current, added, written:false}
    for (const h of added) for (let i=0;i<3;i++) check(await probe.delay(ctx.api,h), `直连失败：${h}，整批未写入`)
  }
  check(equal(old, await snapshot(ctx)), '预检期间配置已变')
  fs.mkdirSync(folder,{recursive:true})
  const backup = randomUUID()
  fs.writeFileSync(join(folder,backup+'.json'),JSON.stringify({current:old.current,uid:old.uid,before:old.text,added,action}),{flag:'wx'})
  replace(old.file,old.text,text)
  try {
    check(profile(ctx.dir).current === old.current, '订阅切换')
    await reload(ctx,old,lines)
    if (action === 'apply') for (const host of added) {
      const r = await probe.route(ctx.api,host)
      check(equal(r.chains,['DIRECT']) && r.rule === 'Domain' && r.payload === host, `新连接未确认直连：${host}`)
    }
    check(read(old.file) === text && profile(ctx.dir).current === old.current, '验收期间配置已变')
    return {action, current:old.current, domains:added, backup, written:true}
  } catch (e) {
    try {
      replace(old.file,text,old.text)
      const active = profile(ctx.dir)
      check(active.current === old.current && active.file === old.file, '订阅已切换')
      const now = await live(ctx.api)
      if (!equal(now,old.lines.map(signature))) {
        check(equal(now,lines.map(signature)), '运行规则已被外部修改')
        await reload(ctx,old,old.lines)
      }
      check(equal(await settings(ctx.api),old.cfg), '设置漂移')
    } catch { throw Error(`${e.message}；恢复状态未知，请核查备份 ${backup}`) }
    throw Error(`${e.message}；已恢复原规则，备份 ${backup}`)
  }
}

cli(import.meta.url, async () => console.log(JSON.stringify(await run(discover(),process.argv.slice(2)))))
