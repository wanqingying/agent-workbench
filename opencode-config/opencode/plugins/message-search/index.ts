import { Plugin } from '@opencode/plugin';
import { searchSessionMessages } from '../../lib/message-search.ts';

const DESCRIPTION =
  '按关键词搜 OpenCode 会话标题和消息正文（用户消息和助手回复，跨项目只读；不搜工具输出）。' +
  '返回命中的会话 id、标题、目录、是否在跑、outcome、更新时间、命中条数与片段（状态会自动查回）。' +
  '用户说「刚才那个会话」「你看下结论」但不知道标题时，先用它按内容定位会话。' +
  'includeRecent=true 时另外在 recent 字段单独返回最近活跃会话；只给 includeRecent 不给 query 就是列最近会话。';

interface SearchInput {
  query?: string;
  role?: 'user' | 'assistant';
  directory?: string;
  lifecycle?: 'active' | 'archived' | 'all';
  match?: 'content' | 'title' | 'both';
  includeRecent?: boolean;
  limit?: number;
}

export default Plugin.define({
  id: 'message-search',
  async setup(ctx) {
    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'search_sessions',
        description: DESCRIPTION,
        input: {
          type: 'object',
          properties: {
            query: {
              type: 'string',
              description: '关键词（至少 3 个字符，中文按原词）；includeRecent 时可不传',
            },
            role: {
              type: 'string',
              enum: ['user', 'assistant'],
              description: '只看用户消息或助手回复',
            },
            directory: {
              type: 'string',
              description: '限定项目目录（完整路径）',
            },
            lifecycle: {
              type: 'string',
              enum: ['active', 'archived', 'all'],
              description: '默认 all',
            },
            match: {
              type: 'string',
              enum: ['content', 'title', 'both'],
              description: '搜索范围，默认 both：消息正文和会话标题',
            },
            includeRecent: {
              type: 'boolean',
              description: '同时在 recent 字段单独返回最近会话（不混进 hits）',
            },
            limit: { type: 'number' },
          },
          additionalProperties: false,
        },
        async execute(rawArgs) {
          const args = (rawArgs ?? {}) as SearchInput;
          const result = await searchSessionMessages({
            query: args.query,
            role: args.role,
            directory: args.directory,
            lifecycle: args.lifecycle,
            match: args.match,
            includeRecent: args.includeRecent,
            limit: args.limit,
          });
          return { content: JSON.stringify(result) };
        },
      });
    });
  },
});
