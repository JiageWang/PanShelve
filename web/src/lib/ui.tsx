export function Empty({ text }: { text: string }) {
  return <div className="grid h-28 place-items-center rounded-xl border border-dashed border-[#38325A] text-xs text-[#8A83AC]">{text}</div>;
}

export function StatusBadge({ status }: { status: string }) {
  const map: Record<string, string> = {
    queued: 'border-[#9A96BC]/30 bg-[#9A96BC]/12 text-[#9A96BC]',
    running: 'border-[#7BCDE8]/30 bg-[#7BCDE8]/12 text-[#7BCDE8]',
    completed: 'border-[#63D6A8]/30 bg-[#63D6A8]/12 text-[#63D6A8]',
    failed: 'border-[#F08AA0]/30 bg-[#F08AA0]/12 text-[#F08AA0]',
    interrupted: 'border-[#E6B86B]/30 bg-[#E6B86B]/12 text-[#E6B86B]',
    ok: 'border-[#7BCDE8]/30 bg-[#7BCDE8]/12 text-[#7BCDE8]',
    expired: 'border-[#E6B86B]/30 bg-[#E6B86B]/12 text-[#E6B86B]',
    unknown: 'border-[#9A96BC]/30 bg-[#9A96BC]/12 text-[#9A96BC]',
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
