import { useEffect, useState } from 'react';
import { Pause, Play, RefreshCw, Trash2 } from 'lucide-react';
import { del, formatBytes, get, post } from '../lib/api';
import { ConfirmDialog, Empty, stageLabel } from '../lib/ui';

const ACTIVE = ['queued', 'running', 'interrupted'];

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
  if (isDownload(j) && j.status === 'running' && j.speedBps > 0) {
    parts.push(`${formatBytes(j.speedBps)}/s`);
  }
  if (j.bytesTotal > 0) parts.push(`${formatBytes(j.bytesDone)} / ${formatBytes(j.bytesTotal)}`);
  const path = j.targetPath || j.payload?.localPath;
  if (path) parts.push(path);
  return parts.join(' · ');
}

function isActive(j: any): boolean {
  return ACTIVE.includes(j.status);
}

// 暂停/已中断任务不再显示暂停按钮，只有排队中与运行中可暂停
function canPause(j: any): boolean {
  return j.status === 'queued' || j.status === 'running';
}

// 统一为单个状态标签：运行中展示当前阶段，其余状态展示语义文案
function jobStatus(j: any): { label: string; className: string } {
  switch (j.status) {
    case 'queued':
      return { label: '排队中', className: 'border-[var(--border)] bg-[var(--surface)] text-[var(--text-secondary)]' };
    case 'running':
      return {
        label: isDownload(j) ? '下载中' : (j.stageLabel || stageLabel(j.stage)),
        className: 'border-[var(--info)]/20 bg-[var(--info-bg)] text-[var(--info)]',
      };
    case 'interrupted':
      return { label: '已暂停', className: 'border-[var(--warning)]/20 bg-[var(--warning-bg)] text-[var(--warning)]' };
    case 'failed':
      return { label: '失败', className: 'border-[var(--danger)]/20 bg-[var(--danger-bg)] text-[var(--danger)]' };
    default:
      return { label: '已完成', className: 'border-[var(--success)]/20 bg-[var(--success-bg)] text-[var(--success)]' };
  }
}

export default function JobsPage({ tick }: { tick: number }) {
  const [jobs, setJobs] = useState<any[]>([]);
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [retryLimit, setRetryLimit] = useState(3);
  const [confirmJob, setConfirmJob] = useState<any>(null);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };

  // 统一展示所有进行中（含排队、运行、已暂停）与失败的任务，不按类型或状态切换过滤
  const load = () => {
    get('/api/jobs?limit=100').then((all: any[]) => {
      setJobs((all || []).filter(j => isActive(j) || j.status === 'failed'));
    }).catch((e: any) => notice(e.message || '任务列表加载失败', true));
  };
  useEffect(() => { load(); }, [tick]);
  useEffect(() => { get('/api/settings').then(s => setRetryLimit(Number(s?.scheduler?.autoRetryLimit ?? 3))).catch(() => {}); }, []);

  const removeJob = async (j: any) => {
    const download = isDownload(j);
    await del(`/api/jobs/${j.id}`);
    notice(download ? '已删除任务并清理本地下载文件' : '已删除任务并清理网盘文件');
    load();
  };
  const confirmMessage = (j: any) => isDownload(j)
    ? `将同步删除该任务已下载到本地的文件与空目录，并移除任务记录，此操作不可恢复。`
    : `将同步删除网盘目录 ${j.targetPath || '（该任务对应目录）'}，并移除本地记录，此操作不可恢复。`;

  const activeCount = jobs.filter(isActive).length;
  const failedCount = jobs.filter(j => j.status === 'failed').length;

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <div className="panel p-5">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-baseline gap-2.5">
            <h2 className="text-[14px] font-semibold">任务队列</h2>
            <span className="text-xs text-[var(--text-muted)]">进行中与失败任务 · 共 {jobs.length} 项</span>
          </div>
          <div className="flex items-center gap-3 text-xs text-[var(--text-muted)]" title="进行中包含排队、运行与已暂停任务">
            <span className="inline-flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full bg-[var(--info)]" /> 进行中 {activeCount}
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full bg-[var(--danger)]" /> 失败 {failedCount}
            </span>
          </div>
        </div>
        {msg && <div role="status" className={`notice mb-3 ${msgErr ? 'notice-err' : 'notice-info'}`}>{msg}</div>}
        {jobs.length === 0 ? <Empty text="暂无进行中或失败的任务" /> : (
          <div className="space-y-2">
            {jobs.map(j => {
              const active = isActive(j);
              const failed = j.status === 'failed';
              const download = isDownload(j);
              const status = jobStatus(j);
              return (
                <div key={j.id} className="rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] px-4 py-3 transition hover:border-[var(--border)] hover:bg-[var(--surface)]">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={`chip shrink-0 border ${download
                      ? 'border-[var(--info)]/20 bg-[var(--info-bg)] text-[var(--info)]'
                      : 'border-[var(--brand)]/20 bg-[var(--brand-pale)] text-[var(--brand-soft)]'}`}>
                      {download ? '下载到本地' : '转存归位'}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-[14px] font-semibold" title={jobTitle(j)}>{jobTitle(j)}</span>
                    <span className={`chip shrink-0 border ${status.className}`}>{status.label}</span>
                    <div className="ml-auto flex shrink-0 items-center gap-1.5">
                      {canPause(j) && (
                        <button className="btn-ghost h-8 px-2.5 py-0 text-xs"
                          title={download ? '暂停下载，已下载部分会保留，之后可继续下载' : '暂停任务，保留检查点，之后可恢复'}
                          onClick={() => post(`/api/jobs/${j.id}/pause`)
                            .then(() => { notice(download ? '下载已暂停，已下载文件已保留' : '任务已暂停'); load(); })
                            .catch((err: any) => notice(err.message || '暂停失败', true))}>
                          <Pause className="h-3.5 w-3.5" /> 暂停
                        </button>
                      )}
                      {failed && (
                        <button className="btn-ghost h-8 px-2.5 py-0 text-xs"
                          disabled={j.retryCount >= retryLimit}
                          title={j.retryCount >= retryLimit ? `已重试 ${j.retryCount} 次，达到系统设置的上限 ${retryLimit}` : `在原任务上重试（上限 ${retryLimit} 次）`}
                          onClick={() => post(`/api/jobs/${j.id}/retry`)
                            .then(() => { notice('已重新排队'); load(); })
                            .catch((err: any) => notice(err.message || '重试失败', true))}>
                          <RefreshCw className="h-3.5 w-3.5" /> 重试
                        </button>
                      )}
                      {(j.status === 'interrupted' || (failed && (j.resumable || download))) && (
                        <button className="btn-ghost h-8 px-2.5 py-0 text-xs"
                          title={download ? '从已下载的字节继续，不重复下载已完成的文件' : '从上次中断的阶段继续执行'}
                          onClick={() => post(`/api/jobs/${j.id}/resume`)
                            .then(() => { notice(download ? '已从断点继续下载' : `已从「${j.stageLabel || stageLabel(j.stage)}」继续`); load(); })
                            .catch((err: any) => notice(err.message || '恢复失败', true))}>
                          <Play className="h-3.5 w-3.5" /> {download ? '继续下载' : '恢复'}
                        </button>
                      )}
                      <button className="btn-danger h-8 w-8 p-0" title={download ? '删除任务并同步删除本地下载文件' : '删除任务并清理网盘文件与文件夹'}
                        onClick={() => setConfirmJob(j)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                  <div className="mt-2.5 flex items-center gap-3">
                    <div className="h-1 w-[36%] shrink-0 overflow-hidden rounded-full bg-[var(--border-subtle)]">
                      <div className="h-full rounded-full bg-[var(--ink)] transition-all duration-300"
                        style={{ width: `${Math.max(active ? 3 : 0, Math.round((j.progress || 0) * 100))}%` }} />
                    </div>
                    <span className="min-w-0 flex-1 truncate font-mono tabular-nums text-[11px] text-[var(--text-muted)]" title={jobMeta(j)}>{jobMeta(j)}</span>
                  </div>
                  {failed && j.error && (
                    <div className="mt-1.5 truncate text-[11px] text-[var(--danger)]" title={j.error}>{j.error}</div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
      {confirmJob && (
        <ConfirmDialog label="删除任务" title={`删除「${jobTitle(confirmJob)}」？`}
          message={confirmMessage(confirmJob)} onClose={() => setConfirmJob(null)}
          onConfirm={() => removeJob(confirmJob)} onError={(e: any) => notice(e.message || '删除失败', true)} />
      )}
    </div>
  );
}
