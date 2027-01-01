import { Plugin } from '@opencode/plugin';
import { execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import { dirname, isAbsolute, join } from 'node:path';
import { promisify } from 'node:util';

const run = promisify(execFile);

export default Plugin.define({
  id: 'codegraph',
  async setup(ctx) {
    const directory = ctx.location.directory;
    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'codegraph_explore',
        description: '查询已有 CodeGraph 索引中的源码、调用链和影响范围。索引手工更新；无索引、近期修改和工作树差异直接查文件。',
        input: {
          type: 'object',
          properties: {
            query: { type: 'string', minLength: 1, description: '英文符号、文件名或包含这些标识的查询。' },
            projectPath: { type: 'string', description: '有索引的项目绝对目录，默认当前会话目录。' },
            maxFiles: { type: 'integer', minimum: 1, description: '限制返回的文件数；省略时沿用 CodeGraph 默认值。' },
          },
          required: ['query'],
          additionalProperties: false,
        },
        async execute(input) {
          const { query, projectPath = directory, maxFiles } = input as {
            query: string; projectPath?: string; maxFiles?: number;
          };
          if (!isAbsolute(projectPath) || !query.trim()) throw new Error('Expected an absolute projectPath and a non-empty query.');
          // Allow queries from subdirectories, but never silently switch checkouts.
          let root = projectPath;
          while (!existsSync(join(root, '.codegraph', 'codegraph.db'))) {
            if (existsSync(join(root, '.git')) || dirname(root) === root) {
              return { content: `当前检出没有 CodeGraph 索引：${projectPath}。请直接用 grep/read；查主检出时可显式指定 projectPath。` };
            }
            root = dirname(root);
          }
          // One large graph can take 500+ MiB. Serialize across locations and servers.
          const args = ['-w', '60', '-E', '75', '/workspace/.opencode/codegraph-explore.lock',
            'timeout', '-k', '5s', '90s', 'codegraph', 'explore', '--path', root];
          if (maxFiles !== undefined) args.push('--max-files', String(maxFiles));
          args.push('--', query);
          try {
            const { stdout, stderr } = await run('flock', args, {
              cwd: directory, maxBuffer: 4 * 1024 * 1024,
              env: { ...process.env, CODEGRAPH_TELEMETRY: '0' },
            });
            return { content: [stderr, stdout].filter(Boolean).join('\n') };
          } catch (error) {
            const e = error as Error & { code?: number; stdout?: string; stderr?: string };
            if (e.code === 75) throw new Error('CodeGraph busy for 60s. Retry or use Grep/Read.');
            if (e.code === 124) throw new Error('CodeGraph query timed out after 90s. Narrow the query.');
            throw new Error(e.stderr?.trim() || e.stdout?.trim() || e.message);
          }
        },
      });
    });
  },
});
