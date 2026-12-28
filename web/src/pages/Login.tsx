import { useState } from 'react';
import { Lock, ShieldCheck, User } from 'lucide-react';
import { post, setToken } from '../lib/api';

export default function Login({ onSuccess }: { onSuccess: () => void }) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true); setError('');
    try {
      await post('/api/auth/login', { username, password });
      setToken('1');
      onSuccess();
    } catch (err: any) {
      setError(err.message || '登录失败');
    } finally { setLoading(false); }
  };

  return (
    <div className="grid min-h-screen place-items-center p-6">
      <div className="w-full max-w-md">
        <div className="mb-8 flex flex-col items-center text-center">
          <img src="./panshelve-icon.png" alt="PanShelve" className="h-20 w-20 rounded-xl object-contain" />
          <h1 className="mt-5 text-2xl font-bold tracking-tight">PanShelve</h1>
          <p className="mt-1.5 text-sm text-[#8A83AC]">你的网盘资源自动搜索与媒体库整理中枢</p>
        </div>

        <form onSubmit={submit} className="panel space-y-5 p-7">
          <div>
            <label className="label">用户名</label>
            <div className="relative">
              <User className="pointer-events-none absolute left-3.5 top-3 h-4 w-4 text-[#8A83AC]" />
              <input className="input pl-10" value={username} onChange={e => setUsername(e.target.value)} autoComplete="username" required />
            </div>
          </div>
          <div>
            <label className="label">密码</label>
            <div className="relative">
              <Lock className="pointer-events-none absolute left-3.5 top-3 h-4 w-4 text-[#8A83AC]" />
              <input className="input pl-10" type="password" value={password} onChange={e => setPassword(e.target.value)} autoComplete="current-password" required />
            </div>
          </div>
          {error && <div className="rounded-xl border border-[#F08AA0]/30 bg-[#F08AA0]/12 px-3 py-2 text-xs text-[#F08AA0]">{error}</div>}
          <button type="submit" disabled={loading} className="btn-primary w-full py-3">
            {loading ? '登录中...' : '登录控制台'}
          </button>
          <div className="flex items-center gap-2 border-t border-[#2A2542] pt-4 text-[11px] text-[#8A83AC]">
            <ShieldCheck className="h-3.5 w-3.5 shrink-0" />
            登录令牌仅保存在 HttpOnly Cookie；首次部署密码见启动日志或 INIT_ADMIN_PASSWORD 环境变量，登录后请及时修改
          </div>
        </form>
      </div>
    </div>
  );
}
