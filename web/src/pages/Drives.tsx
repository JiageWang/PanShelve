import { useEffect, useState } from 'react';
import { CheckCircle2, Cookie, KeyRound, QrCode, RefreshCw, Trash2 } from 'lucide-react';
import { del, get, post } from '../lib/api';
import { DriveIcon } from '../lib/driveIcons';
import { Empty, StatusBadge } from '../lib/ui';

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
  const [busy, setBusy] = useState(false);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };
  const load = () => get('/api/drives').then(setAccounts).catch((e: any) => notice(e.message || '网盘列表加载失败', true));

  // 「检测」只触发服务端校验，绝不调用凭据更新接口，避免清空已保存的登录态。
  // 图标状态与校验结果取自同一次检测响应，保证显示一致。
  const checkAccount = (id: number) =>
    post(`/api/drives/${id}/check`)
      .then((r: any) => {
        const ok = !!r?.valid;
        const text = r?.message || (ok ? '登录有效' : '登录已失效');
        setCheckMsgs(prev => ({ ...prev, [id]: { text, ok } }));
        setAccounts(prev => prev.map(a => (a.id === id ? { ...a, status: ok ? 'ok' : 'expired' } : a)));
        load();
      })
      .catch((e: any) => setCheckMsgs(prev => ({ ...prev, [id]: { text: e?.message || '检测失败', ok: false } })));
  useEffect(() => { load(); }, []);

  const selected = DRIVES.find(d => d.id === type)!;

  const startQR = async () => {
    setBusy(true); setQrData(''); setQrSid(''); setQrStatus('正在获取二维码...'); notice('');
    try {
      const r = await post('/api/auth/qr/start', { type, name: name || undefined });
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
          notice('扫码登录成功：' + r.message);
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
      const r = await post('/api/drives', { type, name: name || undefined, cookie, accessToken, refreshToken, bdstoken });
      notice(`账号已保存：${r.account.name}，检测结果：${r.check?.message || '未知'}`, !r.check?.valid);
      setCookie(''); setAccessToken(''); setRefreshToken(''); setBdstoken('');
      load();
    } catch (err: any) { notice(err.message || '保存失败', true); }
    finally { setBusy(false); }
  };

  const removeAccount = (a: any) => {
    if (!window.confirm(`确定删除「${a.name}」吗？将移除该账号在媒体库中的所有记录，并清理对应的 strm 直链缓存，此操作不可恢复。`)) return;
    del(`/api/drives/${a.id}`).then(() => { notice(`已删除账号「${a.name}」并清理媒体库记录`); load(); })
      .catch((e: any) => notice(e.message || '删除失败', true));
  };

  return (
    <div className="space-y-6">
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {DRIVES.map(d => (
          <button key={d.id} onClick={() => { setType(d.id); setName(''); notice(''); }}
            className={`panel flex items-center gap-3 p-4 text-left transition duration-150 ${type === d.id ? 'border-[#A09DEE]/60 bg-[#1D1A31]' : 'hover:border-[#4B4472]'}`}>
            <DriveIcon type={d.id} className="h-10 w-10" />
            <div className="min-w-0">
              <div className="text-sm font-semibold">{d.name}</div>
              <div className="text-[11px] text-[#8A83AC]">{d.need}</div>
            </div>
          </button>
        ))}
      </div>

      <div className="panel p-5">
        <div className="mb-5 flex flex-wrap gap-2">
          {([
            { k: 'qr', label: '扫码登录', icon: QrCode },
            { k: 'manual', label: '手动输入 Token / Cookie', icon: Cookie },
          ] as const).map(m => (
            <button key={m.k} onClick={() => { setMode(m.k); notice(''); }}
              className={`btn py-2 border ${mode === m.k ? 'border-[#A09DEE]/60 bg-[#A09DEE]/15 text-[#D6D3FB]' : 'border-[#38325A] bg-[#1D1A31] text-[#EFEDFC] hover:border-[#4B4472] hover:bg-[#24203A]'}`}>
              <m.icon className="h-4 w-4" /> {m.label}
            </button>
          ))}
        </div>

        <div className="mb-4 max-w-sm"><label className="label">账号名称（可选）</label>
          <input className="input" placeholder={selected.name} value={name} onChange={e => setName(e.target.value)} /></div>

        {mode === 'qr' && (
          <div className="flex flex-col items-center rounded-xl border border-[#38325A] bg-[#100E1D] p-6">
            <div className="flex items-center gap-2 text-sm font-semibold text-[#EFEDFC]">
              <DriveIcon type={type} className="h-7 w-7" /> 扫码登录 · {selected.name}
            </div>
            <div className="my-5 grid h-[240px] w-[240px] place-items-center rounded-xl bg-white p-2.5 shadow">
              {qrData ? (
                <img src={qrData} alt="登录二维码" className="h-full w-full object-contain" />
              ) : (
                <span className="text-xs text-[#8A83AC]">{busy ? '二维码生成中…' : '暂未获取二维码'}</span>
              )}
            </div>
            <div className="text-center text-xs text-[#D6D3FB]">{qrStatus}</div>
            <div className="mt-3 flex items-center gap-2">
              <button className="btn-ghost py-1.5 text-xs" onClick={startQR} disabled={busy}>
                <RefreshCw className="h-3.5 w-3.5" /> {busy ? '获取中...' : qrData ? '刷新二维码' : '重新获取二维码'}
              </button>
              {qrUrl && <a href={qrUrl} target="_blank" rel="noreferrer" className="text-xs text-[#D6D3FB] hover:underline">打开独立窗口 →</a>}
            </div>
          </div>
        )}

        {mode === 'manual' && (
          <form onSubmit={doManual} className="space-y-4">
            <h3 className="flex items-center gap-2 font-semibold">
              <DriveIcon type={type} className="h-7 w-7" /> 手动输入 Token / Cookie · {selected.name}
            </h3>
            <div className="grid gap-3 md:grid-cols-2">
              <div><label className="label">Cookie 字符串或 JSON 数组</label><input className="input" placeholder="K1=V1; K2=V2" value={cookie} onChange={e => setCookie(e.target.value)} /></div>
              {type === 'aliyun' && <>
                <div><label className="label">access_token</label><input className="input" value={accessToken} onChange={e => setAccessToken(e.target.value)} /></div>
                <div><label className="label">refresh_token</label><input className="input" value={refreshToken} onChange={e => setRefreshToken(e.target.value)} /></div>
              </>}
              {type === 'baidu' && <div><label className="label">bdstoken（可选）</label><input className="input" value={bdstoken} onChange={e => setBdstoken(e.target.value)} /></div>}
            </div>
            <button className="btn-primary" disabled={busy}><KeyRound className="h-4 w-4" /> 保存并检测账号</button>
          </form>
        )}

        {msg && <div className={`mt-4 rounded-xl border px-4 py-2.5 text-xs ${msgErr ? 'border-[#F08AA0]/30 bg-[#F08AA0]/12 text-[#F08AA0]' : 'border-[#38325A] bg-[#100E1D] text-[#D6D3FB]'}`}>{msg}</div>}
      </div>

      <div className="panel p-5">
        <div className="mb-4 flex items-center justify-between">
          <h3 className="font-semibold">已授权网盘账号 <span className="ml-1 text-xs font-normal text-[#8A83AC]">({accounts.length})</span></h3>
          <button className="btn-ghost py-1.5 text-xs" onClick={load}><RefreshCw className="h-3.5 w-3.5" /> 刷新</button>
        </div>
        {accounts.length === 0 ? (
          <Empty text="暂无已授权网盘，选择上方网盘后使用扫码登录或手动输入凭据" />
        ) : (
          <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
            {accounts.map(a => (
              <div key={a.id} className="rounded-xl border border-[#38325A] bg-[#100E1D] p-4">
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-center gap-2.5">
                    <DriveIcon type={a.type} className="h-8 w-8" />
                    <div>
                      <div className="text-sm font-semibold">{a.name}</div>
                      <div className="text-[11px] text-[#8A83AC]">{a.type} · #{a.id}</div>
                    </div>
                  </div>
                  <StatusBadge status={a.status || 'unknown'} />
                </div>
                <div className="mt-3 flex items-center gap-2">
                  <button className="btn-ghost flex-1 py-1.5 text-xs" onClick={() => checkAccount(a.id)}>
                    <CheckCircle2 className="h-3.5 w-3.5" /> 检测
                  </button>
                  <button className="btn-danger py-1.5 text-xs" onClick={() => removeAccount(a)}>
                    <Trash2 className="h-3.5 w-3.5" /> 删除
                  </button>
                </div>
                {checkMsgs[a.id] && (
                  <div className={`mt-2 text-[11px] ${checkMsgs[a.id].ok ? 'text-[#63D6A8]' : 'text-[#E6B86B]'}`}>
                    校验结果：{checkMsgs[a.id].text}
                    {!checkMsgs[a.id].ok && /refresh_token|AccessToken|过期|失效/i.test(checkMsgs[a.id].text) && (
                      <button className="ml-2 underline hover:text-[#D6D3FB]" onClick={() => reAuthAccount(a)}>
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
    </div>
  );
}
