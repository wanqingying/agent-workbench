import { Plugin } from '@opencode/plugin';
import { execFile } from 'node:child_process';
import { isAbsolute } from 'node:path';
import { promisify } from 'node:util';

const run = promisify(execFile);

export default Plugin.define({
  id: 'codegraph',
  async setup(ctx) {
    const directory = ctx.location.directory;
    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'codegraph_explore',
        description: 'Query an existing CodeGraph index for source, call paths and impact. Use English symbols or filenames. Indexes are updated manually; verify recent edits and worktree differences with Read/Grep.',
        input: {
          type: 'object',
          properties: {
            query: { type: 'string', minLength: 1 },
            projectPath: { type: 'string', description: 'Absolute project directory. Defaults to the current workspace.' },
            maxFiles: { type: 'integer', minimum: 1 },
          },
          required: ['query'],
          additionalProperties: false,
        },
        async execute(input) {
          const { query, projectPath = directory, maxFiles } = input as {
            query: string; projectPath?: string; maxFiles?: number;
          };
          if (!isAbsolute(projectPath) || !query.trim()) throw new Error('Expected an absolute projectPath and a non-empty query.');
          // One large graph can take 500+ MiB. Serialize across locations and servers.
          const args = ['-w', '60', '-E', '75', '/workspace/.opencode/codegraph-explore.lock',
            'timeout', '-k', '5s', '90s', 'codegraph', 'explore', '--path', projectPath];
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
