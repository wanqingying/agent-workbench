import { request as httpRequest } from "node:http"

export const socketPath = `/dev/shm/opencode-bw-${process.getuid?.()}/vault.sock`
const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/
export const locked = "个人密码库未解锁或连接已关闭。请在独立终端运行 bw-personal。"

function field(args: unknown, key: string) {
  if (!args || typeof args !== "object" || Object.keys(args).length !== 1 ||
      !Object.hasOwn(args, key)) return
  const value = (args as Record<string, unknown>)[key]
  if (typeof value === "string") return value
}

export function readID(args: unknown) {
  const id = field(args, "id")
  return id && uuid.test(id) ? id : undefined
}

export async function request(args: unknown, signal: AbortSignal, action: "search" | "read") {
  const key = action === "search" ? "query" : "id"
  const value = action === "search" ? field(args, key) : readID(args)
  if (value === undefined || value.length > 100) return "输入无效。"
  const path = `/${action}?${key}=${encodeURIComponent(value)}`
  return new Promise<string>(resolve => {
    const req = httpRequest({socketPath, path, signal, agent: false}, res => {
      let body = ""
      res.setEncoding("utf8")
      res.on("data", chunk => { body += chunk })
      res.on("error", () => resolve(locked))
      res.on("end", () => resolve(res.statusCode === 200 ? body : "未获批准或条目不可用。"))
    })
    req.on("error", () => resolve(locked))
    req.setTimeout(75000, () => req.destroy())
    req.end()
  })
}

export async function respond(path: string, list: (id?: string) => Promise<unknown>,
  approve: (label: string) => Promise<boolean>) {
  const url = new URL(path, "http://localhost")
  const query = url.searchParams.get("query")?.trim().toLowerCase()
  const id = readID({ id: url.searchParams.get("id") })
  const search = url.pathname === "/search" && query !== undefined && query.length <= 100
  if (!search && !(url.pathname === "/read" && id)) throw Error()
  const rows = await list(search ? undefined : id)
  if (!Array.isArray(rows)) throw Error()
  const logins = rows.filter(x => x?.type === 1 && !x.deletedDate && !x.reprompt &&
    typeof x.name === "string" && typeof x.id === "string" && uuid.test(x.id))
  if (search) {
    return JSON.stringify(logins.filter(x => x.name.toLowerCase().includes(query))
      .map(({id, name}) => ({id, name})))
  }
  const item = logins.find(x => x.id === id)
  if (!item || typeof item.login?.password !== "string" || !item.login.password) throw Error()
  const label = item.name.replace(/[\p{Cc}\p{Cf}]/gu, "").slice(0, 100)
  if (!await approve(`${label} (${id})`)) throw Error()
  return JSON.stringify({id, name: item.name, value: item.login.password})
}
