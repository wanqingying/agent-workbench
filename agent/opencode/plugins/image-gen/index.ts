import { Plugin } from '@opencode/plugin';
import { generateImage } from '../../lib/image-gen.ts';

const DESCRIPTION =
  '生成或编辑一张图片。付费调用配置的图片网关（默认 a6api），发送提示词和参考图。写入本机文件（同名覆盖），返回路径、格式、字节数和可识别的实际尺寸。';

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
              description: '输出文件绝对路径或相对会话目录的路径。默认 generated/<时间>-<提示词片段>.<扩展名>。可识别格式会替换已有扩展名，以返回路径为准。',
            },
            size: {
              type: 'string',
              description: '期望宽x高（像素），如 1792x1024；网关可能只采用宽高比。',
            },
            images: {
              type: 'array',
              items: { type: 'string' },
              description: '非空时走编辑接口。传本地图片路径（相对会话目录或绝对路径）或 HTTP(S) 地址，远程图片会先下载再上传。',
            },
            model: {
              type: 'string',
              description: '网关账号可用的模型。省略时先取 A6API_IMAGE_MODEL，未配置时用 nano-banana-2.1。',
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
