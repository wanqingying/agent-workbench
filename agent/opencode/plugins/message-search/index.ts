import { Plugin } from '@opencode/plugin';
import { searchSessionMessages, type SearchInput } from '../../lib/message-search.ts';

export default Plugin.define({
  id: 'message-search',
  async setup(ctx) {
    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'search_sessions',
        description: '找本机历史讨论原文，用有辨识度的短语搜标题或对话，已知时间范围时传 days。不搜工具输出。可只传 includeRecent=true。检查 truncated；查整理过的知识用 memory_search，统计用量用 opencode-db。',
        input: {
          type: 'object',
          properties: {
            query: { type: 'string', description: '一个原文子串，支持中文短词。' },
            keywords: { type: 'array', items: { type: 'string', minLength: 1 }, minItems: 1, maxItems: 6, description: '多个原文子串，优先于 query。' },
            require: { type: 'string', enum: ['any', 'all'], description: '同一会话命中任一词（默认）或全部词。' },
            match: { type: 'string', enum: ['content', 'title', 'both'], description: '默认 both；指定 role 时默认 content。' },
            role: { type: 'string', enum: ['user', 'assistant'], description: '限定正文角色；显式 both 仍包含标题命中。' },
            directory: { type: 'string', description: '项目目录子串。' },
            days: { type: 'integer', minimum: 1, description: '最近 N 天更新过的会话。' },
            lifecycle: { type: 'string', enum: ['active', 'archived', 'all'], description: '默认 all，包含已归档会话。' },
            include_children: { type: 'boolean', description: '包含子会话，默认排除。' },
            include_tmp: { type: 'boolean', description: '包含 /tmp 下的会话，默认排除。' },
            includeRecent: { type: 'boolean', description: 'recent 单列最近会话，不按关键词过滤。' },
            limit: { type: 'integer', minimum: 1, maximum: 100, description: 'hits 和 recent 各自上限，默认 10。' },
          },
          additionalProperties: false,
        },
        async execute(rawArgs) {
          return { content: JSON.stringify(await searchSessionMessages(rawArgs as SearchInput)) };
        },
      });
    });
  },
});
