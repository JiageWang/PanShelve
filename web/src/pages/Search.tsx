import { useEffect, useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, ChevronUp, CloudDownload, ExternalLink, Film, Filter, Link2, RotateCcw, Search, Square, Tv, X } from 'lucide-react';
import { DRIVE_META, formatBytes, get, post } from '../lib/api';
import { Empty, Modal, ModalCloseButton, Notice, PageHeader } from '../lib/ui';

// 前端访问兜底超时（后端在线抓取整体超时为 60 秒，会先返回部分结果与超时提示；
// 兜底需略大于后端超时，避免后端尚未返回部分结果就被前端提前中断）
const SEARCH_TIMEOUT_MS = 75000;

const RESOLUTIONS = ['2160p', '1080p', '720p', '480p', '4K'];

function toggle(list: string[], value: string): string[] {
  return list.includes(value) ? list.filter(v => v !== value) : [...list, value];
}
function normalizeTag(v: string): string {
  if (v === '4k' || v === 'uhd' || v === 'ultrahd') return '2160p';
  if (v === 'fhd' || v === 'fullhd') return '1080p';
  if (v === 'hd') return '720p';
  return v;
}
// 与后端一致的严格词元匹配：1080p 不会命中 2160p，仅在 HDR/Dolby 族允许词元前缀
function matchAny(value: string | undefined, allowed: string[]): boolean {
  if (!allowed.length) return true;
  const tokens = new Set((value || '').toLowerCase().split(/[^\p{L}\p{N}.-]+/u)
    .map(t => normalizeTag(t.replace(/^[.-]+|[.-]+$/g, ''))).filter(Boolean));
  return allowed.some(raw => {
    const a = normalizeTag(raw.trim().toLowerCase().replace(/^[.-]+|[.-]+$/g, ''));
    if (!a) return false;
    if (tokens.has(a)) return true;
    return a.length >= 3 && (a.startsWith('hdr') || a.startsWith('dolby')) &&
      Array.from(tokens).some(t => t.startsWith(a));
  });
}
// 分享链接唯一键：网盘类型 + 分享码（与后端 LinkKey 对齐）
function linkKey(r: any): string {
  const drive = String(r?.driveType || '').trim().toLowerCase();
  let code = String(r?.shareCode || '').trim();
  if (!code) {
    const u = String(r?.shareUrl || '').trim().replace(/\/+#?$/, '').replace(/^https?:\/\//, '').replace(/^www\./, '');
    code = 'url:' + u;
  }
  return `${drive}:${code}`;
}

export default function SearchPage({ focusTick = 0, active = true }: { focusTick?: number; active?: boolean }) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [keyword, setKeyword] = useState('');
  const [online, setOnline] = useState(true);
  const [items, setItems] = useState<any[]>([]);
  const [loading, setLoading] = useState(false);
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const showMsg = (text: string, err = false) => { setMsg(text); setMsgErr(err); };
  const [timedOut, setTimedOut] = useState(false);
  const [pasteOpen, setPasteOpen] = useState(false);
  const [pasteUrl, setPasteUrl] = useState('');
  const [pasteErr, setPasteErr] = useState('');
  const [pasteBusy, setPasteBusy] = useState(false);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [previewingId, setPreviewingId] = useState<number | null>(null);
  const [submittedIds, setSubmittedIds] = useState<number[]>([]);
  const [preview, setPreview] = useState<{ resource: any; data: any } | null>(null);
  const [pvMediaType, setPvMediaType] = useState('movie');
  const [pvSelectedId, setPvSelectedId] = useState('');
  const [pvSeasons, setPvSeasons] = useState<number[]>([]);
  const [pvLoading, setPvLoading] = useState(false);
  const [expandedSeason, setExpandedSeason] = useState<number | null>(null);
  const [manualOpen, setManualOpen] = useState(false);
  const [manualTitle, setManualTitle] = useState('');
  const [manualYear, setManualYear] = useState('');
  const [manualCandidates, setManualCandidates] = useState<any[]>([]);
  const [manualSearching, setManualSearching] = useState(false);
  const [manualError, setManualError] = useState('');
  const [pvOverride, setPvOverride] = useState<{ manualTitle?: string; tmdbId?: number }>({});
  const [allowNoMeta, setAllowNoMeta] = useState(false);
  const submittingRef = useRef<Set<number>>(new Set());
  const [showFilters, setShowFilters] = useState(false);
  const [hasResults, setHasResults] = useState(false);
  const [stopped, setStopped] = useState(false);
  const [channelsDone, setChannelsDone] = useState(0);
  const [channelsTotal, setChannelsTotal] = useState(0);
  const abortRef = useRef<AbortController | null>(null);
  const stopReason = useRef<'user' | 'timeout' | null>(null);

  const [drives, setDrives] = useState<string[]>([]);
  const [resolutions, setResolutions] = useState<string[]>([]);
  const [minScore, setMinScore] = useState(0);
  const [minSizeMB, setMinSizeMB] = useState(0);
  const [maxSizeGB, setMaxSizeGB] = useState(0);
  const [hdrOnly, setHdrOnly] = useState(false);
  const [language, setLanguage] = useState('');
  const [sortBy, setSortBy] = useState('score');

  // 已选条件摘要：折叠筛选面板后仍可感知当前条件并逐项移除
  const activeFilters = useMemo(() => {
    const out: { key: string; label: string; clear: () => void }[] = [];
    drives.forEach(d => out.push({
      key: `drive-${d}`, label: DRIVE_META[d]?.label || d,
      clear: () => setDrives(prev => prev.filter(x => x !== d)),
    }));
    resolutions.forEach(r => out.push({
      key: `res-${r}`, label: r,
      clear: () => setResolutions(prev => prev.filter(x => x !== r)),
    }));
    if (hdrOnly) out.push({ key: 'hdr', label: 'HDR / 杜比', clear: () => setHdrOnly(false) });
    if (language) out.push({ key: 'lang', label: language, clear: () => setLanguage('') });
    if (minScore > 0) out.push({ key: 'score', label: `${minScore} 分以上`, clear: () => setMinScore(0) });
    if (minSizeMB > 0) out.push({
      key: 'minSize',
      label: `${minSizeMB >= 1024 ? `${minSizeMB / 1024} GB` : `${minSizeMB} MB`} 以上`,
      clear: () => setMinSizeMB(0),
    });
    if (maxSizeGB > 0) out.push({ key: 'maxSize', label: `${maxSizeGB} GB 以内`, clear: () => setMaxSizeGB(0) });
    return out;
  }, [drives, resolutions, hdrOnly, language, minScore, minSizeMB, maxSizeGB]);
  const filterCount = activeFilters.length;

  const runSearch = async () => {
    abortRef.current?.abort();
    stopReason.current = null;
    const controller = new AbortController();
    abortRef.current = controller;
    setLoading(true); showMsg(''); setTimedOut(false); setStopped(false);
    setItems([]); setHasResults(false); setChannelsDone(0); setChannelsTotal(0);
    // 重新搜索后恢复所有资源的转存按钮为可点击状态
    setSubmittedIds([]); submittingRef.current.clear(); setBusyId(null); setPreview(null);

    let gotItems = 0;
    const gotKeys = new Set<string>();
    const applyChunk = (chunk: any) => {
      if (chunk.type === 'start') {
        setChannelsTotal(chunk.total || 0);
      } else if (Array.isArray(chunk.items) && chunk.items.length) {
        // 同一分享链接只保留评分最高的一条，跨本地与在线频道统一去重。
        // 计数在 updater 外维护，避免 React StrictMode 重复执行 updater 导致计数翻倍。
        const incoming = chunk.items.filter((x: any) => x && x.id);
        if (incoming.length) {
          for (const x of incoming) gotKeys.add(linkKey(x));
          gotItems = gotKeys.size;
          setItems(prev => {
            const byLink = new Map<string, any>();
            for (const x of prev) byLink.set(linkKey(x), x);
            let changed = false;
            for (const x of incoming) {
              const k = linkKey(x);
              const old = byLink.get(k);
              if (!old) { changed = true; byLink.set(k, x); }
              else if ((x.score || 0) > (old.score || 0)) { changed = true; byLink.set(k, x); }
            }
            return changed ? Array.from(byLink.values()) : prev;
          });
          setHasResults(true);
        }
      }
      if (chunk.type === 'channel') {
        setChannelsDone((chunk.channelsOk || 0) + (chunk.channelsBad || 0));
      }
      if (chunk.type === 'done') {
        setTimedOut(!!chunk.timedOut);
        setStopped(!!chunk.stopped);
        if (chunk.message) showMsg(chunk.message, !!chunk.timedOut);
        else if (chunk.stopped) showMsg(`已停止搜索，保留已获取的 ${gotItems} 条结果`);
        else if (online && gotItems === 0) showMsg('未找到匹配资源，请检查频道与代理配置，或尝试放宽筛选条件');
      }
    };

    const timer = window.setTimeout(() => {
      stopReason.current = 'timeout';
      controller.abort();
    }, SEARCH_TIMEOUT_MS);
    try {
      const qs = new URLSearchParams();
      if (keyword.trim()) qs.set('keyword', keyword.trim());
      qs.set('online', online ? 'true' : 'false');
      drives.forEach(d => qs.append('driveType', d));
      resolutions.forEach(r => qs.append('resolution', r));
      if (minScore > 0) qs.set('minScore', String(minScore));
      if (minSizeMB > 0) qs.set('minSizeMB', String(minSizeMB));
      if (maxSizeGB > 0) qs.set('maxSizeGB', String(maxSizeGB));
      if (hdrOnly) qs.append('hdr', 'HDR');
      if (language) qs.set('language', language);
      if (sortBy !== 'score') qs.set('sort', sortBy);
      const resp = await fetch('/api/search/stream?' + qs.toString(), {
        signal: controller.signal,
        credentials: 'same-origin',
      });
      if (!resp.ok || !resp.body) throw new Error(`搜索失败 (${resp.status})`);
      const reader = resp.body.getReader();
      const decoder = new TextDecoder();
      let buffer = '';
      const flush = (frame: string) => {
        const line = frame.split('\n').find(l => l.startsWith('data: '));
        if (!line) return;
        try { applyChunk(JSON.parse(line.slice(6))); } catch { /* ignore */ }
      };
      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let idx: number;
        while ((idx = buffer.indexOf('\n\n')) >= 0) {
          flush(buffer.slice(0, idx));
          buffer = buffer.slice(idx + 2);
        }
      }
      if (buffer.trim()) flush(buffer);
    } catch (e: any) {
      if (stopReason.current === 'user') {
        setStopped(true);
        showMsg(`已停止搜索，保留已获取的 ${gotItems} 条结果`);
      } else if (stopReason.current === 'timeout' || e?.name === 'AbortError') {
        setTimedOut(true);
        showMsg(`搜索超时（超过 ${Math.round(SEARCH_TIMEOUT_MS / 1000)} 秒），已保留已获取的结果，请检查网络或代理配置，或关闭「在线抓取频道」仅查本地索引。`, true);
      } else {
        showMsg(e.message, true);
      }
    } finally {
      window.clearTimeout(timer);
      if (abortRef.current === controller) abortRef.current = null;
      setLoading(false);
    }
  };

  const stopSearch = () => {
    stopReason.current = 'user';
    abortRef.current?.abort();
  };

  // 进入搜索页不自动发起搜索，仅卸载时中断可能正在进行的请求
  useEffect(() => () => abortRef.current?.abort(), []);
  useEffect(() => { if (focusTick > 0) inputRef.current?.focus(); }, [focusTick]);

  // 前端同步过滤，切换条件无需重新抓取在线频道
  const visible = useMemo(() => {
    return items.filter(r => {
      if (drives.length && !drives.includes(r.driveType)) return false;
      if (!matchAny(r.tags?.resolution, resolutions)) return false;
      if (minScore > 0 && (r.score || 0) < minScore) return false;
      const sizeMB = (r.sizeBytes || 0) / (1024 * 1024);
      if (minSizeMB > 0 && sizeMB < minSizeMB) return false;
      if (maxSizeGB > 0 && sizeMB > maxSizeGB * 1024) return false;
      if (hdrOnly && !/hdr|dolby/i.test(`${r.tags?.hdr || ''} ${r.tags?.resolution || ''} ${r.rawTitle || ''}`)) return false;
      if (language && !String(r.tags?.language || r.rawTitle || '').toLowerCase().includes(language.toLowerCase())) return false;
      return true;
    }).sort((a: any, b: any) => {
      if (sortBy === 'size_desc') return (b.sizeBytes || 0) - (a.sizeBytes || 0);
      if (sortBy === 'size_asc') return (a.sizeBytes || 0) - (b.sizeBytes || 0);
      if (sortBy === 'newest') return String(b.publishedAt || '').localeCompare(String(a.publishedAt || '')) || (b.score || 0) - (a.score || 0);
      return (b.score || 0) - (a.score || 0) || (b.id || 0) - (a.id || 0);
    });
  }, [items, drives, resolutions, minScore, minSizeMB, maxSizeGB, hdrOnly, language, sortBy]);

  const resetFilters = () => {
    setDrives([]); setResolutions([]); setMinScore(0); setMinSizeMB(0); setMaxSizeGB(0);
    setHdrOnly(false); setLanguage('');
  };

  const resetManual = (prefill = '') => {
    setManualOpen(false);
    setManualTitle(prefill);
    setManualYear('');
    setManualCandidates([]);
    setManualError('');
    setPvOverride({});
    setAllowNoMeta(false);
  };

  const closePreview = () => {
    setPreview(null);
    resetManual();
  };

  const loadPreview = async (r: any, mediaType: string, override: { manualTitle?: string; tmdbId?: number } = {}) => {
    setPvLoading(true);
    try {
      const body: any = { resourceId: r.id, mediaType, allSeasons: true };
      if (override.tmdbId) body.tmdbId = override.tmdbId;
      if (override.manualTitle) body.manualTitle = override.manualTitle;
      const pv = await post('/api/jobs/preview', body);
      setPreview({ resource: r, data: pv });
      setPvMediaType(pv.mediaType || mediaType);
      setPvSelectedId(pv.recommendedId || pv.files?.[0]?.id || '');
      setPvSeasons((pv.seasons || []).map((g: any) => g.season));
      setExpandedSeason(null);
      setPvOverride(override);
      if (!pv.plan?.tmdbOK) {
        setManualOpen(true);
        setManualTitle(prev => prev.trim() ? prev : (r.title || ''));
      }
    } catch (e: any) {
      showMsg('转存预览失败：' + e.message, true);
      setPreview(null);
    } finally { setPvLoading(false); }
  };

  const startTransfer = async (r: any) => {
    if (submittingRef.current.has(r.id) || submittedIds.includes(r.id) || previewingId === r.id) return;
    setPreviewingId(r.id);
    resetManual(r.title || '');
    await loadPreview(r, r.mediaType || 'movie');
    setPreviewingId(null);
  };

  const searchManualCandidates = async () => {
    const title = manualTitle.trim();
    if (!title) { setManualError('请输入要查询的标题'); return; }
    setManualSearching(true); setManualError(''); setManualCandidates([]);
    try {
      const qs = new URLSearchParams({ title, type: pvMediaType });
      if (manualYear.trim()) qs.set('year', manualYear.trim());
      const d = await get('/api/tmdb/candidates?' + qs.toString());
      const list = d.items || [];
      setManualCandidates(list);
      if (!list.length) setManualError('未找到匹配结果，请更换标题或去掉年份重试');
    } catch (e: any) { setManualError(e.message); }
    finally { setManualSearching(false); }
  };

  const pickCandidate = async (c: any) => {
    if (!preview) return;
    const override = {
      manualTitle: c.title || manualTitle.trim(),
      tmdbId: c.id,
    };
    setManualOpen(false);
    setManualError('');
    await loadPreview(preview.resource, pvMediaType, override);
  };

  const submitTransfer = async (r: any, opts: {
    mediaType?: string;
    chosenFile?: any;
    seasons?: number[];
    allSeasons?: boolean;
    manualTitle?: string;
    tmdbId?: number;
  } = {}) => {
    // 同一资源只允许提交一次：重新搜索后 submittedIds 清空，按钮恢复可点击
    if (submittingRef.current.has(r.id) || submittedIds.includes(r.id)) return;
    submittingRef.current.add(r.id);
    setBusyId(r.id);
    try {
      await post('/api/jobs', {
        resourceId: r.id, query: r.title,
        mediaType: opts.mediaType || pvMediaType,
        chosenFile: opts.chosenFile,
        allSeasons: opts.allSeasons,
        seasons: opts.seasons,
        manualTitle: opts.manualTitle,
        tmdbId: opts.tmdbId,
        confirmed: true,
      });
      setSubmittedIds(prev => prev.includes(r.id) ? prev : [...prev, r.id]);
      const label = opts.allSeasons ? '（全部季）' : (opts.seasons?.length ? `（${opts.seasons.length} 个季）` : '');
      showMsg(`已加入转存队列：${r.title}${label}`);
      closePreview();
    } catch (e: any) { showMsg(e.message, true); }
    finally { submittingRef.current.delete(r.id); setBusyId(null); }
  };

  const confirmPasteShare = async () => {
    const url = pasteUrl.trim();
    if (!url) { setPasteErr('请输入网盘分享地址'); return; }
    setPasteBusy(true); setPasteErr('');
    try {
      const r = await post('/api/search/parse-share', { url });
      setPasteOpen(false); setPasteUrl('');
      setItems(prev => {
        const k = linkKey(r);
        const rest = prev.filter(x => linkKey(x) !== k);
        return [r, ...rest];
      });
      setHasResults(true);
      showMsg(`已读取分享：${r.title || r.rawTitle}`);
      await startTransfer(r);
    } catch (e: any) {
      setPasteErr(e.message || '读取分享地址失败');
    } finally { setPasteBusy(false); }
  };

  const pvSeasonsList: any[] = preview?.data?.seasons || [];
  const pvSelectedGroups = pvSeasonsList.filter(g => pvSeasons.includes(g.season));
  const pvAllSeasons = pvSeasonsList.length > 0 && pvSelectedGroups.length === pvSeasonsList.length;
  const pvTotalFiles = pvMediaType === 'tv'
    ? pvSelectedGroups.reduce((n, g) => n + (g.slotCount || 0), 0)
    : 1;
  const pvTotalBytes = pvMediaType === 'tv'
    ? pvSelectedGroups.reduce((n, g) => n + (g.totalSize || 0), 0)
    : ((preview?.data?.files || []).find((f: any) => f.id === pvSelectedId)?.size || 0);
  const pvTmdbOK = !!preview?.data?.plan?.tmdbOK;
  const pvCanSubmit = !pvLoading && (pvMediaType === 'tv' ? pvSelectedGroups.length > 0 : !!pvSelectedId) &&
    (pvTmdbOK || allowNoMeta);

  const chip = (active: boolean, onClick: () => void, children: React.ReactNode) => (
    <button key={String(children)} type="button" aria-pressed={active} onClick={onClick}
      className={`chip inline-flex h-8 items-center border px-2.5 text-xs transition duration-150 ${active
        ? 'border-[var(--focus)] bg-[var(--brand-pale)] font-semibold text-[var(--ink)]'
        : 'border-[var(--border)] bg-[var(--surface)] text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--ink)]'}`}>
      {children}
    </button>
  );

  // 隐藏时保留组件状态与筛选条件，但不渲染 DOM，降低空闲页面开销
  if (!active) return null;

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <PageHeader title="资源搜索" subtitle="从 Telegram 订阅频道与本地索引检索可转存资源" />
      {/* 搜索条：单层输入区，不套多层卡片 */}
      <form onSubmit={e => { e.preventDefault(); runSearch(); }}
        className="flex flex-col gap-2 rounded-[10px] border border-[var(--card-border)] bg-[var(--surface)] p-1.5 shadow-[var(--shadow-1)] transition duration-150 focus-within:border-[var(--focus)] focus-within:shadow-[0_0_0_1px_var(--focus),0_0_0_4px_var(--focus-ring)] sm:flex-row sm:items-center">
        <div className="flex min-w-0 flex-1 items-center gap-2.5 px-2.5">
          <Search className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
          <input ref={inputRef} aria-label="搜索电影、剧集名称或发行标签"
            className="h-10 min-w-0 flex-1 bg-transparent text-sm text-[var(--ink)] outline-none placeholder:text-[var(--text-muted)]"
            placeholder="搜索电影、剧集名称或发行标签" value={keyword}
            onChange={e => setKeyword(e.target.value)}
            onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); runSearch(); } }} />
        </div>
        {loading ? (
          <button type="button" className="btn-danger h-10 shrink-0 px-4" onClick={stopSearch}>
            <Square className="h-3.5 w-3.5 fill-current" /> 停止搜索
          </button>
        ) : (
          <button type="submit" className="btn-primary h-10 shrink-0 px-5">
            <Search className="h-4 w-4" /> 搜索资源
          </button>
        )}
      </form>

      {/* 工具行：在线开关、常驻排序、筛选与粘贴分享 */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-xs text-[var(--text-muted)]">
        <label className="flex cursor-pointer items-center gap-2 text-[var(--text-secondary)]">
          <input type="checkbox" checked={online} onChange={e => setOnline(e.target.checked)} />
          在线抓取频道<span className="hidden sm:inline">（关闭则只查本地索引）</span>
        </label>
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          <label className="inline-flex items-center gap-1.5 text-[var(--text-muted)]" htmlFor="sort-select">
            排序
            <select id="sort-select" className="input h-8 w-auto min-w-[112px] py-0 text-xs" value={sortBy} onChange={e => setSortBy(e.target.value)}>
              <option value="score">匹配度</option><option value="newest">最新发布</option>
              <option value="size_desc">体积从大到小</option><option value="size_asc">体积从小到大</option>
            </select>
          </label>
          <button type="button" className={`btn-ghost h-8 py-0 text-xs ${showFilters ? 'border-[var(--focus)] bg-[var(--brand-pale)] text-[var(--ink)]' : ''}`}
            aria-expanded={showFilters} aria-controls="search-filters" onClick={() => setShowFilters(!showFilters)}>
            <Filter className="h-3.5 w-3.5" /> 筛选{filterCount > 0 && <span className="rounded-full bg-[var(--ink)] px-1.5 text-xs font-bold text-white">{filterCount}</span>}
          </button>
          <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={() => { setPasteOpen(true); setPasteErr(''); }}>
            <Link2 className="h-3.5 w-3.5" /> 粘贴分享链接
          </button>
        </div>
      </div>

      {/* 已选条件：折叠筛选面板后仍可见，支持逐项移除 */}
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

      {/* 筛选面板：分组网格，条件变更即时生效 */}
      {showFilters && (
        <div id="search-filters" className="filter-enter space-y-4 rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-4">
          <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <div id="filter-drives-label" className="label !mb-2">网盘类型</div>
              <div role="group" aria-labelledby="filter-drives-label" className="flex flex-wrap gap-1.5">
                {Object.entries(DRIVE_META).map(([k, v]) => chip(drives.includes(k), () => setDrives(toggle(drives, k)), v.label))}
              </div>
            </div>
            <div>
              <div id="filter-res-label" className="label !mb-2">分辨率</div>
              <div role="group" aria-labelledby="filter-res-label" className="flex flex-wrap gap-1.5">
                {RESOLUTIONS.map(r => chip(resolutions.includes(r), () => setResolutions(toggle(resolutions, r)), r))}
              </div>
            </div>
            <div className="sm:col-span-2 lg:col-span-1">
              <div id="filter-quality-label" className="label !mb-2">画质 / 语言</div>
              <div role="group" aria-labelledby="filter-quality-label" className="flex flex-wrap items-center gap-1.5">
                {chip(hdrOnly, () => setHdrOnly(!hdrOnly), 'HDR / 杜比')}
                <select id="filter-language" className="input h-8 w-auto min-w-[104px] py-0 text-xs" aria-label="语言" value={language} onChange={e => setLanguage(e.target.value)}>
                  <option value="">全部语言</option>
                  <option value="国语">国语</option>
                  <option value="中英双语">中英双语</option>
                  <option value="简体">简体</option>
                  <option value="英语">英语</option>
                </select>
              </div>
            </div>
          </div>
          <div className="grid gap-3 border-t border-[var(--border)] pt-4 sm:grid-cols-3">
            <label className="block text-xs text-[var(--text-muted)]" htmlFor="filter-min-score">最低评分
              <select id="filter-min-score" className="input mt-1 h-8 py-0 text-xs" value={minScore} onChange={e => setMinScore(Number(e.target.value))}>
                <option value={0}>不限</option><option value={40}>40 分以上</option>
                <option value={60}>60 分以上</option><option value={80}>80 分以上</option>
              </select>
            </label>
            <label className="block text-xs text-[var(--text-muted)]" htmlFor="filter-min-size">最小体积
              <select id="filter-min-size" className="input mt-1 h-8 py-0 text-xs" value={minSizeMB} onChange={e => setMinSizeMB(Number(e.target.value))}>
                <option value={0}>不限</option><option value={100}>100 MB 以上</option>
                <option value={500}>500 MB 以上</option><option value={1024}>1 GB 以上</option>
                <option value={4096}>4 GB 以上</option>
              </select>
            </label>
            <label className="block text-xs text-[var(--text-muted)]" htmlFor="filter-max-size">最大体积
              <select id="filter-max-size" className="input mt-1 h-8 py-0 text-xs" value={maxSizeGB} onChange={e => setMaxSizeGB(Number(e.target.value))}>
                <option value={0}>不限</option><option value={5}>5 GB 以内</option>
                <option value={20}>20 GB 以内</option><option value={50}>50 GB 以内</option>
                <option value={100}>100 GB 以内</option>
              </select>
            </label>
          </div>
          <div className="flex items-center justify-between border-t border-[var(--border)] pt-3 text-xs text-[var(--text-muted)]">
            <span>筛选即时生效，无需重新搜索</span>
            <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={resetFilters} disabled={filterCount === 0}>
              <RotateCcw className="h-3.5 w-3.5" /> 重置筛选
            </button>
          </div>
        </div>
      )}

        {msg && <Notice kind={msgErr ? 'err' : timedOut ? 'warn' : 'info'} message={msg} />}

      {(hasResults || loading) && (
        <div className="flex flex-wrap items-center gap-2 px-0.5 text-xs text-[var(--text-muted)]" aria-busy={loading}>
          {loading && (
            <span role="status" aria-live="polite" aria-atomic="true" className="inline-flex items-center gap-1.5 text-[var(--ink)]">
              <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--brand)]" />
              实时搜索中{channelsTotal > 0 ? ` · 频道 ${channelsDone}/${channelsTotal}` : ''}
            </span>
          )}
          {hasResults && <span>{loading ? '· ' : ''}命中 {visible.length} / {items.length} 条结果</span>}
        </div>
      )}

      {visible.length === 0 ? (
        <Empty text={loading ? '正在搜索…' : (filterCount > 0 ? '无匹配结果' : '输入关键词开始搜索')} action={
          filterCount > 0 ? <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={resetFilters}>重置筛选条件</button> : undefined
        } />
      ) : (
        <div className="panel divide-y divide-[var(--border-subtle)] overflow-hidden">
          {visible.map(r => {
            const submitted = submittedIds.includes(r.id);
            const busy = busyId === r.id || previewingId === r.id;
            const tags = [r.tags?.resolution, r.tags?.language, r.tags?.hdr, r.tags?.audio, r.tags?.source, r.year ? String(r.year) : ''].filter(Boolean);
            return (
              <div key={r.id} className="group flex items-start gap-3 px-4 py-3 transition-colors hover:bg-[var(--surface-subtle)]">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="min-w-0 truncate text-sm font-semibold text-[var(--ink)]" title={r.rawTitle}>{r.rawTitle}</span>
                    <span className="shrink-0 font-mono tabular-nums text-xs font-medium text-[var(--text-secondary)]" title="匹配评分">{r.score} 分</span>
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-[var(--text-muted)]">
                    <span className="text-[var(--text-secondary)]">{DRIVE_META[r.driveType]?.short || r.driveType}</span>
                    <span aria-hidden="true">·</span>
                    <span className="font-mono tabular-nums">{formatBytes(r.sizeBytes)}</span>
                    {tags.map((t, i) => <span key={i} className="inline-flex items-center gap-2"><span aria-hidden="true">·</span>{t}</span>)}
                  </div>
                  {r.title && r.title !== r.rawTitle && (
                    <div className="mt-1 truncate text-xs text-[var(--text-muted)]" title={r.title}>整理：{r.title}</div>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-1.5 pt-0.5">
                  <a href={r.shareUrl} target="_blank" rel="noreferrer" title="打开原链接"
                    aria-label={`打开「${r.rawTitle}」原链接`}
                    className="icon-btn grid h-8 w-8 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]">
                    <ExternalLink className="h-3.5 w-3.5" />
                  </a>
                  {submitted ? (
                    <span className="inline-flex h-8 items-center gap-1 px-2 text-xs font-medium text-[var(--success)]">
                      <Check className="h-3.5 w-3.5" /> 已提交
                    </span>
                  ) : (
                    <button type="button" className="btn-primary h-8 px-3 py-0 text-xs" onClick={() => startTransfer(r)} disabled={busy}>
                      <CloudDownload className="h-3.5 w-3.5" /> {busy ? '准备中' : '一键转存'}
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {preview && (
        <Modal onClose={closePreview} label="选择转存类型与范围" className="max-w-2xl">
          <div className="min-h-0 overflow-y-auto p-6">
            <div className="flex items-start justify-between gap-3">
              <div>
                <h3 className="text-[16px] font-bold">选择转存类型与范围</h3>
                <p className="mt-1 text-xs text-[var(--text-muted)]" title={preview.resource.rawTitle}>
                  {preview.resource.rawTitle}
                </p>
              </div>
              <ModalCloseButton label="关闭" className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]"><X className="h-4 w-4" /></ModalCloseButton>
            </div>

            <div className="mt-5">
              <div className="label !mb-2">转存为</div>
              <div className="segment">
                {[{ v: 'movie', label: '电影', icon: Film }, { v: 'tv', label: '剧集（按季）', icon: Tv }].map(t => (
                  <button type="button" key={t.v} data-active={pvMediaType === t.v} aria-pressed={pvMediaType === t.v} disabled={pvLoading}
                    onClick={() => {
                      setPvMediaType(t.v);
                      setManualOpen(false); setManualCandidates([]); setManualError(''); setAllowNoMeta(false);
                      void loadPreview(preview.resource, t.v);
                    }}
                    className="segment-item">
                    <t.icon className="h-3.5 w-3.5" /> {t.label}
                  </button>
                ))}
              </div>
            </div>

            {pvLoading ? (
              <div className="mt-6 py-10 text-center text-xs text-[var(--text-secondary)]">正在解析分享目录并计算归位路径...</div>
            ) : pvMediaType === 'tv' ? (
              <div className="mt-4 space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2 surface-inset px-3 py-2.5">
                  <label className="flex cursor-pointer items-center gap-2 text-xs text-[var(--ink)]">
                    <input type="checkbox" checked={pvAllSeasons}
                      onChange={() => setPvSeasons(pvAllSeasons ? [] : pvSeasonsList.map(g => g.season))}
                      className="accent-[var(--brand)]" />
                    全部季
                  </label>
                  <span className="text-xs text-[var(--text-muted)]">共 {pvSeasonsList.length} 季</span>
                </div>

                {pvSeasonsList.length === 0 && (
                  <div className="rounded-[10px] border border-[var(--warning)]/30 bg-[var(--warning)]/12 px-3 py-2 text-xs text-[var(--warning)]">
                    未识别到可转存的剧集文件
                  </div>
                )}

                <div className="max-h-[46vh] space-y-2 overflow-y-auto pr-1">
                  {pvSeasonsList.map((g: any) => {
                    const checked = pvSeasons.includes(g.season);
                    const open = expandedSeason === g.season;
                    return (
                      <div key={g.season} className={`rounded-[8px] border transition ${checked
                        ? 'border-[var(--focus)] bg-[var(--surface-hover)]' : 'border-[var(--border)] bg-[var(--surface)]'}`}>
                        <div className="flex items-center gap-3 px-3 py-2.5">
                          <input type="checkbox" checked={checked}
                            onChange={() => setPvSeasons(prev => prev.includes(g.season) ? prev.filter(s => s !== g.season) : [...prev, g.season])}
                            className="accent-[var(--brand)]" />
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5 text-xs font-medium text-[var(--ink)]">
                              <span>{g.label}</span>
                              <span className="chip border border-[var(--border)] bg-[var(--surface-hover)] text-xs text-[var(--text-secondary)]">{g.slotCount} 个文件</span>
                              <span className="text-xs font-normal text-[var(--text-muted)]">{formatBytes(g.totalSize)}</span>
                            </div>
                            <div className="mt-1 truncate font-mono tabular-nums text-xs text-[var(--text-muted)]" title={g.fullPath}>
                              {g.fullPath || `PanShelve/tv/${(g.dirs || []).join('/')}/`}
                            </div>
                          </div>
                          <button type="button" className="btn-ghost py-1 text-xs" onClick={() => setExpandedSeason(open ? null : g.season)}>
                            {open ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />} 文件
                          </button>
                        </div>
                        {open && (
                          <div className="border-t border-[var(--border)] px-3 py-2">
                            <div className="mb-1.5 text-xs text-[var(--text-muted)]">
                              {g.candidateCount} 个候选 → {g.slotCount} 个文件
                            </div>
                            <div className="max-h-40 space-y-1 overflow-y-auto">
                              {(g.slots || []).map((s: any, idx: number) => (
                                <div key={s.best.id + '_' + idx} className="flex items-center justify-between gap-2 text-xs text-[var(--text-secondary)]">
                                  <span className="shrink-0 font-mono tabular-nums text-[var(--brand-soft)]">{s.label}</span>
                                  <span className="truncate" title={s.best.name}>{s.best.name}</span>
                                  <span className="shrink-0 text-[var(--text-muted)]">{formatBytes(s.best.size)}</span>
                                </div>
                              ))}
                            </div>
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            ) : (
              <div className="mt-4 space-y-3">
                <div className="surface-inset p-3">
                  <div className="label !mb-1.5">选择要转存的视频文件</div>
                  <div className="max-h-56 space-y-2 overflow-y-auto pr-1">
                    {(preview.data.files || []).map((f: any) => {
                      const selected = pvSelectedId === f.id;
                      return (
                        <label key={f.id} className={`flex cursor-pointer items-center gap-3 rounded-[8px] border px-3 py-2.5 transition ${selected
                          ? 'border-[var(--focus)] bg-[var(--surface-hover)]' : 'border-[var(--border)] bg-[var(--surface)] hover:border-[var(--border-strong)]'}`}>
                          <input type="radio" name="chosenFile" checked={selected} onChange={() => setPvSelectedId(f.id)}
                            className="accent-[var(--brand)]" />
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-xs font-medium">{f.name}</span>
                              {f.recommended && <span className="chip border border-[var(--success)]/30 bg-[var(--success)]/12 text-xs text-[var(--success)]">推荐</span>}
                            </div>
                            <div className="mt-0.5 text-xs text-[var(--text-muted)]">
                              {formatBytes(f.size)} · 评分 {f.score}{f.reason ? ` · ${f.reason}` : ''}
                            </div>
                          </div>
                        </label>
                      );
                    })}
                  </div>
                </div>
                <div className="surface-inset p-3 text-xs">
                  <span className="text-[var(--text-muted)]">归位路径：</span>
                  <span className="font-mono tabular-nums text-[var(--brand-soft)]">{preview.data.plan?.fullPath}</span>
                </div>
              </div>
            )}

            {preview.data.plan?.note && (
              <div className={`mt-3 rounded-[10px] border px-3 py-2 text-xs ${pvTmdbOK
                ? 'border-[var(--border)] bg-[var(--input)] text-[var(--text-muted)]' : 'border-[var(--warning)]/30 bg-[var(--warning)]/12 text-[var(--warning)]'}`}>
                {preview.data.plan.note}
              </div>
            )}

            {pvTmdbOK && !pvLoading && (
              <div className="mt-3 flex flex-wrap items-center justify-between gap-2 text-xs">
                <span className="inline-flex items-center gap-1.5 text-[var(--success)]">
                  <Check className="h-3.5 w-3.5" />
                  已确认元数据：{preview.data.plan?.title}{preview.data.plan?.year ? ` (${preview.data.plan.year})` : ''}
                  {pvOverride.tmdbId ? ` · TMDB #${pvOverride.tmdbId}` : ' · TMDB'}
                </span>
                <button type="button" className="text-link text-xs text-[var(--brand-soft)]" onClick={() => {
                  setManualOpen(!manualOpen);
                  setManualTitle(prev => prev || preview.data.plan?.title || preview.resource.title || '');
                }}>
                  {manualOpen ? '收起手动指定' : '手动指定标题'}
                </button>
              </div>
            )}

            {manualOpen && !pvLoading && (
              <div className="mt-3 surface-inset p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="text-xs font-medium text-[var(--ink)]">手动指定标题</div>
                </div>
                <div className="mt-2.5 flex flex-wrap gap-2">
                  <input className="input min-w-[200px] flex-1 py-2 text-xs" aria-label="准确片名" placeholder="输入准确片名，如：沙丘2 / Dune Part Two"
                    value={manualTitle} onChange={e => setManualTitle(e.target.value)}
                    onKeyDown={e => e.key === 'Enter' && searchManualCandidates()} />
                  <input className="input w-24 py-2 text-xs" aria-label="年份（可选）" placeholder="年份(可选)" inputMode="numeric"
                    value={manualYear} onChange={e => setManualYear(e.target.value.replace(/\D/g, '').slice(0, 4))}
                    onKeyDown={e => e.key === 'Enter' && searchManualCandidates()} />
                  <button type="button" className="btn-primary py-2 text-xs" disabled={manualSearching || !manualTitle.trim()} onClick={searchManualCandidates}>
                    <Search className="h-3.5 w-3.5" /> {manualSearching ? '查询中…' : '查询候选'}
                  </button>
                </div>
                {manualError && <div className="mt-2 text-xs text-[var(--danger)]">{manualError}</div>}
                {manualCandidates.length > 0 && (
                  <div className="mt-3 max-h-64 space-y-1.5 overflow-y-auto pr-1">
                    {manualCandidates.map((c: any) => (
                      <button type="button" key={c.id || `${c.originalName}-${c.year}`} onClick={() => pickCandidate(c)}
                        className={`flex w-full items-center gap-3 rounded-[8px] border px-2.5 py-2 text-left transition ${pvOverride.tmdbId === c.id && c.id
                          ? 'border-[var(--focus)] bg-[var(--surface-hover)]' : 'border-[var(--border)] bg-[var(--surface)] hover:border-[var(--border-strong)]'}`}>
                        {c.posterPath ? (
                          <img alt="" className="h-14 w-10 shrink-0 rounded object-cover"
                            src={'/api/tmdb/poster?path=' + encodeURIComponent(c.posterPath)}
                            onError={e => { e.currentTarget.style.display = 'none'; }} />
                        ) : <div className="h-14 w-10 shrink-0 rounded bg-[var(--surface-subtle)]" />}
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5 text-xs font-medium text-[var(--ink)]">
                            <span className="truncate">{c.title}</span>
                            {c.year > 0 && <span className="text-xs font-normal text-[var(--text-muted)]">({c.year})</span>}
                            {c.voteAverage > 0 && <span className="text-xs text-[var(--brand-soft)]">★ {Number(c.voteAverage).toFixed(1)}</span>}
                          </div>
                          {c.originalName && c.originalName !== c.title && (
                            <div className="truncate text-xs text-[var(--text-muted)]">{c.originalName}</div>
                          )}
                          {c.overview && <div className="mt-0.5 line-clamp-2 text-xs leading-relaxed text-[var(--text-muted)]">{c.overview}</div>}
                        </div>
                        <span className="shrink-0 text-xs text-[var(--brand-soft)]">选择</span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}

            <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border)] pt-4">
              <div className="space-y-1">
                <span className="text-xs text-[var(--text-secondary)]">
                  将转存 <strong className="text-[var(--brand-soft)]">{pvTotalFiles}</strong> 个文件 · {formatBytes(pvTotalBytes)}
                </span>
                {!pvTmdbOK && !pvLoading && (
                  <label className="flex cursor-pointer items-center gap-1.5 text-xs text-[var(--warning)]">
                    <input type="checkbox" checked={allowNoMeta} onChange={e => setAllowNoMeta(e.target.checked)} className="accent-[var(--brand)]" />
                    不获取元数据，转存到 temp
                  </label>
                )}
              </div>
              <div className="flex shrink-0 gap-2">
                <button type="button" className="btn-ghost py-2 text-xs" onClick={closePreview}>取消</button>
                <button type="button" className="btn-primary py-2 text-xs" disabled={!pvCanSubmit}
                  onClick={() => {
                    const f = (preview.data.files || []).find((x: any) => x.id === pvSelectedId);
                    submitTransfer(preview.resource, {
                      mediaType: pvMediaType,
                      chosenFile: pvMediaType === 'tv' ? undefined : f,
                      seasons: pvMediaType === 'tv' ? pvSelectedGroups.map(g => g.season) : undefined,
                      allSeasons: pvMediaType === 'tv' && pvAllSeasons,
                      manualTitle: pvOverride.manualTitle,
                      tmdbId: pvOverride.tmdbId,
                    });
                  }}>
                  <CloudDownload className="h-3.5 w-3.5" /> 确认转存
                </button>
              </div>
            </div>
          </div>
        </Modal>
      )}

      {pasteOpen && (
        <Modal onClose={() => { if (!pasteBusy) setPasteOpen(false); }} label="输入网盘分享地址" className="max-w-xl">
          <div className="min-h-0 overflow-y-auto p-6">
            <div className="flex items-start justify-between gap-3">
              <div>
                <h3 className="text-[16px] font-bold">输入网盘分享地址</h3>
                <p className="mt-1 text-xs text-[var(--text-muted)]">支持百度网盘 / 115 / 夸克 / 阿里云盘</p>
              </div>
              <ModalCloseButton label="关闭" disabled={pasteBusy} className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]"><X className="h-4 w-4" /></ModalCloseButton>
            </div>
            <div className="mt-4">
              <label className="label" htmlFor="share-url-input">网盘分享地址</label>
              <input id="share-url-input" autoFocus className="input font-mono text-xs"
                placeholder="https://pan.quark.cn/s/..."
                value={pasteUrl} onChange={e => { setPasteUrl(e.target.value); setPasteErr(''); }}
                onKeyDown={e => { if (e.key === 'Enter' && !pasteBusy) void confirmPasteShare(); }} />
              {pasteErr && <Notice kind="err" message={pasteErr} className="mt-2" />}
            </div>
            <div className="mt-4 flex justify-end gap-3 border-t border-[var(--border)] pt-4">
              <div className="flex shrink-0 gap-2">
                <button type="button" className="btn-ghost py-2 text-xs" disabled={pasteBusy} onClick={() => setPasteOpen(false)}>取消</button>
                <button type="button" className="btn-primary py-2 text-xs" disabled={pasteBusy} onClick={() => void confirmPasteShare()}>
                  <Link2 className="h-3.5 w-3.5" /> {pasteBusy ? '读取中...' : '确定并转存'}
                </button>
              </div>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}
