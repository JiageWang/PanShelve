import { useEffect, useState } from 'react';
import { HashRouter, NavLink, useLocation, useNavigate } from 'react-router-dom';
import {
  AlertCircle, CheckCircle2, Cloud, ListChecks, LogOut, Radio,
  ScrollText, Search, Settings, ShieldCheck, Library, Zap,
} from 'lucide-react';
import { connectEvents, getToken, post, setToken } from './lib/api';
import Login from './pages/Login';
import LogsPage from './pages/Logs';
import MediaLibraryPage from './pages/MediaLibrary';
import SearchPage from './pages/Search';
import ChannelsPage from './pages/Channels';
import DrivesPage from './pages/Drives';
import JobsPage from './pages/Jobs';
import SettingsPage from './pages/Settings';

// 菜单按日常使用流程分组排布：先资源与媒体，再账号与系统配置
const nav = [
  { to: '/search', label: '资源搜索', icon: Search, desc: '在线搜索、匹配排序与一键转存', group: '资源与媒体' },
  { to: '/library', label: '媒体库', icon: Library, desc: '扫描网盘 PanShelve 目录，自动搜刮海报与元数据', group: '资源与媒体' },
  { to: '/jobs', label: '任务管理', icon: ListChecks, desc: '转存队列、阶段进度、失败重试与断点恢复', group: '资源与媒体' },
  { to: '/channels', label: '订阅频道', icon: Radio, desc: 'Telegram 公开频道订阅与增量采集', group: '资源与媒体' },
  { to: '/drives', label: '网盘授权', icon: Cloud, desc: '四家网盘登录与凭据维护', group: '账号与系统' },
  { to: '/settings', label: '系统设置', icon: Settings, desc: 'TMDB 刮削、媒体根目录与本地映射、命名模板、strm 服务、代理与密码', group: '账号与系统' },
  { to: '/logs', label: '系统日志', icon: ScrollText, desc: '运行日志、级别筛选与实时刷新', group: '账号与系统' },
];

export default function App() {
  const [authed, setAuthed] = useState(!!getToken());
  const [sseOk, setSseOk] = useState(false);
  const [tick, setTick] = useState(0);
  const [toast, setToast] = useState<{ text: string; kind: 'ok' | 'err' } | null>(null);
  const showToast = (text: string, kind: 'ok' | 'err' = 'ok') => setToast({ text, kind });

  useEffect(() => {
    const onLogout = () => setAuthed(false);
    window.addEventListener('panshelve:logout', onLogout);
    return () => window.removeEventListener('panshelve:logout', onLogout);
  }, []);

  useEffect(() => {
    if (!authed) return;
    const stop = connectEvents((topic, data) => {
      setTick(t => t + 1);
      if (topic === 'job' && data?.action === 'updated') {
        if (data.job?.status === 'completed') showToast(`转存完成：${data.job.targetPath || '#' + data.job.id}`);
        if (data.job?.status === 'failed') showToast(`任务 #${data.job.id} 失败：${data.job.error || '请查看任务详情'}，请在『任务管理』重试`, 'err');
      }
      if (topic === 'resource' && data?.action === 'scan_complete' && data.inserted > 0) {
        showToast(`频道扫描新增 ${data.inserted} 条资源`);
      }
      if (topic === 'medialib' && data?.action === 'scan_complete') {
        if (data.error) showToast(`媒体库扫描失败：${data.error}`, 'err');
        else showToast(`媒体库扫描完成：发现 ${data.result?.found || 0} 部作品`);
      }
      if (topic === 'drive' && data?.action === 'checked' && data.status && data.status !== 'ok') {
        showToast(`网盘账号校验异常（${data.status}），转存会失败，请前往『网盘授权』重新登录`, 'err');
      }
    }, setSseOk);
    return stop;
  }, [authed]);

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(null), toast.kind === 'err' ? 8000 : 5500);
    return () => clearTimeout(t);
  }, [toast]);

  const doLogout = async () => {
    await post('/api/auth/logout').catch(() => {});
    setToken('');
    setAuthed(false);
  };

  if (!authed) return <Login onSuccess={() => setAuthed(true)} />;

  return (
    <HashRouter>
      <Shell sseOk={sseOk} tick={tick} onLogout={doLogout} toast={toast} onToast={showToast} />
    </HashRouter>
  );
}

function Shell({ sseOk, tick, onLogout, toast, onToast }: {
  sseOk: boolean; tick: number; onLogout: () => void;
  toast: { text: string; kind: 'ok' | 'err' } | null;
  onToast: (msg: string, kind?: 'ok' | 'err') => void;
}) {
  const loc = useLocation();
  const navigate = useNavigate();
  const defaultTo = nav[0].to;
  const current = nav.find(n => n.to === loc.pathname) || nav[0];

  useEffect(() => {
    if (!nav.some(n => n.to === loc.pathname)) {
      navigate(defaultTo, { replace: true });
    }
  }, [loc.pathname, navigate, defaultTo]);

  // 切换菜单时立即归零滚动位置，避免长页面滚动后切换导致侧栏位置抖动
  useEffect(() => {
    window.scrollTo(0, 0);
  }, [loc.pathname]);

  return (
    <div className="flex min-h-screen">
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-64 flex-col border-r border-[#2A2542] bg-[#0F0D1C] px-4 py-6 lg:flex">
        <div className="flex items-center gap-3 px-2">
          <img src="./panshelve-icon.png" alt="PanShelve" className="h-11 w-11 rounded-xl object-contain" />
          <div>
            <div className="text-base font-bold tracking-tight">PanShelve</div>
            <div className="text-[11px] text-[#8A83AC]">网盘资源与媒体库中枢</div>
          </div>
        </div>

        <nav className="mt-6 space-y-1">
          {nav.map((item, idx) => (
            <div key={item.to}>
              {(idx === 0 || nav[idx - 1].group !== item.group) && (
                <div className="px-3 pb-1 pt-4 text-[11px] font-semibold tracking-wider text-[#8A83AC]">
                  {item.group}
                </div>
              )}
              <NavLink to={item.to}
                className={({ isActive }) => `group flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition ${
                  isActive
                    ? 'bg-[#A09DEE]/12 text-[#D6D3FB] shadow-[inset_2px_0_0_#A09DEE]'
                    : 'text-[#B7B1D4] hover:bg-[#24203A] hover:text-[#EFEDFC]'
                }`}>
                <item.icon className="h-4.5 w-4.5" />
                <span>{item.label}</span>
              </NavLink>
            </div>
          ))}
        </nav>

        <div className="mt-auto space-y-3 px-2">
          <div className="rounded-xl border border-[#2A2542] bg-[#1D1A31] p-3 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-[#8A83AC]">实时连接</span>
              <span className={`inline-flex items-center gap-1.5 ${sseOk ? 'text-[#63D6A8]' : 'text-[#E6B86B]'}`}>
                <span className={`h-1.5 w-1.5 rounded-full ${sseOk ? 'bg-[#63D6A8]' : 'bg-[#E6B86B]'}`} />
                {sseOk ? '在线' : '重连中'}
              </span>
            </div>
            <div className="mt-2 flex items-center gap-1.5 text-[11px] text-[#8A83AC]">
              <ShieldCheck className="h-3.5 w-3.5" /> 本地自托管 · 24h 常驻
            </div>
          </div>
          <button onClick={onLogout} className="flex w-full items-center gap-2 rounded-xl px-3 py-2 text-xs text-[#8A83AC] transition hover:bg-[#24203A] hover:text-[#F08AA0]">
            <LogOut className="h-4 w-4" /> 退出登录
          </button>
        </div>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col lg:pl-64">
        <header className="sticky top-0 z-20 flex items-center justify-between border-b border-[#2A2542] bg-[#0B0A14]/85 px-5 py-4 backdrop-blur-xl lg:px-8">
          <div className="flex min-w-0 items-center gap-2.5">
            <img src="./panshelve-icon.png" alt="" className="h-8 w-8 rounded-lg object-contain lg:hidden" />
            <div className="min-w-0">
              <h1 className="text-lg font-semibold tracking-tight">{current.label}</h1>
              <p className="truncate text-xs text-[#8A83AC]">{current.desc}</p>
            </div>
          </div>
          <div className="flex items-center gap-2.5">
            <span className={`chip border ${sseOk ? 'border-[#63D6A8]/30 bg-[#63D6A8]/12 text-[#63D6A8]' : 'border-[#E6B86B]/30 bg-[#E6B86B]/12 text-[#E6B86B]'}`}>
              <Zap className="h-3.5 w-3.5" /> {sseOk ? '实时同步' : '连接中'}
            </span>
            <button onClick={onLogout} title="退出登录" className="rounded-lg p-2 text-[#8A83AC] hover:bg-[#24203A] hover:text-[#F08AA0] lg:hidden">
              <LogOut className="h-4 w-4" />
            </button>
          </div>
        </header>

        <nav className="flex gap-1.5 overflow-x-auto border-b border-[#2A2542] bg-[#0B0A14] px-4 py-2 lg:hidden">
          {nav.map(n => <NavLink key={n.to} to={n.to}
            className={({ isActive }) => `flex shrink-0 items-center gap-1.5 rounded-md px-2.5 py-1.5 text-xs ${isActive ? 'border-b-2 border-[#A09DEE] bg-[#A09DEE]/15 text-[#D6D3FB]' : 'text-[#B7B1D4]'}`}>
            <n.icon className="h-3.5 w-3.5" />{n.label}
          </NavLink>)}
        </nav>

        <main className="flex-1 p-5 lg:p-8">
          {/* 仅搜索页保持挂载以保留筛选条件与结果；其余页面切换即卸载，释放轮询与订阅 */}
          <div style={{ display: loc.pathname === '/search' ? undefined : 'none' }}>
            <SearchPage />
          </div>
          {loc.pathname === '/library' && <MediaLibraryPage />}
          {loc.pathname === '/channels' && <ChannelsPage />}
          {loc.pathname === '/drives' && <DrivesPage />}
          {loc.pathname === '/jobs' && <JobsPage tick={tick} />}
          {loc.pathname === '/logs' && <LogsPage tick={tick} />}
          {loc.pathname === '/settings' && <SettingsPage onToast={onToast} />}
        </main>
      </div>

      {toast && (
        <div role="status" aria-live="polite" className={`fixed bottom-6 right-6 z-50 flex max-w-md items-center gap-2 rounded-[10px] border bg-[#141224] px-4 py-3 text-sm shadow-[0_8px_28px_rgba(0,0,0,0.35)] ${
          toast.kind === 'err' ? 'border-[#F08AA0]/30 text-[#F08AA0]' : 'border-[#63D6A8]/30 text-[#63D6A8]'
        }`}>
          {toast.kind === 'err' ? <AlertCircle className="h-4 w-4 shrink-0" /> : <CheckCircle2 className="h-4 w-4 shrink-0" />}
          <span className="text-[#EFEDFC]">{toast.text}</span>
        </div>
      )}
    </div>
  );
}
