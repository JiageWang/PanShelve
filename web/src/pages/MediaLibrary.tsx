import { useEffect, useId, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  AlertCircle, ArrowLeft, Check, Cloud, Copy, Film, FolderDown, FolderOpen,
  RefreshCw, Search, Star, Tv, X, Layers, HardDrive, Trash2, Square,
} from 'lucide-react';
import { del, DRIVE_META, formatBytes, get, post, postAbort } from '../lib/api';

const TABS = [
  { v: 'movie', label: '电影', icon: Film },
  { v: 'tv', label: '剧集', icon: Tv },
];

export default function MediaLibraryPage() {
  const [category, setCategory] = useState('movie');
  const [keyword, setKeyword] = useState('');
  const [scrapedOnly, setScrapedOnly] = useState(true);
  const [items, setItems] = useState<any[]>([]);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [loading, setLoading] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [scanProgress, setScanProgress] = useState('');
  const [scanElapsed, setScanElapsed] = useState(0);
  const scanAbortRef = useRef<AbortController | null>(null);
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [detail, setDetail] = useState<any | null>(null);
  const [tvShow, setTvShow] = useState<any | null>(null); // 剧集两层目录：第一层剧名 → 第二层季

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };

  const load = async () => {
    setLoading(true);
    try {
      const qs = new URLSearchParams();
      if (category !== 'all') qs.set('category', category);
      if (keyword.trim()) qs.set('keyword', keyword.trim());
      if (!scrapedOnly) qs.set('scraped', '0');
      const data = await get('/api/medialib?' + qs.toString());
      setItems(data.items || []);
      setCounts(data.counts || {});
    } catch (e: any) { notice(e.message || '媒体库加载失败', true); }
    finally { setLoading(false); }
  };

  useEffect(() => { setTvShow(null); }, [category]);
  useEffect(() => {
    const t = window.setTimeout(load, 250);
    return () => window.clearTimeout(t);
  }, [category, keyword, scrapedOnly]);

  useEffect(() => {
    if (!scanning) return;
    const t = window.setInterval(() => setScanElapsed(s => s + 1), 1000);
    return () => window.clearInterval(t);
  }, [scanning]);

  // 扫描与重新刮削合并为一次操作：扫描网盘目录并强制重新拉取 TMDB 元数据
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

  const removeItem = async (it: any) => {
    if (!window.confirm(`确定删除「${it.title}」吗？将同步删除网盘目录 ${it.folderPath || it.fileName}（共 ${it.fileCount || 1} 个文件），并移除本地记录，此操作不可恢复。`)) return;
    setMsg('');
    try {
      await del(`/api/medialib/${it.cacheKey}`);
      setItems((prev: any[]) => prev.filter(x => x.cacheKey !== it.cacheKey));
      setDetail((prev: any) => prev?.cacheKey === it.cacheKey ? null : prev);
      setTvShow((prev: any) => prev?.cacheKey === it.cacheKey ? null : prev);
      setCounts((prev: Record<string, number>) => ({ ...prev, [it.category]: Math.max(0, (prev[it.category] || 0) - 1), all: Math.max(0, (prev.all || 0) - 1) }));
      notice(`已删除「${it.title}」及网盘中对应目录与文件`);
    } catch (e: any) { notice(e.message || '删除失败', true); }
  };

  const removeSeason = async (show: any, season: any) => {
    if (!window.confirm(`确定删除「${show.title}」的 ${season.name || season.folderName} 吗？将同步删除网盘目录 ${season.folderPath}（共 ${season.fileCount} 个文件），并移除本地记录，此操作不可恢复。`)) return;
    setMsg('');
    try {
      const r = await del(`/api/medialib/${show.cacheKey}?season=${season.season}`);
      if (r.showRemoved) {
        setItems((prev: any[]) => prev.filter(x => x.cacheKey !== show.cacheKey));
        setTvShow(null);
        setCounts((prev: Record<string, number>) => ({ ...prev, [show.category]: Math.max(0, (prev[show.category] || 0) - 1), all: Math.max(0, (prev.all || 0) - 1) }));
      } else {
        setTvShow((prev: any) => prev ? {
          ...prev,
          seasons: (prev.seasons || []).filter((x: any) => x.season !== season.season),
          fileCount: Math.max(0, (prev.fileCount || 0) - (season.fileCount || 0)),
          size: Math.max(0, (prev.size || 0) - (season.size || 0)),
        } : null);
      }
      notice(`已删除「${show.title}」的 ${season.name || season.folderName} 及网盘对应目录`);
    } catch (e: any) { notice(e.message || '删除失败', true); }
  };

  const tabIcon = (v: string) => TABS.find(t => t.v === v)?.icon || Film;

  return (
    <div className="space-y-5">
      {/* 顶部导航与操作区 */}
      <div className="panel flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="flex flex-wrap items-center gap-1.5">
          <button onClick={() => setCategory('all')}
            className={`rounded-xl px-3.5 py-2 text-sm font-medium transition ${category === 'all'
              ? 'bg-[#A09DEE]/15 text-[#D6D3FB] ring-1 ring-[#A09DEE]/30'
              : 'text-[#8A83AC] hover:bg-[#24203A] hover:text-[#EFEDFC]'}`}>
            全部 <span className="ml-1 text-[11px] opacity-70">{counts.all || 0}</span>
          </button>
          {TABS.map(t => (
            <button key={t.v} onClick={() => setCategory(t.v)}
              className={`flex items-center gap-1.5 rounded-xl px-3.5 py-2 text-sm font-medium transition ${category === t.v
                ? 'bg-[#A09DEE]/15 text-[#D6D3FB] ring-1 ring-[#A09DEE]/30'
                : 'text-[#8A83AC] hover:bg-[#24203A] hover:text-[#EFEDFC]'}`}>
              <t.icon className="h-4 w-4" /> {t.label}
              <span className="ml-0.5 text-[11px] opacity-70">{counts[t.v] || 0}</span>
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[#8A83AC]" />
            <input className="input w-44 py-2 pl-8 pr-3 text-xs" placeholder="输入片名即时筛选…" value={keyword}
              onChange={e => setKeyword(e.target.value)} />
          </div>
          <label className="flex cursor-pointer items-center gap-1.5 rounded-xl border border-[#2A2542] bg-[#1D1A31] px-2.5 py-2 text-xs text-[#B7B1D4]">
            <input type="checkbox" checked={scrapedOnly} onChange={e => setScrapedOnly(e.target.checked)} className="accent-[#A09DEE]" />
            仅显示已刮削
          </label>
          {scanning ? (
            <button className="btn py-2 text-xs border border-[#E6B86B]/30 bg-[#E6B86B]/12 text-[#E6B86B] hover:bg-[#E6B86B]/18" onClick={() => scanAbortRef.current?.abort()}>
              <Square className="h-3.5 w-3.5" /> 停止扫描
            </button>
          ) : (
            <button className="btn-primary py-2 text-xs" onClick={scan}
              title="扫描网盘目录并重新拉取 TMDB 元数据；未拉到新数据时保留原版本">
              <RefreshCw className="h-3.5 w-3.5" /> 扫描并重新刮削
            </button>
          )}
        </div>
      </div>

      {scanning && (
        <div className="rounded-[10px] border border-[#42BCDC]/30 bg-[#42BCDC]/10 px-4 py-2.5 text-xs text-[#8CD9EE]">
          {scanProgress} 已用时 {scanElapsed} 秒；全量重新刮削受 TMDB 速率限制可能需要数分钟，可随时点击「停止扫描」取消（已完成部分会保留）。
        </div>
      )}

      {msg && (
        <div className={`flex items-center justify-between rounded-xl border px-4 py-2.5 text-xs ${msgErr ? 'border-[#F08AA0]/30 bg-[#F08AA0]/12 text-[#F08AA0]' : 'border-[#38325A] bg-[#1D1A31] text-[#B7B1D4]'}`}>
          <span>{msg}</span>
          <button onClick={() => setMsg('')} className="text-[#8A83AC] hover:text-[#EFEDFC]"><X className="h-3.5 w-3.5" /></button>
        </div>
      )}

      {/* 剧集第二层：季目录 */}
      {tvShow ? <SeasonView show={tvShow} onBack={() => setTvShow(null)} onDeleteShow={() => removeItem(tvShow)} onDeleteSeason={s => removeSeason(tvShow, s)} />
      : loading && items.length === 0 ? (
        <div className="py-20 text-center text-sm text-[#8A83AC]">正在加载媒体库…</div>
      ) : items.length === 0 ? (
        <div className="panel flex flex-col items-center justify-center gap-4 p-10 text-center">
          <div className="grid h-16 w-16 place-items-center rounded-xl bg-[#A09DEE]/10 text-[#A09DEE] ring-1 ring-[#A09DEE]/20">
            <Layers className="h-8 w-8" />
          </div>
          <div>
            {keyword.trim() ? (
              <>
                <div className="text-base font-semibold text-[#EFEDFC]">没有匹配『{keyword.trim()}』的作品，可清空搜索词</div>
                <p className="mx-auto mt-2 max-w-md text-xs leading-relaxed text-[#8A83AC]">也可尝试其他片名关键词，或取消「仅显示已刮削」扩大查看范围。</p>
              </>
            ) : scrapedOnly ? (
              <>
                <div className="text-base font-semibold text-[#EFEDFC]">当前仅显示已刮削作品，可取消『仅显示已刮削』</div>
                <p className="mx-auto mt-2 max-w-md text-xs leading-relaxed text-[#8A83AC]">取消后可查看尚未拉取 TMDB 元数据的作品，或点击下方按钮重新扫描刮削。</p>
              </>
            ) : (
              <>
                <div className="text-base font-semibold text-[#EFEDFC]">媒体库还没有内容</div>
                <p className="mx-auto mt-2 max-w-md text-xs leading-relaxed text-[#8A83AC]">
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
            onClick={() => { if (it.category === 'tv' && it.seasons?.length) setTvShow(it); else setDetail(it); }}
            onDelete={() => removeItem(it)} />)}
        </div>
      )}

      {detail && <DetailModal item={detail} onClose={() => setDetail(null)} onDelete={() => removeItem(detail)} />}
    </div>
  );
}

function SeasonView({ show, onBack, onDeleteShow, onDeleteSeason }: {
  show: any; onBack: () => void; onDeleteShow: () => void; onDeleteSeason: (s: any) => void;
}) {
  const [broken, setBroken] = useState(false);
  const drive = DRIVE_META[show.driveType];
  const seasons = show.seasons || [];
  return (
    <div className="space-y-4">
      <div className="panel flex flex-wrap items-center gap-3 p-3">
        <button className="btn-ghost py-1.5 text-xs" onClick={onBack}>
          <ArrowLeft className="h-3.5 w-3.5" /> 返回剧集列表
        </button>
        <span className="text-sm font-semibold text-[#EFEDFC]">{show.title}{show.year ? ` (${show.year})` : ''}</span>
        <span className="text-xs text-[#8A83AC]">共 {seasons.length} 季 · 第一层剧名 / 第二层季</span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {drive && <span className={`rounded-md border px-1.5 py-0.5 text-[10px] font-medium ${drive.color}`}>{drive.short}</span>}
          <SaveLocalButton cacheKey={show.cacheKey} compact />
          <button className="btn-danger py-1.5 text-xs" onClick={onDeleteShow}>
            <Trash2 className="h-3.5 w-3.5" /> 删除整部剧
          </button>
        </div>
      </div>

      <div className="panel flex flex-col gap-4 p-4 md:flex-row">
        <div className="w-full shrink-0 overflow-hidden rounded-xl border border-[#2A2542] md:w-40">
          {show.posterPath && !broken ? (
            <img src={`/api/medialib/poster?key=${show.cacheKey}`} alt={show.title}
              className="aspect-[2/3] w-full object-cover" onError={() => setBroken(true)} />
          ) : (
            <div className="grid aspect-[2/3] w-full place-items-center bg-[linear-gradient(155deg,#1D1A31_0%,#141224_100%)] text-[#A09DEE]/70">
              <Tv className="h-10 w-10" />
            </div>
          )}
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-lg font-bold text-[#EFEDFC]">{show.title}</h2>
            {show.originalName && <span className="text-xs text-[#8A83AC]">{show.originalName}</span>}
            {show.rating > 0 && <span className="chip border border-[#A09DEE]/30 bg-[#A09DEE]/10 text-[#D6D3FB]"><Star className="h-3 w-3 fill-[#D6D3FB]" /> {show.rating.toFixed(1)}</span>}
          </div>
          {show.overview && <p className="mt-2 text-xs leading-relaxed text-[#B7B1D4]">{show.overview}</p>}
          <div className="mt-3 flex flex-wrap gap-3 text-[11px] text-[#8A83AC]">
            <span className="inline-flex items-center gap-1"><FolderOpen className="h-3.5 w-3.5" /> {show.folderPath}</span>
            <span className="inline-flex items-center gap-1"><HardDrive className="h-3.5 w-3.5" /> {formatBytes(show.size)}</span>
          </div>
        </div>
      </div>

      {seasons.length === 0 ? (
        <div className="panel p-8 text-center text-xs text-[#8A83AC]">未发现 Season XX 季目录，请检查网盘目录结构后重新扫描</div>
      ) : (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {seasons.map((s: any) => (
            <div key={s.folderName} className="panel group flex items-center gap-3 p-3 transition hover:border-[#A09DEE]/45">
              <div className="grid h-16 w-12 shrink-0 place-items-center overflow-hidden rounded-lg border border-[#2A2542] bg-[linear-gradient(155deg,#1D1A31_0%,#141224_100%)] text-[#A09DEE]">
                <span className="text-sm font-bold">S{String(s.season).padStart(2, '0')}</span>
              </div>
              <div className="min-w-0 flex-1">
                <div className="truncate text-sm font-semibold text-[#EFEDFC]">{s.name || s.folderName}</div>
                <div className="mt-0.5 text-[11px] text-[#8A83AC]">{s.folderName}</div>
                <div className="mt-1 flex flex-wrap gap-2 text-[11px] text-[#8A83AC]">
                  <span>{s.fileCount} 个文件</span>
                  <span>·</span>
                  <span>{formatBytes(s.size)}</span>
                  {s.episodeCount > 0 && <><span>·</span><span>TMDB {s.episodeCount} 集</span></>}
                </div>
              </div>
              <div className="flex shrink-0 flex-col items-end gap-1">
                <SaveLocalButton cacheKey={show.cacheKey} season={s.season} compact />
                <button onClick={() => onDeleteSeason(s)} title="删除该季网盘目录"
                  className="rounded-lg bg-[#0B0A14]/60 p-1.5 text-[#8A83AC] transition hover:text-[#F08AA0]">
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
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
      <div className="relative aspect-[2/3] overflow-hidden rounded-xl border border-[#2A2542] bg-[#141224] shadow-[0_2px_8px_rgba(0,0,0,0.24)] transition duration-150 group-hover:border-[#A09DEE]/45 group-hover:shadow-[0_8px_24px_rgba(0,0,0,0.35)]">
        {hasPoster ? (
          <img src={`/api/medialib/poster?key=${item.cacheKey}`} alt={item.title}
            className="h-full w-full object-cover" loading="lazy" onError={() => setBroken(true)} />
        ) : (
          <div className="flex h-full w-full flex-col items-center justify-center bg-[linear-gradient(155deg,#1D1A31_0%,#141224_100%)] p-4 text-center">
            <div className="grid h-14 w-14 place-items-center rounded-xl bg-[#A09DEE]/10 text-[#A09DEE]/80 ring-1 ring-[#A09DEE]/20">
              <Icon className="h-7 w-7" />
            </div>
            <div className="mt-3 line-clamp-3 text-sm font-semibold text-[#EFEDFC]">{item.title}</div>
            {item.year ? <div className="mt-1 text-xs text-[#8A83AC]">{item.year}</div> : null}
          </div>
        )}
        {/* 评分角标 */}
        {item.rating > 0 && (
          <div className="absolute right-2 top-2 flex items-center gap-1 rounded-md bg-[#0B0A14]/85 px-2 py-1 text-[11px] font-bold text-[#D6D3FB]">
            <Star className="h-3 w-3 fill-[#D6D3FB]" /> {item.rating.toFixed(1)}
          </div>
        )}
        {/* 网盘角标 */}
        {drive && <span className={`absolute left-2 top-2 rounded-md border px-1.5 py-0.5 text-[10px] font-medium ${drive.color}`}>{drive.short}</span>}
        {/* 悬浮简介 */}
        {item.overview && (
          <div className="pointer-events-none absolute inset-x-0 bottom-0 hidden translate-y-full bg-gradient-to-t from-[#0B0A14] via-[#0B0A14]/90 to-transparent p-3 pt-8 text-[11px] leading-relaxed text-[#B7B1D4] transition-transform duration-150 group-hover:translate-y-0 line-clamp-4 sm:block">
            {item.overview}
          </div>
        )}
        {/* 快捷操作：移除 */}
        <div className="absolute bottom-2 right-2 z-10 flex gap-1">
          <button onClick={e => { e.stopPropagation(); onDelete(); }} title="删除网盘资源并移出媒体库" aria-label={`删除《${item.title}》网盘资源并移出媒体库`}
            className="rounded-md bg-[#0B0A14]/85 p-1.5 text-[#8A83AC] transition duration-150 md:opacity-0 md:group-hover:opacity-100 hover:text-[#F08AA0]">
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      <div className="mt-2 px-0.5">
        <div className="truncate text-sm font-medium text-[#EFEDFC] group-hover:text-[#D6D3FB]">{item.title}</div>
        <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-[#8A83AC]">
          {item.year ? <span>{item.year}</span> : null}
          {item.resolution ? <><span>·</span><span>{item.resolution}</span></> : null}
          {item.fileCount > 1 ? <><span>·</span><span>{item.fileCount} 个文件</span></> : null}
        </div>
      </div>
    </div>
  );
}

function tabIcon(v: string) {
  return v === 'tv' ? Tv : Film;
}

function DetailModal({ item, onClose, onDelete }: { item: any; onClose: () => void; onDelete: () => void }) {
  const [broken, setBroken] = useState(false);
  const drive = DRIVE_META[item.driveType];
  const rows: { label: string; value: string }[] = [
    { label: '类型', value: TABS.find(t => t.v === item.category)?.label || item.category },
    { label: '年份', value: item.year ? String(item.year) : '—' },
    ...(item.originalName ? [{ label: '原名', value: item.originalName }] : []),
    ...(item.resolution ? [{ label: '分辨率', value: item.resolution }] : []),
    ...(item.source ? [{ label: '片源', value: item.source }] : []),
    ...(item.rating > 0 ? [{ label: '评分', value: `${item.rating.toFixed(1)} / 10` }] : []),
    { label: '网盘', value: `${item.accountName}（${drive?.label || item.driveType}）` },
    { label: '文件', value: `${item.fileCount || 1} 个 · ${formatBytes(item.size)}` },
    { label: '目录', value: item.folderPath || '—' },
    { label: '元数据', value: item.scraped ? 'TMDB 元数据（优先读取文件夹内元数据）' : '文件名解析（未刮削成功）' },
  ];
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4" onClick={onClose}>
      <div className="panel relative flex max-h-[88vh] w-full max-w-3xl flex-col overflow-hidden md:flex-row" onClick={e => e.stopPropagation()}>
        <button onClick={onClose} className="absolute right-3 top-3 z-10 rounded-lg bg-[#0B0A14]/80 p-1.5 text-[#8A83AC] hover:text-[#EFEDFC]"><X className="h-4 w-4" /></button>
        <div className="w-full shrink-0 bg-[#1D1A31] md:w-60">
          {item.posterPath && !broken ? (
            <img src={`/api/medialib/poster?key=${item.cacheKey}`} alt={item.title}
              className="h-56 w-full object-cover md:h-full" onError={() => setBroken(true)} />
          ) : (
            <div className="flex h-56 flex-col items-center justify-center bg-[linear-gradient(155deg,#1D1A31_0%,#141224_100%)] p-4 text-center md:h-full">
              {(() => { const Icon = tabIcon(item.category); return <Icon className="h-12 w-12 text-[#A09DEE]/70" />; })()}
              <div className="mt-3 text-sm font-semibold text-[#EFEDFC]">{item.title}</div>
            </div>
          )}
        </div>
        <div className="flex-1 overflow-y-auto p-6">
          <div className="flex items-start gap-2">
            <h2 className="text-xl font-bold text-[#EFEDFC]">{item.title}</h2>
            {item.rating > 0 && <span className="chip mt-1 border border-[#A09DEE]/30 bg-[#A09DEE]/10 text-[#D6D3FB]"><Star className="h-3 w-3 fill-[#D6D3FB]" /> {item.rating.toFixed(1)}</span>}
          </div>
          {item.overview && <p className="mt-3 text-sm leading-relaxed text-[#B7B1D4]">{item.overview}</p>}
          <div className="mt-5 grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            {rows.map(r => (
              <div key={r.label} className="rounded-xl border border-[#2A2542] bg-[#100E1D]/70 px-3 py-2">
                <div className="text-[11px] uppercase tracking-wide text-[#8A83AC]">{r.label}</div>
                <div className="mt-0.5 break-all text-xs text-[#EFEDFC]">{r.value}</div>
              </div>
            ))}
          </div>
          <div className="mt-4 flex flex-wrap gap-2 text-[11px] text-[#8A83AC]">
            <span className="inline-flex items-center gap-1"><Cloud className="h-3.5 w-3.5" /> {drive?.label || item.driveType}</span>
            <span className="inline-flex items-center gap-1"><FolderOpen className="h-3.5 w-3.5" /> {item.fileName}</span>
            <span className="inline-flex items-center gap-1"><HardDrive className="h-3.5 w-3.5" /> {formatBytes(item.size)}</span>
          </div>
          <div className="mt-6 flex flex-wrap items-center justify-between gap-3 border-t border-[#2A2542] pt-4">
            <SaveLocalButton cacheKey={item.cacheKey} />
            <button className="btn-danger py-2 text-xs" onClick={onDelete}>
              <Trash2 className="h-3.5 w-3.5" /> 删除网盘资源并移出媒体库
            </button>
          </div>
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
      <button type="button" disabled={disabled} onClick={save} title={hint} aria-describedby={preview && !preview.mapped ? hintId : undefined}
        className={compact ? 'btn-ghost py-1 text-xs' : 'btn-ghost py-2 text-xs'}>
        <FolderDown className="h-3.5 w-3.5" />
        {busy ? '创建任务...' : '保存到本地'}
      </button>
      {preview && !preview.mapped && (
        <span id={hintId} className="max-w-[260px] truncate text-[11px] text-[#8A83AC]" title={hint}>{hint}</span>
      )}
      {err && (
        <span className="flex max-w-[280px] items-start gap-1 text-[11px] text-[#F08AA0]">
          <AlertCircle className="mt-0.5 h-3 w-3 shrink-0" />{err}
        </span>
      )}
      {job && (
        <div className="flex max-w-full items-center gap-1.5 rounded-md border border-[#63D6A8]/30 bg-[#63D6A8]/12 px-2 py-1 text-[11px] text-[#63D6A8]">
          <Check className="h-3 w-3 shrink-0" />
          <span className="truncate" title={job.payload?.localPath || ''}>已创建下载任务 #{job.id}</span>
          <button type="button" onClick={() => navigate('/jobs')} className="shrink-0 underline hover:text-white">查看进度</button>
          {job.payload?.localPath && (
            <button type="button" onClick={copyPath} title="复制本地目录地址" className="shrink-0 hover:text-white">
              {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
            </button>
          )}
        </div>
      )}
    </div>
  );
}
