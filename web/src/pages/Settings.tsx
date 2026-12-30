import { Children, cloneElement, isValidElement, useEffect, useId, useRef, useState } from 'react';
import {
  AlertCircle, Check, Download, Globe, Lock, RefreshCw, RotateCcw,
} from 'lucide-react';
import { get, post, put, setToken } from '../lib/api';
import { Notice, PageHeader } from '../lib/ui';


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
const DEFAULT_PATHS = { movieRoot: '/PanShelve/movies', tvRoot: '/PanShelve/tv', localMovieRoot: '/media/downloads/movies', localTVRoot: '/media/downloads/tv' };
const LOCAL_MAPPINGS = [
  { key: 'movie', label: '电影', cloudKey: 'movieRoot', localKey: 'localMovieRoot', defaultCloud: '/PanShelve/movies', defaultLocal: '/media/downloads/movies' },
  { key: 'tv', label: '剧集', cloudKey: 'tvRoot', localKey: 'localTVRoot', defaultCloud: '/PanShelve/tv', defaultLocal: '/media/downloads/tv' },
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
  const [passErr, setPassErr] = useState('');
  const [passBusy, setPassBusy] = useState(false);
  const [numErr, setNumErr] = useState('');
  const [testing, setTesting] = useState(false);
  const [proxyMsg, setProxyMsg] = useState('');
  const [syncStatus, setSyncStatus] = useState<any>(null);
  const [syncing, setSyncing] = useState(false);

  // 自动保存防抖与版本控制：避免逐字提交，也避免慢响应覆盖新输入
  const initialized = useRef(false);
  const lastSaved = useRef('');
  const version = useRef(0);

  const loadSyncStatus = () => get('/api/strm/sync/status').then(setSyncStatus).catch(() => setSyncStatus(null));

  useEffect(() => {
    get('/api/settings').then(setS).catch((e: any) => setMsg({ text: e.message || '加载配置失败', ok: false }));
    get('/api/settings/naming/presets').then(setNamingData).catch(() => {});
    loadSyncStatus();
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
        loadSyncStatus();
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
    notice('配置已导出（含密钥，请妥善保管）');
  };

  // 立即同步前先把未落盘的配置刷入服务端，避免防抖期间点击导致按旧配置导出
  const flushSave = async () => {
    if (!s) return;
    const serialized = JSON.stringify(s);
    if (serialized === lastSaved.current) return;
    const v = ++version.current;
    const saved = await put('/api/settings', s);
    if (v !== version.current) return;
    lastSaved.current = JSON.stringify(saved);
    setSaveState('saved');
    setS((prev: any) => JSON.stringify(prev) === serialized ? saved : prev);
  };

  const syncNow = async () => {
    setSyncing(true);
    try {
      await flushSave();
      const r = await post('/api/strm/sync');
      await loadSyncStatus();
      const errors = r?.errors?.length || 0;
      notice(`同步完成：新增 ${r?.added ?? 0}、更新 ${r?.updated ?? 0}、清理 ${r?.removed ?? 0}${errors ? `，${errors} 个错误` : ''}`, errors === 0);
    } catch (e: any) { notice(e.message || '同步失败', false); }
    finally { setSyncing(false); }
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
    if (newPass.length < 8) { setPassErr('新密码至少 8 位'); return; }
    setPassErr(''); setPassBusy(true);
    try {
      await post('/api/auth/password', { oldPassword: oldPass, newPassword: newPass });
      setOldPass(''); setNewPass('');
      await post('/api/auth/logout').catch(() => {});
      setToken('');
      notice('密码已修改，请重新登录');
      setTimeout(() => window.dispatchEvent(new Event('panshelve:logout')), 800);
    } catch (err: any) { notice(err.message || '修改失败', false); }
    finally { setPassBusy(false); }
  };

  // 数值输入非法时保留原值，避免清空输入触发 0 值自动保存
  const updNumber = (path: string, raw: string, min: number, max: number) => {
    if (raw.trim() === '') { setNumErr('数值不能为空，已保留原值'); return; }
    const n = Number(raw);
    if (!Number.isInteger(n) || n < min || n > max) {
      setNumErr(`请输入 ${min}–${max} 之间的整数`);
      return;
    }
    setNumErr('');
    upd(path, n);
  };

  const upd = (path: string, value: any) => {
    setS((prev: any) => {
      const next = structuredClone(prev);
      const keys = path.split('.');
      let cur = next;
      for (let i = 0; i < keys.length - 1; i++) cur = cur[keys[i]];
      cur[keys[keys.length - 1]] = value;
      // 代理地址不为空时默认开启代理；清空地址时自动关闭
      if (path === 'proxy.url') next.proxy.enabled = String(value).trim() !== '';
      return next;
    });
  };

  const applyPreset = (key: string) => {
    const cfg = namingData?.presets?.[key];
    if (!cfg) return;
    setS((prev: any) => ({ ...prev, naming: structuredClone(cfg) }));
    notice(`已套用「${PRESET_LABELS[key] || key}」模板`);
  };

  const up = (field: string, value: any) => {
    setS((prev: any) => ({ ...prev, paths: { ...(prev.paths || DEFAULT_PATHS), [field]: value } }));
  };

  const resetPaths = () => setS((prev: any) => ({ ...prev, paths: { ...DEFAULT_PATHS } }));

  const header = (
    <PageHeader title="系统设置" subtitle="修改自动保存并即时生效" className="pb-5" actions={
      <>
        <span role="status" aria-live="polite" aria-atomic="true" className={`inline-flex items-center gap-1 rounded-[6px] px-2 py-1 text-xs font-medium ${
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
      </>
    } />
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
      {msg.text && <Notice kind={msg.ok ? 'ok' : 'err'} message={msg.text} />}

        <Section title="管理员密码">
          <form onSubmit={changePass} className="flex flex-wrap items-end gap-3">
            <Field label="原密码"><input className="input w-56" type="password" placeholder="请输入当前密码" value={oldPass} onChange={e => setOldPass(e.target.value)} required /></Field>
            <Field label="新密码"><input className="input w-56" type="password" placeholder="至少 8 位" minLength={8} aria-invalid={!!passErr} value={newPass} onChange={e => { setNewPass(e.target.value); setPassErr(''); }} required /></Field>
            <button type="submit" className="btn-primary" disabled={passBusy}>
              {passBusy ? <RefreshCw className="h-3.5 w-3.5 animate-spin" /> : <Lock className="h-3.5 w-3.5" />}
              {passBusy ? '修改中...' : '修改密码'}
            </button>
          </form>
          {passErr && <Notice kind="err" message={passErr} className="mt-2" />}
        </Section>

          <Section title="元数据刮削">
            <div className="grid gap-4 md:grid-cols-3">
              <Field label="TMDB API Key"><input className="input" type="password" placeholder="在 themoviedb.org 申请" value={s.tmdb.apiKey} onChange={e => upd('tmdb.apiKey', e.target.value)} /></Field>
              <Field label="TMDB 语言"><input className="input" value={s.tmdb.language} onChange={e => upd('tmdb.language', e.target.value)} /></Field>
              <Field label="TMDB 地区"><input className="input" value={s.tmdb.region} onChange={e => upd('tmdb.region', e.target.value)} /></Field>
            </div>
          </Section>

          <Section title="标准化命名模板" desc="仅用于文件名，扩展名自动追加">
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
                  <div key={t.key} className="surface-inset p-3.5">
                    <Field label={t.label}>
                      <input className="input font-mono tabular-nums text-xs" value={s.naming[t.key]} onChange={e => upd(`naming.${t.key}`, e.target.value)} />
                    </Field>
                    <div className="mt-2 truncate text-xs text-[var(--text-muted)]">
                      渲染预览：<span className="font-mono tabular-nums text-[var(--brand-soft)]">{previews[t.key] || `${(s.paths?.[t.rootKey] || t.defaultRoot).replace(/^\/+|\/+$/g, '')}/...`}</span>
                    </div>
                  </div>
                ))}
              </div>
              <div className="text-xs leading-relaxed text-[var(--text-muted)]">
                支持变量：{' '}
                <span className="font-mono tabular-nums text-[var(--text-secondary)]">
                  {(namingData?.variables || ['{title}', '{originalTitle}', '{year}', '{tmdbId}', '{resolution}', '{source}', '{codec}', '{audio}', '{hdr}', '{season:02d}', '{episode:02d}', '{episodeTitle}']).join(' ')}
                </span>
                （02d 补零两位）
              </div>
            </div>
          </Section>

        <Section title="媒体根目录与本地映射">
          <div className="space-y-4">
            <div className="grid min-w-0 gap-4 md:grid-cols-2">
              {LOCAL_MAPPINGS.map(m => {
                const cloud = s.paths?.[m.cloudKey] ?? m.defaultCloud;
                const local = s.paths?.[m.localKey] ?? m.defaultLocal;
                return (
                  <div key={m.key} className="min-w-0 surface-inset p-4">
                    <div className="mb-3 flex items-center gap-2 text-sm font-semibold text-[var(--ink)]">
                      <span className="grid h-6 w-6 place-items-center rounded-[8px] bg-[var(--brand-pale)] text-xs text-[var(--brand-soft)]">{m.label}</span>
                      目录映射
                    </div>
                    <Field label={`网盘${m.label}根目录`}>
                      <input className="input font-mono tabular-nums text-xs" placeholder={m.defaultCloud} value={cloud}
                        onChange={e => up(m.cloudKey, e.target.value)} />
                    </Field>
                    <div className="my-2 flex items-center gap-2 text-xs text-[var(--brand)]">
                      <span className="h-px flex-1 bg-[var(--border)]" /> ↓ <span className="h-px flex-1 bg-[var(--border)]" />
                    </div>
                    <Field label={`本地${m.label}根目录`}>
                      <input className="input font-mono tabular-nums text-xs" placeholder={m.defaultLocal} value={local}
                        onChange={e => up(m.localKey, e.target.value)} />
                    </Field>
                  </div>
                );
              })}
            </div>
            <div className="flex justify-end">
              <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={resetPaths}>
                <RotateCcw className="h-3.5 w-3.5" /> 恢复默认路径
              </button>
            </div>
          </div>
        </Section>

        <Section title="strm 本地目录" desc="导出本地 .strm 文件供 Emby / Jellyfin 扫描播放">
          <label className="flex cursor-pointer items-center gap-2 text-xs text-[var(--text-secondary)]">
            <input type="checkbox" checked={s.strm?.enabled !== false} onChange={e => upd('strm.enabled', e.target.checked)} />
            启用 strm 播放网关与目录同步
          </label>

          <fieldset disabled={s.strm?.enabled === false} className={`m-0 mt-3 min-w-0 border-0 p-0 transition-opacity ${s.strm?.enabled === false ? 'opacity-55' : ''}`}>
            <div className="grid gap-4 md:grid-cols-2">
              <Field label="本地电影 strm 目录">
                <input className="input font-mono tabular-nums text-xs" placeholder="/media/strm/movies"
                  value={s.strm?.localMovieRoot || ''} onChange={e => upd('strm.localMovieRoot', e.target.value)} />
              </Field>
              <Field label="本地剧集 strm 目录">
                <input className="input font-mono tabular-nums text-xs" placeholder="/media/strm/tv"
                  value={s.strm?.localTVRoot || ''} onChange={e => upd('strm.localTVRoot', e.target.value)} />
              </Field>
            </div>

            <div className="mt-3 flex flex-wrap items-end gap-3">
              <Field label="同步周期 Cron">
                <input className="input font-mono tabular-nums text-xs" placeholder="30 */2 * * *"
                  value={s.strm?.syncCron || '30 */2 * * *'} onChange={e => upd('strm.syncCron', e.target.value)} />
              </Field>
              <button type="button" className="btn-primary h-9" disabled={syncing || s.strm?.enabled === false} onClick={syncNow}>
                <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
                {syncing ? '同步中...' : '立即同步'}
              </button>
            </div>
          </fieldset>

          {syncStatus?.lastSyncAt && (
            <p className="mt-2 text-xs text-[var(--text-muted)]">
              上次同步 {syncStatus.lastSyncAt}：新增 {syncStatus.lastResult?.added ?? 0} · 更新 {syncStatus.lastResult?.updated ?? 0} · 清理 {syncStatus.lastResult?.removed ?? 0}
              {syncStatus.lastResult?.errors?.length ? ` · ${syncStatus.lastResult.errors.length} 个错误` : ''}
            </p>
          )}
        </Section>

        <Section title="网络">
          <div className="flex flex-wrap items-end gap-3">
            <Field label="代理地址（http / socks5）"><input className="input w-full max-w-[320px]" placeholder="http://127.0.0.1:7890" value={s.proxy.url} onChange={e => upd('proxy.url', e.target.value)} /></Field>
            <label className="flex cursor-pointer items-center gap-2 pb-2.5 text-xs text-[var(--text-secondary)]"><input type="checkbox" checked={s.proxy.enabled} onChange={e => upd('proxy.enabled', e.target.checked)} /> 启用代理（仅搜索与刮削）</label>
            <button type="button" className="btn-ghost h-9 py-0 text-xs" onClick={testProxy} disabled={testing}>
              <Globe className="h-3.5 w-3.5" /> {testing ? '测试中...' : '测试 Telegram 连接'}
            </button>
          </div>
          {proxyMsg && <Notice kind="info" message={proxyMsg} className="mt-3" />}
        </Section>

        <Section title="自动化">
          <div className="grid gap-4 md:grid-cols-2">
            <Field label="频道扫描 Cron"><input className="input" value={s.scheduler.scanCron} onChange={e => upd('scheduler.scanCron', e.target.value)} /></Field>
            <Field label="自愈检查 Cron"><input className="input" value={s.scheduler.selfHealCron} onChange={e => upd('scheduler.selfHealCron', e.target.value)} /></Field>
            <Field label="网盘转存并发"><input className="input" type="number" min={1} max={8} aria-invalid={!!numErr} value={s.scheduler.maxConcurrentDownloads} onChange={e => updNumber('scheduler.maxConcurrentDownloads', e.target.value, 1, 8)} /></Field>
            <Field label="自动重选次数上限"><input className="input" type="number" min={0} max={20} aria-invalid={!!numErr} value={s.scheduler.autoRetryLimit} onChange={e => updNumber('scheduler.autoRetryLimit', e.target.value, 0, 20)} /></Field>
          </div>
          {numErr && <Notice kind="err" message={numErr} className="mt-2" />}
          <label className="mt-3 flex cursor-pointer items-center gap-2 text-xs text-[var(--text-secondary)]"><input type="checkbox" checked={s.scheduler.enabled} onChange={e => upd('scheduler.enabled', e.target.checked)} /> 启用定时任务</label>
        </Section>
      </div>
    </div>
  );
}

function Section({ title, desc, children }: { title: string; desc?: string; children: React.ReactNode }) {
  return (
    <section className="panel p-5">
      <div className="mb-4">
        <h3 className="text-sm font-semibold text-[var(--ink)]">{title}</h3>
        {desc && <p className="mt-1 text-xs leading-relaxed text-[var(--text-muted)]">{desc}</p>}
      </div>
      {children}
    </section>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  const id = useId();
  return <div className="min-w-0">
    <label className="label" htmlFor={id}>{label}</label>
    {Children.map(children, (child, idx) =>
      idx === 0 && isValidElement(child)
        ? cloneElement(child as React.ReactElement<any>, { id })
        : child)}
  </div>;
}
