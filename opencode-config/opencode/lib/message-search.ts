/**
 * lib/message-search.js — 全局会话消息搜索工具的后端实现。
 *
 * 复用 OpenChamber 服务自建的 FTS5 索引（Cmd+P 同一套）：
 *   - GET /api/openchamber/message-search/sessions  按会话聚合的命中（正文：用户消息 + 助手回复）
 *   - GET /api/session/:id                          补查会话实时状态（busy/outcome/updatedAt）
 *   - GET /api/session?limit=N                      includeRecent 时取最近活跃会话
 *
 * 只依赖 OpenChamber 本机 HTTP 服务（默认 127.0.0.1:${OPENCHAMBER_PORT:-6001}），
 * 用 OPENCHAMBER_UI_PASSWORD 登录换 cookie；所有 OpenCode 会话都能加载这个插件。
 */

import { searchSessions } from './session-search.ts';

const COOKIE_PREFIX = 'oc_ui_session_';
const TIMEOUT_MS = 8_000;

function resolveBase() {
  return (
    process.env.OPENCHAMBER_BASE_URL ||
    `http://127.0.0.1:${process.env.OPENCHAMBER_PORT || 6001}`
  ).replace(/\/+$/, '');
}

function resolvePassword() {
  return process.env.OPENCHAMBER_UI_PASSWORD || '';
}

function cookieFrom(res) {
  const list =
    typeof res.headers.getSetCookie === 'function'
      ? res.headers.getSetCookie()
      : [res.headers.get('set-cookie') || ''];
  for (const raw of list) {
    const pair = raw.split(';')[0]?.trim() || '';
    if (pair.startsWith(COOKIE_PREFIX)) return pair;
  }
  return '';
}

let cached = null; // { base, password, cookie }

async function login() {
  const base = resolveBase();
  const password = resolvePassword();
  if (!password) throw new Error('未配置 OPENCHAMBER_UI_PASSWORD，无法登录 OpenChamber 消息搜索');
  const res = await fetch(`${base}/auth/session`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ password }),
    signal: AbortSignal.timeout(TIMEOUT_MS),
  });
  if (!res.ok) throw new Error(`登录 OpenChamber 失败（${res.status}）`);
  const cookie = cookieFrom(res);
  if (!cookie) throw new Error('登录 OpenChamber 后没有拿到会话 cookie');
  cached = { base, password, cookie };
  return cookie;
}

async function ensureCookie() {
  const base = resolveBase();
  const password = resolvePassword();
  if (cached && cached.base === base && cached.password === password && cached.cookie) {
    return cached.cookie;
  }
  return login();
}

async function ocGet(pathname) {
  let cookie = await ensureCookie();
  let res = await fetch(`${resolveBase()}${pathname}`, {
    headers: { cookie },
    signal: AbortSignal.timeout(TIMEOUT_MS),
  });
  if (res.status === 401) {
    cached = null;
    cookie = await ensureCookie();
    res = await fetch(`${resolveBase()}${pathname}`, {
      headers: { cookie },
      signal: AbortSignal.timeout(TIMEOUT_MS),
    });
  }
  return res;
}

async function sessionStatus(sessionId) {
  try {
    const res = await ocGet(`/api/session/${encodeURIComponent(sessionId)}`);
    if (!res.ok) return { exists: false, unreadable: res.status !== 404 };
    const body = await res.json();
    const d = body?.data || body;
    if (!d || !d.id) return { exists: false };
    const time = d.time || {};
    const busyAt = Number(time.busy ?? 0);
    const idleAt = Number(time.idle ?? 0);
    return {
      exists: true,
      busy: busyAt > idleAt,
      updatedAt: Number(time.updated) || undefined,
      outcome: typeof d.outcome === 'string' ? d.outcome : undefined,
      title: typeof d.title === 'string' ? d.title : undefined,
      directory:
        typeof d.location?.directory === 'string' ? d.location.directory : undefined,
      archived: Boolean(time.archived) || d.archived === true,
    };
  } catch {
    return { exists: false, unreadable: true };
  }
}

async function recentSessions(limit) {
  const res = await ocGet(`/api/session?limit=${encodeURIComponent(String(limit))}`);
  if (!res.ok) throw new Error(`读取最近会话失败（${res.status}）`);
  const body = await res.json();
  const list = Array.isArray(body?.data) ? body.data : [];
  return list
    .map((s) => {
      const time = s.time || {};
      const busyAt = Number(time.busy ?? 0);
      const idleAt = Number(time.idle ?? 0);
      const updatedAt = Number(time.updated ?? 0);
      return {
        id: String(s.id || ''),
        title: String(s.title || ''),
        directory: String(s.location?.directory || ''),
        busy: busyAt > idleAt,
        updatedAt: updatedAt ? new Date(updatedAt).toISOString() : '',
        ...(typeof s.outcome === 'string' ? { outcome: s.outcome } : {}),
      };
    })
    .filter((s) => s.id)
    .sort((a, b) => String(b.updatedAt).localeCompare(String(a.updatedAt)))
    .slice(0, limit);
}

async function localTitleMatches(options) {
  const result = await searchSessions({
    query: options.query,
    match: options.match === 'content' ? 'content' : options.match === 'title' ? 'title' : 'both',
    directory: options.directory,
    includeArchived: options.lifecycle === 'all',
    limit: 100,
  });
  return (result.hits || []).map((h) => ({
    sessionId: String(h.session || ''),
    title: String(h.title || ''),
    directory: String(h.directory || ''),
    archived: false,
    messageId: '',
    role: Number(h.matches) > 0 ? 'content' : 'title',
    createdAt: h.at ? new Date(h.at.replace(' ', 'T') + ':00Z').toISOString() : '',
    snippet: String(h.snippet || ''),
    matchCount: Number(h.matches) || 0,
    titleMatch: Boolean(h.title_match),
  })).filter((h) => h.sessionId);
}

/**
 * @param {object} options
 * @param {string} [options.query]
 * @param {'user'|'assistant'} [options.role]
 * @param {string} [options.directory]
 * @param {'active'|'archived'|'all'} [options.lifecycle]
 * @param {'content'|'title'|'both'} [options.match] default 'both'
 * @param {number} [options.limit]
 * @param {boolean} [options.includeRecent]
 */
export async function searchSessionMessages(options = {}) {
  const query = String(options.query ?? '').trim();
  const includeRecent = options.includeRecent === true;
  const match = options.match || 'both';
  if (!['content', 'title', 'both'].includes(match)) throw new Error("match must be 'content', 'title' or 'both'");
  if (!query && !includeRecent) throw new Error('缺少搜索关键词 query');

  const limit = Math.max(1, Math.min(50, Number(options.limit) || 10));
  if (!query) {
    return { status: 'ok', hits: [], recent: await recentSessions(limit) };
  }

  // OpenChamber 的 FTS 端点要求至少 3 个字符；本地只读索引兜底标题搜索和两个字关键词。
  const localHits = match === 'content' && query.length >= 3
    ? []
    : await localTitleMatches({ query, match, directory: options.directory, lifecycle: options.lifecycle });
  const titleHits = match === 'content' ? localHits.filter((h) => h.matchCount > 0) : localHits;
  if (match === 'title' || query.length < 3) {
    return {
      status: titleHits.length ? 'ok' : query.length < 3 ? 'query-too-short' : 'ok',
      hits: titleHits.slice(0, limit),
      ...(includeRecent ? { recent: await recentSessions(limit) } : {}),
    };
  }

  const params = new URLSearchParams();
  params.set('q', query);
  params.set('limit', String(limit));
  if (options.role === 'user' || options.role === 'assistant') params.set('role', options.role);
  if (options.directory) params.set('directory', String(options.directory));
  if (options.lifecycle) params.set('lifecycle', options.lifecycle);

  const res = await ocGet(`/api/openchamber/message-search/sessions?${params.toString()}`);
  if (res.status === 503) throw new Error('OpenChamber 消息搜索索引未开启');
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(`OpenChamber 消息搜索失败（${res.status}）：${text.slice(0, 300)}`);
  }
  const raw = await res.json();
  if (raw.status === 'query-too-short') {
    return {
      status: 'query-too-short',
      hits: [],
      ...(includeRecent ? { recent: await recentSessions(limit) } : {}),
    };
  }

  const baseHits = (raw.hits || [])
    .map((h) => ({
      sessionId: String(h.sessionId || ''),
      title: String(h.sessionTitle || ''),
      directory: String(h.directory || ''),
      archived: Boolean(h.archived),
      messageId: String(h.messageId || ''),
      role: String(h.role || '') === 'user' ? 'user' : 'assistant',
      createdAt: h.createdAt ? new Date(Number(h.createdAt)).toISOString() : '',
      snippet: String(h.snippet || ''),
      matchCount: Number(h.matchCount) || 0,
    }))
    .filter((h) => h.sessionId);

  const contentHits = await Promise.all(
    baseHits.map(async (h) => {
      const st = await sessionStatus(h.sessionId);
      return {
        ...h,
        title: h.title || st.title || '',
        directory: h.directory || st.directory || '',
        archived: h.archived || Boolean(st.archived),
        busy: st.exists ? Boolean(st.busy) : false,
        ...(st.outcome ? { outcome: st.outcome } : {}),
        ...(st.updatedAt ? { updatedAt: new Date(st.updatedAt).toISOString() } : {}),
        ...(st.unreadable ? { unreadable: true } : {}),
      };
    }),
  );

  const byId = new Map(contentHits.map((h) => [h.sessionId, h]));
  if (match === 'both') {
    for (const h of titleHits) {
      const existing = byId.get(h.sessionId);
      if (existing) existing.titleMatch = true;
      else byId.set(h.sessionId, h);
    }
  }
  const hits = [...byId.values()];

  const totalSessions =
    raw.totals && typeof raw.totals.sessions === 'number' ? raw.totals.sessions : undefined;
  return {
    status: 'ok',
    match,
    hits,
    ...(totalSessions !== undefined ? { totalSessions } : {}),
    ...(includeRecent ? { recent: await recentSessions(limit) } : {}),
  };
}
