import { Plugin } from "@opencode/plugin"
import { createVault, readID } from "./vault.ts"

const vault = createVault("/workspace/.opencode/bitwarden-readonly", "/workspace/.local/bin/bws")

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
        description: "在 Bitwarden 机器账户可访问的全部项目中按密钥名称搜索，仅返回名称、编号和项目编号。空字符串可列出全部名称。",
        input: {
          type: "object", properties: { query: { type: "string", maxLength: 100 } },
          required: ["query"], additionalProperties: false,
        },
        async execute(args, context) {
          return { content: await vault.search(args, context.signal) }
        },
      })
      editor.add({
        name: "secret_read",
        description: "按 secret_search 返回的编号申请读取单条 Bitwarden 密钥。原值将进入模型上下文和会话记录，禁止回显或写入记忆。",
        input: {
          type: "object", properties: { id: { type: "string", format: "uuid" } },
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
          return { content: await vault.read(id, context.signal) }
        },
      })
    })
  },
})
