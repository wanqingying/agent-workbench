import { execFile } from "node:child_process"
import { constants } from "node:fs"
import { lstat, mkdtemp, open, rm } from "node:fs/promises"
import { join } from "node:path"
import { promisify } from "node:util"

const run = promisify(execFile)
const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/
const failure = "错误：读取失败，请检查机器账户授权、配置和连接。"

function record(x: unknown): x is Record<string, unknown> {
  return !!x && typeof x === "object" && !Array.isArray(x)
}

function field(args: unknown, key: string) {
  if (!record(args) || Object.keys(args).length !== 1 || !Object.hasOwn(args, key)) return
  const value = args[key]
  return typeof value === "string" ? value : undefined
}

export function readID(args: unknown) {
  const id = field(args, "id")
  return id && uuid.test(id) ? id : undefined
}

async function readToken(dir: string) {
  const parent = await lstat(dir)
  if (!parent.isDirectory() || parent.uid !== process.getuid?.() || (parent.mode & 0o077)) throw Error()
  const file = await open(join(dir, "access-token"), constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
  try {
    const stat = await file.stat()
    if (!stat.isFile() || stat.uid !== parent.uid || (stat.mode & 0o077) || stat.size > 8192) throw Error()
    const token = (await file.readFile("utf8")).trim()
    if (!token || /\s/.test(token)) throw Error()
    return token
  } finally {
    await file.close()
  }
}

function metadata(item: unknown) {
  if (!record(item) || typeof item.id !== "string" || !uuid.test(item.id) ||
      typeof item.projectId !== "string" || !uuid.test(item.projectId) ||
      typeof item.key !== "string") throw Error()
  return { id: item.id, projectId: item.projectId, name: item.key }
}

export function createVault(dir: string, binary: string) {
  async function request(signal: AbortSignal, id?: string): Promise<unknown> {
    signal.throwIfAborted()
    const token = await readToken(dir)
    // 每次单独使用 CLI 配置及缓存，避免继承项目环境和已撤销的登录状态。
    const home = await mkdtemp(join(dir, "run-"))
    try {
      const args = id ? ["secret", "get", id] : ["secret", "list"]
      const { stdout } = await run(binary, [...args, "--output", "json"], {
        env: { HOME: home, BWS_ACCESS_TOKEN: token },
        cwd: home, timeout: 15000, maxBuffer: 8 * 1024 * 1024, signal, killSignal: "SIGKILL",
      })
      signal.throwIfAborted()
      if (stdout.includes(token)) throw Error()
      return JSON.parse(stdout)
    } finally {
      await rm(home, { recursive: true, force: true })
    }
  }
  return {
    async search(args: unknown, signal: AbortSignal) {
      const query = field(args, "query")?.trim().toLowerCase()
      if (query === undefined || query.length > 100) return "错误：搜索词无效。"
      try {
        const list = await request(signal)
        if (!Array.isArray(list)) throw Error()
        // CLI 列表包含原值与备注；严格投影后才可交给模型。
        return JSON.stringify(list.map(metadata).filter(e => e.name.toLowerCase().includes(query)))
      } catch {
        return failure
      }
    },
    async read(id: string, signal: AbortSignal) {
      if (!uuid.test(id)) return failure
      try {
        const result = await request(signal, id)
        const item = Array.isArray(result) && result.length === 1 ? result[0] : result
        if (!record(item) || item.id !== id || typeof item.value !== "string") throw Error()
        return JSON.stringify({ ...metadata(item), value: item.value })
      } catch {
        // CLI 异常可能含明文输出，不能直接转交给模型。
        return failure
      }
    },
  }
}
