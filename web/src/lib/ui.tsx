import { useCallback, useEffect, useRef, useState } from 'react';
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

const FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

/**
 * 统一弹层：挂载到 document.body，彻底避免任何祖先 transform / backdrop-filter
 * 影响 position:fixed 的视口定位；附带焦点陷阱、焦点还原、Esc 关闭与滚动锁定。
 */
export function Modal({ onClose, label, className = '', children }: {
  onClose: () => void;
  label: string;
  className?: string;
  children: React.ReactNode;
}) {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const [closing, setClosing] = useState(false);
  const closingRef = useRef(false);
  const dialogRef = useRef<HTMLDivElement>(null);

  const requestClose = useCallback(() => {
    if (closingRef.current) return;
    closingRef.current = true;
    setClosing(true);
    window.setTimeout(() => onCloseRef.current(), 140);
  }, []);

  useEffect(() => {
    lockScroll();
    const prevFocus = document.activeElement as HTMLElement | null;
    const dialog = dialogRef.current;
    const focusable = () => dialog
      ? Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(el => el.getClientRects().length > 0)
      : [];
    (focusable()[0] || dialog)?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { e.preventDefault(); requestClose(); return; }
      if (e.key === 'Tab') {
        const items = focusable();
        if (items.length === 0) { e.preventDefault(); return; }
        const first = items[0], last = items[items.length - 1];
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      unlockScroll();
      window.removeEventListener('keydown', onKey);
      prevFocus?.focus?.();
    };
  }, [requestClose]);

  return createPortal(
    <div className={`fixed inset-0 z-50 flex items-center justify-center modal-scrim p-4 ${closing ? 'scrim-exit' : 'scrim-enter'}`}
      onMouseDown={requestClose}>
      <div ref={dialogRef} tabIndex={-1} role="dialog" aria-modal="true" aria-label={label}
        className={`panel relative flex max-h-[88vh] w-full flex-col overflow-hidden shadow-[var(--shadow-3)] outline-none ${closing ? 'modal-exit' : 'modal-enter'} ${className}`}
        onMouseDown={e => e.stopPropagation()}>
        {children}
      </div>
    </div>,
    document.body,
  );
}

/** 统一二次确认弹窗，替代风格割裂的原生 window.confirm */
export function ConfirmDialog({ label, title, message, confirmText = '确认删除', danger = true, onConfirm, onError, onClose }: {
  label?: string; title: string; message: string; confirmText?: string; danger?: boolean;
  onConfirm: () => void | Promise<void>; onError?: (e: any) => void; onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setBusy(true);
    try {
      await onConfirm();
      onClose();
    } catch (e) {
      onError?.(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal onClose={onClose} label={label || title} className="max-w-md">
      <div className="p-5">
        <h3 className="text-[16px] font-semibold text-[var(--ink)]">{title}</h3>
        <p className="mt-2 text-[12px] leading-relaxed text-[var(--text-secondary)]">{message}</p>
      </div>
      <div className="flex items-center justify-end gap-2 border-t border-[var(--border)] px-5 py-3">
        <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={onClose} disabled={busy}>取消</button>
        <button type="button" className={`${danger ? 'btn-danger' : 'btn-primary'} h-8 py-0 text-xs`} onClick={submit} disabled={busy}>
          {busy ? '处理中...' : confirmText}
        </button>
      </div>
    </Modal>
  );
}

export function Empty({ text }: { text: string }) {
  return (
    <div className="flex min-h-[132px] flex-col items-center justify-center gap-2 rounded-[10px] border border-dashed border-[var(--border)] bg-[var(--surface-subtle)] px-6 py-8 text-center">
      <span className="h-1.5 w-1.5 rounded-full bg-[var(--border-strong)]" />
      <span className="text-[14px] text-[var(--text-muted)]">{text}</span>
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
