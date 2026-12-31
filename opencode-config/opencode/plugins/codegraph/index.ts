import { Plugin } from '@opencode/plugin';
import { execFile } from 'node:child_process';
import { isAbsolute, join } from 'node:path';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { setTimeout as delay } from 'node:timers/promises';
import { promisify } from 'node:util';

const run = promisify(execFile);

// Windows has no flock. A named pipe is released even if the plugin exits.
async function windowsLock() {
  const deadline = Date.now() + 60_000;
  for (;;) {
    const server = createServer(socket => socket.destroy());
    try {
      await new Promise<void>((resolve, reject) => {
        server.once('error', reject);
        server.listen('\\\\.\\pipe\\opencode-codegraph-explore', resolve);
      });
      return server;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'EADDRINUSE') throw error;
      if (Date.now() >= deadline) throw new Error('CodeGraph busy for 60s. Retry or use Grep/Read.');
      await delay(250);
    }
  }
}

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
          const root = process.platform === 'win32'
            ? readFileSync(new URL('./windows-root.txt', import.meta.url), 'utf8').trim() : '';
          const args = root
            ? ['--liftoff-only', '--disable-warning=ExperimentalWarning', '--max-semi-space-size=16',
               join(root, 'lib/dist/bin/codegraph.js')]
            : ['-w', '60', '-E', '75', '/workspace/.opencode/codegraph-explore.lock',
               'timeout', '-k', '5s', '90s', 'codegraph'];
          args.push('explore', '--path', projectPath);
          if (maxFiles !== undefined) args.push('--max-files', String(maxFiles));
          args.push('--', query);
          const lock = root ? await windowsLock() : undefined;
          try {
            const { stdout, stderr } = await run(root ? join(root, 'node.exe') : 'flock', args, {
              timeout: root ? 90_000 : 0, windowsHide: true,
              cwd: directory, maxBuffer: 4 * 1024 * 1024,
              env: { ...process.env, CODEGRAPH_TELEMETRY: '0' },
            });
            return { content: [stderr, stdout].filter(Boolean).join('\n') };
          } catch (error) {
            const e = error as Error & { code?: number; stdout?: string; stderr?: string };
            if (e.code === 75) throw new Error('CodeGraph busy for 60s. Retry or use Grep/Read.');
            if (e.code === 124 || ('killed' in e && e.killed)) throw new Error('CodeGraph query timed out after 90s. Narrow the query.');
            throw new Error(e.stderr?.trim() || e.stdout?.trim() || e.message);
          } finally {
            lock?.close();
          }
        },
      });
    });
  },
});
