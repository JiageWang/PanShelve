import { useCallback, useEffect, useMemo, useState } from 'react';
import { Activity, RefreshCw, Search } from 'lucide-react';
import { get } from '../lib/api';
import { Empty } from '../lib/ui';

const LEVELS = [
  { key: 'all', label: '全部' },
  { key: 'error', label: '错误' },
  { key: 'warn', label: '警告' },
  { key: 'info', label: '信息' },
];

export default function LogsPage({ tick }: { tick: number }) {
  const [logs, setLogs] = useState<any[]>([]);
  const [level, setLevel] = useState('all');
  const [keyword, setKeyword] = useState('');
  const [loading, setLoading] = useState(false);
  const [loadErr, setLoadErr] = useState('');
  const [autoRefresh, setAutoRefresh] = useState(true);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await get('/api/logs?limit=300');
      setLogs(Array.isArray(data) ? data : []);
      setLoadErr('');
    } catch (e: any) { setLoadErr(e.message || '日志加载失败'); }
    finally { setLoading(false); }
  }, []);

  useEffect(() => { void load(); }, [load, tick]);

  useEffect(() => {
    if (!autoRefresh) return;
    const timer = window.setInterval(() => { void load(); }, 10000);
    return () => window.clearInterval(timer);
  }, [autoRefresh, load]);

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    return logs.filter(l => {
      if (level !== 'all' && String(l.level).toLowerCase() !== level) return false;
      if (!kw) return true;
      return [l.message, l.module, l.level, l.detail].some(v => String(v || '').toLowerCase().includes(kw));
    });
  }, [logs, level, keyword]);

  const levelClass = (lv: string) => lv === 'error' ? 'text-[var(--danger)]' : lv === 'warn' ? 'text-[var(--warning)]' : 'text-[var(--info)]';

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <section className="panel p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <div className="segment">
              {LEVELS.map(l => (
                <button key={l.key} type="button" data-active={level === l.key} onClick={() => setLevel(l.key)} className="segment-item">{l.label}</button>
              ))}
            </div>
            <div className="relative">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
              <input className="input h-9 w-56 py-0 pl-8 text-xs" placeholder="过滤模块或日志内容…" value={keyword} onChange={e => setKeyword(e.target.value)} />
            </div>
          </div>
          <div className="flex items-center gap-3 text-xs text-[var(--text-muted)]">
            <span>共 {filtered.length} 条</span>
            <label className="flex cursor-pointer items-center gap-1.5">
              <input type="checkbox" checked={autoRefresh} onChange={e => setAutoRefresh(e.target.checked)} />
              自动刷新
            </label>
            <button type="button" className="btn-ghost h-8 px-2.5 py-0 text-xs" onClick={() => void load()} disabled={loading}>
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
            </button>
          </div>
        </div>

        {loadErr && <div role="alert" className="notice notice-err mt-3">{loadErr}</div>}

        <div className="mt-4 max-h-[calc(100vh-260px)] min-h-[320px] space-y-1 overflow-y-auto rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-2.5 font-mono tabular-nums text-[11px]">
          {filtered.length === 0 ? <Empty text={logs.length === 0 ? '暂无系统日志' : '当前过滤条件下无日志'} /> : filtered.map(l => (
            <div key={l.id} className="flex flex-wrap items-start gap-x-3 gap-y-1 rounded-[8px] border border-transparent bg-[var(--surface)] px-3 py-2">
              <span className="shrink-0 text-[var(--text-muted)]">{String(l.createdAt || '').replace('T', ' ').slice(0, 19)}</span>
              <span className={`shrink-0 uppercase font-semibold ${levelClass(String(l.level || ''))}`}>{l.level}</span>
              <span className="shrink-0 text-[var(--text-muted)]">[{l.module}]</span>
              <span className="min-w-0 flex-1 break-all text-[var(--ink)]">{l.message}</span>
              {l.detail && <pre className="w-full overflow-x-auto whitespace-pre-wrap rounded-[6px] bg-[var(--surface-subtle)] p-2 text-[11px] text-[var(--text-secondary)]">{typeof l.detail === 'string' ? l.detail : JSON.stringify(l.detail)}</pre>}
            </div>
          ))}
        </div>
        <div className="mt-3 flex items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
          <Activity className="h-3.5 w-3.5" /> 日志实时记录转存、刮削、网盘保活与调度任务的执行情况，最多展示最近 300 条。
        </div>
      </section>
    </div>
  );
}
