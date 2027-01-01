import { Plugin } from "@opencode/plugin"
import { readID, request } from "./vault.ts"

export default Plugin.define({
  id: "bitwarden-readonly",
  async setup(ctx) {
    await ctx.permission.hook("evaluate", decision => {
      if (decision.action === "bitwarden.read_value" && decision.effect === "allow") {
        decision.effect = "ask"
      }
    })
    await ctx.tool.transform(editor => {
      editor.add({
        name: "secret_search",
        description: "按名称查本人已手动解锁的 Bitwarden 登录条目，只返回名称和编号。排除已删除和要求重新验证的条目。开发密钥同步用 agent-env。",
        input: {
          type: "object", properties: { query: { type: "string", maxLength: 100, description: "名称子串，忽略大小写；空字符串列出全部可见登录条目。" } },
          required: ["query"], additionalProperties: false,
        },
        async execute(args, context) {
          return { content: await request(args, context.signal, "search") }
        },
      })
      editor.add({
        name: "secret_read",
        description: "仅在明确需要模型读取单条 Bitwarden 登录密码时申请，须本人在解锁终端确认。原值会进入模型与会话记录，禁止回显或写入记忆。仅为命令传值时用私密输入。",
        input: {
          type: "object", properties: { id: { type: "string", format: "uuid", description: "secret_search 返回并已确认的单个条目编号。" } },
          required: ["id"], additionalProperties: false,
        },
        async execute(args, context) {
          const id = readID(args)
          if (!id) return { content: "错误：需要单个有效的密钥编号。" }
          await ctx.permission.assert({
            sessionID: context.sessionID, agent: context.agent,
            action: "bitwarden.read_value", resources: [id], save: [],
            metadata: { warning: "读取后密钥原值将传给模型并可能保留在会话历史中。" },
            source: { type: "tool", messageID: context.messageID, id: context.id },
          })
          return { content: await request({id}, context.signal, "read") }
        },
      })
    })
  },
})
