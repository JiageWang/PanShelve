import { Cloud } from 'lucide-react';

// 直接使用各网盘官网提供的官方图标（存放于 public/drive-icons），不再自绘近似图形。
const DRIVE_ICON: Record<string, { src: string; name: string }> = {
  baidu: { src: './drive-icons/baidu.png', name: '百度网盘' },
  pan115: { src: './drive-icons/pan115.png', name: '115 网盘' },
  quark: { src: './drive-icons/quark.png', name: '夸克网盘' },
  aliyun: { src: './drive-icons/aliyun.png', name: '阿里云盘' },
};

export function DriveIcon({ type, className = 'h-10 w-10', bare = false }: {
  type: string;
  className?: string;
  bare?: boolean;
}) {
  const icon = DRIVE_ICON[type];
  const content = icon ? (
    <img src={icon.src} alt={icon.name} className="h-full w-full object-contain" draggable={false} />
  ) : (
    <Cloud className="h-[58%] w-[58%] text-[var(--text-muted)]" aria-hidden="true" />
  );
  if (bare) return <>{content}</>;
  return (
    <span className={`grid shrink-0 place-items-center overflow-hidden rounded-[8px] border border-[var(--border)] bg-white ${className}`}>
      {content}
    </span>
  );
}
