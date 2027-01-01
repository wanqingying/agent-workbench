import { Plugin } from '@opencode/plugin';
import { collectSystemInfo } from '../../lib/sysinfo.ts';

const DESCRIPTION =
  '只读查看当前会话所在机器的时间、系统、会话目录所在磁盘、端口和工具版本。可用时含容器 cgroup 配额、运行时间和 Railway 部署信息。公网可达性需另行验证；对照安装定义用 agent-environment。';

// OpenCode 2 registers tools from plugins; a `tools/<name>.ts` file is not a
// discovery path (verified against 2.1.4: a file there is never read, while the
// same file under plugins/ loads). The tool is declared once per location, so
// the workspace directory is captured here and reused by every call.
export default Plugin.define({
  id: 'sysinfo',
  async setup(ctx) {
    const directory = ctx.location.directory;

    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'sysinfo',
        description: DESCRIPTION,
        input: {
          type: 'object',
          properties: {},
          required: [],
          additionalProperties: false,
        },
        async execute() {
          return { content: JSON.stringify(collectSystemInfo({ diskTarget: directory })) };
        },
      });
    });
  },
});
