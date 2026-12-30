import { useEffect, useRef, useState } from 'react';
import { HashRouter, NavLink, useLocation, useNavigate } from 'react-router-dom';
import {
  AlertCircle, CheckCircle2, Cloud, FolderOpen, Home, ListChecks,
  LogOut, Menu, PanelLeftClose, PanelLeftOpen, Radio, ScrollText, Search, Settings, X,
} from 'lucide-react';
import { connectEvents, getToken, post, setToken } from './lib/api';
import { useDialogFocus } from './lib/ui';
import Login, { ForceChangePassword } from './pages/Login';
import HomePage from './pages/Home';
import LogsPage from './pages/Logs';
import MediaLibraryPage from './pages/MediaLibrary';
import SearchPage from './pages/Search';
import ChannelsPage from './pages/Channels';
import DrivesPage from './pages/Drives';
import JobsPage from './pages/Jobs';
import SettingsPage from './pages/Settings';

// 紧凑侧栏：先日常入口，再采集与系统，参照参考页分组结构
const nav = [
  { to: '/', label: '首页', icon: Home, group: '' },
  { to: '/search', label: '资源搜索', icon: Search, group: '' },
  { to: '/library', label: '媒体库', icon: FolderOpen, group: '' },
  { to: '/jobs', label: '任务管理', icon: ListChecks, group: '' },
  { to: '/channels', label: '订阅频道', icon: Radio, group: '采集' },
  { to: '/drives', label: '网盘授权', icon: Cloud, group: '采集' },
  { to: '/settings', label: '系统设置', icon: Settings, group: '系统' },
  { to: '/logs', label: '系统日志', icon: ScrollText, group: '系统' },
];

export default function App() {
  const [authed, setAuthed] = useState(!!getToken());
  const [mustChange, setMustChange] = useState(false);
  const [sseOk, setSseOk] = useState(false);
  const [jobTick, setJobTick] = useState(0);
  const [logTick, setLogTick] = useState(0);
  const lastJobTickRef = useRef(0);
  const [toast, setToast] = useState<{ text: string; kind: 'ok' | 'err'; closing?: boolean } | null>(null);
  const showToast = (text: string, kind: 'ok' | 'err' = 'ok') => setToast({ text, kind });

  useEffect(() => {
    const onLogout = () => { setAuthed(false); setMustChange(false); };
    const onChangeRequired = () => setMustChange(true);
    window.addEventListener('panshelve:logout', onLogout);
    window.addEventListener('panshelve:must-change-password', onChangeRequired);
    return () => {
      window.removeEventListener('panshelve:logout', onLogout);
      window.removeEventListener('panshelve:must-change-password', onChangeRequired);
    };
  }, []);

  useEffect(() => {
    if (!authed || mustChange) return;
    const stop = connectEvents((topic, data) => {
      // 按 topic 分流刷新：进度帧只刷新任务队列，不连带重拉日志；
      // 300ms 内合并突发进度更新，状态切换立即刷新。
      if (topic === 'job') {
        const now = Date.now();
        if (data?.job?.status !== 'running' || now - lastJobTickRef.current >= 300) {
          lastJobTickRef.current = now;
          setJobTick(t => t + 1);
        }
      } else if (topic === 'log') {
        setLogTick(t => t + 1);
      }
      if (topic === 'job' && data?.action === 'updated') {
        if (data.job?.status === 'completed') showToast(`转存完成：${data.job.targetPath || '#' + data.job.id}`);
        if (data.job?.status === 'failed') showToast(`任务 #${data.job.id} 失败：${data.job.error || '请查看任务详情'}，请在「任务管理」重试`, 'err');
      }
      if (topic === 'resource' && data?.action === 'scan_complete' && data.inserted > 0) {
        showToast(`频道扫描新增 ${data.inserted} 条资源`);
      }
      if (topic === 'medialib' && data?.action === 'scan_complete') {
        if (data.error) showToast(`媒体库扫描失败：${data.error}`, 'err');
        else showToast(`媒体库扫描完成：发现 ${data.result?.found || 0} 部作品`);
      }
      if (topic === 'drive' && data?.action === 'checked' && data.status && data.status !== 'ok') {
        showToast(`网盘账号校验异常（${data.status}），转存会失败，请前往「网盘授权」重新登录`, 'err');
      }
    }, setSseOk);
    return stop;
  }, [authed]);

  useEffect(() => {
    if (!toast || toast.closing) return;
    const t = setTimeout(() => setToast(cur => cur ? { ...cur, closing: true } : null), toast.kind === 'err' ? 8000 : 5500);
    return () => clearTimeout(t);
  }, [toast]);
  useEffect(() => {
    if (!toast?.closing) return;
    const t = setTimeout(() => setToast(null), 150);
    return () => clearTimeout(t);
  }, [toast?.closing]);

  const doLogout = async () => {
    await post('/api/auth/logout').catch(() => {});
    setToken('');
    setAuthed(false);
  };

  if (!authed) return <Login onSuccess={mc => { setAuthed(true); setMustChange(!!mc); }} />;
  if (mustChange) return <ForceChangePassword onDone={() => setMustChange(false)} />;

  return (
    <HashRouter>
      <Shell sseOk={sseOk} jobTick={jobTick} logTick={logTick} onLogout={doLogout} toast={toast} onToast={showToast}
        onDismissToast={() => setToast(cur => cur && !cur.closing ? { ...cur, closing: true } : cur)} />
    </HashRouter>
  );
}

function Shell({ sseOk, jobTick, logTick, onLogout, toast, onToast, onDismissToast }: {
  sseOk: boolean; jobTick: number; logTick: number; onLogout: () => void;
  toast: { text: string; kind: 'ok' | 'err'; closing?: boolean } | null;
  onToast: (msg: string, kind?: 'ok' | 'err') => void;
  onDismissToast: () => void;
}) {
  const loc = useLocation();
  const navigate = useNavigate();
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerClosing, setDrawerClosing] = useState(false);
  const drawerRef = useRef<HTMLDivElement>(null);
  const requestDrawerClose = () => {
    if (drawerClosing) return;
    setDrawerClosing(true);
    window.setTimeout(() => { setDrawerOpen(false); setDrawerClosing(false); }, 140);
  };
  useDialogFocus(drawerRef, requestDrawerClose, drawerOpen);
  const [focusTick, setFocusTick] = useState(0);
  const [sidebarWidth, setSidebarWidth] = useState(() => {
    const saved = Number(localStorage.getItem('panshelve.sidebar.width'));
    return saved >= 140 && saved <= 280 ? Math.round(saved) : 176;
  });
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem('panshelve.sidebar.collapsed') === '1');
  const [resizing, setResizing] = useState(false);

  const effectiveWidth = collapsed ? 60 : sidebarWidth;

  useEffect(() => {
    localStorage.setItem('panshelve.sidebar.width', String(sidebarWidth));
  }, [sidebarWidth]);

  useEffect(() => {
    localStorage.setItem('panshelve.sidebar.collapsed', collapsed ? '1' : '0');
  }, [collapsed]);

  const startResize = (e: React.PointerEvent) => {
    e.preventDefault();
    const startX = e.clientX;
    const startW = sidebarWidth;
    setResizing(true);
    document.body.style.userSelect = 'none';
    document.body.style.cursor = 'col-resize';
    const onMove = (ev: PointerEvent) => {
      setSidebarWidth(Math.min(280, Math.max(140, Math.round(startW + ev.clientX - startX))));
    };
    const onUp = () => {
      document.body.style.userSelect = '';
      document.body.style.cursor = '';
      setResizing(false);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  };

  useEffect(() => {
    const base = '/' + (loc.pathname.split('/')[1] || '');
    if (!nav.some(n => n.to === base)) navigate('/', { replace: true });
  }, [loc.pathname, navigate]);

  useEffect(() => { window.scrollTo(0, 0); }, [loc.pathname]);
  useEffect(() => { setDrawerOpen(false); setDrawerClosing(false); }, [loc.pathname]);

  const quickSearch = () => {
    navigate('/search');
    setFocusTick(t => t + 1);
  };

  // Ctrl / Cmd + K 唤起全局搜索
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        quickSearch();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [navigate]);

  const renderPage = (path: string) => {
    if (path === '/library' || path.startsWith('/library/')) return <MediaLibraryPage />;
    switch (path) {
      case '/': return <HomePage />;
      case '/channels': return <ChannelsPage />;
      case '/drives': return <DrivesPage />;
      case '/jobs': return <JobsPage tick={jobTick} />;
      case '/logs': return <LogsPage tick={logTick} />;
      case '/settings': return <SettingsPage onToast={onToast} />;
      default: return null;
    }
  };

  const renderSidebar = (inDrawer: boolean) => {
    const isCollapsed = !inDrawer && collapsed;
    return (
      <div className="flex h-full flex-col">
        <div className={`flex items-center gap-2 pb-4 pt-4 ${isCollapsed ? 'justify-center px-2' : 'px-3'}`}>
          <img src="./panshelve-icon.png" alt="PanShelve" className="h-6 w-6 shrink-0 rounded-[6px] object-contain" />
          {!isCollapsed && (
            <>
              <span className="min-w-0 truncate font-display text-sm font-extrabold tracking-[-0.035em] text-[var(--ink)]">PanShelve</span>
              {!inDrawer && (
                <button type="button" onClick={() => setCollapsed(true)} title="折叠侧栏" aria-label="折叠侧栏"
                  className="icon-btn ml-auto grid h-8 w-8 shrink-0 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]">
                  <PanelLeftClose className="h-[15px] w-[15px]" />
                </button>
              )}
            </>
          )}
        </div>
        {isCollapsed && (
          <div className="px-2 pb-2">
            <button type="button" onClick={() => setCollapsed(false)} title="展开侧栏" aria-label="展开侧栏"
              className="icon-btn grid h-8 w-full place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]">
              <PanelLeftOpen className="h-[15px] w-[15px]" />
            </button>
          </div>
        )}

        <nav className="flex-1 space-y-0.5 overflow-y-auto px-2" aria-label="主导航">
          {nav.map((item, idx) => (
            <div key={item.to}>
              {(idx === 0 || nav[idx - 1].group !== item.group) && item.group && (
                isCollapsed ? (
                  <div className="mx-1 my-2.5 border-t border-[var(--border)]" />
                ) : (
                  <div className="px-2.5 pb-1 pt-4 text-xs font-medium tracking-[0.04em] text-[var(--text-muted)]">
                    {item.group}
                  </div>
                )
              )}
              <NavLink to={item.to} end={item.to === '/'} title={isCollapsed ? item.label : undefined}
                className={({ isActive }) => `flex h-[32px] items-center rounded-[6px] text-xs transition duration-150 ${
                  isCollapsed ? 'justify-center px-0' : 'gap-2 px-2.5'
                } ${
                  isActive
                    ? 'bg-[var(--surface-hover)] font-semibold text-[var(--ink)]'
                    : 'font-medium text-[var(--text-secondary)] hover:bg-[var(--surface-hover)]/70 hover:text-[var(--ink)]'
                }`}>
                <item.icon className="h-[14px] w-[14px] shrink-0" strokeWidth={1.8} />
                {!isCollapsed && <span className="truncate">{item.label}</span>}
              </NavLink>
            </div>
          ))}
        </nav>

        <div className={`border-t border-[var(--border)] ${isCollapsed ? 'px-2 py-3' : 'px-2.5 py-3'}`}>
          {isCollapsed ? (
            <div className="flex flex-col items-center gap-2">
              <div className="relative" title={`管理员 · ${sseOk ? '已连接' : '重连中'}`}>
                <div className="grid h-8 w-8 place-items-center rounded-full bg-[var(--ink)] text-xs font-bold text-[var(--ink-on-brand)]">P</div>
                <span role="img" aria-label={sseOk ? '实时连接已建立' : '实时连接重连中'}
                  className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full ring-2 ring-[var(--sidebar)] ${sseOk ? 'bg-[var(--success)]' : 'bg-[var(--warning)]'}`} />
              </div>
              <button type="button" onClick={onLogout} title="退出登录" aria-label="退出登录"
                className="icon-btn grid h-8 w-8 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--surface-hover)] hover:text-[var(--danger)]">
                <LogOut className="h-[14px] w-[14px]" />
              </button>
            </div>
          ) : (
            <div className="flex items-center gap-2">
              <div className="grid h-7 w-7 shrink-0 place-items-center rounded-full bg-[var(--ink)] text-xs font-bold text-[var(--ink-on-brand)]">P</div>
              <div className="min-w-0 flex-1">
                <div className="truncate text-xs font-semibold text-[var(--ink)]">管理员</div>
                <div className="flex items-center gap-1 text-xs text-[var(--text-muted)]">
                  <span className={`h-1.5 w-1.5 rounded-full ${sseOk ? 'bg-[var(--success)]' : 'bg-[var(--warning)]'}`} />
                  {sseOk ? '已连接' : '重连中'}
                </div>
              </div>
              <button type="button" onClick={onLogout} title="退出登录" aria-label="退出登录"
                className="icon-btn grid h-8 w-8 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--surface-hover)] hover:text-[var(--danger)]">
                <LogOut className="h-[14px] w-[14px]" />
              </button>
            </div>
          )}
        </div>
      </div>
    );
  };

  return (
    <div className="min-h-screen bg-[var(--bg-page)]" style={{ '--sidebar-w': `${effectiveWidth}px` } as React.CSSProperties}>
      <aside style={{ width: effectiveWidth }}
        className={`fixed inset-y-0 left-0 z-30 hidden border-r border-[var(--border)] bg-[var(--sidebar)] md:block ${resizing ? '' : 'transition-[width] duration-150'}`}>
        {renderSidebar(false)}
        {!collapsed && (
          <div onPointerDown={startResize} onDoubleClick={() => setSidebarWidth(176)}
            onKeyDown={e => {
              const step = e.shiftKey ? 24 : 8;
              if (e.key === 'ArrowLeft') { e.preventDefault(); setSidebarWidth(w => Math.max(140, w - step)); }
              else if (e.key === 'ArrowRight') { e.preventDefault(); setSidebarWidth(w => Math.min(280, w + step)); }
              else if (e.key === 'Home') { e.preventDefault(); setSidebarWidth(176); }
              else if (e.key === 'End') { e.preventDefault(); setSidebarWidth(280); }
            }}
            role="separator" tabIndex={0} aria-orientation="vertical"
            aria-label="调整侧栏宽度" aria-valuemin={140} aria-valuemax={280} aria-valuenow={sidebarWidth}
            title="拖动调整宽度 · 双击恢复默认 · 方向键微调"
            className="group absolute inset-y-0 right-[-3px] z-10 w-[6px] cursor-col-resize">
            <div className="mx-auto h-full w-[1px] bg-transparent transition group-hover:bg-[var(--border-strong)] group-active:bg-[var(--ink)] group-focus-visible:bg-[var(--ink)]" />
          </div>
        )}
      </aside>

      {drawerOpen && (
        <div className="fixed inset-0 z-50 md:hidden" role="dialog" aria-modal="true" aria-label="导航菜单">
          <div className={`modal-scrim absolute inset-0 ${drawerClosing ? 'scrim-exit' : 'scrim-enter'}`} onClick={requestDrawerClose} />
          <aside ref={drawerRef} tabIndex={-1} className={`relative h-full w-[200px] border-r border-[var(--border)] bg-[var(--sidebar)] shadow-[var(--shadow-3)] outline-none ${drawerClosing ? 'modal-exit' : 'modal-enter'}`}>
            <button type="button" onClick={requestDrawerClose} aria-label="关闭菜单"
              className="icon-btn absolute right-2 top-2 z-10 grid h-8 w-8 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)]">
              <X className="h-4 w-4" />
            </button>
            {renderSidebar(true)}
          </aside>
        </div>
      )}

      <div className="app-main flex min-w-0 flex-col">
        {/* 仅移动端承载导航抽屉入口；桌面端不设顶栏 */}
        <header className="sticky top-0 z-20 flex h-[48px] items-center border-b border-[var(--border-subtle)] bg-[var(--bg-page)]/92 px-3 backdrop-blur-sm md:hidden">
          <button type="button" onClick={() => setDrawerOpen(true)} aria-label="打开菜单"
            className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] text-[var(--text-secondary)] hover:bg-[var(--surface-hover)]">
            <Menu className="h-[18px] w-[18px]" />
          </button>
        </header>

        <main className="mx-auto w-full max-w-[1440px] flex-1">
          {/* 搜索页常驻挂载以保留筛选条件，隐藏时不渲染 DOM；其余页面切换即卸载 */}
          <div style={{ display: loc.pathname === '/search' ? undefined : 'none' }}>
            <SearchPage focusTick={focusTick} active={loc.pathname === '/search'} />
          </div>
          <div key={'/' + (loc.pathname.split('/')[1] || '')} className="page-enter">
            {renderPage(loc.pathname)}
          </div>
        </main>
      </div>

      {toast && (
        <div role={toast.kind === 'err' ? 'alert' : 'status'}
          className={`fixed bottom-5 right-5 z-50 flex max-w-md items-center gap-2 rounded-[10px] border bg-[var(--surface)] px-3.5 py-2.5 text-xs shadow-[var(--shadow-2)] ${toast.closing ? 'toast-exit' : 'toast-enter'} ${
            toast.kind === 'err' ? 'border-[var(--danger)]/25 text-[var(--danger)]' : 'border-[var(--border)] text-[var(--ink)]'
          }`}>
          {toast.kind === 'err' ? <AlertCircle className="h-4 w-4 shrink-0" /> : <CheckCircle2 className="h-4 w-4 shrink-0 text-[var(--success)]" />}
          <span className="min-w-0 flex-1">{toast.text}</span>
          <button type="button" onClick={onDismissToast} aria-label="关闭通知"
            className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] opacity-60 transition hover:bg-[var(--surface-hover)] hover:opacity-100">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
    </div>
  );
}
