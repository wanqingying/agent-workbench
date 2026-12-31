import { execFile } from "node:child_process"
import { createReadStream, lstatSync, mkdirSync, rmSync } from "node:fs"
import { createServer } from "node:http"
import { dirname } from "node:path"
import { createInterface } from "node:readline/promises"
import { text } from "node:stream/consumers"
import { promisify } from "node:util"
import { respond, socketPath } from "./vault.ts"

const session = (await text(createReadStream("", { fd: 3 }))).trim()
if (!session || /\s/.test(session)) process.exit(1)
const dir = dirname(socketPath)
mkdirSync(dir, {recursive: true, mode: 0o700})
const stat = lstatSync(dir)
if (!stat.isDirectory() || stat.uid !== process.getuid?.() || (stat.mode & 0o077)) process.exit(1)
rmSync(socketPath, {force: true})
const prompts = createInterface({input: process.stdin, output: process.stdout, terminal: false})
const expires = Date.now() + 600000
const run = promisify(execFile)
let busy = false
const server = createServer(async (req, res) => {
  if (busy || req.method !== "GET" || Date.now() >= expires) return res.writeHead(403).end()
  busy = true
  const cancel = new AbortController()
  res.on("close", () => cancel.abort())
  const signal = AbortSignal.any([cancel.signal, AbortSignal.timeout(60000)])
  try {
    const result = await respond(req.url ?? "", async id => {
      const {stdout} = await run("/workspace/.local/bitwarden-cli/node_modules/.bin/bw",
        [...(id ? ["get", "item", id] : ["list", "items"]), "--nointeraction"], {
          env: { PATH: "/usr/local/bin:/usr/bin:/bin", HOME: process.env.HOME,
            BITWARDENCLI_APPDATA_DIR: process.env.BITWARDENCLI_APPDATA_DIR, BW_SESSION: session },
          maxBuffer: 32 * 1024 * 1024, timeout: 20000, signal,
        })
      return id ? [JSON.parse(stdout)] : JSON.parse(stdout)
    }, async label => {
      const answer = await prompts.question(`允许将 ${label} 的密码原文交给模型并进入会话记录？输入 YES 确认：`, {signal})
      return answer === "YES"
    })
    if (signal.aborted || Date.now() >= expires) throw Error()
    res.end(result)
  } catch {
    res.writeHead(403).end()
  } finally {
    busy = false
  }
})
function stop() {
  server.close()
  console.log("已关闭访问。")
  process.exit()
}
process.once("SIGINT", stop)
process.once("SIGTERM", stop)
process.once("SIGHUP", stop)
prompts.once("close", stop)
setTimeout(stop, 600000)
server.listen(socketPath, () => console.log("已开放个人库登录名称查询，10 分钟后锁定。按 Ctrl+C 提前结束。"))
