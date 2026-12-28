import { useState } from 'react';
import { Lock, ShieldCheck, User } from 'lucide-react';
import { post, setToken } from '../lib/api';

export default function Login({ onSuccess }: { onSuccess: (mustChange?: boolean) => void }) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true); setError('');
    try {
      const r = await post('/api/auth/login', { username, password });
      setToken('1');
      onSuccess(!!r?.user?.mustChangePassword);
    } catch (err: any) {
      setError(err.message || '登录失败');
    } finally { setLoading(false); }
  };

  return (
    <div className="grid min-h-screen place-items-center p-6">
      <div className="enter-1 w-full max-w-[380px]">
        <div className="mb-8 flex flex-col items-center text-center">
          <img src="./panshelve-icon.png" alt="PanShelve" className="h-14 w-14 rounded-[10px] object-contain shadow-[var(--shadow-1)]" />
          <h1 className="font-display mt-5 text-[28px] font-extrabold tracking-[-0.03em]">PanShelve</h1>
          <p className="mt-1 text-[14px] text-[var(--text-muted)]">把散落的网盘资源，收进一座井井有条的影音架</p>
        </div>

        <form onSubmit={submit} className="panel enter-2 space-y-4 p-6">
          <div>
            <label className="label" htmlFor="login-user">用户名</label>
            <div className="relative">
              <User className="pointer-events-none absolute left-3.5 top-3 h-4 w-4 text-[var(--text-muted)]" />
              <input id="login-user" className="input pl-10" value={username} onChange={e => setUsername(e.target.value)} autoComplete="username" required />
            </div>
          </div>
          <div>
            <label className="label" htmlFor="login-pass">密码</label>
            <div className="relative">
              <Lock className="pointer-events-none absolute left-3.5 top-3 h-4 w-4 text-[var(--text-muted)]" />
              <input id="login-pass" className="input pl-10" type="password" value={password} onChange={e => setPassword(e.target.value)} autoComplete="current-password" required autoFocus />
            </div>
          </div>
          {error && <div role="alert" className="notice notice-err">{error}</div>}
          <button type="submit" disabled={loading} className="btn-primary h-11 w-full">
            {loading ? '登录中…' : '登录控制台'}
          </button>
          <div className="flex items-start gap-2 border-t border-[var(--border)] pt-4 text-[11px] leading-relaxed text-[var(--text-muted)]">
            <ShieldCheck className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            <span>登录令牌仅保存在 HttpOnly Cookie；首次部署请在 data/.init_admin_password 查看随机初始密码，或配置 INIT_ADMIN_PASSWORD 环境变量，登录后请及时修改。</span>
          </div>
        </form>
      </div>
    </div>
  );
}

// 首次使用随机初始密码登录时强制改密，避免默认凭据长期有效。
export function ForceChangePassword({ onDone }: { onDone: () => void }) {
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (newPassword.length < 8) { setError('新密码至少 8 位'); return; }
    if (newPassword !== confirm) { setError('两次输入的新密码不一致'); return; }
    setLoading(true); setError('');
    try {
      await post('/api/auth/password', { oldPassword, newPassword });
      onDone();
    } catch (err: any) {
      setError(err.message || '修改失败');
    } finally { setLoading(false); }
  };

  return (
    <div className="grid min-h-screen place-items-center p-6">
      <form onSubmit={submit} className="panel enter-1 w-full max-w-[380px] space-y-4 p-6">
        <div>
          <h1 className="text-[20px] font-semibold text-[var(--ink)]">首次登录 · 请修改管理员密码</h1>
          <p className="mt-1 text-[12px] leading-relaxed text-[var(--text-muted)]">
            当前使用系统随机生成的初始密码。为保护网盘授权凭据与媒体库，修改密码前暂不能访问其他功能。
          </p>
        </div>
        <div>
          <label className="label" htmlFor="fc-old">当前密码</label>
          <input id="fc-old" className="input" type="password" value={oldPassword} onChange={e => setOldPassword(e.target.value)} autoComplete="current-password" required autoFocus />
        </div>
        <div>
          <label className="label" htmlFor="fc-new">新密码（至少 8 位）</label>
          <input id="fc-new" className="input" type="password" value={newPassword} onChange={e => setNewPassword(e.target.value)} autoComplete="new-password" required />
        </div>
        <div>
          <label className="label" htmlFor="fc-confirm">确认新密码</label>
          <input id="fc-confirm" className="input" type="password" value={confirm} onChange={e => setConfirm(e.target.value)} autoComplete="new-password" required />
        </div>
        {error && <div role="alert" className="notice notice-err">{error}</div>}
        <button type="submit" disabled={loading} className="btn-primary h-11 w-full">
          {loading ? '保存中…' : '设置新密码并进入'}
        </button>
      </form>
    </div>
  );
}
