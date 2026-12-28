import { useEffect, useId, useRef, useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import {
  AlertCircle, ArrowLeft, Check, ChevronRight, Cloud, Copy, Film, FolderDown, FolderOpen,
  RefreshCw, Search, Star, Tv, X, Layers, HardDrive, Trash2, Square,
} from 'lucide-react';
import { del, DRIVE_META, formatBytes, get, post, postAbort } from '../lib/api';
import { ConfirmDialog } from '../lib/ui';

const TABS = [
  { v: 'movie', label: '电影', icon: Film },
  { v: 'tv', label: '剧集', icon: Tv },
];

const tabIcon = (v: string) => (v === 'tv' ? Tv : Film);

// 按季号升序排列；无法识别季号的目录排在末尾，同季号按目录名自然顺序。
const cmpNum = (a: number, b: number) => {
  if (a === b) return 0;
  if (!a) return 1;
  if (!b) return -1;
  return a - b;
};
const sortedSeasons = (list: any[]): any[] =>
  [...(list || [])].sort((a, b) =>
    cmpNum(Number(a?.season) || 0, Number(b?.season) || 0) ||
    String(a?.folderName || '').localeCompare(String(b?.folderName || ''), 'zh-Hans-CN', { numeric: true }));
const sortedEpisodes = (list: any[]): any[] =>
  [...(list || [])].sort((a, b) =>
    cmpNum(Number(a?.episode) || 0, Number(b?.episode) || 0) ||
    String(a?.fileName || '').localeCompare(String(b?.fileName || ''), 'zh-Hans-CN', { numeric: true }));

export default function MediaLibraryPage() {
  const navigate = useNavigate();
  const loc = useLocation();
  const parts = loc.pathname.split('/').filter(Boolean);
  const detailKey = parts[1] ? decodeURIComponent(parts[1]) : '';
  const seasonNo = parts[2] && /^\d+$/.test(parts[2]) ? Number(parts[2]) : 0;

  const [category, setCategory] = useState('movie');
  const [keyword, setKeyword] = useState('');
  const [scrapedOnly, setScrapedOnly] = useState(true);
  const [allItems, setAllItems] = useState<any[]>([]);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [loading, setLoading] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [scanProgress, setScanProgress] = useState('');
  const [scanElapsed, setScanElapsed] = useState(0);
  const scanAbortRef = useRef<AbortController | null>(null);
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState<{ kind: 'item' | 'season'; item: any; season?: any } | null>(null);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };

  // 一次拉取全量媒体库：列表筛选与详情页导航共享同一数据源，直达链接也能打开
  const load = async () => {
    setLoading(true);
    try {
      const data = await get('/api/medialib?scraped=0');
      setAllItems(data.items || []);
      setCounts(data.counts || {});
    } catch (e: any) { notice(e.message || '媒体库加载失败', true); }
    finally { setLoading(false); }
  };

  useEffect(() => { void load(); }, []);

  useEffect(() => {
    if (!scanning) return;
    const t = window.setInterval(() => setScanElapsed(s => s + 1), 1000);
    return () => window.clearInterval(t);
  }, [scanning]);

  const scan = async () => {
    const controller = new AbortController();
    scanAbortRef.current = controller;
    setScanning(true); setScanElapsed(0); setScanProgress('正在列举网盘目录并读取元数据…'); notice('');
    try {
      const r = await postAbort('/api/medialib/scan?force=1', undefined, controller.signal);
      setMsg(`扫描与刮削完成：覆盖 ${r.accounts} 个网盘账号，发现 ${r.found} 部作品，更新 ${r.scraped} 条元数据${r.kept ? `，${r.kept} 条未拉到新数据已保留原版本` : ''}${r.sidecar ? `，${r.sidecar} 条沿用文件夹内元数据` : ''}${r.removed ? `，清理 ${r.removed} 条失效媒体` : ''}${r.errors?.length ? `，${r.errors.length} 个目录出错` : ''}`);
      setMsgErr(false);
      await load();
    } catch (e: any) {
      if (e.name === 'AbortError' || controller.signal.aborted) notice('已停止扫描，已完成部分已保存');
      else notice(e.message || '扫描失败', true);
    } finally {
      scanAbortRef.current = null;
      setScanning(false); setScanProgress('');
    }
  };

  const goList = () => navigate('/library');
  const goWork = (key: string) => navigate('/library/' + encodeURIComponent(key));
  const goSeason = (key: string, season: number) => navigate('/library/' + encodeURIComponent(key) + '/' + season);

  const removeItem = async (it: any) => {
    setMsg('');
    await del(`/api/medialib/${it.cacheKey}`);
    goList();
    await load();
    notice(`已删除「${it.title}」及网盘中对应目录与文件`);
  };

  const removeSeason = async (show: any, season: any) => {
    setMsg('');
    const r = await del(`/api/medialib/${show.cacheKey}?season=${season.season}`);
    if (r.showRemoved) goList();
    else goWork(show.cacheKey);
    await load();
    notice(`已删除「${show.title}」的 ${season.name || season.folderName} 及网盘对应目录`);
  };

  const askRemoveItem = (it: any) => setConfirmDelete({ kind: 'item', item: it });
  const askRemoveSeason = (show: any, season: any) => setConfirmDelete({ kind: 'season', item: show, season });

  const detailItem = detailKey ? allItems.find(x => x.cacheKey === detailKey) : null;
  const detailMissing = Boolean(detailKey) && !loading && !detailItem;

  const items = allItems.filter(it =>
    (category === 'all' || it.category === category) &&
    (scrapedOnly ? it.scraped : true) &&
    (!keyword.trim() || String(it.title || '').toLowerCase().includes(keyword.trim().toLowerCase()) ||
      String(it.originalName || '').toLowerCase().includes(keyword.trim().toLowerCase())));

  const crumbs = (
    <div className="panel flex flex-wrap items-center gap-2 px-3 py-2.5">
      <button type="button" className="btn-ghost h-8 px-2 text-xs" onClick={seasonNo ? () => goWork(detailKey) : goList}>
        <ArrowLeft className="h-3.5 w-3.5" /> {seasonNo ? '返回作品详情' : '返回媒体库'}
      </button>
      <span className="h-4 w-px bg-[var(--border)]" />
      <nav aria-label="面包屑导航" className="flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
        {detailItem ? (
          <button type="button" onClick={() => goWork(detailItem.cacheKey)}
            className={seasonNo ? 'truncate text-[var(--text-muted)] transition hover:text-[var(--ink)]' : 'truncate font-semibold text-[var(--ink)]'}>
            {detailItem.title}
          </button>
        ) : <span className="truncate font-medium text-[var(--ink)]">作品详情</span>}
        {seasonNo > 0 && (
          <>
            <ChevronRight className="h-3 w-3 shrink-0 text-[var(--text-muted)]" />
            <span className="font-semibold text-[var(--ink)]">第 {seasonNo} 季</span>
          </>
        )}
      </nav>
    </div>
  );

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      {detailKey ? crumbs : (
        <>
          {/* 列表筛选与操作区 */}
          <div className="panel flex flex-wrap items-center justify-between gap-3 p-3">
            <div className="segment">
              <button data-active={category === 'all'} onClick={() => setCategory('all')} className="segment-item">
                全部 <span className="text-[11px] opacity-70">{counts.all || 0}</span>
              </button>
              {TABS.map(t => (
                <button key={t.v} data-active={category === t.v} onClick={() => setCategory(t.v)} className="segment-item">
                  <t.icon className="h-3.5 w-3.5" /> {t.label}
                  <span className="text-[11px] opacity-70">{counts[t.v] || 0}</span>
                </button>
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
                <input className="input h-9 w-44 py-0 pl-8 pr-3 text-xs" placeholder="输入片名即时筛选…" value={keyword}
                  onChange={e => setKeyword(e.target.value)} />
              </div>
              <label className="flex h-9 cursor-pointer items-center gap-1.5 rounded-[10px] border border-[var(--border)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-secondary)]">
                <input type="checkbox" checked={scrapedOnly} onChange={e => setScrapedOnly(e.target.checked)} />
                仅显示已刮削
              </label>
              {scanning ? (
                <button className="btn h-9 border border-[var(--warning)]/30 bg-[var(--warning-bg)] py-0 text-xs text-[var(--warning)]" onClick={() => scanAbortRef.current?.abort()}>
                  <Square className="h-3.5 w-3.5" /> 停止扫描
                </button>
              ) : (
                <button className="btn-primary h-9 py-0 text-xs" onClick={scan}
                  title="扫描网盘目录并重新拉取 TMDB 元数据；未拉到新数据时保留原版本">
                  <RefreshCw className="h-3.5 w-3.5" /> 扫描并重新刮削
                </button>
              )}
            </div>
          </div>

          {scanning && (
            <div className="notice notice-info">
              {scanProgress} 已用时 {scanElapsed} 秒；全量重新刮削受 TMDB 速率限制可能需要数分钟，可随时点击「停止扫描」取消（已完成部分会保留）。
            </div>
          )}
        </>
      )}

      {msg && (
        <div className={`notice justify-between ${msgErr ? 'notice-err' : 'notice-info'}`}>
          <span>{msg}</span>
          <button onClick={() => setMsg('')} aria-label="关闭提示" className="shrink-0 opacity-70 hover:opacity-100"><X className="h-3.5 w-3.5" /></button>
        </div>
      )}

      {detailKey ? (
        <div key={`${detailKey}/${seasonNo}`} className="page-forward">
          {loading && !detailItem ? (
            <div className="py-20 text-center text-sm text-[var(--text-muted)]">正在加载作品详情…</div>
          ) : detailMissing ? (
            <div className="panel flex flex-col items-center gap-3 p-10 text-center">
              <Layers className="h-8 w-8 text-[var(--text-muted)]" />
              <div className="text-sm font-semibold text-[var(--ink)]">未找到该作品</div>
              <p className="text-xs text-[var(--text-muted)]">可能已被删除，或媒体库尚未完成扫描。</p>
              <button className="btn-primary py-2 text-xs" onClick={goList}><ArrowLeft className="h-3.5 w-3.5" /> 返回媒体库</button>
            </div>
          ) : seasonNo > 0 ? (
            <SeasonDetail show={detailItem} seasonNo={seasonNo} onGoSeason={s => goSeason(detailItem.cacheKey, s)}
              onGoWork={() => goWork(detailItem.cacheKey)} onDeleteSeason={s => askRemoveSeason(detailItem, s)} />
          ) : (
            <WorkDetail item={detailItem} onGoSeason={s => goSeason(detailItem.cacheKey, s)}
              onDelete={() => askRemoveItem(detailItem)} onDeleteSeason={s => askRemoveSeason(detailItem, s)} />
          )}
        </div>
      ) : loading && allItems.length === 0 ? (
        <div className="py-20 text-center text-sm text-[var(--text-muted)]">正在加载媒体库…</div>
      ) : items.length === 0 ? (
        <div className="panel flex flex-col items-center justify-center gap-4 p-10 text-center">
          <div className="grid h-14 w-14 place-items-center rounded-[10px] bg-[var(--surface-hover)] text-[var(--ink)]">
            <Layers className="h-7 w-7" />
          </div>
          <div>
            {keyword.trim() ? (
              <>
                <div className="text-base font-semibold text-[var(--ink)]">没有匹配『{keyword.trim()}』的作品，可清空搜索词</div>
                <p className="mx-auto mt-2 max-w-md text-xs leading-relaxed text-[var(--text-muted)]">也可尝试其他片名关键词，或取消「仅显示已刮削」扩大查看范围。</p>
              </>
            ) : scrapedOnly ? (
              <>
                <div className="text-base font-semibold text-[var(--ink)]">当前仅显示已刮削作品，可取消『仅显示已刮削』</div>
                <p className="mx-auto mt-2 max-w-md text-xs leading-relaxed text-[var(--text-muted)]">取消后可查看尚未拉取 TMDB 元数据的作品，或点击下方按钮重新扫描刮削。</p>
              </>
            ) : (
              <>
                <div className="text-base font-semibold text-[var(--ink)]">媒体库还没有内容</div>
                <p className="mx-auto mt-2 max-w-md text-xs leading-relaxed text-[var(--text-muted)]">
                  先在「网盘授权」绑定网盘并转存资源，文件会按 Jellyfin 目录层级与文件名模板归入设置的媒体根目录（默认 PanShelve/movies 与 PanShelve/tv），媒体库也只扫描这两个目录；
                  然后点击「扫描并重新刮削」，即可从 TMDB 拉取海报与元数据，并保存在媒体同目录下。
                </p>
              </>
            )}
          </div>
          <button className="btn-primary" onClick={scan} disabled={scanning}>
            <RefreshCw className={`h-4 w-4 ${scanning ? 'animate-spin' : ''}`} /> 立即扫描并刮削
          </button>
        </div>
      ) : (
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6">
          {items.map(it => <PosterCard key={it.cacheKey} item={it}
            onClick={() => goWork(it.cacheKey)} onDelete={() => askRemoveItem(it)} />)}
        </div>
      )}
      {confirmDelete && (
        <ConfirmDialog label="删除网盘资源"
          title={confirmDelete.kind === 'item'
            ? `删除《${confirmDelete.item.title}》？`
            : `删除《${confirmDelete.item.title}》的 ${confirmDelete.season.name || confirmDelete.season.folderName}？`}
          message={confirmDelete.kind === 'item'
            ? `将同步删除网盘目录 ${confirmDelete.item.folderPath || confirmDelete.item.fileName}（共 ${confirmDelete.item.fileCount || 1} 个文件），并移除本地记录，此操作不可恢复。`
            : `将同步删除网盘目录 ${confirmDelete.season.folderPath}（共 ${confirmDelete.season.fileCount} 个文件），并移除本地记录，此操作不可恢复。`}
          onClose={() => setConfirmDelete(null)}
          onConfirm={() => confirmDelete.kind === 'item'
            ? removeItem(confirmDelete.item)
            : removeSeason(confirmDelete.item, confirmDelete.season)}
          onError={(e: any) => notice(e.message || '删除失败', true)} />
      )}
    </div>
  );
}

// 作品详情：页内视图，剧集可继续钻取到季详情
function WorkDetail({ item, onGoSeason, onDelete, onDeleteSeason }: {
  item: any; onGoSeason: (season: number) => void; onDelete: () => void; onDeleteSeason: (s: any) => void;
}) {
  const [broken, setBroken] = useState(false);
  const drive = DRIVE_META[item.driveType];
  const seasons: any[] = sortedSeasons(item.seasons);
  const Icon = tabIcon(item.category);
  const rows: { label: string; value: string }[] = [
    { label: '类型', value: TABS.find(t => t.v === item.category)?.label || item.category },
    { label: '年份', value: item.year ? String(item.year) : '—' },
    ...(item.originalName ? [{ label: '原名', value: item.originalName }] : []),
    ...(item.resolution ? [{ label: '分辨率', value: item.resolution }] : []),
    ...(item.source ? [{ label: '片源', value: item.source }] : []),
    ...(item.rating > 0 ? [{ label: '评分', value: `${item.rating.toFixed(1)} / 10` }] : []),
    { label: '网盘', value: item.accountName ? `${item.accountName}（${drive?.label || item.driveType}）` : (drive?.label || item.driveType || '—') },
    { label: '文件', value: `${item.fileCount || 1} 个 · ${formatBytes(item.size)}` },
    { label: '目录', value: item.folderPath || '—' },
    { label: '元数据', value: item.scraped ? 'TMDB 元数据（优先读取文件夹内元数据）' : '文件名解析（未刮削成功）' },
  ];

  return (
    <div className="space-y-4">
      <div className="panel flex flex-col gap-5 p-5 md:flex-row">
        <div className="w-full shrink-0 overflow-hidden rounded-[10px] border border-[var(--border)] md:w-52">
          {item.posterPath && !broken ? (
            <img src={`/api/medialib/poster?key=${item.cacheKey}`} alt={item.title}
              className="aspect-[2/3] w-full object-cover" onError={() => setBroken(true)} />
          ) : (
            <div className="flex aspect-[2/3] w-full flex-col items-center justify-center bg-[linear-gradient(155deg,var(--surface-subtle)_0%,var(--surface)_100%)] p-4 text-center">
              <div className="grid h-14 w-14 place-items-center rounded-[10px] bg-[var(--brand)]/10 text-[var(--brand)]">
                <Icon className="h-7 w-7" />
              </div>
              <div className="mt-3 line-clamp-3 text-sm font-semibold text-[var(--ink)]">{item.title}</div>
              {item.year ? <div className="mt-1 text-xs text-[var(--text-muted)]">{item.year}</div> : null}
            </div>
          )}
        </div>

        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-xl font-bold tracking-[-0.02em] text-[var(--ink)]">{item.title}</h1>
            {item.year && <span className="text-sm text-[var(--text-muted)]">{item.year}</span>}
            {item.rating > 0 && (
              <span className="chip border border-[var(--brand)]/30 bg-[var(--brand)]/10 text-[var(--brand-soft)]">
                <Star className="h-3 w-3 fill-[var(--brand-soft)]" /> {item.rating.toFixed(1)}
              </span>
            )}
            {drive && <span className={`rounded-[6px] border px-1.5 py-0.5 text-[11px] font-medium ${drive.color}`}>{drive.short}</span>}
          </div>
          {item.originalName && <div className="mt-1 text-xs text-[var(--text-muted)]">{item.originalName}</div>}
          {item.overview ? (
            <p className="mt-4 max-w-3xl text-[14px] leading-relaxed text-[var(--text-secondary)]">{item.overview}</p>
          ) : <p className="mt-4 text-xs text-[var(--text-muted)]">暂无 TMDB 简介，可点击「扫描并重新刮削」补齐元数据。</p>}

          <dl className="mt-5 grid grid-cols-1 gap-x-6 gap-y-2 border-t border-[var(--border)] pt-4 sm:grid-cols-2 lg:grid-cols-3">
            {rows.map(r => (
              <div key={r.label} className="flex min-w-0 items-baseline gap-2 text-[12px]">
                <dt className="w-12 shrink-0 text-[var(--text-muted)]">{r.label}</dt>
                <dd className="min-w-0 break-all text-[var(--ink)]">{r.value}</dd>
              </div>
            ))}
          </dl>

          <div className="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border)] pt-4">
            <div className="flex flex-wrap items-center gap-4 text-[11px] text-[var(--text-muted)]">
              <span className="inline-flex items-center gap-1"><Cloud className="h-3.5 w-3.5" /> {drive?.label || item.driveType || '—'}</span>
              {item.fileName && <span className="inline-flex items-center gap-1"><FolderOpen className="h-3.5 w-3.5" /> {item.fileName}</span>}
              <span className="inline-flex items-center gap-1"><HardDrive className="h-3.5 w-3.5" /> {formatBytes(item.size)}</span>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <SaveLocalButton cacheKey={item.cacheKey} />
              <button className="btn-danger py-2 text-xs" onClick={onDelete}>
                <Trash2 className="h-3.5 w-3.5" /> 删除网盘资源并移出媒体库
              </button>
            </div>
          </div>
        </div>
      </div>

      {item.category === 'tv' && (
        <div className="panel p-4">
          <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
            <h2 className="text-sm font-semibold text-[var(--ink)]">季目录</h2>
            <span className="text-[11px] text-[var(--text-muted)]">共 {seasons.length} 季 · 按季号升序 · 点击任一季查看所有集</span>
          </div>
          {seasons.length === 0 ? (
            <div className="py-8 text-center text-xs text-[var(--text-muted)]">未发现 Season XX 季目录，请检查网盘目录结构后重新扫描</div>
          ) : (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
              {seasons.map((s: any) => (
                <div key={s.folderName} onClick={() => onGoSeason(s.season)}
                  role="button" tabIndex={0} aria-label={`查看第 ${s.season} 季详情`}
                  onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onGoSeason(s.season); } }}
                  className="group flex cursor-pointer items-center gap-3 rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-3 transition hover:border-[var(--brand)]/45">
                  <div className="grid h-16 w-12 shrink-0 place-items-center overflow-hidden rounded-[8px] border border-[var(--border)] bg-[linear-gradient(155deg,var(--surface-hover)_0%,var(--surface)_100%)] text-[var(--brand)]">
                    <span className="text-sm font-bold">S{String(s.season).padStart(2, '0')}</span>
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-semibold text-[var(--ink)] group-hover:text-[var(--brand-soft)]">{s.name || s.folderName}</div>
                    <div className="mt-0.5 truncate text-[11px] text-[var(--text-muted)]">{s.folderName}</div>
                    <div className="mt-1 flex flex-wrap gap-2 text-[11px] text-[var(--text-muted)]">
                      <span>{s.fileCount} 个文件</span>
                      <span>·</span>
                      <span>{formatBytes(s.size)}</span>
                      {s.episodeCount > 0 && <><span>·</span><span>TMDB {s.episodeCount} 集</span></>}
                    </div>
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1">
                    <SaveLocalButton cacheKey={item.cacheKey} season={s.season} compact />
                    <button onClick={e => { e.stopPropagation(); onDeleteSeason(s); }} title="删除该季网盘目录" aria-label={`删除第 ${s.season} 季网盘目录`}
                      className="rounded-[8px] bg-[var(--surface)]/70 p-1.5 text-[var(--text-muted)] transition hover:text-[var(--danger)]">
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

// 季详情：页内第三层导航，支持上一季 / 下一季切换
function SeasonDetail({ show, seasonNo, onGoSeason, onGoWork, onDeleteSeason }: {
  show: any; seasonNo: number; onGoSeason: (season: number) => void;
  onGoWork: () => void; onDeleteSeason: (s: any) => void;
}) {
  const seasons: any[] = sortedSeasons(show.seasons);
  const idx = seasons.findIndex((s: any) => Number(s.season) === seasonNo);
  const season = idx >= 0 ? seasons[idx] : null;
  const episodes: any[] = season ? sortedEpisodes(season.episodes) : [];
  const prev = idx > 0 ? seasons[idx - 1] : null;
  const next = idx >= 0 && idx < seasons.length - 1 ? seasons[idx + 1] : null;
  const [broken, setBroken] = useState(false);

  if (!season) {
    return (
      <div className="panel flex flex-col items-center gap-3 p-10 text-center">
        <Layers className="h-8 w-8 text-[var(--text-muted)]" />
        <div className="text-sm font-semibold text-[var(--ink)]">未找到第 {seasonNo} 季</div>
        <button className="btn-primary py-2 text-xs" onClick={onGoWork}>
          <ArrowLeft className="h-3.5 w-3.5" /> 返回《{show.title}》
        </button>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <div className="panel flex flex-col gap-5 p-5 md:flex-row">
        <div className="w-full shrink-0 md:w-44">
          {show.posterPath && !broken ? (
            <img src={`/api/medialib/poster?key=${show.cacheKey}`} alt={show.title}
              className="aspect-[2/3] w-full rounded-[10px] border border-[var(--border)] object-cover" onError={() => setBroken(true)} />
          ) : (
            <div className="grid aspect-[2/3] w-full place-items-center rounded-[10px] border border-[var(--border)] bg-[linear-gradient(155deg,var(--surface-subtle)_0%,var(--surface)_100%)] text-[var(--brand)]">
              <Tv className="h-10 w-10" />
            </div>
          )}
        </div>

        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <span className="chip border border-[var(--brand)]/30 bg-[var(--brand)]/10 text-[var(--brand-soft)] font-bold">
              S{String(season.season).padStart(2, '0')}
            </span>
            <h1 className="text-xl font-bold tracking-[-0.02em] text-[var(--ink)]">{season.name || season.folderName}</h1>
          </div>
          <div className="mt-1 text-xs text-[var(--text-muted)]">《{show.title}》{show.year ? ` (${show.year})` : ''} · 共 {seasons.length} 季</div>
          {show.overview && <p className="mt-4 max-w-3xl text-[14px] leading-relaxed text-[var(--text-secondary)]">{show.overview}</p>}

          <dl className="mt-5 grid grid-cols-1 gap-x-6 gap-y-2 border-t border-[var(--border)] pt-4 sm:grid-cols-3">
            {[
              ['季目录', season.folderPath || season.folderName],
              ['文件', `${season.fileCount} 个 · ${formatBytes(season.size)}`],
              ['TMDB 集数', season.episodeCount > 0 ? `${season.episodeCount} 集` : '—'],
            ].map(([label, value]) => (
              <div key={label} className="flex min-w-0 items-baseline gap-2 text-[12px]">
                <dt className="w-16 shrink-0 text-[var(--text-muted)]">{label}</dt>
                <dd className="min-w-0 break-all text-[var(--ink)]">{value}</dd>
              </div>
            ))}
          </dl>

          <div className="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border)] pt-4">
            <div className="flex flex-wrap items-center gap-2">
              <SaveLocalButton cacheKey={show.cacheKey} season={season.season} />
              <button className="btn-danger py-2 text-xs" onClick={() => onDeleteSeason(season)}>
                <Trash2 className="h-3.5 w-3.5" /> 删除该季网盘目录
              </button>
            </div>
            <div className="flex items-center gap-2">
              {prev && (
                <button className="btn-ghost py-2 text-xs" onClick={() => onGoSeason(prev.season)}>
                  <ArrowLeft className="h-3.5 w-3.5" /> 第 {prev.season} 季
                </button>
              )}
              {next && (
                <button className="btn-ghost py-2 text-xs" onClick={() => onGoSeason(next.season)}>
                  第 {next.season} 季 <ChevronRight className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          </div>
        </div>
      </div>

      <div className="panel p-4">
        <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
          <h2 className="text-sm font-semibold text-[var(--ink)]">全部季</h2>
          <div className="flex items-center gap-3">
            <span className="text-[11px] text-[var(--text-muted)]">共 {seasons.length} 季 · 按季号升序</span>
            <button className="link-more" onClick={onGoWork}>查看作品详情 <ChevronRight className="h-3 w-3" /></button>
          </div>
        </div>
        <div className="segment flex-wrap">
          {seasons.map((s: any) => (
            <button key={s.folderName} type="button" onClick={() => onGoSeason(s.season)}
              data-active={Number(s.season) === seasonNo} className="segment-item">
              {Number(s.season) > 0 ? `S${String(s.season).padStart(2, '0')}` : (s.folderName || '未分季')}
            </button>
          ))}
        </div>
      </div>

      <div className="panel p-4">
        <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
          <h2 className="text-sm font-semibold text-[var(--ink)]">本季剧集</h2>
          <span className="text-[11px] text-[var(--text-muted)]">
            共 {episodes.length} 集
            {season.episodeCount > 0 ? ` · TMDB ${season.episodeCount} 集` : ''}
            {season.episodeCount > 0 && episodes.length < season.episodeCount ? `（网盘已收录 ${episodes.length} 集）` : ''}
          </span>
        </div>
        {episodes.length === 0 ? (
          <div className="py-8 text-center text-xs text-[var(--text-muted)]">
            尚未记录分集清单，请点击媒体库「扫描并重新刮削」补齐。
          </div>
        ) : (
          <ol className="divide-y divide-[var(--border)] overflow-hidden rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)]">
            {episodes.map((ep: any, i: number) => (
              <li key={`${ep.fileName}-${i}`} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 text-[12px]">
                <span className="chip shrink-0 border border-[var(--brand)]/25 bg-[var(--brand)]/10 font-semibold tabular-nums text-[var(--brand-soft)]">
                  {Number(ep.episode) > 0 ? `E${String(ep.episode).padStart(2, '0')}` : '—'}
                </span>
                <span className="min-w-0 flex-1 truncate font-medium text-[var(--ink)]" title={ep.name || ep.fileName}>
                  {ep.name || ep.fileName}
                </span>
                {ep.name && (
                  <span className="max-w-[42%] truncate text-[11px] text-[var(--text-muted)]" title={ep.fileName}>
                    {ep.fileName}
                  </span>
                )}
                {ep.airDate && <span className="shrink-0 text-[11px] text-[var(--text-muted)]">{ep.airDate}</span>}
                {ep.size > 0 && <span className="shrink-0 text-[11px] tabular-nums text-[var(--text-muted)]">{formatBytes(ep.size)}</span>}
              </li>
            ))}
          </ol>
        )}
      </div>
    </div>
  );
}

function PosterCard({ item, onClick, onDelete }: { item: any; onClick: () => void; onDelete: () => void }) {
  const [broken, setBroken] = useState(false);
  const Icon = tabIcon(item.category);
  const hasPoster = item.posterPath && !broken;
  const drive = DRIVE_META[item.driveType];

  return (
    <div onClick={onClick} role="button" tabIndex={0} aria-label={`查看《${item.title}》详情`}
      onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onClick(); } }}
      className="group cursor-pointer text-left transition duration-150">
      <div className="relative aspect-[2/3] overflow-hidden rounded-[10px] border border-[var(--border)] bg-[var(--surface)] shadow-[var(--shadow-1)] transition duration-150 group-hover:border-[var(--brand)]/45">
        {hasPoster ? (
          <img src={`/api/medialib/poster?key=${item.cacheKey}`} alt={item.title}
            className="h-full w-full object-cover" loading="lazy" onError={() => setBroken(true)} />
        ) : (
          <div className="flex h-full w-full flex-col items-center justify-center bg-[linear-gradient(155deg,var(--surface-subtle)_0%,var(--surface)_100%)] p-4 text-center">
            <div className="grid h-14 w-14 place-items-center rounded-[10px] bg-[var(--brand)]/10 text-[var(--brand)]/80 ring-1 ring-[var(--brand)]/20">
              <Icon className="h-7 w-7" />
            </div>
            <div className="mt-3 line-clamp-3 text-sm font-semibold text-[var(--ink)]">{item.title}</div>
            {item.year ? <div className="mt-1 text-xs text-[var(--text-muted)]">{item.year}</div> : null}
          </div>
        )}
        {/* 评分角标 */}
        {item.rating > 0 && (
          <div className="absolute right-2 top-2 flex items-center gap-1 rounded-[6px] bg-[var(--ink)]/85 px-2 py-1 text-[11px] font-bold text-white backdrop-blur-sm">
            <Star className="h-3 w-3 fill-[var(--brand-soft)]" /> {item.rating.toFixed(1)}
          </div>
        )}
        {/* 网盘角标 */}
        {drive && <span className={`absolute left-2 top-2 rounded-[6px] border px-1.5 py-0.5 text-[11px] font-medium ${drive.color}`}>{drive.short}</span>}
        {/* 悬浮简介 */}
        {item.overview && (
          <div className="pointer-events-none absolute inset-x-0 bottom-0 hidden translate-y-full bg-gradient-to-t from-[var(--ink)]/85 via-[var(--ink)]/70 to-transparent p-3 pt-8 text-[11px] leading-relaxed text-white transition-transform duration-150 group-hover:translate-y-0 line-clamp-4 sm:block">
            {item.overview}
          </div>
        )}
        {/* 快捷操作：移除 */}
        <div className="absolute bottom-2 right-2 z-10 flex gap-1">
          <button onClick={e => { e.stopPropagation(); onDelete(); }} title="删除网盘资源并移出媒体库" aria-label={`删除《${item.title}》网盘资源并移出媒体库`}
            className="rounded-[6px] bg-[var(--ink)]/80 p-1.5 text-white transition duration-150 md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100 hover:bg-[var(--danger)]">
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      <div className="mt-2 px-0.5">
        <div className="truncate text-sm font-medium text-[var(--ink)] group-hover:text-[var(--brand-soft)]">{item.title}</div>
        <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
          {item.year ? <span>{item.year}</span> : null}
          {item.resolution ? <><span>·</span><span>{item.resolution}</span></> : null}
          {item.fileCount > 1 ? <><span>·</span><span>{item.fileCount} 个文件</span></> : null}
        </div>
      </div>
    </div>
  );
}

// 按「网盘分类根目录 → 本地分类根目录」映射，创建下载任务把网盘原目录结构与文件名下载到本地
function SaveLocalButton({ cacheKey, season = 0, compact = false }: {
  cacheKey: string; season?: number; compact?: boolean;
}) {
  const navigate = useNavigate();
  const [preview, setPreview] = useState<any>(null);
  const [busy, setBusy] = useState(false);
  const [job, setJob] = useState<any>(null);
  const [err, setErr] = useState('');
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setJob(null); setErr('');
    get(`/api/medialib/local-preview?key=${encodeURIComponent(cacheKey)}&season=${season}`)
      .then(p => { if (!cancelled) setPreview(p); })
      .catch(() => { if (!cancelled) setPreview({ mapped: false, reason: '本地映射读取失败，请检查服务后重试' }); });
    return () => { cancelled = true; };
  }, [cacheKey, season]);

  const save = async () => {
    setBusy(true); setErr(''); setJob(null);
    try {
      const r = await post('/api/medialib/save-local', { key: cacheKey, season });
      setJob(r?.job || r);
    } catch (e: any) { setErr(e.message || '创建本地下载任务失败'); }
    finally { setBusy(false); }
  };

  const copyPath = async () => {
    if (!job?.payload?.localPath) return;
    try {
      await navigator.clipboard.writeText(job.payload.localPath);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch { /* 浏览器禁止剪贴板时忽略 */ }
  };

  const hintId = useId();
  const hint = !preview ? '正在读取本地映射…'
    : preview.mapped ? `按网盘目录结构与文件名下载到：${preview.localPath}`
      : `${preview.reason || '未配置本地映射'}；请先在『系统设置 → 媒体根目录与本地映射』配置`;
  const disabled = busy || !preview?.mapped;

  return (
    <div className="flex max-w-full flex-col items-start gap-1">
      <button type="button" disabled={disabled} onClick={save} title={hint} aria-describedby={!compact && preview && !preview.mapped ? hintId : undefined}
        className={compact ? 'btn-ghost py-1 text-xs' : 'btn-primary py-2 text-xs'}>
        <FolderDown className="h-3.5 w-3.5" />
        {busy ? '创建任务...' : '保存到本地'}
      </button>
      {!compact && preview && !preview.mapped && (
        <span id={hintId} className="max-w-[280px] text-[11px] leading-relaxed text-[var(--text-secondary)]">{hint}</span>
      )}
      {!compact && err && (
        <span className="flex max-w-[280px] items-start gap-1 text-[11px] text-[var(--danger)]">
          <AlertCircle className="mt-0.5 h-3 w-3 shrink-0" />{err}
        </span>
      )}
      {job && (
        <div className="flex max-w-full items-center gap-1.5 rounded-[6px] border border-[var(--success)]/30 bg-[var(--success)]/12 px-2 py-1 text-[11px] text-[var(--success)]">
          <Check className="h-3 w-3 shrink-0" />
          <span className="truncate" title={job.payload?.localPath || ''}>{compact ? `#${job.id}` : `已创建下载任务 #${job.id}`}</span>
          {!compact && <button type="button" onClick={() => navigate('/jobs')} className="shrink-0 underline">查看进度</button>}
          {!compact && job.payload?.localPath && (
            <button type="button" onClick={copyPath} title="复制本地目录地址" className="shrink-0">
              {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
            </button>
          )}
        </div>
      )}
    </div>
  );
}
