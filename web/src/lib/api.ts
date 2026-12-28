// 登录令牌仅存于服务端签发的 HttpOnly Cookie，前端只保留一个非敏感登录标记，
// 供页面判断登录态与 SSE 重连使用；XSS 无法读取真实凭证。
const AUTH_FLAG = 'panshelve_auth';

export function getToken(): string {
  return localStorage.getItem(AUTH_FLAG) || '';
}
export function setToken(ok: string): void {
  if (ok) localStorage.setItem(AUTH_FLAG, '1');
  else localStorage.removeItem(AUTH_FLAG);
}

export class ApiError extends Error {
  constructor(public status: number, message: string) { super(message); }
}

export async function apiRaw<T = any>(path: string, opts: RequestInit = {}): Promise<{ data: T; headers: Headers }> {
  const headers: Record<string, string> = {
    ...(opts.body && typeof opts.body === 'string' ? { 'Content-Type': 'application/json' } : {}),
    ...(opts.headers as Record<string, string> || {}),
  };
  const res = await fetch(path, { ...opts, headers, credentials: 'same-origin' });
  const text = await res.text();
  let data: any;
  try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!res.ok) {
    if (res.status === 401 && !path.includes('/auth/login')) {
      setToken('');
      window.dispatchEvent(new Event('panshelve:logout'));
    }
    if (res.status === 403 && data?.mustChangePassword && !path.includes('/auth/password')) {
      window.dispatchEvent(new Event('panshelve:must-change-password'));
    }
    throw new ApiError(res.status, data?.error || `请求失败 (${res.status})`);
  }
  return { data: data as T, headers: res.headers };
}

export async function api<T = any>(path: string, opts: RequestInit = {}): Promise<T> {
  return (await apiRaw<T>(path, opts)).data;
}

export const get = <T = any>(p: string) => api<T>(p);
export const getWithHeaders = <T = any>(p: string, opts?: RequestInit) => apiRaw<T>(p, opts);
export const post = <T = any>(p: string, body?: any) => api<T>(p, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) });
export const postAbort = <T = any>(p: string, body: any, signal: AbortSignal) =>
  api<T>(p, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body), signal });
export const put = <T = any>(p: string, body: any) => api<T>(p, { method: 'PUT', body: JSON.stringify(body) });
export const del = <T = any>(p: string) => api<T>(p, { method: 'DELETE' });

export function connectEvents(onEvent: (topic: string, data: any) => void, onStatus?: (connected: boolean) => void): () => void {
  let es: EventSource | null = null;
  let closed = false;
  let retry: number | undefined;
  const topics = ['job', 'log', 'resource', 'drive', 'system', 'settings', 'medialib'];

  const connect = () => {
    if (closed || !getToken()) return;
    es = new EventSource('/api/events');
    es.addEventListener('connected', () => onStatus?.(true));
    es.onerror = () => {
      onStatus?.(false);
      es?.close();
      if (!closed && getToken()) retry = window.setTimeout(connect, 3000);
    };
    for (const t of topics) {
      es.addEventListener(t, (e: MessageEvent) => {
        try { onEvent(t, JSON.parse(e.data)); } catch { /* ignore */ }
      });
    }
  };
  connect();
  return () => {
    closed = true;
    if (retry) clearTimeout(retry);
    es?.close();
  };
}

export function formatBytes(n: number): string {
  if (!n || n <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${units[i]}`;
}

export const DRIVE_META: Record<string, { label: string; color: string; short: string }> = {
  quark:  { label: '夸克网盘', color: 'bg-[var(--drive-quark)]/10 text-[var(--drive-quark)] border-[var(--drive-quark)]/20', short: '夸克' },
  aliyun: { label: '阿里云盘', color: 'bg-[var(--drive-aliyun)]/10 text-[var(--drive-aliyun)] border-[var(--drive-aliyun)]/20', short: '阿里' },
  baidu:  { label: '百度网盘', color: 'bg-[var(--drive-baidu)]/10 text-[var(--drive-baidu)] border-[var(--drive-baidu)]/20', short: '百度' },
  pan115: { label: '115 网盘', color: 'bg-[var(--drive-115)]/10 text-[var(--drive-115)] border-[var(--drive-115)]/20', short: '115' },
};

export const MEDIA_LABEL: Record<string, string> = { movie: '电影', tv: '剧集' };
