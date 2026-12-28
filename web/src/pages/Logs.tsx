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

  const levelClass = (lv: string) => lv === 'error' ? 'text-[#F08AA0]' : lv === 'warn' ? 'text-[#E6B86B]' : 'text-[#7BCDE8]';

  return (
    <div className="space-y-5">
      <section className="panel p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-1.5">
            {LEVELS.map(l => (
              <button key={l.key} type="button" onClick={() => setLevel(l.key)}
                className={`rounded-lg border px-3 py-1.5 text-xs transition ${level === l.key
                  ? 'border-[#A09DEE]/60 bg-[#A09DEE]/15 text-[#D6D3FB]'
                  : 'border-[#38325A] bg-[#100E1D] text-[#8A83AC] hover:border-[#4B4472] hover:text-[#EFEDFC]'}`}>
                {l.label}
              </button>
            ))}
            <div className="relative ml-2">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[#8A83AC]" />
              <input className="input w-56 py-1.5 pl-8 text-xs" placeholder="过滤模块或日志内容…" value={keyword} onChange={e => setKeyword(e.target.value)} />
            </div>
          </div>
          <div className="flex items-center gap-3 text-xs text-[#8A83AC]">
            <span>共 {filtered.length} 条</span>
            <label className="flex cursor-pointer items-center gap-1.5">
              <input type="checkbox" checked={autoRefresh} onChange={e => setAutoRefresh(e.target.checked)} className="accent-[#A09DEE]" />
              自动刷新
            </label>
            <button type="button" className="btn-ghost py-1 text-xs" onClick={() => void load()} disabled={loading}>
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
            </button>
          </div>
        </div>

        {loadErr && <div className="mt-3 rounded-xl border border-[#F08AA0]/30 bg-[#F08AA0]/12 px-3 py-2 text-xs text-[#F08AA0]">{loadErr}</div>}

        <div className="mt-4 max-h-[calc(100vh-260px)] min-h-[320px] space-y-1.5 overflow-y-auto rounded-xl border border-[#2A2542] bg-[#100E1D] p-3 font-mono tabular-nums text-xs">
          {filtered.length === 0 ? <Empty text={logs.length === 0 ? '暂无系统日志' : '当前过滤条件下无日志'} /> : filtered.map(l => (
            <div key={l.id} className="flex flex-wrap items-start gap-x-3 gap-y-1 rounded-lg bg-[#1D1A31] px-3 py-2">
              <span className="shrink-0 text-[#8A83AC]">{String(l.createdAt || '').replace('T', ' ').slice(0, 19)}</span>
              <span className={`shrink-0 uppercase font-semibold ${levelClass(String(l.level || ''))}`}>{l.level}</span>
              <span className="shrink-0 text-[#8A83AC]">[{l.module}]</span>
              <span className="min-w-0 flex-1 break-all text-[#EFEDFC]">{l.message}</span>
              {l.detail && <pre className="w-full overflow-x-auto whitespace-pre-wrap rounded bg-[#0B0A14] p-2 text-[11px] text-[#8A83AC]">{typeof l.detail === 'string' ? l.detail : JSON.stringify(l.detail)}</pre>}
            </div>
          ))}
        </div>
        <div className="mt-3 flex items-center gap-1.5 text-[11px] text-[#8A83AC]">
          <Activity className="h-3.5 w-3.5" /> 日志实时记录转存、刮削、网盘保活与调度任务的执行情况，最多展示最近 300 条。
        </div>
      </section>
    </div>
  );
}
