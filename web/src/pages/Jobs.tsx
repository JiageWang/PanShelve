import { useEffect, useMemo, useState } from 'react';
import { AlertCircle, Pause, Play, RefreshCw, Search, Trash2, X } from 'lucide-react';
import { del, formatBytes, get, post } from '../lib/api';
import { ConfirmDialog, Empty, Notice, PageHeader, stageLabel } from '../lib/ui';

const ACTIVE = ['queued', 'running', 'interrupted'];

type TabKey = 'all' | 'active' | 'failed' | 'completed';

const TABS: { key: TabKey; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'active', label: '进行中' },
  { key: 'failed', label: '失败' },
  { key: 'completed', label: '已完成' },
];

const PRIORITY: Record<string, number> = {
  running: 0, queued: 0, interrupted: 0, failed: 1, completed: 2,
};

function isDownload(j: any): boolean {
  return j.type === 'local_download';
}

function jobTitle(j: any): string {
  const p = j.payload || {};
  return p.manualTitle || p.title || p.checkpoint?.orgInput?.Title || p.query || j.targetPath || `任务 #${j.id}`;
}

function isActive(j: any): boolean {
  return ACTIVE.includes(j.status);
}

// 暂停/已中断任务不再显示暂停按钮，只有排队中与运行中可暂停
function canPause(j: any): boolean {
  return j.status === 'queued' || j.status === 'running';
}

// 单一状态标签：色点 + 文案，运行中展示当前阶段，其余状态展示语义文案
function jobStatus(j: any): { label: string; dot: string } {
  switch (j.status) {
    case 'queued':
      return { label: '排队中', dot: 'bg-[var(--queued)]' };
    case 'running':
      return {
        label: isDownload(j) ? '下载中' : (j.stageLabel || stageLabel(j.stage)),
        dot: 'bg-[var(--info)]',
      };
    case 'interrupted':
      return { label: '已暂停', dot: 'bg-[var(--warning)]' };
    case 'failed':
      return { label: '失败', dot: 'bg-[var(--danger)]' };
    default:
      return { label: '已完成', dot: 'bg-[var(--success)]' };
  }
}

export default function JobsPage({ tick }: { tick: number }) {
  const [jobs, setJobs] = useState<any[]>([]);
  const [tab, setTab] = useState<TabKey>('all');
  const [keyword, setKeyword] = useState('');
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [retryLimit, setRetryLimit] = useState(3);
  const [confirmJob, setConfirmJob] = useState<any>(null);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [loading, setLoading] = useState(false);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };

  const load = () => {
    setLoading(true);
    get('/api/jobs?limit=200').then((all: any[]) => {
      setJobs(all || []);
    }).catch((e: any) => notice(e.message || '任务列表加载失败', true))
      .finally(() => setLoading(false));
  };
  useEffect(() => { load(); }, [tick]);
  useEffect(() => { get('/api/settings').then(s => setRetryLimit(Number(s?.scheduler?.autoRetryLimit ?? 3))).catch(() => {}); }, []);

  const counts = useMemo(() => ({
    all: jobs.length,
    active: jobs.filter(isActive).length,
    failed: jobs.filter(j => j.status === 'failed').length,
    completed: jobs.filter(j => j.status === 'completed').length,
  }), [jobs]);

  const visible = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    const rows = jobs.filter(j => {
      if (tab === 'active' && !isActive(j)) return false;
      if (tab === 'failed' && j.status !== 'failed') return false;
      if (tab === 'completed' && j.status !== 'completed') return false;
      if (!kw) return true;
      const path = j.targetPath || j.payload?.localPath || '';
      return [jobTitle(j), path, j.error || '', `#${j.id}`, jobStatus(j).label,
        isDownload(j) ? '本地下载' : '转存归位']
        .some(v => String(v).toLowerCase().includes(kw));
    });
    return rows.sort((a, b) =>
      (PRIORITY[a.status] ?? 3) - (PRIORITY[b.status] ?? 3) || Number(b.id) - Number(a.id));
  }, [jobs, tab, keyword]);

  const runAction = async (id: number, action: string, okMsg: string, failMsg: string) => {
    if (busyId !== null) return;
    setBusyId(id);
    try {
      await post(`/api/jobs/${id}/${action}`);
      notice(okMsg);
    } catch (err: any) {
      notice(err.message || failMsg, true);
    } finally {
      load();
      setBusyId(null);
    }
  };

  const removeJob = async (j: any) => {
    const download = isDownload(j);
    await del(`/api/jobs/${j.id}`);
    notice(download ? '已删除任务并清理本地下载文件' : '已删除任务并清理网盘文件');
    load();
  };
  const confirmMessage = (j: any) => isDownload(j)
    ? `将同步删除该任务已下载到本地的文件与空目录，并移除任务记录，此操作不可恢复。`
    : `将同步删除网盘目录 ${j.targetPath || '（该任务对应目录）'}，并移除本地记录，此操作不可恢复。`;

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <PageHeader title="任务管理" subtitle="实时跟踪转存与本地下载进度" />

      {/* 筛选与操作区：与媒体库保持一致的通栏分段 + 搜索 + 操作 */}
      <div className="panel flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="segment" role="tablist" aria-label="任务状态筛选">
          {TABS.map(t => (
            <button key={t.key} type="button" role="tab" aria-selected={tab === t.key}
              data-active={tab === t.key} onClick={() => setTab(t.key)} className="segment-item">
              {t.label} <span className="text-xs opacity-70">{counts[t.key]}</span>
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
            <input className="input h-9 w-44 py-0 pl-8 pr-8 text-xs" aria-label="按名称、路径或状态筛选任务"
              placeholder="搜索任务名称或路径…" value={keyword} onChange={e => setKeyword(e.target.value)} />
            {keyword && (
              <button type="button" className="icon-btn absolute right-1 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]"
                aria-label="清空搜索" onClick={() => setKeyword('')}>
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
          <button type="button" className="btn-ghost h-9 py-0 text-xs" onClick={load} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
          </button>
        </div>
      </div>

      {msg && <Notice kind={msgErr ? 'err' : 'info'} message={msg}
        action={<button type="button" onClick={() => setMsg('')} aria-label="关闭提示" className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] opacity-70 hover:opacity-100"><X className="h-3.5 w-3.5" /></button>} />}

      <div className="flex flex-wrap items-center gap-2 px-0.5 text-xs text-[var(--text-muted)]" aria-busy={loading}>
        <span>显示 {visible.length} / {jobs.length} 项</span>
        <span aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1.5">
          <span className="h-1.5 w-1.5 rounded-full bg-[var(--info)]" /> 进行中 {counts.active}
        </span>
        <span aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1.5">
          <span className="h-1.5 w-1.5 rounded-full bg-[var(--danger)]" /> 失败 {counts.failed}
        </span>
      </div>

      {visible.length === 0 ? <Empty text={jobs.length === 0 ? '暂无任务' : '当前筛选条件下无任务'} action={
        (keyword || tab !== 'all') ? (
          <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={() => { setKeyword(''); setTab('all'); }}>
            <RefreshCw className="h-3.5 w-3.5" /> 重置筛选
          </button>
        ) : (
          <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={load}>
            <RefreshCw className="h-3.5 w-3.5" /> 刷新任务
          </button>
        )
      } /> : (
        <div className="panel divide-y divide-[var(--border-subtle)] overflow-hidden">
          {visible.map(j => {
            const active = isActive(j);
            const failed = j.status === 'failed';
            const download = isDownload(j);
            const status = jobStatus(j);
            const pct = Math.round((j.progress || 0) * 100);
            const path = j.targetPath || j.payload?.localPath;
            const showSpeed = download && j.status === 'running' && j.speedBps > 0;
            const iconBtn = 'icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--surface-hover)] hover:text-[var(--ink)] disabled:cursor-not-allowed disabled:opacity-40';
            return (
              <div key={j.id} className="list-row">
                <div className="flex items-start gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                      <span className="min-w-0 truncate text-sm font-semibold text-[var(--ink)]" title={jobTitle(j)}>{jobTitle(j)}</span>
                      <span className="inline-flex shrink-0 items-center gap-1.5 text-xs font-medium text-[var(--text-secondary)]">
                        <span className={`h-1.5 w-1.5 rounded-full ${status.dot}`} aria-hidden="true" />
                        {status.label}
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-[var(--text-muted)]">
                      <span>{download ? '本地下载' : '转存归位'}</span>
                      <span aria-hidden="true">·</span>
                      <span className="font-mono tabular-nums text-[var(--text-secondary)]">{pct}%</span>
                      {showSpeed && (
                        <><span aria-hidden="true">·</span><span className="font-mono tabular-nums text-[var(--text-secondary)]">{formatBytes(j.speedBps)}/s</span></>
                      )}
                      {j.bytesTotal > 0 && (
                        <><span aria-hidden="true">·</span><span className="font-mono tabular-nums">{formatBytes(j.bytesDone)} / {formatBytes(j.bytesTotal)}</span></>
                      )}
                    </div>
                    <div className="mt-2.5 h-[3px] w-full overflow-hidden rounded-full bg-[var(--border-subtle)]"
                      role="progressbar" aria-label={`任务 #${j.id} 进度`}
                      aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
                      <div className={`h-full w-full origin-left rounded-full transition-transform duration-300 ${failed ? 'bg-[var(--danger)]' : 'bg-[var(--ink)]'}`}
                        style={{ transform: `scaleX(${Math.max(active ? 0.03 : 0, Math.min(1, j.progress || 0))})` }} />
                    </div>
                    {path && (
                      <div className="mt-1.5 truncate font-mono text-xs text-[var(--text-muted)]" title={path}>{path}</div>
                    )}
                    {failed && j.error && (
                      <div className="mt-1.5 flex items-start gap-1.5 text-xs text-[var(--danger)]" title={j.error}>
                        <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                        <span className="min-w-0 flex-1 truncate">{j.error}</span>
                      </div>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-1 pt-0.5">
                    {canPause(j) && (
                      <button type="button" className={iconBtn} disabled={busyId !== null}
                        title={download ? '暂停下载，已下载部分会保留，之后可继续下载' : '暂停任务，保留检查点，之后可恢复'}
                        aria-label={download ? '暂停下载' : '暂停任务'}
                        onClick={() => void runAction(j.id, 'pause', download ? '下载已暂停，已下载文件已保留' : '任务已暂停', '暂停失败')}>
                        <Pause className="h-3.5 w-3.5" />
                      </button>
                    )}
                    {failed && (
                      <button type="button" className={iconBtn}
                        disabled={busyId !== null || j.retryCount >= retryLimit}
                        title={j.retryCount >= retryLimit ? `已重试 ${j.retryCount} 次，达到系统设置的上限 ${retryLimit}` : `在原任务上重试（上限 ${retryLimit} 次）`}
                        aria-label="重试任务"
                        onClick={() => void runAction(j.id, 'retry', '已重新排队', '重试失败')}>
                        <RefreshCw className="h-3.5 w-3.5" />
                      </button>
                    )}
                    {(j.status === 'interrupted' || (failed && (j.resumable || download))) && (
                      <button type="button" className={iconBtn} disabled={busyId !== null}
                        title={download ? '从已下载的字节继续，不重复下载已完成的文件' : '从上次中断的阶段继续执行'}
                        aria-label={download ? '继续下载' : '恢复任务'}
                        onClick={() => void runAction(j.id, 'resume', download ? '已从断点继续下载' : `已从「${j.stageLabel || stageLabel(j.stage)}」继续`, '恢复失败')}>
                        <Play className="h-3.5 w-3.5" />
                      </button>
                    )}
                    <button type="button"
                      className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--danger-bg)] hover:text-[var(--danger)]"
                      title={download ? '删除任务并同步删除本地下载文件' : '删除任务并清理网盘文件与文件夹'}
                      aria-label={`删除任务 #${j.id}`} onClick={() => setConfirmJob(j)}>
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}
      {confirmJob && (
        <ConfirmDialog label="删除任务" title={`删除「${jobTitle(confirmJob)}」？`}
          message={confirmMessage(confirmJob)} onClose={() => setConfirmJob(null)}
          onConfirm={() => removeJob(confirmJob)} onError={(e: any) => notice(e.message || '删除失败', true)} />
      )}
    </div>
  );
}
