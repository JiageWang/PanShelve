import { useEffect, useMemo, useState } from 'react';
import { CheckCircle2, Cookie, KeyRound, QrCode, RefreshCw, Trash2 } from 'lucide-react';
import { del, get, post, put } from '../lib/api';
import { DriveIcon } from '../lib/driveIcons';
import { ConfirmDialog, Empty, Notice, PageHeader, StatusBadge } from '../lib/ui';

const DRIVES = [
  { id: 'baidu', name: '百度网盘', need: 'BDUSS Cookie（pan.baidu.com）' },
  { id: 'pan115', name: '115 网盘', need: 'UID / SEID Cookie（115.com）' },
  { id: 'quark', name: '夸克网盘', need: '__pus / __puus Cookie（pan.quark.cn）' },
  { id: 'aliyun', name: '阿里云盘', need: 'access_token / refresh_token（www.alipan.com）' },
];

type AuthMode = 'qr' | 'manual';

export default function DrivesPage() {
  const [accounts, setAccounts] = useState<any[]>([]);
  const [mode, setMode] = useState<AuthMode>('qr');
  const [type, setType] = useState('quark');
  const [name, setName] = useState('');
  const [cookie, setCookie] = useState('');
  const [accessToken, setAccessToken] = useState('');
  const [refreshToken, setRefreshToken] = useState('');
  const [bdstoken, setBdstoken] = useState('');

  const [qrSid, setQrSid] = useState('');
  const [qrData, setQrData] = useState('');
  const [qrStatus, setQrStatus] = useState('生成中...');
  const [qrUrl, setQrUrl] = useState('');

  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [checkMsgs, setCheckMsgs] = useState<Record<number, { text: string; ok: boolean }>>({});
  const [checkingId, setCheckingId] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirmAccount, setConfirmAccount] = useState<any>(null);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };
  const load = () => get('/api/drives').then(setAccounts).catch((e: any) => notice(e.message || '网盘列表加载失败', true));

  // 「检测」只触发服务端校验，绝不调用凭据更新接口，避免清空已保存的登录态。
  // 图标状态与校验结果取自同一次检测响应，保证显示一致。
  const checkAccount = (id: number) => {
    setCheckingId(id);
    return post(`/api/drives/${id}/check`)
      .then((r: any) => {
        const ok = !!r?.valid;
        const text = r?.message || (ok ? '登录有效' : '登录已失效');
        setCheckMsgs(prev => ({ ...prev, [id]: { text, ok } }));
        setAccounts(prev => prev.map(a => (a.id === id ? { ...a, status: ok ? 'ok' : 'expired' } : a)));
        load();
      })
      .catch((e: any) => setCheckMsgs(prev => ({ ...prev, [id]: { text: e?.message || '检测失败', ok: false } })))
      .finally(() => setCheckingId(cur => cur === id ? null : cur));
  };
  useEffect(() => { load(); }, []);

  const selected = DRIVES.find(d => d.id === type)!;
  // 每种网盘仅允许登录一个账号：已授权时扫码/手动输入都用于覆盖该账号凭据
  const existing = useMemo(() => accounts.find(a => a.type === type) || null, [accounts, type]);

  const startQR = async () => {
    setBusy(true); setQrData(''); setQrSid(''); setQrStatus('正在获取二维码...'); notice('');
    try {
      const r = await post('/api/auth/qr/start', { type, name: existing?.name || name || undefined });
      setQrSid(r.id);
      setQrData(r.qr);
      setQrStatus(r.message);
      setQrUrl(new URL(r.url, location.origin).href);
    } catch (e: any) {
      setQrStatus(e.message);
      notice(e.message || '二维码获取失败', true);
    } finally { setBusy(false); }
  };

  // 进入扫码模式或切换网盘时自动获取二维码，无需用户手动点击生成
  useEffect(() => {
    if (mode === 'qr') startQR();
    else { setQrSid(''); setQrData(''); setQrStatus(''); setQrUrl(''); }
  }, [mode, type]);

  const reAuthAccount = (acc: any) => {
    setType(acc.type);
    setName('');
    setMode('qr');
    notice(`请重新扫码登录「${acc.name}」，成功后将自动覆盖该账号的旧凭据`);
  };

  useEffect(() => {
    if (!qrSid) return;
    let active = true;
    let stopped = false;
    const timer = setInterval(async () => {
      if (stopped) return;
      try {
        const r = await get('/api/auth/qr/' + qrSid);
        if (!active) return;
        setQrStatus(r.message);
        if (r.status === 'success') {
          stopped = true;
          notice((existing ? '账号已重新授权：' : '扫码登录成功：') + r.message);
          // 清空上一次的旧检测文案，避免与新登录后的账号状态矛盾
          setCheckMsgs({});
          setQrSid(''); load();
        } else if (r.status === 'failed' || r.status === 'expired') {
          stopped = true;
          notice('扫码登录未完成：' + r.message, true);
          setQrSid('');
        }
      } catch {
        if (!active) return;
        stopped = true;
        setQrStatus('二维码已失效，请刷新重试');
        notice('扫码会话已失效，请点击「刷新二维码」重试', true);
        setQrSid('');
      }
    }, 2000);
    return () => { active = false; clearInterval(timer); };
  }, [qrSid]);

  const doManual = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true); notice('');
    try {
      const body = { cookie, accessToken, refreshToken, bdstoken };
      const r = existing
        ? await put(`/api/drives/${existing.id}/credentials`, body)
        : await post('/api/drives', { type, name: name || undefined, ...body });
      notice(`${existing ? '账号凭据已更新' : '账号已保存'}：${r.account.name}，检测结果：${r.check?.message || '未知'}`, !r.check?.valid);
      setCookie(''); setAccessToken(''); setRefreshToken(''); setBdstoken('');
      load();
    } catch (err: any) { notice(err.message || '保存失败', true); }
    finally { setBusy(false); }
  };

  const removeAccount = async (a: any) => {
    await del(`/api/drives/${a.id}`);
    notice(`已删除账号「${a.name}」并清理媒体库记录`);
    load();
  };

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <PageHeader title="网盘授权" subtitle="选择网盘并完成扫码登录或凭据授权" />
      {/* 第一步：选择网盘 */}
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {DRIVES.map(d => (
          <button key={d.id} type="button" aria-pressed={type === d.id} onClick={() => { setType(d.id); setName(''); notice(''); }}
            className={`panel flex items-center gap-3 p-4 text-left transition duration-150 ${
              type === d.id ? 'border-[var(--focus)] bg-[var(--brand-pale)]' : 'hover:border-[var(--border-strong)]'
            }`}>
            <DriveIcon type={d.id} className="h-10 w-10" />
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <div className="text-sm font-semibold">{d.name}</div>
                {accounts.some(a => a.type === d.id) && (
                  <span className="chip shrink-0 border border-[var(--success)]/20 bg-[var(--success-bg)] text-[var(--success)]">已授权</span>
                )}
              </div>
              <div className="truncate text-xs text-[var(--text-muted)]">{d.need}</div>
            </div>
          </button>
        ))}
      </div>

      {/* 第二步：授权 */}
      <div className="panel p-5">
        <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
          <div className="segment">
            {([
              { k: 'qr', label: existing ? '重新扫码授权' : '扫码登录', icon: QrCode },
              { k: 'manual', label: existing ? '更新 Token / Cookie' : '手动输入 Token / Cookie', icon: Cookie },
            ] as const).map(m => (
              <button type="button" key={m.k} data-active={mode === m.k} aria-pressed={mode === m.k} onClick={() => { setMode(m.k); notice(''); }} className="segment-item">
                <m.icon className="h-3.5 w-3.5" /> {m.label}
              </button>
            ))}
          </div>
          {!existing && (
            <div className="w-full max-w-[220px]">
              <input className="input py-2 text-xs" placeholder="账号名称（可选）" aria-label="账号名称（可选）" value={name} onChange={e => setName(e.target.value)} />
            </div>
          )}
        </div>

        {existing && (
          <Notice kind="info" message={`${selected.name} 已授权「${existing.name}」，重新授权将覆盖原凭据`} className="mb-4" />
        )}

        {mode === 'qr' && (
          <div className="surface-inset flex flex-col items-center p-6">
            <div className="flex items-center gap-2 text-sm font-semibold text-[var(--ink)]">
              <DriveIcon type={type} className="h-7 w-7" /> {existing ? '重新扫码授权' : '扫码登录'} · {selected.name}
            </div>
            <div className="my-5 grid h-[220px] w-[220px] place-items-center rounded-[8px] border border-[var(--border)] bg-[var(--surface)] p-2.5">
              {qrData ? (
                <img src={qrData} alt="登录二维码" className="h-full w-full object-contain" />
              ) : (
                <span className="text-xs text-[var(--text-muted)]">{busy ? '二维码生成中…' : '暂未获取二维码'}</span>
              )}
            </div>
            <div role="status" aria-live="polite" aria-atomic="true" className="text-center text-xs text-[var(--text-secondary)]">{qrStatus}</div>
            <div className="mt-3 flex items-center gap-2">
              <button type="button" className="btn-ghost h-8 px-3 py-0 text-xs" onClick={startQR} disabled={busy}>
                <RefreshCw className="h-3.5 w-3.5" /> {busy ? '获取中...' : qrData ? '刷新二维码' : '重新获取二维码'}
              </button>
              {qrUrl && <a href={qrUrl} target="_blank" rel="noreferrer" className="text-link text-xs">打开独立窗口 →</a>}
            </div>
          </div>
        )}

        {mode === 'manual' && (
          <form onSubmit={doManual} className="space-y-4">
            <h3 className="flex items-center gap-2 text-sm font-semibold">
              <DriveIcon type={type} className="h-7 w-7" /> {existing ? '更新 Token / Cookie' : '手动输入 Token / Cookie'} · {selected.name}
            </h3>
            <div className="grid gap-3 md:grid-cols-2">
              <div><label htmlFor="drive-cookie" className="label">Cookie 字符串或 JSON 数组</label><input id="drive-cookie" className="input" placeholder="K1=V1; K2=V2" value={cookie} onChange={e => setCookie(e.target.value)} /></div>
              {type === 'aliyun' && <>
                <div><label htmlFor="drive-access-token" className="label">access_token</label><input id="drive-access-token" className="input" value={accessToken} onChange={e => setAccessToken(e.target.value)} /></div>
                <div><label htmlFor="drive-refresh-token" className="label">refresh_token</label><input id="drive-refresh-token" className="input" value={refreshToken} onChange={e => setRefreshToken(e.target.value)} /></div>
              </>}
              {type === 'baidu' && <div><label htmlFor="drive-bdstoken" className="label">bdstoken（可选）</label><input id="drive-bdstoken" className="input" value={bdstoken} onChange={e => setBdstoken(e.target.value)} /></div>}
            </div>
            <button type="submit" className="btn-primary" disabled={busy}><KeyRound className="h-4 w-4" /> {existing ? '更新凭据并检测' : '保存并检测账号'}</button>
          </form>
        )}

        {msg && <Notice kind={msgErr ? 'err' : 'info'} message={msg} className="mt-4" />}
      </div>

      {/* 第三步：已授权账号 */}
      <div className="panel p-5">
        <div className="mb-4 flex items-center justify-between">
          <h3 className="text-sm font-semibold">已授权网盘账号 <span className="ml-1 text-xs font-normal text-[var(--text-muted)]">({accounts.length})</span></h3>
          <button type="button" className="btn-ghost h-8 px-2.5 py-0 text-xs" onClick={load}><RefreshCw className="h-3.5 w-3.5" /> 刷新</button>
        </div>
        {accounts.length === 0 ? (
          <Empty text="暂无已授权网盘，选择上方网盘后使用扫码登录或手动输入凭据" action={
            <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={load}>
              <RefreshCw className="h-3.5 w-3.5" /> 刷新账号
            </button>
          } />
        ) : (
          <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
            {accounts.map(a => (
              <div key={a.id} className="surface-inset p-4">
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-center gap-2.5">
                    <DriveIcon type={a.type} className="h-8 w-8" />
                    <div>
                      <div className="text-sm font-semibold">{a.name}</div>
                      <div className="font-mono text-xs text-[var(--text-muted)]">{a.type} · #{a.id}</div>
                    </div>
                  </div>
                  <StatusBadge status={a.status || 'unknown'} />
                </div>
                <div className="mt-3 flex items-center gap-2">
                  <button type="button" className="btn-ghost h-8 flex-1 py-0 text-xs" onClick={() => checkAccount(a.id)} disabled={checkingId === a.id}>
                    {checkingId === a.id
                      ? <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                      : <CheckCircle2 className="h-3.5 w-3.5" />}
                    {checkingId === a.id ? '检测中...' : '检测'}
                  </button>
                  <button type="button" className="btn-danger h-8 px-2.5 py-0 text-xs" onClick={() => setConfirmAccount(a)}>
                    <Trash2 className="h-3.5 w-3.5" /> 删除
                  </button>
                </div>
                {checkMsgs[a.id] && (
                  <div className={`mt-2 text-xs ${checkMsgs[a.id].ok ? 'text-[var(--success)]' : 'text-[var(--warning)]'}`}>
                    校验结果：{checkMsgs[a.id].text}
                    {!checkMsgs[a.id].ok && /refresh_token|AccessToken|过期|失效/i.test(checkMsgs[a.id].text) && (
                      <button type="button" className="text-link ml-2" onClick={() => reAuthAccount(a)}>
                        重新扫码覆盖此账号 →
                      </button>
                    )}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
      {confirmAccount && (
        <ConfirmDialog label="删除网盘账号" title={`删除「${confirmAccount.name}」？`}
          message="将移除该账号在媒体库中的所有记录，此操作不可恢复。"
          onClose={() => setConfirmAccount(null)} onConfirm={() => removeAccount(confirmAccount)}
          onError={(e: any) => notice(e.message || '删除失败', true)} />
      )}
    </div>
  );
}
