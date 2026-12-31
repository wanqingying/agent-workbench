import { searchSessions, type MatchMode, type RequireMode } from './session-search.ts';

const COOKIE_PREFIX = 'oc_ui_session_';
const TIMEOUT_MS = 8_000;

function resolveBase() {
  return (
    process.env.OPENCHAMBER_BASE_URL ||
    `http://127.0.0.1:${process.env.OPENCHAMBER_PORT || 3001}`
  ).replace(/\/+$/, '');
}

function resolvePassword() {
  return process.env.OPENCHAMBER_UI_PASSWORD || '';
}

function cookieFrom(res: Response) {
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

let cached: { base: string; password: string; cookie: string } | null = null;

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

async function ocGet(pathname: string) {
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

export interface SearchInput {
  query?: string;
  keywords?: string[];
  require?: RequireMode;
  match?: MatchMode;
  role?: 'user' | 'assistant';
  directory?: string;
  lifecycle?: 'active' | 'archived' | 'all';
  days?: number;
  include_children?: boolean;
  include_tmp?: boolean;
  includeRecent?: boolean;
  limit?: number;
}

// Never use a partial page as a filter: high-ranking hits can be outside the requested scope.
async function indexedSessions(term: string, role?: SearchInput['role']): Promise<string[] | undefined> {
  const params = new URLSearchParams({ q: term, limit: '50', lifecycle: 'all' });
  if (role) params.set('role', role);
  try {
    const res = await ocGet(`/api/openchamber/message-search/sessions?${params}`);
    if (!res.ok) return;
    const data = await res.json();
    if (data.status !== 'ok' || data.next || data.index?.backfill?.state !== 'done' ||
        !data.index.lifecycleComplete || !Array.isArray(data.hits) || !data.hits.length) return;
    const ids = new Set<string>(data.hits.map((h: { sessionId: string }) => h.sessionId));
    if (ids.size !== data.totals?.sessions || [...ids].some(id => !id)) return;
    // The current turn may not have reached the index yet.
    if (process.env.OPENCODE_SESSION_ID) ids.add(process.env.OPENCODE_SESSION_ID);
    return [...ids];
  } catch {
    return; // Local search works without OpenChamber.
  }
}

export async function searchSessionMessages(options: SearchInput = {}, dbPath?: string) {
  const match = options.match ?? (options.role ? 'content' : 'both');
  const query = options.query?.trim() ?? '';
  const candidateIds = !options.keywords?.length && match !== 'title' && [...query].length >= 3
    ? await indexedSessions(query, options.role) : undefined;
  const result = await searchSessions({
    query, match, candidateIds, dbPath,
    keywords: options.keywords, require: options.require, role: options.role,
    directory: options.directory, days: options.days, limit: options.limit ?? 10,
    includeArchived: options.lifecycle !== 'active',
    archivedOnly: options.lifecycle === 'archived',
    includeChildren: options.include_children, includeTmp: options.include_tmp,
    includeRecent: options.includeRecent,
  });
  if (result.status !== 'ok') return result;
  return {
    status: result.status, match, source: candidateIds ? 'fts+local' : 'local',
    totalSessions: result.total, truncated: result.truncated, hint: result.hint,
    recent: result.recent,
    hits: result.hits.map(({ session, matches, title_match, at, ...hit }) => ({
      sessionId: session, matchCount: matches, titleMatch: title_match, ...hit,
    })),
  };
}
