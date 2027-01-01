import { Plugin } from '@opencode/plugin';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const settingsPath = new URL('./settings.json', import.meta.url);
const settings = existsSync(settingsPath) ? JSON.parse(readFileSync(settingsPath, 'utf8')) : {};
const DATA_DIR = process.env.MEMORY_DATA_DIR || settings.dataDir || '/workspace/.opencode/personal-knowledge';
const SERVICE_URL = (process.env.MEMORY_SERVICE_URL || settings.serviceURL || 'http://127.0.0.1:4100').replace(/\/+$/, '');
const TOKEN_PATH = process.env.MEMORY_TOOL_TOKEN_PATH || join(DATA_DIR, 'config', 'tool-token');

function readToken(): string {
  return readFileSync(TOKEN_PATH, 'utf8').trim();
}

async function callTool(
  name: string,
  args: Record<string, unknown>,
  headers: Record<string, string> = {},
  signal?: AbortSignal,
): Promise<string> {
  let token: string;
  try {
    token = readToken();
  } catch {
    throw new Error('无法读取个人知识服务凭据，请检查插件配置和文件权限');
  }
  let response: Response;
  try {
    response = await fetch(`${SERVICE_URL}/api/tools/${name}`, {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        authorization: `Bearer ${token}`,
        ...headers,
      },
      body: JSON.stringify(args),
      signal,
    });
  } catch {
    throw new Error(signal?.aborted ? '个人知识服务请求已取消' : '无法连接个人知识服务，请检查服务状态和插件地址');
  }
  const text = await response.text();
  if (!response.ok) {
    const id = response.headers.get('x-request-id');
    const ref = id && /^req_[A-Z0-9]+$/.test(id) ? `，请求编号 ${id}` : '';
    throw new Error(`个人知识服务返回 HTTP ${response.status}${ref}: ${text}`);
  }
  const notice = response.headers.get('x-memory-notice');
  if (!notice && name !== 'memory_search') return text;
  const result = JSON.parse(text);
  if (name === 'memory_search' && Array.isArray(result?.results)) {
    // Only documents can be fetched again with memory_read. Keep pending evidence intact.
    for (const hit of result.results) {
      if (hit.record_type === 'document' && hit.document_id && !hit.pending) delete hit.sources;
    }
  }
  return JSON.stringify(notice ? {notice: decodeURIComponent(notice.replaceAll('+', ' ')), result} : result);
}

const SEARCH_DESCRIPTION = `涉及个人背景、决策、纠错、调研或可能复用的任务，先按对象和目标查跨项目知识，即使用户没提“上次”。未命中可换常用说法或关键步骤。pending 是待核对提交。历史命中用 memory_read 带 version 查原文。`;

const READ_DESCRIPTION = `核对决策、完整步骤或证据时读原文。长文按命中的 section 读取；include_sources 返回来源和证据，include_related 查当前关联。核对版本、环境和有效期；旧授权不能沿用，偏好和推断不能排除更优方案。`;

const SUBMIT_DESCRIPTION = `用户明确要求记住、纠正、遗忘或撤销时，content 只填用户原话。假设后台看不到对话，遇到“刚才的流程”等指代须用 context 补足必要事实。撤销前用 memory_activity 定位任务。普通对话无需提交。返回 task_id，用 memory_status 查询。`;

const STATUS_DESCRIPTION = `查询 memory_submit 返回的任务状态、处理摘要、关联文档和修订结果。`;

export default Plugin.define({
  id: 'personal-knowledge-memory',
  async setup(ctx) {
    const headers = (sessionID: string) => ({'x-memory-source-session-id': sessionID});
    await ctx.command.transform(editor => {
      editor.add({
        name: 'memory',
        description: '切换当前会话的知识库读写；重新开启后跳过关闭期间的内容',
        async execute({sessionID}) {
          const request = async (args: Record<string, unknown>) => {
            const raw = await callTool('memory_switch', args, headers(sessionID));
            return JSON.parse(raw) as {enabled: boolean; version: number; pending?: boolean; toggled?: boolean};
          };
          // Older centers ignore the toggle field and return the current policy.
          const result = await request({toggle: true});
          const after = result.toggled || result.pending ? result :
            await request({enabled: !result.enabled, version: result.version});
          await ctx.session.synthetic({sessionID, text: `当前会话的个人记忆读写已${after.enabled ? '开启' : '关闭'}。${after.pending ? '等待同步到中心。' : ''}`});
        },
      });
    });
    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'memory_activity',
        description: '查询最近 30 次记忆整理、依据、修订版本、状态与用量，撤销前先定位任务。',
        input: {type: 'object', properties: {task_id: {type:'string'}, session_id: {type:'string'}, since: {type:'string',description:'YYYY-MM-DD'}}, additionalProperties:false},
        async execute(args, context) {
          return {content: await callTool('memory_activity', args as Record<string, unknown>, headers(context.sessionID), context.signal)};
        },
      });
      editor.add({
        name: 'memory_hint',
        description: '重要纠错或阶段完成时，提示后台提前检查本轮；只发送定位，不代表用户请求或写入成功。',
        input: {type:'object', properties:{reason:{type:'string',enum:['correction','milestone']}}, required:['reason'], additionalProperties:false},
        async execute(args, context) {
          return {content: await callTool('memory_hint', args as Record<string, unknown>, {...headers(context.sessionID),'x-memory-source-message-id':context.messageID}, context.signal)};
        },
      });
      editor.add({
        name: 'memory_search',
        description: SEARCH_DESCRIPTION,
        input: {
          type: 'object',
          properties: {
            query: { type: 'string', description: '自然语言问题或关键词' },
            tags: { type: 'array', items: { type: 'string' }, description: '文档必须同时包含这些标签' },
            type: {
              type: 'array',
              items: { type: 'string', enum: ['fact', 'note', 'research', 'decision', 'procedure', 'journal', 'reference'] },
              description: '按文档类型过滤',
            },
            as_of: { type: 'string', description: 'YYYY-MM-DD，按历史有效时间和版本查找' },
            limit: { type: 'integer', minimum: 1, maximum: 20, description: '返回数量，默认 8' },
          },
          required: ['query'],
          additionalProperties: false,
        },
        async execute(rawArgs, context) {
          const args = (rawArgs ?? {}) as Record<string, unknown>;
          return { content: await callTool('memory_search', args, headers(context.sessionID), context.signal) };
        },
      });

      editor.add({
        name: 'memory_read',
        description: READ_DESCRIPTION,
        input: {
          type: 'object',
          properties: {
            document_id: { type: 'string', description: 'memory_search 返回的稳定文档编号' },
            version: { type: 'integer', minimum: 1, description: '历史命中的修订号；省略读取当前版本' },
            section: { type: 'string', description: '可选 Markdown 章节标题' },
            include_sources: { type: 'boolean', description: '是否返回来源和证据引用' },
            include_related: { type: 'boolean', description: '是否返回关联文档摘要' },
          },
          required: ['document_id'],
          additionalProperties: false,
        },
        async execute(rawArgs, context) {
          const args = (rawArgs ?? {}) as Record<string, unknown>;
          return { content: await callTool('memory_read', args, headers(context.sessionID), context.signal) };
        },
      });

      editor.add({
        name: 'memory_submit',
        description: SUBMIT_DESCRIPTION,
        input: {
          type: 'object',
          properties: {
            content: { type: 'string', description: '用户原话，不要改写为操作指令或摘要' },
            context: { type: 'string', description: '仅附相关项目背景、关键对话、步骤、失败原因和验证结果，注明来源，区分原文与总结。排除凭据和记忆关闭期间的内容。' },
            hint: { type: 'string', description: '可选定位提示，例如刚才做的事' },
            target_document_id: { type: 'string', description: '只有用户明确指向某条记录且已知文档编号时填写' },
            attachments: {
              type: 'array',
              items: {
                type: 'object',
                properties: {
                  path: { type: 'string' },
                  original_name: { type: 'string' },
                  media_type: { type: 'string' },
                },
                required: ['path'],
              },
            },
            requested_visibility: { type: 'string', enum: ['private', 'allowlist', 'public'] },
          },
          required: ['content'],
          additionalProperties: false,
        },
        async execute(rawArgs, context) {
          const args = (rawArgs ?? {}) as Record<string, unknown>;
          const headers: Record<string, string> = {
            'x-memory-source-client': 'opencode',
          };
          if (context?.sessionID) headers['x-memory-source-session-id'] = context.sessionID;
          if (context?.messageID) {
            headers['x-memory-source-message-id'] = context.messageID;
            headers['x-memory-source-boundary'] = context.messageID;
          }
          return { content: await callTool('memory_submit', args, headers, context.signal) };
        },
      });

      editor.add({
        name: 'memory_status',
        description: STATUS_DESCRIPTION,
        input: {
          type: 'object',
          properties: {
            task_id: { type: 'string', description: 'memory_submit 返回的任务编号' },
          },
          required: ['task_id'],
          additionalProperties: false,
        },
        async execute(rawArgs, context) {
          const args = (rawArgs ?? {}) as Record<string, unknown>;
          return { content: await callTool('memory_status', args, headers(context.sessionID), context.signal) };
        },
      });
    });
  },
});
