import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  ArrowRight, ChevronRight, Cloud, Film, FolderOpen, ListChecks,
  Radio, Search, Tv, Zap,
} from 'lucide-react';
import { get } from '../lib/api';

type MediaItem = {
  cacheKey: string;
  category: string;
  title: string;
  year?: number;
  rating?: number;
  resolution?: string;
  scraped?: boolean;
  fileCount?: number;
  size?: number;
  overview?: string;
};
type Job = { id: number; status: string; targetPath?: string; payload?: any; stageLabel?: string; error?: string };
type Channel = { id: number; name: string; enabled: boolean; lastFetchAt?: string };
type Drive = { id: number; name: string; type: string; status?: string };
type Log = { id: number; createdAt?: string; level?: string; module?: string; message?: string };

const greeting = () => {
  const h = new Date().getHours();
  if (h < 6) return '夜深了';
  if (h < 11) return '早上好';
  if (h < 14) return '中午好';
  if (h < 18) return '下午好';
  return '晚上好';
};

export default function HomePage() {
  const navigate = useNavigate();
  const [category, setCategory] = useState<'all' | 'movie' | 'tv'>('all');
  const [media, setMedia] = useState<MediaItem[]>([]);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [channels, setChannels] = useState<Channel[]>([]);
  const [drives, setDrives] = useState<Drive[]>([]);
  const [logs, setLogs] = useState<Log[]>([]);
  const [resources, setResources] = useState<any[]>([]);

  useEffect(() => {
    let alive = true;
    const safe = <T,>(p: string, fallback: T) => get<T>(p).catch(() => fallback);
    Promise.all([
      safe<any>('/api/medialib', { items: [] }),
      safe<Job[]>('/api/jobs', []),
      safe<Channel[]>('/api/channels', []),
      safe<Drive[]>('/api/drives', []),
      safe<Log[]>('/api/logs', []),
      safe<any[]>('/api/resources', []),
    ]).then(([lib, j, c, d, l, r]) => {
      if (!alive) return;
      setMedia(Array.isArray(lib?.items) ? lib.items : []);
      setJobs(Array.isArray(j) ? j : []);
      setChannels(Array.isArray(c) ? c : []);
      setDrives(Array.isArray(d) ? d : []);
      setLogs(Array.isArray(l) ? l : []);
      setResources(Array.isArray(r) ? r : []);
    });
    return () => { alive = false; };
  }, []);

  const filtered = category === 'all' ? media : media.filter(m => m.category === category);
  const hero = filtered[0] || media[0];
  const jobQueued = jobs.filter(j => j.status === 'queued').length;
  const jobRunning = jobs.filter(j => j.status === 'running').length;
  const jobFailed = jobs.filter(j => j.status === 'failed').length;
  const driveOk = drives.filter(d => d.status === 'ok').length;
  const channelOn = channels.filter(c => c.enabled).length;
  const recentLogs = logs.slice(0, 3);

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] px-4 pb-12 pt-7 sm:px-6">
      {/* 问候与快捷入口 */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-[25px] font-bold tracking-[-0.035em] text-[var(--ink)]">
            {greeting()}，管理员
          </h1>
          <div className="mt-2.5 flex items-center gap-1">
            {([['all', '全部'], ['movie', '电影'], ['tv', '剧集']] as const).map(([k, label]) => (
              <button key={k} type="button" onClick={() => setCategory(k)}
                className={`rounded-[6px] px-2.5 py-1 text-[11px] font-medium transition ${category === k
                  ? 'bg-[var(--ink)] text-white'
                  : 'text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]'}`}>
                {label}
              </button>
            ))}
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          <button type="button" onClick={() => navigate('/search')}
            className="btn-ghost h-8 px-2.5 text-[11px]">
            <Search className="h-3 w-3" /> 搜索
          </button>
          <button type="button" onClick={() => navigate('/library')}
            className="btn-ghost h-8 px-2.5 text-[11px]">
            <FolderOpen className="h-3 w-3" /> 媒体库
          </button>
        </div>
      </div>

      {/* Bento 概览：左大图跨两行 + 右侧统计卡 */}
      <div className="enter-2 mt-5 grid gap-3 sm:grid-cols-3">
        {/* 主打作品横幅 */}
        <button type="button" onClick={() => navigate('/library')}
          className="panel group relative flex min-h-[260px] flex-col justify-end overflow-hidden p-4 text-left sm:row-span-2">
          {hero ? (
            <Poster key={hero.cacheKey} cacheKey={hero.cacheKey} title={hero.title}
              className="absolute inset-0 h-full w-full object-cover opacity-95 transition duration-300 group-hover:scale-[1.03]" />
          ) : null}
          <div className="absolute inset-0 bg-gradient-to-t from-[var(--ink)]/80 via-[var(--ink)]/20 to-[var(--ink)]/10" />
          <span className="absolute left-3 top-3 rounded-[6px] bg-[var(--ink)]/55 px-2 py-0.5 text-[10px] font-medium text-white backdrop-blur-sm">
            媒体库精选
          </span>
          <div className="relative z-10">
            <div className="text-[22px] font-bold leading-tight tracking-[-0.03em] text-white drop-shadow">
              {hero?.title || '开始你的影音架'}
            </div>
            <div className="mt-1 text-[11px] text-white/80">
              {hero ? `${hero.year || ''} · ${hero.resolution || '高清'} · ${hero.rating ? hero.rating + ' 分' : '已收录'}` : '添加订阅频道或网盘后自动归位'}
            </div>
          </div>
        </button>

        {/* 任务状态 */}
        <Card title="任务队列" icon={ListChecks} to="/jobs" className="sm:col-start-2">
          <div className="grid grid-cols-3 gap-1.5">
            <Stat num={jobFailed} label="失败" alert={jobFailed > 0} />
            <Stat num={jobRunning} label="进行中" />
            <Stat num={jobQueued} label="排队" />
          </div>
        </Card>

        {/* 媒体库 */}
        <Card title="媒体库" icon={FolderOpen} to="/library" className="sm:col-start-3 sm:row-start-1">
          <div className="grid grid-cols-3 gap-1.5">
            <Stat num={media.filter(m => m.category === 'movie').length} label="电影" />
            <Stat num={media.filter(m => m.category === 'tv').length} label="剧集" />
            <Stat num={media.length} label="总计" />
          </div>
        </Card>

        {/* 订阅频道 */}
        <Card title="订阅频道" icon={Radio} to="/channels" className="sm:col-start-2 sm:row-start-2">
          <div className="flex items-end justify-between">
            <div>
              <div className="text-[26px] font-bold leading-none tracking-[-0.04em] text-[var(--ink)]">{channelOn}</div>
              <div className="mt-1.5 text-[11px] text-[var(--text-muted)]">启用 / 共 {channels.length} 个</div>
            </div>
            <Zap className="h-4 w-4 text-[var(--text-muted)]" />
          </div>
        </Card>

        {/* 网盘账号 */}
        <Card title="网盘账号" icon={Cloud} to="/drives" className="sm:col-start-3 sm:row-start-2">
          <div className="flex items-end justify-between">
            <div>
              <div className="text-[26px] font-bold leading-none tracking-[-0.04em] text-[var(--ink)]">{driveOk}</div>
              <div className="mt-1.5 text-[11px] text-[var(--text-muted)]">有效 / 共 {drives.length} 个</div>
            </div>
            <div className="flex gap-1">
              {drives.slice(0, 4).map(d => (
                <span key={d.id} title={`${d.name} · ${d.status || '未检测'}`}
                  className={`h-2 w-2 rounded-full ${d.status === 'ok' ? 'bg-[var(--success)]' : 'bg-[var(--accent)]'}`} />
              ))}
            </div>
          </div>
        </Card>
      </div>

      {/* 本周新增 */}
      <Section title="本周新增" desc={`共收录 ${resources.length} 条资源 · 已归位 ${media.length} 部作品`} to="/library" icon={ArrowRight} />
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        {filtered.slice(0, 4).map(item => (
          <button key={item.cacheKey} type="button" onClick={() => navigate('/library')}
            className="panel group overflow-hidden text-left transition hover:border-[var(--border-strong)]">
            <div className="relative aspect-[16/10] overflow-hidden bg-[var(--surface-hover)]">
              <Poster cacheKey={item.cacheKey} title={item.title}
                className="h-full w-full object-cover object-top transition duration-300 group-hover:scale-[1.03]" />
              <div className="absolute left-2 top-2 rounded-[6px] bg-[var(--ink)]/55 px-1.5 py-0.5 text-[10px] font-medium text-white backdrop-blur-sm">
                {item.category === 'tv' ? '剧集' : '电影'}
              </div>
            </div>
            <div className="p-2.5">
              <div className="truncate text-[12px] font-semibold text-[var(--ink)]">{item.title}</div>
              <div className="mt-0.5 truncate text-[11px] text-[var(--text-muted)]">
                {[item.year, item.resolution, item.rating ? `${item.rating} 分` : ''].filter(Boolean).join(' · ') || '已入库'}
              </div>
            </div>
          </button>
        ))}
        {filtered.length === 0 && (
          <div className="panel col-span-full grid h-36 place-items-center text-xs text-[var(--text-muted)]">
            暂无媒体作品，前往「资源搜索」转存后会自动归位到媒体库
          </div>
        )}
      </div>

      {/* 最近活动 */}
      <Section title="最近活动" desc="转存、刮削与频道采集的执行记录" to="/logs" />
      <div className="panel divide-y divide-[var(--border)]">
        {recentLogs.length === 0 ? (
          <div className="px-4 py-6 text-center text-xs text-[var(--text-muted)]">暂无运行日志</div>
        ) : recentLogs.map(l => (
          <div key={l.id} className="flex items-center gap-3 px-4 py-2.5 text-xs">
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${l.level === 'error' ? 'bg-[var(--danger)]' : l.level === 'warn' ? 'bg-[var(--warning)]' : 'bg-[var(--success)]'}`} />
            <span className="w-16 shrink-0 font-mono text-[11px] text-[var(--text-muted)]">
              {String(l.createdAt || '').replace('T', ' ').slice(11, 16) || '—'}
            </span>
            <span className="shrink-0 text-[11px] font-medium text-[var(--text-secondary)]">[{l.module}]</span>
            <span className="min-w-0 flex-1 truncate text-[var(--ink)]">{l.message}</span>
          </div>
        ))}
        {jobs.filter(j => j.status === 'failed').slice(0, 1).map(j => (
          <button key={j.id} type="button" onClick={() => navigate('/jobs')}
            className="flex w-full items-center gap-3 px-4 py-2.5 text-left text-xs transition hover:bg-[var(--surface-hover)]">
            <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--accent)]" />
            <span className="shrink-0 text-[11px] font-medium text-[var(--danger)]">待处理</span>
            <span className="min-w-0 flex-1 truncate text-[var(--ink)]">任务 #{j.id} {j.error || '执行失败，请前往任务队列重试'}</span>
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
          </button>
        ))}
      </div>
    </div>
  );
}

function Poster({ cacheKey, title, className }: { cacheKey: string; title: string; className?: string }) {
  const [failed, setFailed] = useState(false);
  if (failed) {
    return <div className={`${className || ''} flex items-center justify-center bg-[var(--surface-hover)] text-[var(--text-secondary)]`}>
      <div className="flex items-center gap-1.5">
        {title.includes('季') || title.includes('集') ? <Tv className="h-5 w-5" /> : <Film className="h-5 w-5" />}
        <span className="text-xs font-semibold">{title}</span>
      </div>
    </div>;
  }
  return <img src={`/api/medialib/poster?key=${encodeURIComponent(cacheKey)}`} alt={title}
    onError={() => setFailed(true)} className={className} />;
}

function Card({ title, icon: Icon, to, children, className = '' }: {
  title: string; icon: any; to: string; children: React.ReactNode; className?: string;
}) {
  const navigate = useNavigate();
  return (
    <div className={`panel flex flex-col justify-between p-3.5 ${className}`}>
      <div className="flex items-center justify-between">
        <span className="flex items-center gap-1.5 text-[11px] font-medium text-[var(--text-muted)]">
          <Icon className="h-3.5 w-3.5" strokeWidth={1.8} /> {title}
        </span>
        <button type="button" onClick={() => navigate(to)} className="link-more" aria-label={`查看${title}`}>
          查看全部 <ChevronRight className="h-3 w-3" />
        </button>
      </div>
      <div className="mt-3">{children}</div>
    </div>
  );
}

function Stat({ num, label, alert = false }: { num: number; label: string; alert?: boolean }) {
  return (
    <div className="rounded-[8px] bg-[var(--surface-subtle)] px-2 py-2 text-center">
      <div className={`text-[22px] font-bold leading-none tracking-[-0.04em] ${alert ? 'text-[var(--accent)]' : 'text-[var(--ink)]'}`}>{num}</div>
      <div className="mt-1.5 text-[10px] text-[var(--text-muted)]">{label}</div>
    </div>
  );
}

function Section({ title, desc, to, icon }: { title: string; desc?: string; to: string; icon?: any }) {
  const navigate = useNavigate();
  const Icon = icon || ChevronRight;
  return (
    <div className="mt-7 mb-3 flex items-end justify-between gap-3">
      <div>
        <h2 className="text-[15px] font-bold tracking-[-0.02em] text-[var(--ink)]">{title}</h2>
        {desc && <p className="mt-0.5 text-[11px] text-[var(--text-muted)]">{desc}</p>}
      </div>
      <button type="button" onClick={() => navigate(to)} className="link-more shrink-0">
        查看全部 <Icon className="h-3 w-3" />
      </button>
    </div>
  );
}
