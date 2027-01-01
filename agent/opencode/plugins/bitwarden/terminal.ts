import { execFile, spawnSync } from "node:child_process"
import { randomBytes } from "node:crypto"
import { lstatSync, mkdirSync, rmSync, writeFileSync } from "node:fs"
import { createServer } from "node:http"
import { dirname } from "node:path"
import { createInterface } from "node:readline/promises"
import { promisify } from "node:util"
import { pipeFile, respond, socketPath } from "./vault.ts"

const cli = process.argv[2]
if (!cli || !process.stdin.isTTY || !process.stdout.isTTY) process.exit(1)
const windows = process.platform === "win32"
const token = randomBytes(32).toString("hex")
const endpoint = socketPath(token)
if (!windows) {
  const dir = dirname(endpoint)
  mkdirSync(dir, {recursive: true, mode: 0o700})
  const stat = lstatSync(dir)
  if (!stat.isDirectory() || stat.uid !== process.getuid?.() || (stat.mode & 0o077)) process.exit(1)
  rmSync(endpoint, {force: true})
}
console.log("请在此终端输入主密码解锁（输入不显示）：")
const unlock = spawnSync(process.execPath, [cli, "unlock", "--raw"],
  {stdio: ["inherit", "pipe", "inherit"], encoding: "utf8"})
const session = unlock.stdout?.trim()
if (unlock.status !== 0 || !session || /\s/.test(session)) process.exit(1)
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
      const {stdout} = await run(process.execPath,
        [cli, ...(id ? ["get", "item", id] : ["list", "items"]), "--nointeraction"], {
          env: { ...process.env, BW_SESSION: session },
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
  if (windows) rmSync(pipeFile, {force: true})
  console.log("已关闭访问。")
  process.exit()
}
process.once("SIGINT", stop)
process.once("SIGTERM", stop)
process.once("SIGHUP", stop)
prompts.once("close", stop)
setTimeout(stop, 600000)
server.listen(endpoint, () => {
  if (windows) writeFileSync(pipeFile, token)
  console.log("已开放个人库登录名称查询，10 分钟后锁定。按 Ctrl+C 提前结束。")
})
