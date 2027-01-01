import { Plugin } from '@opencode/plugin';
import { generateImage } from '../../lib/image-gen.ts';

const DESCRIPTION =
  '生成或编辑图片。付费调用 a6api，提示词和参考图会发送到该服务。写入本机文件（同名覆盖），返回路径、格式、字节数和可识别的实际尺寸。';

export default Plugin.define({
  id: 'image-gen',
  async setup(ctx) {
    const directory = ctx.location.directory;

    await ctx.tool.transform((editor) => {
      editor.add({
        name: 'image_generate',
        description: DESCRIPTION,
        input: {
          type: 'object',
          properties: {
            prompt: {
              type: 'string',
              description: 'What to draw, or for an edit, what to change. Chinese is fine.',
            },
            path: {
              type: 'string',
              description: 'Destination file, relative to the session directory or absolute. The real extension is applied from the returned format. Defaults to generated/<timestamp>-<prompt-slug>.<ext>.',
            },
            size: {
              type: 'string',
              description: 'Requested size, e.g. 1024x1024, 1792x1024 (landscape), 1024x1792 (portrait). The gateway translates it into an aspect ratio.',
            },
            images: {
              type: 'array',
              items: { type: 'string' },
              description: 'Local paths or http(s) URLs used to edit the picture or as style/subject references. The gateway\'s image-to-image endpoint is used when this is set.',
            },
            model: {
              type: 'string',
              description: 'Image model available to this a6api account. Defaults to nano-banana-2.1.',
            },
          },
          required: ['prompt'],
          additionalProperties: false,
        },
        async execute(input) {
          const result = await generateImage({ ...input, cwd: directory });
          return { content: JSON.stringify(result) };
        },
      });
    });
  },
});
