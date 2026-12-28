import { useEffect, useRef } from 'react';
import { createPortal } from 'react-dom';

let scrollLockCount = 0;
let prevOverflow = '';
function lockScroll() {
  if (scrollLockCount++ === 0) {
    prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
  }
}
function unlockScroll() {
  if (--scrollLockCount === 0) document.body.style.overflow = prevOverflow;
}

/**
 * 统一弹层：挂载到 document.body，彻底避免任何祖先 transform / backdrop-filter
 * 影响 position:fixed 的视口定位；附带 Esc 关闭、背景滚动锁定与语义角色。
 */
export function Modal({ onClose, label, className = '', children }: {
  onClose: () => void;
  label: string;
  className?: string;
  children: React.ReactNode;
}) {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    lockScroll();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onCloseRef.current();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      unlockScroll();
      window.removeEventListener('keydown', onKey);
    };
  }, []);

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center modal-scrim scrim-enter p-4" onMouseDown={onClose}>
      <div role="dialog" aria-modal="true" aria-label={label}
        className={`panel modal-enter relative flex max-h-[88vh] w-full flex-col overflow-hidden shadow-[var(--shadow-3)] ${className}`}
        onMouseDown={e => e.stopPropagation()}>
        {children}
      </div>
    </div>,
    document.body,
  );
}

export function Empty({ text }: { text: string }) {
  return (
    <div className="flex min-h-[132px] flex-col items-center justify-center gap-2 rounded-[10px] border border-dashed border-[var(--border)] bg-[var(--surface-subtle)] px-6 py-8 text-center">
      <span className="h-1.5 w-1.5 rounded-full bg-[var(--border-strong)]" />
      <span className="text-[13px] text-[var(--text-muted)]">{text}</span>
    </div>
  );
}

export function StatusBadge({ status }: { status: string }) {
  const map: Record<string, string> = {
    queued: 'border-[var(--border)] bg-[var(--surface-hover)] text-[var(--text-secondary)]',
    running: 'border-[var(--info)]/20 bg-[var(--info-bg)] text-[var(--info)]',
    completed: 'border-[var(--success)]/20 bg-[var(--success-bg)] text-[var(--success)]',
    failed: 'border-[var(--danger)]/20 bg-[var(--danger-bg)] text-[var(--danger)]',
    interrupted: 'border-[var(--warning)]/20 bg-[var(--warning-bg)] text-[var(--warning)]',
    ok: 'border-[var(--success)]/20 bg-[var(--success-bg)] text-[var(--success)]',
    expired: 'border-[var(--warning)]/20 bg-[var(--warning-bg)] text-[var(--warning)]',
    unknown: 'border-[var(--border)] bg-[var(--surface-hover)] text-[var(--text-secondary)]',
  };
  const label: Record<string, string> = {
    queued: '排队中', running: '进行中', completed: '已完成', failed: '失败',
    interrupted: '已中断', ok: '有效', expired: '已过期', unknown: '未检测',
  };
  return <span className={`chip border ${map[status] || map.unknown}`}>{label[status] || status}</span>;
}

// 转存任务四阶段，与后端 pipeline 保持一致
export const JOB_STAGES = [
  { key: 'transferring', label: '转存中' },
  { key: 'scraping', label: '刮削中' },
  { key: 'renaming', label: '重命名' },
  { key: 'completed', label: '已完成' },
] as const;

export function stageIndex(s: string): number {
  if (s === 'queued' || s === 'parsing' || s === 'failed' || s === 'interrupted') return -1;
  return JOB_STAGES.findIndex(x => x.key === s);
}

export function stageLabel(s: string): string {
  const map: Record<string, string> = {
    queued: '排队中', parsing: '转存中', transferring: '转存中', downloading: '转存中',
    scraping: '刮削中', organizing: '重命名', renaming: '重命名',
    completed: '已完成', failed: '失败', interrupted: '已中断',
  };
  return map[s] || s;
}
