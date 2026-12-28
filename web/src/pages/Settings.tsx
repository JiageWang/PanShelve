import { Children, cloneElement, isValidElement, useEffect, useId, useRef, useState } from 'react';
import {
  AlertCircle, Check, Copy, Download, Globe, KeyRound, Link2, Lock,
  RefreshCw, RotateCcw, Server, ShieldAlert,
} from 'lucide-react';
import { get, post, put, setToken } from '../lib/api';


const PRESET_LABELS: Record<string, string> = {
  standard: '标准点号（默认）',
  jellyfin: '经典括号式',
  tags: '画质标签',
  tmdb: 'TMDB ID 优先',
  simple: '简洁（无年份）',
};
const NAMING_TYPES = [
  { key: 'movie', label: '电影文件名模板', rootKey: 'movieRoot', defaultRoot: '/PanShelve/movies' },
  { key: 'tv', label: '剧集文件名模板', rootKey: 'tvRoot', defaultRoot: '/PanShelve/tv' },
] as const;
const DEFAULT_PATHS = { movieRoot: '/PanShelve/movies', tvRoot: '/PanShelve/tv', localMovieRoot: '', localTVRoot: '' };
const LOCAL_MAPPINGS = [
  { key: 'movie', label: '电影', cloudKey: 'movieRoot', localKey: 'localMovieRoot', defaultCloud: '/PanShelve/movies', placeholder: '例如 /Volumes/Media/Movies 或 D:/Media/Movies', example: '沙丘 (2024)/沙丘.2024.2160p.strm' },
  { key: 'tv', label: '剧集', cloudKey: 'tvRoot', localKey: 'localTVRoot', defaultCloud: '/PanShelve/tv', placeholder: '例如 /Volumes/Media/TV 或 D:/Media/TV', example: '怪奇物语 (2016)/Season 01/怪奇物语.2160p.S01E01.strm' },
] as const;

type SaveState = 'saved' | 'saving' | 'error';

export default function SettingsPage({ onToast }: {
  onToast?: (msg: string, kind?: 'ok' | 'err') => void;
}) {
  const [s, setS] = useState<any>(null);
  const [msg, setMsg] = useState<{ text: string; ok: boolean }>({ text: '', ok: true });
  const [saveState, setSaveState] = useState<SaveState>('saved');
  const [namingData, setNamingData] = useState<any>(null);
  const [previews, setPreviews] = useState<Record<string, string>>({});
  const [oldPass, setOldPass] = useState('');
  const [newPass, setNewPass] = useState('');
  const [testing, setTesting] = useState(false);
  const [proxyMsg, setProxyMsg] = useState('');
  const [serviceInfo, setServiceInfo] = useState<any>(null);
  const [copiedService, setCopiedService] = useState(false);
  const [resettingToken, setResettingToken] = useState(false);
  const [showBaseUrl, setShowBaseUrl] = useState(false);

  // 自动保存防抖与版本控制：避免逐字提交，也避免慢响应覆盖新输入
  const initialized = useRef(false);
  const lastSaved = useRef('');
  const version = useRef(0);

  const loadService = () => get('/api/strm/service').then(setServiceInfo).catch(() => setServiceInfo(null));

  useEffect(() => {
    get('/api/settings').then(setS).catch((e: any) => setMsg({ text: e.message || '加载配置失败', ok: false }));
    get('/api/settings/naming/presets').then(setNamingData).catch(() => {});
    loadService();
  }, []);

  // 配置变更后 650ms 自动提交，服务端即时生效；不依赖任何「保存」按钮
  useEffect(() => {
    if (!s) return;
    const serialized = JSON.stringify(s);
    if (!initialized.current) {
      initialized.current = true;
      lastSaved.current = serialized;
      return;
    }
    if (serialized === lastSaved.current) return;
    const v = ++version.current;
    const timer = window.setTimeout(async () => {
      setSaveState('saving');
      try {
        const saved = await put('/api/settings', s);
        if (v !== version.current) return;
        lastSaved.current = JSON.stringify(saved);
        setSaveState('saved');
        // 服务端会对命名与路径做归一化，仅在用户没有继续编辑时回填
        setS((prev: any) => JSON.stringify(prev) === serialized ? saved : prev);
        loadService();
      } catch (e: any) {
        if (v !== version.current) return;
        setSaveState('error');
        notice(e.message || '自动保存失败', false);
      }
    }, 650);
    return () => window.clearTimeout(timer);
  }, [s]);

  useEffect(() => {
    if (!s?.naming) return;
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      const entries = await Promise.all(NAMING_TYPES.map(async t => {
        try {
          const r = await post('/api/settings/naming/preview', { mediaType: t.key, template: s.naming[t.key] });
          const root = (s.paths?.[t.rootKey] || t.defaultRoot).replace(/^\/+|\/+$/g, '');
          return [t.key, root + '/' + (r.path || '')] as const;
        } catch { return [t.key, ''] as const; }
      }));
      if (!cancelled) setPreviews(Object.fromEntries(entries));
    }, 250);
    return () => { cancelled = true; window.clearTimeout(timer); };
  }, [s?.naming?.movie, s?.naming?.tv, s?.paths?.movieRoot, s?.paths?.tvRoot]);

  const notice = (text: string, ok = true) => {
    setMsg({ text, ok });
    onToast?.(text, ok ? 'ok' : 'err');
  };

  const exportConfig = () => {
    if (!s) return;
    const blob = new Blob([JSON.stringify(s, null, 2)], { type: 'application/json;charset=utf-8' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'panshelve-settings.json';
    a.click();
    URL.revokeObjectURL(a.href);
    notice('配置已导出，文件含密钥信息，请妥善保管');
  };

  const copyServiceUrl = async () => {
    const url = serviceInfo?.playlistUrl;
    if (!url || s?.strm?.enabled === false) return;
    try {
      await navigator.clipboard.writeText(url);
      setCopiedService(true);
      setTimeout(() => setCopiedService(false), 1800);
    } catch { notice('复制失败，请手动选中地址复制', false); }
  };

  const resetPlaylistToken = async () => {
    if (!window.confirm('重置后，已添加到 Emby / Jellyfin 的旧播放列表地址将立即失效，需要在播放器中更新为新地址。确定继续？')) return;
    setResettingToken(true);
    version.current += 1; // 作废尚未完成的自动保存，避免旧配置覆盖新令牌
    try {
      const bytes = new Uint8Array(24);
      crypto.getRandomValues(bytes);
      const token = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
      const saved = await put('/api/settings', { ...s, strm: { ...s.strm, playlistToken: token } });
      lastSaved.current = JSON.stringify(saved);
      setS(saved);
      await loadService();
      notice('播放列表访问令牌已重置，旧订阅地址已失效，请复制新地址');
    } catch (e: any) { notice(e.message || '重置失败', false); }
    finally { setResettingToken(false); }
  };

  // 临时试连表单中的代理地址，不依赖自动保存时机
  const testProxy = async () => {
    setTesting(true); setProxyMsg('正在测试 Telegram 连通性...');
    try {
      const r = await post('/api/proxy/test', { url: s.proxy?.url, enabled: s.proxy?.enabled });
      setProxyMsg(r.message);
    } catch (e: any) { setProxyMsg(e.message || '测试失败'); }
    finally { setTesting(false); }
  };

  const changePass = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await post('/api/auth/password', { oldPassword: oldPass, newPassword: newPass });
      setOldPass(''); setNewPass('');
      await post('/api/auth/logout').catch(() => {});
      setToken('');
      notice('密码已修改，所有旧登录会话已失效，请重新登录');
      setTimeout(() => window.dispatchEvent(new Event('panshelve:logout')), 800);
    } catch (err: any) { notice(err.message || '修改失败', false); }
  };

  const upd = (path: string, value: any) => {
    setS((prev: any) => {
      const next = structuredClone(prev);
      const keys = path.split('.');
      let cur = next;
      for (let i = 0; i < keys.length - 1; i++) cur = cur[keys[i]];
      cur[keys[keys.length - 1]] = value;
      return next;
    });
  };

  const applyPreset = (key: string) => {
    const cfg = namingData?.presets?.[key];
    if (!cfg) return;
    setS((prev: any) => ({ ...prev, naming: structuredClone(cfg) }));
    notice(`已套用「${PRESET_LABELS[key] || key}」模板，即将自动保存并生效`);
  };

  const up = (field: string, value: any) => {
    setS((prev: any) => ({ ...prev, paths: { ...(prev.paths || DEFAULT_PATHS), [field]: value } }));
  };

  const resetPaths = () => setS((prev: any) => ({ ...prev, paths: { ...DEFAULT_PATHS } }));
  const mappingPreview = (local: string, example: string) => `${local.replace(/\/+$/, '')}/${example}`;

  const header = (
    <div className="flex flex-wrap items-end justify-between gap-3 pb-5">
      <div>
        <h1 className="text-[25px] font-bold tracking-[-0.035em] text-[var(--ink)]">系统设置</h1>
        <p className="mt-1 text-[12px] text-[var(--text-muted)]">所有修改在 0.65 秒后自动保存并即时生效，无需手动提交</p>
      </div>
      <div className="flex items-center gap-2">
        <span className={`inline-flex items-center gap-1 rounded-[6px] px-2 py-1 text-[11px] font-medium ${
          saveState === 'error' ? 'bg-[var(--danger-bg)] text-[var(--danger)]'
            : saveState === 'saving' ? 'bg-[var(--warning-bg)] text-[var(--warning)]'
              : 'bg-[var(--success-bg)] text-[var(--success)]'
        }`}>
          {saveState === 'saving' ? <><RefreshCw className="h-3 w-3 animate-spin" /> 保存中</>
            : saveState === 'error' ? <><AlertCircle className="h-3 w-3" /> 保存失败</>
              : <><Check className="h-3 w-3" /> 已同步</>}
        </span>
        <button type="button" className="btn-ghost h-8 px-3 py-0 text-xs" onClick={exportConfig} disabled={!s}>
          <Download className="h-3.5 w-3.5" /> 导出配置
        </button>
      </div>
    </div>
  );


  if (!s) return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] px-4 py-7 sm:px-6">
      {header}
      <div className="panel grid h-40 place-items-center text-sm text-[var(--text-muted)]">正在加载配置…</div>
    </div>
  );

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] px-4 pb-12 pt-7 sm:px-6">
      {header}
      <div className="space-y-5">
      {msg.text && (
        <div className={`notice ${msg.ok ? 'notice-ok' : 'notice-err'}`}>
          {msg.ok ? <Check className="mt-0.5 h-3.5 w-3.5 shrink-0" /> : <Server className="mt-0.5 h-3.5 w-3.5 shrink-0" />}
          <span>{msg.text}</span>
        </div>
      )}

        <Section title="管理员密码" desc="首次使用默认密码登录后建议立即修改；修改后所有旧登录会话立即失效">
          <form onSubmit={changePass} className="flex flex-wrap items-end gap-3">
            <Field label="原密码"><input className="input w-56" type="password" placeholder="请输入当前密码" value={oldPass} onChange={e => setOldPass(e.target.value)} required /></Field>
            <Field label="新密码"><input className="input w-56" type="password" placeholder="至少 6 位" value={newPass} onChange={e => setNewPass(e.target.value)} required /></Field>
            <button type="submit" className="btn-primary"><Lock className="h-3.5 w-3.5" /> 修改密码</button>
          </form>
        </Section>

          <Section title="元数据刮削" desc="电影、剧集的标题、年份、季集、海报与评分统一取自 TMDB">
            <div className="grid gap-4 md:grid-cols-3">
              <Field label="TMDB API Key"><input className="input" type="password" placeholder="在 themoviedb.org 申请" value={s.tmdb.apiKey} onChange={e => upd('tmdb.apiKey', e.target.value)} /></Field>
              <Field label="TMDB 语言"><input className="input" value={s.tmdb.language} onChange={e => upd('tmdb.language', e.target.value)} /></Field>
              <Field label="TMDB 地区"><input className="input" value={s.tmdb.region} onChange={e => upd('tmdb.region', e.target.value)} /></Field>
            </div>
            <p className="mt-3 text-[11px] text-[var(--text-muted)]">作品目录按 Jellyfin 规范自动创建在媒体根目录下（默认 <code className="font-mono">PanShelve/movies</code> 与 <code className="font-mono">PanShelve/tv</code>），媒体库扫描与转存归位使用同一路径；可在「媒体目录」自定义，无需配置本地媒体库路径。</p>
          </Section>

          <Section title="标准化命名模板" desc="模板仅用于文件名（扩展名自动追加）；作品目录固定按 Jellyfin 规范由 TMDB 元数据自动创建">
            <div className="space-y-4">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-xs text-[var(--text-muted)]">快速套用：</span>
                {Object.keys(namingData?.presets || {}).map(k => (
                  <button key={k} type="button" className="btn-ghost h-8 py-0 text-xs" onClick={() => applyPreset(k)}>
                    {PRESET_LABELS[k] || k}
                  </button>
                ))}
                {namingData?.default && (
                  <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={() => applyPreset('standard')}>
                    <RotateCcw className="h-3.5 w-3.5" /> 恢复默认
                  </button>
                )}
              </div>
              <div className="space-y-3">
                {NAMING_TYPES.map(t => (
                  <div key={t.key} className="rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-3.5">
                    <Field label={t.label}>
                      <input className="input font-mono tabular-nums text-xs" value={s.naming[t.key]} onChange={e => upd(`naming.${t.key}`, e.target.value)} />
                    </Field>
                    <div className="mt-2 truncate text-[11px] text-[var(--text-muted)]">
                      渲染预览：<span className="font-mono tabular-nums text-[var(--brand-soft)]">{previews[t.key] || `${(s.paths?.[t.rootKey] || t.defaultRoot).replace(/^\/+|\/+$/g, '')}/...`}</span>
                    </div>
                  </div>
                ))}
              </div>
              <div className="text-[11px] leading-relaxed text-[var(--text-muted)]">
                支持变量：{' '}
                <span className="font-mono tabular-nums text-[var(--text-secondary)]">
                  {(namingData?.variables || ['{title}', '{originalTitle}', '{year}', '{tmdbId}', '{resolution}', '{source}', '{codec}', '{audio}', '{hdr}', '{season:02d}', '{episode:02d}', '{episodeTitle}']).join(' ')}
                </span>
                ：02d 表示补零两位（如 S01E02）；值为空的变量会自动省略对应标签。目录层级不受模板影响。
              </div>
            </div>
          </Section>

        <Section title="媒体根目录与本地映射" desc="网盘目录用于转存归位与媒体库扫描；本地目录用于媒体库详情「保存到本地」，按网盘原结构与文件名下载">
          <div className="space-y-4">
            <div className="grid gap-4 md:grid-cols-2">
              {LOCAL_MAPPINGS.map(m => {
                const cloud = s.paths?.[m.cloudKey] ?? m.defaultCloud;
                const local = s.paths?.[m.localKey] ?? '';
                return (
                  <div key={m.key} className="rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-4">
                    <div className="mb-3 flex items-center gap-2 text-sm font-semibold text-[var(--ink)]">
                      <span className="grid h-6 w-6 place-items-center rounded-[8px] bg-[var(--brand-pale)] text-[11px] text-[var(--brand-soft)]">{m.label}</span>
                      目录映射
                    </div>
                    <Field label={`网盘${m.label}根目录`}>
                      <input className="input font-mono tabular-nums text-xs" placeholder={m.defaultCloud} value={cloud}
                        onChange={e => up(m.cloudKey, e.target.value)} />
                      <p className="mt-1 text-[11px] text-[var(--text-muted)]">默认 <span className="font-mono">{m.defaultCloud}</span>，支持多级目录</p>
                    </Field>
                    <div className="my-2 flex items-center gap-2 text-[11px] text-[var(--brand)]">
                      <span className="h-px flex-1 bg-[var(--border)]" /> ↓ 映射到本地地址 <span className="h-px flex-1 bg-[var(--border)]" />
                    </div>
                    <Field label={`本地${m.label}根目录（可选）`}>
                      <input className="input font-mono tabular-nums text-xs" placeholder={m.placeholder} value={local}
                        onChange={e => up(m.localKey, e.target.value)} />
                      <p className="mt-1 text-[11px] text-[var(--text-muted)]">留空则不启用本地保存；支持 POSIX / Windows 绝对路径</p>
                    </Field>
                    {local.trim() && (
                      <div className="mt-2 truncate rounded-[8px] border border-[var(--border)] bg-[var(--input)] px-2.5 py-1.5 text-[11px] text-[var(--text-muted)]"
                        title={mappingPreview(local, m.example)}>
                        示例：<span className="font-mono tabular-nums text-[var(--brand-soft)]">{mappingPreview(local, m.example)}</span>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-muted)]">
              <span>网盘暂存目录自动取两者共同父目录下的 <span className="font-mono">temp</span>（默认 <span className="font-mono">/PanShelve/temp</span>）；本地目录需运行 PanShelve 的主机可写，Docker 需挂载对应卷。已归档媒体不会因修改路径被迁移或删除。</span>
              <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={resetPaths}>
                <RotateCcw className="h-3.5 w-3.5" /> 恢复默认路径
              </button>
            </div>
          </div>
        </Section>

        <Section title="strm 常驻服务" desc="提供一个长期稳定的对外服务地址，添加到 Emby / Jellyfin 后媒体库更新自动生效，无需重复导出 .strm 文件">
          <label className="flex cursor-pointer items-center gap-2 text-xs text-[var(--text-secondary)]">
            <input type="checkbox" checked={s.strm?.enabled !== false} onChange={e => upd('strm.enabled', e.target.checked)} />
            启用 strm 常驻服务（关闭后下方地址立即停止访问）
          </label>

          <div className={`mt-3 rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-4 transition-opacity ${s.strm?.enabled === false ? 'opacity-55' : ''}`}>
            <div className="mb-1 flex flex-wrap items-center gap-2">
              <Link2 className="h-3.5 w-3.5 text-[var(--text-muted)]" />
              <span className="text-[13px] font-semibold text-[var(--ink)]">长期对外服务地址</span>
              <span className="chip bg-[var(--brand-pale)] text-[var(--text-secondary)]">供 Emby / Jellyfin 使用</span>
            </div>
            <p className="mb-2.5 text-[11px] leading-relaxed text-[var(--text-muted)]">
              复制这一个地址，添加到「直播 TV → 播放列表 / M3U」即可；服务端实时换取网盘直链并支持拖动进度条。
            </p>
            <div className="flex items-center gap-2">
              <input
                className="input font-mono tabular-nums text-[12px] text-[var(--info-soft)]"
                readOnly
                aria-label="长期对外服务地址"
                value={s.strm?.enabled === false ? '服务已关闭，请先在上方启用' : (serviceInfo?.playlistUrl || '正在获取服务地址…')}
              />
              <button
                type="button"
                className="btn-primary shrink-0"
                disabled={!serviceInfo?.playlistUrl || s.strm?.enabled === false}
                onClick={copyServiceUrl}
              >
                {copiedService ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                {copiedService ? '已复制' : '复制地址'}
              </button>
            </div>
          </div>

          <div className="notice notice-warn mt-3">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
            <span>该地址含访问令牌，无需登录即可播放全部片库，请勿公开分享；重置令牌后旧地址立即失效。</span>
          </div>

          <div className="mt-3 flex flex-wrap items-center gap-2">
            <button type="button" className="btn-ghost h-8 py-0 text-xs" disabled={resettingToken || !serviceInfo?.playlistToken} onClick={resetPlaylistToken}>
              <KeyRound className="h-3.5 w-3.5" /> {resettingToken ? '重置中...' : '重置访问令牌'}
            </button>
            <button type="button" className="btn-ghost h-8 py-0 text-xs" aria-expanded={showBaseUrl} onClick={() => setShowBaseUrl(v => !v)}>
              <Globe className="h-3.5 w-3.5" /> 自定义访问域名
            </button>
          </div>

          {showBaseUrl && (
            <div className="mt-3 rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-4">
              <Field label="自定义对外服务地址（可选）">
                <input className="input" placeholder="留空自动按当前访问地址推导，如 http://192.168.1.10:8099"
                  value={s.strm?.baseUrl || ''} onChange={e => upd('strm.baseUrl', e.target.value)} />
              </Field>
              <p className="mt-1.5 text-[11px] leading-relaxed text-[var(--text-muted)]">
                Docker 或反向代理部署时，若上方地址显示为 127.0.0.1 / 容器内网地址，在此填写播放器实际可访问的地址；自动保存后上方地址随即更新。
              </p>
            </div>
          )}
        </Section>

        <Section title="网络与自动化" desc="Telegram / TMDB 在国内 NAS 通常需要代理">
          <div className="grid gap-4 md:grid-cols-3">
            <Field label="代理地址（http / socks5）"><input className="input" placeholder="http://127.0.0.1:7890" value={s.proxy.url} onChange={e => upd('proxy.url', e.target.value)} /></Field>
            <Field label="频道扫描 Cron"><input className="input" value={s.scheduler.scanCron} onChange={e => upd('scheduler.scanCron', e.target.value)} /></Field>
            <Field label="自愈检查 Cron"><input className="input" value={s.scheduler.selfHealCron} onChange={e => upd('scheduler.selfHealCron', e.target.value)} /></Field>
            <Field label="网盘转存并发"><input className="input" type="number" min={1} max={8} value={s.scheduler.maxConcurrentDownloads} onChange={e => upd('scheduler.maxConcurrentDownloads', Number(e.target.value))} /></Field>
            <Field label="自动重选次数上限"><input className="input" type="number" min={0} max={20} value={s.scheduler.autoRetryLimit} onChange={e => upd('scheduler.autoRetryLimit', Number(e.target.value))} /></Field>
          </div>
          <div className="mt-3 flex flex-wrap gap-6 text-xs text-[var(--text-secondary)]">
            <label className="flex cursor-pointer items-center gap-2"><input type="checkbox" checked={s.proxy.enabled} onChange={e => upd('proxy.enabled', e.target.checked)} /> 启用全局代理</label>
            <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={testProxy} disabled={testing}>
              <Globe className="h-3.5 w-3.5" /> {testing ? '测试中...' : '测试 Telegram 连接'}
            </button>
            <label className="flex cursor-pointer items-center gap-2"><input type="checkbox" checked={s.scheduler.enabled} onChange={e => upd('scheduler.enabled', e.target.checked)} /> 启用定时任务</label>
          </div>
          <p className="mt-2 text-[11px] text-[var(--text-muted)]">「测试 Telegram 连接」直接使用当前表单填写的代理临时试连，无需等待自动保存；「自动重选次数上限」同时决定任务页失败任务可手动重试的次数。</p>
          {proxyMsg && <div role="status" className="notice notice-info mt-3">{proxyMsg}</div>}
        </Section>
      </div>
    </div>
  );
}

function Section({ title, desc, children }: { title: string; desc?: string; children: React.ReactNode }) {
  return (
    <section className="panel p-5">
      <div className="mb-4">
        <h3 className="text-[14px] font-semibold text-[var(--ink)]">{title}</h3>
        {desc && <p className="mt-1 text-[11px] leading-relaxed text-[var(--text-muted)]">{desc}</p>}
      </div>
      {children}
    </section>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  const id = useId();
  return <div>
    <label className="label" htmlFor={id}>{label}</label>
    {Children.map(children, (child, idx) =>
      idx === 0 && isValidElement(child)
        ? cloneElement(child as React.ReactElement<any>, { id })
        : child)}
  </div>;
}
