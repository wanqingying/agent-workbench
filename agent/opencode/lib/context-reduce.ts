// Magic Context 0.49.161. Only positive receipts are eligible: invalid ranges,
// self-stamps and refusals can all be successful OpenCode tool calls.
export async function reduceAfter(result: { content?: unknown }, flush: () => Promise<void>) {
  const part = Array.isArray(result.content) ? result.content[0] : undefined;
  const text = part?.type === 'text' ? part.text : result.content;
  if (typeof text !== 'string' || !/^[1-9]\d* tags? stamped\./.test(text)) return;
  let note: string;
  try {
    await flush();
    note = "Requested immediate cleanup of this session's pending drops for the next request.";
  } catch {
    note = 'Immediate cleanup unconfirmed. Leave pending drops to Magic Context; do not retry automatically.';
  }
  if (part) part.text = `${text} ${note}`;
  else result.content = `${text} ${note}`;
}

const guidance = 'Use `ctx_reduce` to mark items and immediately flush all pending drops in this session for the next model request. '
  + 'Even recent outputs can disappear. '
  + 'Batch large, spent outputs at natural work boundaries, including multiple stages in one turn. '
  + 'Each flush can invalidate the prompt cache. Skip tiny items and avoid a separate call after the final answer. '
  + 'Inspect each tag; never blanket-stamp ranges. Keep user instructions, your replies, unresolved errors and evidence still needed. '
  + 'Work silently. Recover archived items with `ctx_expand(tag=N)`.';

export function updateGuidance(draft: {
  tools: Record<string, { description: string }>;
  system: { text: string }[];
}) {
  const tool = draft.tools.ctx_reduce;
  if (!tool) return;
  tool.description = guidance + ' Use tag IDs, not message ordinals. Examples: "3-5", "1,2,9".';
  // Full/light presets for both the main agent and children. Leave tag syntax,
  // recovery instructions, and unrelated system parts intact.
  for (const part of draft.system) {
    if (!part.text.includes('Stamp at most once per turn')) continue;
    part.text = part.text.replace(
      /When an item no longer needs to stay (?:on the desk )?for the work ahead, stamp it(?::| with) `ctx_reduce`[^\n]*Stamp at most once per turn[^\n]*/g,
      guidance,
    );
  }
}
