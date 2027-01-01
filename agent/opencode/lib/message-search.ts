import { searchSessions, type MatchMode, type RequireMode } from './session-search.ts';

import path from 'node:path';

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

// The HTTP search page omits per-session sync times. Read matches and watermarks
// from one local snapshot; an unavailable or unfamiliar index is optional.
async function indexedSessions(term: string, file: string) {
  let db;
  try {
    const { DatabaseSync } = await import('node:sqlite');
    db = new DatabaseSync(file, { readOnly: true });
    db.exec('begin');
    if (db.prepare("select value from meta where key='schema'").get()?.value !== '5') return;
    const rows = db.prepare(`select distinct session_id from messages
      where seq in (select rowid from messages_fts where messages_fts match ?)`).all(`"${term.replaceAll('"', '""')}"`);
    // A negative still lets searchSessions skip unchanged, fully synced sessions.
    const hits = new Set(rows.map(row => String(row.session_id)));
    const synced = new Map<string, number>();
    for (const row of db.prepare('select id, synced_updated_at from sessions where revert_id is null').iterate()) {
      if (typeof row.synced_updated_at === 'number') synced.set(String(row.id), row.synced_updated_at);
    }
    return { hits, synced };
  } catch {
    return;
  } finally {
    db?.close();
  }
}

export async function searchSessionMessages(options: SearchInput = {}, dbPath?: string, indexPath?: string) {
  const match = options.match ?? (options.role ? 'content' : 'both');
  const query = options.query?.trim() ?? '';
  const dir = process.env.OPENCHAMBER_DATA_DIR;
  const file = indexPath ?? (!dbPath && dir ? path.join(dir, 'message-search.sqlite') : undefined);
  const index = file && !options.include_children && !options.keywords?.length && match !== 'title' &&
    [...query].length >= 3 && !/[\r\n\0]/.test(query) ? await indexedSessions(query, file) : undefined;
  const result = await searchSessions({
    query, match, index, dbPath,
    keywords: options.keywords, require: options.require, role: options.role,
    directory: options.directory, days: options.days, limit: options.limit ?? 10,
    includeArchived: options.lifecycle !== 'active',
    archivedOnly: options.lifecycle === 'archived',
    includeChildren: options.include_children, includeTmp: options.include_tmp,
    includeRecent: options.includeRecent,
  });
  if (result.status !== 'ok') return result;
  return {
    status: result.status, match, source: index ? 'fts+local' : 'local',
    totalSessions: result.total, truncated: result.truncated, hint: result.hint,
    recent: result.recent,
    hits: result.hits.map(({ session, matches, title_match, at, ...hit }) => ({
      sessionId: session, matchCount: matches, titleMatch: title_match, ...hit,
    })),
  };
}
