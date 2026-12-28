import { Cloud } from 'lucide-react';

// 与 DRIVE_META 的四色角标保持一致，并给出各网盘专属图形，避免全部退化成通用云朵图标
const DRIVE_THEME: Record<string, { bg: string; fg: string }> = {
  baidu: { bg: 'bg-[var(--drive-baidu)]/15', fg: 'text-[var(--drive-baidu)]' },
  pan115: { bg: 'bg-[var(--drive-115)]/15', fg: 'text-[var(--drive-115)]' },
  quark: { bg: 'bg-[var(--brand)]/15', fg: 'text-[var(--brand)]' },
  aliyun: { bg: 'bg-[var(--info)]/15', fg: 'text-[var(--info)]' },
};

function DriveGlyph({ type }: { type: string }) {
  switch (type) {
    case 'baidu':
      return (
        <svg viewBox="0 0 24 24" className="h-[68%] w-[68%]" fill="none" aria-hidden="true">
          <path d="M6.2 18.2h11.6a3.7 3.7 0 0 0 .4-7.38A5.7 5.7 0 0 0 6.6 9.4a4.4 4.4 0 0 0-.4 8.8Z"
            stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" />
          <text x="12" y="15.6" textAnchor="middle" fontSize="8.5" fontWeight="700"
            fontFamily="system-ui, -apple-system, sans-serif" fill="currentColor">度</text>
        </svg>
      );
    case 'pan115':
      return (
        <svg viewBox="0 0 24 24" className="h-[62%] w-[76%]" fill="none" aria-hidden="true">
          <rect x="2.5" y="4.5" width="19" height="15" rx="4" stroke="currentColor" strokeWidth="1.6" />
          <text x="12" y="15.2" textAnchor="middle" fontSize="8.4" fontWeight="800" letterSpacing="-0.4"
            fontFamily="system-ui, -apple-system, sans-serif" fill="currentColor">115</text>
        </svg>
      );
    case 'quark':
      return (
        <svg viewBox="0 0 24 24" className="h-[62%] w-[62%]" fill="none" aria-hidden="true">
          <ellipse cx="12" cy="12" rx="9" ry="3.7" stroke="currentColor" strokeWidth="1.6"
            transform="rotate(30 12 12)" />
          <ellipse cx="12" cy="12" rx="9" ry="3.7" stroke="currentColor" strokeWidth="1.6"
            transform="rotate(-30 12 12)" />
          <ellipse cx="12" cy="12" rx="9" ry="3.7" stroke="currentColor" strokeWidth="1.6"
            transform="rotate(90 12 12)" />
          <circle cx="12" cy="12" r="2.1" fill="currentColor" />
        </svg>
      );
    case 'aliyun':
      return (
        <svg viewBox="0 0 24 24" className="h-[68%] w-[68%]" fill="none" aria-hidden="true">
          <path d="M6.4 18h11.2a3.6 3.6 0 0 0 .4-7.18A5.6 5.6 0 0 0 6.8 9.5a4.3 4.3 0 0 0-.4 8.5Z"
            stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" />
          <text x="12" y="15.7" textAnchor="middle" fontSize="8.5" fontWeight="700"
            fontFamily="system-ui, -apple-system, sans-serif" fill="currentColor">云</text>
        </svg>
      );
    default:
      return <Cloud className="h-[55%] w-[55%]" />;
  }
}

export function DriveIcon({ type, className = 'h-10 w-10', bare = false }: {
  type: string;
  className?: string;
  bare?: boolean;
}) {
  if (bare) return <DriveGlyph type={type} />;
  const theme = DRIVE_THEME[type] || { bg: 'bg-[var(--surface-hover)]', fg: 'text-[var(--text-muted)]' };
  return (
    <span className={`grid shrink-0 place-items-center rounded-[10px] ${theme.bg} ${theme.fg} ${className}`} aria-hidden="true">
      <DriveGlyph type={type} />
    </span>
  );
}
