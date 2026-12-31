import assert from "node:assert/strict"
import { test } from "node:test"
import { chmod, mkdtemp, readdir, rm, writeFile } from "node:fs/promises"
import { join } from "node:path"
import { tmpdir } from "node:os"
import { registerHooks } from "node:module"
import { createVault } from "../opencode-config/opencode/plugins/bitwarden/vault.ts"

// 生产中由 OpenCode 提供插件包；单测仅模拟宿主的注册入口。
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier !== "@opencode/plugin") return next(specifier, context)
    return { shortCircuit: true, url: "data:text/javascript,export const Plugin={define:x=>x}" }
  },
})
const { default: plugin } = await import("../opencode-config/opencode/plugins/bitwarden/index.ts")
hooks.deregister()

const id = "00000000-0000-4000-8000-000000000001"
const id2 = "00000000-0000-4000-8000-000000000002"
const signal = new AbortController().signal

test("宿主只注册两个工具，读取审批被拒绝时停止，保留已有拒绝策略", async () => {
  const tools = new Map()
  let evaluate, approval
  await plugin.setup({
    permission: {
      hook(name, fn) { assert.equal(name, "evaluate"); evaluate = fn },
      assert(input) { approval = input; throw Error("拒绝") },
    },
    tool: { transform(fn) { fn({ add(tool) { tools.set(tool.name, tool) } }) } },
  })
  assert.deepEqual([...tools.keys()], ["secret_search", "secret_read"])
  const read = tools.get("secret_read")
  for (const args of [{id: "foo"}, {id: [id]}, {id, extra: "x"}, {}]) {
    assert.match((await read.execute(args, { signal })).content, /错误/)
  }
  assert.equal(approval, undefined)
  await assert.rejects(read.execute({id}, {signal}), /拒绝/)
  assert.deepEqual(approval.resources, [id])
  assert.deepEqual(approval.save, [])
  for (const effect of ["allow", "ask", "deny"]) {
    const d = {action: approval.action, effect}
    evaluate(d)
    assert.equal(d.effect, effect === "deny" ? "deny" : "ask")
  }
  const other = {action:"other", effect:"allow"}
  evaluate(other)
  assert.equal(other.effect, "allow")
})

test("模拟官方 CLI，跨项目查询、单项读取与失败处理", async t => {
  const dir = await mkdtemp(join(tmpdir(), "bitwarden-test-"))
  t.after(() => rm(dir, {recursive: true, force: true}))
  const binary = join(dir, "bws")
  const token = join(dir, "access-token")
  const vault = createVault(dir, binary)
  const items = [
    {id, projectId:id2, key:"Alpha", value:"test-one", note:"private"},
    {id:id2, projectId:id, key:"Beta", value:"test-two", note:"private"},
  ]
  const stub = body => writeFile(binary, `#!${process.execPath}
    const args = process.argv.slice(2)
    const items = ${JSON.stringify(items)}
    if(process.env.BWS_ACCESS_TOKEN !== "mock-token" || args[0] !== "secret" ||
       args.slice(-2).join() !== "--output,json" || process.cwd() !== process.env.HOME) process.exit(2)
    ${body}`, {mode:0o700})
  await stub(`
    if(args[1] === "list" && args.length === 4) console.log(JSON.stringify(items))
    else if(args[1] === "get" && args.length === 5) console.log(JSON.stringify(items.find(x => x.id === args[2])))
    else process.exit(2)`)
  const all = () => vault.search({query:""},signal)
  await t.test("令牌缺失或文件过度开放时关闭访问", async () => {
    assert.match(await all(), /错误/)
    await writeFile(token, "mock-token", {mode:0o600})
    await chmod(token, 0o644)
    assert.match(await all(), /错误/)
    await chmod(token, 0o600)
  })
  await t.test("全部授权项目可见，仅按名称搜索，移除值与备注", async () => {
    assert.deepEqual(JSON.parse(await all()), items.map(({id,projectId,key}) => ({id,projectId,name:key})))
    assert.equal(JSON.parse(await vault.search({query:"ALP"},signal)).length,1)
    assert.equal(await vault.search({query:"test-one"},signal),"[]")
  })
  await t.test("精确读取，兼容单对象与单元素数组", async () => {
    assert.deepEqual(JSON.parse(await vault.read(id2,signal)),{id:id2,projectId:id,name:"Beta",value:"test-two"})
    await stub("console.log(JSON.stringify([items[0]]))")
    assert.equal(JSON.parse(await vault.read(id,signal)).value,"test-one")
    assert.match(await vault.read(id2,signal),/错误/)
  })
  await t.test("取消、异常和多项响应不能返回原文或遗留缓存", async () => {
    for (const code of ["console.log(JSON.stringify(items))", "console.log('test-one')",
      "console.error('test-one');process.exit(1)", "console.log(process.env.BWS_ACCESS_TOKEN)"]) {
      await stub(code)
      const result = await vault.read(id,signal)
      assert.match(result,/错误/)
      assert.doesNotMatch(result,/test-one|mock-token/)
    }
    assert.match(await vault.read(id,AbortSignal.abort()),/错误/)
    assert.deepEqual((await readdir(dir)).sort(),["access-token","bws"])
  })
})
