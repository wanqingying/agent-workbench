import { Plugin } from '@opencode/plugin';
import { reduceAfter, updateGuidance } from '../context-reduce.ts';

export default Plugin.define({
  id: 'context-reduce',
  async setup(ctx) {
    await ctx.tool.hook('execute.after', async event => {
      if (event.tool !== 'ctx_reduce' || event.status !== 'completed') return;
      await reduceAfter(event.result, () => ctx.session.command({
        sessionID: event.sessionID, name: 'ctx-flush', text: '',
      }));
    });
    await ctx.session.hook('context', updateGuidance);
    await ctx.session.hook('generate', updateGuidance);
  },
});
