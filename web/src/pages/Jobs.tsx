import { useEffect, useState } from 'react';
import { Play, RefreshCw, Trash2 } from 'lucide-react';
import { del, formatBytes, get, post } from '../lib/api';
import { Empty, stageLabel, StatusBadge } from '../lib/ui';

const ACTIVE = ['queued', 'running', 'interrupted'];
const FILTERS = [
  { v: 'active', l: '进行中' },
  { v: 'failed', l: '失败' },
  { v: 'all', l: '全部' },
] as const;

function isDownload(j: any): boolean {
  return j.type === 'local_download';
}

function jobTitle(j: any): string {
  const p = j.payload || {};
  return p.manualTitle || p.title || p.checkpoint?.orgInput?.Title || p.query || j.targetPath || `任务 #${j.id}`;
}

function jobMeta(j: any): string {
  const pct = Math.round((j.progress || 0) * 100);
  const parts = [`${pct}%`];
  if (j.bytesTotal > 0) parts.push(`${formatBytes(j.bytesDone)} / ${formatBytes(j.bytesTotal)}`);
  const path = j.targetPath || j.payload?.localPath;
  if (path) parts.push(path);
  return parts.join(' · ');
}

function isActive(j: any): boolean {
  return ACTIVE.includes(j.status);
}

export default function JobsPage({ tick }: { tick: number }) {
  const [jobs, setJobs] = useState<any[]>([]);
  const [filter, setFilter] = useState<string>('active');
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [retryLimit, setRetryLimit] = useState(3);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };

  const load = () => {
    get('/api/jobs?limit=100').then((all: any[]) => {
      const list = all || [];
      setJobs(filter === 'active' ? list.filter(isActive)
        : filter === 'failed' ? list.filter(j => j.status === 'failed') : list);
    }).catch((e: any) => notice(e.message || '任务列表加载失败', true));
  };
  useEffect(() => { load(); }, [filter, tick]);
  useEffect(() => { get('/api/settings').then(s => setRetryLimit(Number(s?.scheduler?.autoRetryLimit ?? 3))).catch(() => {}); }, []);

  const removeJob = (j: any) => {
    const download = isDownload(j);
    const confirmText = download
      ? `确定删除「${jobTitle(j)}」吗？仅移除任务记录，已下载到本地的文件与网盘资源不会被删除。`
      : `确定删除「${jobTitle(j)}」吗？将同步删除网盘目录 ${j.targetPath || '（该任务对应目录）'}，并移除本地记录，此操作不可恢复。`;
    if (!window.confirm(confirmText)) return;
    del(`/api/jobs/${j.id}`)
      .then(() => { notice(download ? '已删除任务记录' : '已删除任务并清理网盘文件'); load(); })
      .catch((err: any) => notice(err.message || '删除失败', true));
  };

  return (
    <div className="space-y-6">
      <div className="panel p-5">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <h2 className="font-semibold">任务队列</h2>
            <span className="text-xs text-[#8A83AC]">{jobs.length} 项{filter === 'all' ? '全部任务' : filter === 'failed' ? '失败' : '进行中'}</span>
          </div>
          <div className="flex gap-1.5">
            {FILTERS.map(f => (
              <button key={f.v} onClick={() => setFilter(f.v)}
                className={`btn px-3 py-1.5 text-xs border ${filter === f.v ? 'border-[#A09DEE]/60 bg-[#A09DEE]/15 text-[#D6D3FB]' : 'border-[#38325A] bg-[#1D1A31] text-[#EFEDFC] hover:border-[#4B4472] hover:bg-[#24203A]'}`}>{f.l}</button>
            ))}
          </div>
        </div>
        {msg && <div role="status" className={`mb-3 rounded-[10px] border px-3 py-2 text-xs ${msgErr ? 'border-[#F08AA0]/30 bg-[#F08AA0]/12 text-[#F08AA0]' : 'border-[#42BCDC]/30 bg-[#42BCDC]/10 text-[#8CD9EE]'}`}>{msg}</div>}
        {jobs.length === 0 ? <Empty text={filter === 'all' ? '暂无任务记录' : filter === 'failed' ? '暂无失败任务' : '暂无进行中的任务'} /> : (
          <div className="space-y-2.5">
            {jobs.map(j => {
              const active = isActive(j);
              const failed = j.status === 'failed';
              const download = isDownload(j);
              return (
                <div key={j.id} className="rounded-xl border border-[#2A2542] bg-[#100E1D] px-4 py-3">
                  <div className="flex items-center gap-2">
                    <span className={`chip shrink-0 border text-[11px] ${download
                      ? 'border-[#42BCDC]/30 bg-[#42BCDC]/12 text-[#8CD9EE]'
                      : 'border-[#A09DEE]/30 bg-[#A09DEE]/12 text-[#D6D3FB]'}`}>
                      {download ? '下载到本地' : '转存归位'}
                    </span>
                    <span className="truncate text-sm font-medium" title={jobTitle(j)}>{jobTitle(j)}</span>
                    {active && j.stage && <span className="chip shrink-0 border border-[#38325A] bg-[#24203A] text-[11px] text-[#B7B1D4]">{j.stageLabel || stageLabel(j.stage)}</span>}
                    <StatusBadge status={j.status} />
                    <div className="ml-auto flex shrink-0 items-center gap-1.5">
                      {failed && (
                        <button className="btn-ghost py-1 text-xs disabled:opacity-40"
                          disabled={j.retryCount >= retryLimit}
                          title={j.retryCount >= retryLimit ? `已重试 ${j.retryCount} 次，达到系统设置的上限 ${retryLimit}` : `在原任务上重试（上限 ${retryLimit} 次）`}
                          onClick={() => post(`/api/jobs/${j.id}/retry`)
                            .then(() => { notice('已重新排队'); load(); })
                            .catch((err: any) => notice(err.message || '重试失败', true))}>
                          <RefreshCw className="h-3.5 w-3.5" /> 重试
                        </button>
                      )}
                      {failed && j.resumable && (
                        <button className="btn py-1 text-xs border border-[#A09DEE]/40 bg-[#A09DEE]/10 text-[#D6D3FB] hover:bg-[#A09DEE]/20"
                          title="从上次中断的阶段继续执行"
                          onClick={() => post(`/api/jobs/${j.id}/resume`)
                            .then(() => { notice(`已从「${j.stageLabel || stageLabel(j.stage)}」继续`); load(); })
                            .catch((err: any) => notice(err.message || '恢复失败', true))}>
                          <Play className="h-3.5 w-3.5" /> 恢复
                        </button>
                      )}
                      <button className="btn-danger p-1.5" title={download ? '删除任务记录（保留本地文件）' : '删除任务并清理网盘文件与文件夹'}
                        onClick={() => removeJob(j)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                  <div className="mt-2 flex items-center gap-3">
                    <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-[#1D1A31]">
                      <div className="h-full rounded-full bg-[linear-gradient(90deg,#A09DEE,#42BCDC)] transition-all"
                        style={{ width: `${Math.max(active ? 3 : 0, Math.round((j.progress || 0) * 100))}%` }} />
                    </div>
                    <span className="max-w-[55%] truncate font-mono tabular-nums text-[11px] text-[#8A83AC]" title={jobMeta(j)}>{jobMeta(j)}</span>
                  </div>
                  {failed && j.error && (
                    <div className="mt-1 truncate text-[11px] text-[#F08AA0]" title={j.error}>{j.error}</div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
