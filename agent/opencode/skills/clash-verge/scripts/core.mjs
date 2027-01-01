import fs from 'node:fs'
import http from 'node:http'
import tls from 'node:tls'
import { join } from 'node:path'
import { execFileSync } from 'node:child_process'
import { pathToFileURL } from 'node:url'

export function check(ok, message) {
  if (!ok) throw Error(message)
}

export function cli(url, main) {
  if (url === pathToFileURL(process.argv[1]).href) main().catch(e => {
    console.error(e.message)
    process.exitCode = 1
  })
}

export function client(socketPath) {
  return (path, payload) => new Promise((resolve, reject) => {
    const req = http.request({ socketPath, path, method: payload ? 'PUT' : 'GET',
      agent: false, headers: { 'Content-Type': 'application/json' } }, res => {
      let text = ''
      res.on('data', chunk => { text += chunk })
      res.setEncoding('utf8')
      res.on('error', reject)
      res.on('end', () => {
        if (res.statusCode >= 300) return reject(Error(`Mihomo HTTP ${res.statusCode}`))
        try { resolve(text ? JSON.parse(text) : null) } catch { reject(Error('控制接口返回了非 JSON 内容')) }
      })
    })
    const timer = setTimeout(() => req.destroy(Error('控制接口超时')), 15000)
    req.on('close', () => clearTimeout(timer))
    req.on('error', reject)
    req.end(payload ? JSON.stringify(typeof payload === 'string' ? { payload } : payload) : undefined)
  })
}

export function discover() {
  check(process.platform === 'win32', '只支持 Windows')
  const dir = join(process.env.APPDATA, 'io.github.clash-verge-rev.clash-verge-rev')
  const base = '\\\\.\\pipe\\'
  const pipes = fs.readdirSync(base).filter(n => /^verge-mihomo-production-[\da-f]+$/i.test(n))
  check(pipes.length === 1, '未找到唯一的 Verge 生产管道')
  const pipe = base + pipes[0]
  return { dir, pipe, api: client(pipe) }
}

export function field(text, key) {
  const hits = [...text.matchAll(new RegExp(`^${key}: ([^\\r\\n]+)`, 'gm'))]
  check(hits.length === 1, `字段缺失或不唯一：${key.trim()}`)
  return hits[0][1].trim()
}

// Accept only the block layout emitted by Verge. Never deserialize subscription URLs.
export function profile(dir) {
  const index = fs.readFileSync(join(dir, 'profiles.yaml'), 'utf8')
  const current = field(index, 'current')
  const items = index.split(/^- uid: /m).slice(1)
  function item(uid) {
    check(/^[\w-]+$/.test(uid), '订阅 ID 格式未知')
    const rows = items.filter(s => s.split(/\r?\n/, 1)[0] === uid)
    check(rows.length === 1, '订阅或规则记录不唯一')
    return rows[0]
  }
  const active = item(current)
  check(['remote','local'].includes(field(active, '  type')), '订阅类型未知')
  const uid = field(active, '    rules')
  const rules = item(uid)
  check(field(rules, '  type') === 'rules' && field(rules, '  file') === `${uid}.yaml`, '规则文件映射异常')
  const file = join(dir, 'profiles', `${uid}.yaml`)
  check(fs.realpathSync(file) === file, '拒绝链接路径')
  return { current, uid, file, shared: items.filter(s => s.split(/\r?\n/).includes(`    rules: ${uid}`)).length !== 1 }
}

export function hosts(args) {
  const list = [...new Set(args.map(s => s.toLowerCase()))]
  check(list.length && list.every(s => s.length <= 253 && /^[a-z0-9.-]+\.[a-z]{2,63}$/.test(s) &&
    s.split('.').every(p => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(p))), '需要完整 ASCII 域名，勿传 URL、IP、通配符或凭据')
  return list
}

export async function delay(api, host, proxy = 'DIRECT') {
  try {
    const result = await api(`/proxies/${encodeURIComponent(proxy)}/delay?timeout=8000&url=${encodeURIComponent(`https://${host}/`)}`)
    return result.delay > 0 ? result.delay : null
  } catch { return null }
}

export async function route(api, host) {
  const start = Date.now()
  const s = tls.connect({ host, servername: host, port: 443, rejectUnauthorized: true })
  const timer = setTimeout(() => s.destroy(Error('TLS timeout')), 10000)
  try {
    await new Promise((ok, fail) => { s.once('secureConnect', ok); s.on('error', fail) })
    clearTimeout(timer)
    const ms = Date.now() - start
    const matches = (await api('/connections')).connections.filter(({metadata:m}) =>
      m.host === host && +m.sourcePort === s.localPort && +m.destinationPort === 443)
    const c = matches.length === 1 ? matches[0] : null
    return { ms, chains: c?.chains ?? null, rule: c?.rule, payload: c?.rulePayload }
  } catch (e) { return { error: e.code || e.message } }
  finally { clearTimeout(timer); s.destroy() }
}

cli(import.meta.url, async () => {
  const {dir, api} = discover()
  const [version, cfg, rules, proxies] = await Promise.all(['/version','/configs','/rules','/proxies'].map(x => api(x)))
  const raw = fs.readFileSync(join(dir, 'clash-verge.yaml'), 'utf8')
  const processes = execFileSync('pwsh', ['-NoProfile','-Command', 'Get-Process verge-mihomo*,clash-verge | Select-Object Name,Id | ConvertTo-Json -Compress'], {encoding:'utf8'})
  const groups = Object.entries(proxies.proxies).filter(([,p]) => p.now).map(([name,p]) => [name,p.now])
  console.log(JSON.stringify({ processes: JSON.parse(processes), version, ...profile(dir), mode:cfg.mode,
    tun:cfg.tun?.enable, mixedPort:cfg['mixed-port'], generatedDns:raw.match(/^  enhanced-mode: (\S+)/m)?.[1],
    rules:rules.rules.length, groups }, null, 2))
})
