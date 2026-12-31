import assert from "node:assert/strict"
import { test } from "node:test"
import { registerHooks } from "node:module"
import { respond } from "../opencode-config/opencode/plugins/bitwarden/vault.ts"

const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier !== "@opencode/plugin") return next(specifier, context)
    return { shortCircuit: true, url: "data:text/javascript,export const Plugin={define:x=>x}" }
  },
})
const { default: plugin } = await import("../opencode-config/opencode/plugins/bitwarden/index.ts")
hooks.deregister()
const id = "00000000-0000-4000-8000-000000000001"
const item = { type: 1, id, name: "Demo", login: { password: "fake", username: "hidden" }, notes: "hidden" }
const path = `/read?id=${id}`
const never = async () => { throw Error("不应调用") }

test("只注册两个工具，拒绝时不发出读取请求", async () => {
  const tools = new Map()
  let evaluate, approval
  await plugin.setup({
    permission: {
      hook(name, fn) { assert.equal(name,"evaluate"); evaluate = fn },
      assert(input) { approval = input; throw Error("拒绝") },
    },
    tool: { transform(fn) { fn({ add(tool) { tools.set(tool.name,tool) } }) } },
  })
  assert.deepEqual([...tools.keys()], ["secret_search","secret_read"])
  const read = tools.get("secret_read")
  for (const args of [{id:"foo"}, {id:[id]}, {id, extra:"x"}, {}]) {
    assert.match((await read.execute(args, {})).content, /错误/)
  }
  assert.equal(approval,undefined)
  await assert.rejects(read.execute({id},{}), /拒绝/)
  assert.deepEqual(approval.resources,[id])
  assert.deepEqual(approval.save,[])
  for (const effect of ["allow","ask","deny"]) {
    const d = {action:approval.action,effect}
    evaluate(d)
    assert.equal(d.effect,effect === "deny" ? "deny" : "ask")
  }
})

test("名称搜索只返回编号和名称", async () => {
  const list = async () => [item,{...item,type:2},{...item,deletedDate:"now"},{...item,reprompt:1}]
  for (const q of ["","DEm"]) {
    assert.deepEqual(JSON.parse(await respond(`/search?query=${q}`,list,never)),[{id,name:"Demo"}])
  }
  assert.equal(await respond("/search?query=hidden",list,never),"[]")
})

test("终端确认后只返回指定登录项密码", async () => {
  const result = await respond(path,async key => { assert.equal(key,id); return [item] },
    async label => label === `Demo (${id})`)
  assert.deepEqual(JSON.parse(result),{id,name:"Demo",value:"fake"})
})

test("拒绝及不合格条目不会返回值", async () => {
  await assert.rejects(respond(path,async () => [item],async () => false))
  for (const changes of [{type:2},{reprompt:1},{deletedDate:"now"},{id:"other"},{login:{}}]) {
    await assert.rejects(respond(path,async () => [{...item,...changes}], async () => true))
  }
})

test("无效编号与管理操作在访问 CLI 前拒绝", async () => {
  let calls = 0
  for (const url of ["/read?id=bad", "/delete", "/export"]) {
    await assert.rejects(respond(url,async () => { calls++;return [] },never))
  }
  assert.equal(calls,0)
})
