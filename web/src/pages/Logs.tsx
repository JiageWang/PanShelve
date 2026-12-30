import { useCallback, useEffect, useMemo, useState } from 'react';
import { ChevronDown, ChevronUp, Filter, RefreshCw, RotateCcw, Search, X } from 'lucide-react';
import { get } from '../lib/api';
import { Empty, levelMeta, Notice, PageHeader } from '../lib/ui';

const LEVELS = [
  { key: 'all', label: '全部' },
  { key: 'error', label: '错误' },
  { key: 'warn', label: '警告' },
  { key: 'info', label: '信息' },
];
const LIMITS = [100, 200, 300, 500];

const formatTime = (v: any) => String(v || '').replace('T', ' ').slice(0, 19);
const detailText = (detail: any) => detail ? (typeof detail === 'string' ? detail : JSON.stringify(detail)) : '';

export default function LogsPage({ tick }: { tick: number }) {
  const [logs, setLogs] = useState<any[]>([]);
  const [level, setLevel] = useState('all');
  const [module, setModule] = useState('');
  const [keyword, setKeyword] = useState('');
  const [sort, setSort] = useState<'newest' | 'oldest'>('newest');
  const [limit, setLimit] = useState(300);
  const [loading, setLoading] = useState(false);
  const [loadErr, setLoadErr] = useState('');
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [showFilters, setShowFilters] = useState(false);
  const [expanded, setExpanded] = useState<Record<number, boolean>>({});

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await get(`/api/logs?limit=${limit}`);
      setLogs(Array.isArray(data) ? data : []);
      setLoadErr('');
    } catch (e: any) { setLoadErr(e.message || '日志加载失败'); }
    finally { setLoading(false); }
  }, [limit]);

  useEffect(() => { void load(); }, [load, tick]);

  useEffect(() => {
    if (!autoRefresh) return;
    const timer = window.setInterval(() => { void load(); }, 10000);
    return () => window.clearInterval(timer);
  }, [autoRefresh, load]);

  const modules = useMemo(() => {
    const counts = new Map<string, number>();
    logs.forEach(l => {
      const m = String(l.module || '').trim();
      if (m) counts.set(m, (counts.get(m) || 0) + 1);
    });
    return Array.from(counts.entries()).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([m]) => m);
  }, [logs]);

  const levelCounts = useMemo(() => ({
    all: logs.length,
    error: logs.filter(l => String(l.level).toLowerCase() === 'error').length,
    warn: logs.filter(l => String(l.level).toLowerCase() === 'warn').length,
    info: logs.filter(l => String(l.level).toLowerCase() === 'info').length,
  }), [logs]);

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    const rows = logs.filter(l => {
      if (level !== 'all' && String(l.level).toLowerCase() !== level) return false;
      if (module && String(l.module || '') !== module) return false;
      if (!kw) return true;
      return [l.message, l.module, l.level, l.detail].some(v => detailText(v).toLowerCase().includes(kw));
    });
    return sort === 'oldest' ? [...rows].reverse() : rows;
  }, [logs, level, module, keyword, sort]);

  const activeFilters = useMemo(() => {
    const items: { key: string; label: string; clear: () => void }[] = [];
    if (level !== 'all') items.push({ key: 'level', label: `级别：${LEVELS.find(l => l.key === level)?.label || level}`, clear: () => setLevel('all') });
    if (module) items.push({ key: 'module', label: `模块：${module}`, clear: () => setModule('') });
    if (keyword.trim()) items.push({ key: 'keyword', label: `关键词：${keyword.trim()}`, clear: () => setKeyword('') });
    return items;
  }, [level, module, keyword]);

  const resetFilters = () => { setLevel('all'); setModule(''); setKeyword(''); };
  const toggleDetail = (id: number) => setExpanded(prev => ({ ...prev, [id]: !prev[id] }));

  const chip = (active: boolean, onClick: () => void, children: React.ReactNode) => (
    <button key={String(children)} type="button" aria-pressed={active} onClick={onClick}
      className={`chip inline-flex h-8 items-center border px-2.5 text-xs transition duration-150 ${active
        ? 'border-[var(--focus)] bg-[var(--brand-pale)] font-semibold text-[var(--ink)]'
        : 'border-[var(--border)] bg-[var(--surface)] text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--ink)]'}`}>
      {children}
    </button>
  );

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <PageHeader title="系统日志" subtitle="按级别、模块与关键词即时过滤运行日志" />
      {/* 筛选与操作区：与媒体库保持一致的通栏分段 + 搜索 + 操作 */}
      <div className="panel flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="segment" role="tablist" aria-label="日志级别筛选">
          {LEVELS.map(l => (
            <button key={l.key} type="button" role="tab" aria-selected={level === l.key}
              data-active={level === l.key} onClick={() => setLevel(l.key)} className="segment-item">
              {l.label} <span className="text-xs opacity-70">{levelCounts[l.key as keyof typeof levelCounts]}</span>
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
            <input className="input h-9 w-44 py-0 pl-8 pr-8 text-xs" aria-label="过滤模块或日志内容"
              placeholder="搜索模块或日志内容…" value={keyword} onChange={e => setKeyword(e.target.value)} />
            {keyword && (
              <button type="button" className="icon-btn absolute right-1 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]"
                aria-label="清空关键词" onClick={() => setKeyword('')}>
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
          <button type="button" className="btn-ghost h-9 py-0 text-xs" onClick={() => void load()} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> {loading ? '刷新中' : '刷新日志'}
          </button>
        </div>
      </div>

      {/* 工具行：自动刷新、常驻排序与条数、筛选开关 */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-xs text-[var(--text-muted)]">
        <label className="flex cursor-pointer items-center gap-2 text-[var(--text-secondary)]">
          <input type="checkbox" checked={autoRefresh} onChange={e => setAutoRefresh(e.target.checked)} />
          自动刷新<span className="hidden sm:inline">（每 10 秒）</span>
        </label>
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          <label className="inline-flex items-center gap-1.5 text-[var(--text-muted)]" htmlFor="logs-sort">
            排序
            <select id="logs-sort" className="input h-8 w-auto min-w-[96px] py-0 text-xs" value={sort} onChange={e => setSort(e.target.value as 'newest' | 'oldest')}>
              <option value="newest">最新优先</option><option value="oldest">最早优先</option>
            </select>
          </label>
          <label className="inline-flex items-center gap-1.5 text-[var(--text-muted)]" htmlFor="logs-limit">
            条数
            <select id="logs-limit" className="input h-8 w-auto min-w-[78px] py-0 text-xs" value={limit} onChange={e => setLimit(Number(e.target.value))}>
              {LIMITS.map(n => <option key={n} value={n}>{n} 条</option>)}
            </select>
          </label>
          <button type="button" className={`btn-ghost h-8 py-0 text-xs ${showFilters ? 'border-[var(--focus)] bg-[var(--brand-pale)] text-[var(--ink)]' : ''}`}
            aria-expanded={showFilters} aria-controls="logs-filters" onClick={() => setShowFilters(!showFilters)}>
            <Filter className="h-3.5 w-3.5" /> 筛选{activeFilters.length > 0 && <span className="rounded-full bg-[var(--ink)] px-1.5 text-xs font-bold text-white">{activeFilters.length}</span>}
          </button>
        </div>
      </div>

      {/* 已选条件：收起筛选面板后仍可见，支持逐项移除 */}
      {activeFilters.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-[var(--text-muted)]" aria-label="已选筛选条件">
          <span className="mr-1">已选</span>
          {activeFilters.map(f => (
            <button key={f.key} type="button" onClick={f.clear}
              className="inline-flex min-h-[24px] items-center gap-1 rounded-[6px] border border-[var(--border)] bg-[var(--surface)] px-2 py-0.5 text-[var(--text-secondary)] transition hover:border-[var(--border-strong)] hover:text-[var(--ink)]"
              aria-label={`移除筛选条件：${f.label}`}>
              {f.label}<X className="h-3 w-3" />
            </button>
          ))}
          <button type="button" className="text-link ml-1 text-xs" onClick={resetFilters}>清除全部</button>
        </div>
      )}

      {/* 筛选面板：按模块进一步收敛，条件变更即时生效 */}
      {showFilters && (
        <div id="logs-filters" className="filter-enter space-y-4 rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-4">
          <div>
            <div id="log-module-label" className="label !mb-2">模块</div>
            <div role="group" aria-labelledby="log-module-label" className="flex flex-wrap gap-1.5">
              {chip(module === '', () => setModule(''), '全部模块')}
              {modules.map(m => chip(module === m, () => setModule(m), m))}
            </div>
          </div>
          <div className="flex items-center justify-between border-t border-[var(--border)] pt-3 text-xs text-[var(--text-muted)]">
            <span>筛选即时生效，无需重新加载</span>
            <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={resetFilters} disabled={activeFilters.length === 0}>
              <RotateCcw className="h-3.5 w-3.5" /> 重置筛选
            </button>
          </div>
        </div>
      )}

      {loadErr && (
        <Notice kind="err" message={loadErr}
          action={<button type="button" className="text-link text-xs" onClick={() => void load()}>重试</button>} />
      )}

      <div className="flex flex-wrap items-center gap-2 px-0.5 text-xs text-[var(--text-muted)]" aria-busy={loading}>
        {loading && (
          <span role="status" aria-live="polite" aria-atomic="true" className="inline-flex items-center gap-1.5 text-[var(--ink)]">
            <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--brand)]" />
            正在刷新日志
          </span>
        )}
        <span>{loading ? '· ' : ''}显示 {filtered.length} / {logs.length} 条日志</span>
      </div>

      {filtered.length === 0 ? (
        <Empty text={logs.length === 0 ? '暂无系统日志' : '当前过滤条件下无日志'} action={
          logs.length > 0 ? <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={resetFilters}>重置筛选条件</button> : undefined
        } />
      ) : (
        <div className="panel divide-y divide-[var(--border-subtle)] overflow-hidden">
          {filtered.map(l => {
            const meta = levelMeta(String(l.level || ''));
            const detail = detailText(l.detail);
            const isExpanded = !!expanded[l.id];
            const time = formatTime(l.createdAt);
            return (
              <div key={l.id} className="group list-row flex items-start gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span className={`chip shrink-0 border ${meta.cls}`}>{meta.label}</span>
                    <span className="min-w-0 break-words text-sm font-semibold text-[var(--ink)]" title={l.message}>{l.message}</span>
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-[var(--text-muted)]">
                    <span className="text-[var(--text-secondary)]">[{l.module}]</span>
                    {detail && (
                      <>
                        <span aria-hidden="true">·</span>
                        <button type="button" className="text-link inline-flex items-center gap-0.5 text-xs" aria-expanded={isExpanded} aria-controls={`log-detail-${l.id}`} onClick={() => toggleDetail(l.id)}>
                          {isExpanded ? '收起详情' : '查看详情'}
                          {isExpanded ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />}
                        </button>
                      </>
                    )}
                  </div>
                  {detail && isExpanded && (
                    <pre id={`log-detail-${l.id}`} className="surface-inset mt-2 max-h-56 overflow-auto whitespace-pre-wrap p-2.5 font-mono text-xs leading-relaxed text-[var(--text-secondary)]">{detail}</pre>
                  )}
                </div>
                <span className="shrink-0 pt-0.5 font-mono tabular-nums text-xs text-[var(--text-muted)]" title={time}>
                  <span className="hidden sm:inline">{time}</span>
                  <span className="sm:hidden">{time.slice(11)}</span>
                </span>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
