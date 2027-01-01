import { cli, discover, hosts, delay, route, check } from './core.mjs'

cli(import.meta.url, async () => {
  const {api} = discover()
  const args = process.argv.slice(2)
  const proxy = args[0] === '--proxy' ? args.splice(0,2)[1] : null
  if (proxy) check(Object.hasOwn((await api('/proxies')).proxies, proxy), '未知节点或策略组')
  for (const host of hosts(args)) {
    const rounds = []
    for (let i = 0; i < 3; i++) {
      const [directMs, proxyMs] = await Promise.all([delay(api,host), proxy ? delay(api,host,proxy) : undefined])
      rounds.push({directMs, proxyMs})
    }
    const dns = await api(`/dns/query?name=${host}&type=A`).catch(() => null)
    console.log(JSON.stringify({host, answers:dns?.Answer?.map(a => a.data), proxy, rounds, actual:await route(api,host)}))
  }
})
