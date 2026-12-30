import { useEffect, useMemo, useRef, useState } from 'react';
import { CheckCircle2, Download, FileJson, Radio, RefreshCw, Search, Trash2, Upload, X, Zap } from 'lucide-react';
import { del, get, post, put } from '../lib/api';
import { ConfirmDialog, Empty, Modal, ModalCloseButton, Notice, PageHeader } from '../lib/ui';

const SAMPLE_JSON = `[
  { "name": "115网盘资源分享频道", "id": "Lsp115" }
]`;

interface ImportResult {
  total: number;
  imported: number;
  skipped: number;
  errors: string[];
}

type TabKey = 'all' | 'enabled' | 'disabled';
const TABS: { key: TabKey; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'enabled', label: '已启用' },
  { key: 'disabled', label: '已停用' },
];

export default function ChannelsPage() {
  const [channels, setChannels] = useState<any[]>([]);
  const [tab, setTab] = useState<TabKey>('all');
  const [keyword, setKeyword] = useState('');
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [pendingChannel, setPendingChannel] = useState<number | null>(null);

  const [confirmChannel, setConfirmChannel] = useState<any>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [jsonText, setJsonText] = useState('');
  const [fileName, setFileName] = useState('');
  const [importing, setImporting] = useState(false);
  const [importResult, setImportResult] = useState<ImportResult | null>(null);
  const [importError, setImportError] = useState('');
  const fileRef = useRef<HTMLInputElement>(null);

  const notice = (text: string, err = false) => { setMsg(text); setMsgErr(err); };
  const load = () => get('/api/channels').then(setChannels).catch((e: any) => notice(e.message || '频道列表加载失败', true));
  useEffect(() => { load(); }, []);

  const counts = useMemo(() => ({
    all: channels.length,
    enabled: channels.filter(c => c.enabled).length,
    disabled: channels.filter(c => !c.enabled).length,
  }), [channels]);

  const visible = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    return channels.filter(c => {
      if (tab === 'enabled' && !c.enabled) return false;
      if (tab === 'disabled' && c.enabled) return false;
      if (!kw) return true;
      return [c.name, c.url, c.error].some(v => String(v || '').toLowerCase().includes(kw));
    });
  }, [channels, tab, keyword]);

  const scan = async () => {
    setScanning(true); notice('正在扫描所有启用频道...');
    try {
      const r = await post('/api/channels/scan');
      notice(`扫描完成：发现 ${r.found} 条，新增 ${r.inserted} 条${r.errors?.length ? `，${r.errors.length} 个频道出错` : ''}`, !!r.errors?.length);
    } catch (err: any) { notice(err.message || '扫描失败', true); }
    finally { setScanning(false); }
  };

  const toggleChannel = async (c: any) => {
    if (pendingChannel !== null) return;
    setPendingChannel(c.id);
    notice('');
    try {
      await put(`/api/channels/${c.id}`, { enabled: !c.enabled });
      notice(`已${!c.enabled ? '启用' : '停用'}频道「${c.name}」`);
    } catch (err: any) {
      notice(`更新「${c.name}」失败：${err.message || '请重试'}`, true);
    } finally {
      await load();
      setPendingChannel(null);
    }
  };

  const removeChannel = async (c: any) => {
    await del(`/api/channels/${c.id}`);
    notice(`已删除频道「${c.name}」`);
    load();
  };

  const openImport = () => {
    setImportOpen(true);
    setImportResult(null);
    setImportError('');
  };

  const pickFile = async (file?: File) => {
    if (!file) return;
    try {
      setJsonText(await file.text());
      setFileName(file.name);
      setImportError('');
      setImportResult(null);
    } catch (err: any) { setImportError('读取文件失败：' + err.message); }
  };

  const downloadSample = () => {
    const blob = new Blob([SAMPLE_JSON], { type: 'application/json;charset=utf-8' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'channels.json';
    a.click();
    URL.revokeObjectURL(a.href);
  };

  const submitImport = async () => {
    if (!jsonText.trim()) { setImportError('请粘贴 JSON 内容或选择 .json 文件'); return; }
    setImporting(true); setImportError(''); setImportResult(null);
    try {
      const r: ImportResult = await post('/api/channels/import', { content: jsonText });
      setImportResult(r);
      load();
      if (r.imported > 0) notice(`已通过 JSON 导入 ${r.imported} 个频道`);
    } catch (err: any) { setImportError(err.message); }
    finally { setImporting(false); }
  };

  return (
    <div className="enter-1 mx-auto w-full max-w-[1280px] space-y-5 px-4 pb-12 pt-7 sm:px-6">
      <PageHeader title="订阅频道" subtitle="Telegram 频道采集与批量导入" />

      {/* 筛选与操作区：与媒体库保持一致的通栏分段 + 搜索 + 操作 */}
      <div className="panel flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="segment" role="tablist" aria-label="频道状态筛选">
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
            <input className="input h-9 w-44 py-0 pl-8 pr-8 text-xs" aria-label="按频道名称或链接筛选"
              placeholder="搜索频道名称或链接…" value={keyword} onChange={e => setKeyword(e.target.value)} />
            {keyword && (
              <button type="button" className="icon-btn absolute right-1 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]"
                aria-label="清空搜索" onClick={() => setKeyword('')}>
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
          <button type="button" className="btn-primary h-9 py-0 text-xs" onClick={openImport}>
            <FileJson className="h-3.5 w-3.5" /> 导入 JSON
          </button>
          <button type="button" className="btn-ghost h-9 py-0 text-xs" onClick={scan} disabled={scanning}>
            <RefreshCw className={`h-3.5 w-3.5 ${scanning ? 'animate-spin' : ''}`} /> {scanning ? '扫描中...' : '立即扫描全部'}
          </button>
        </div>
      </div>

      {msg && <Notice kind={msgErr ? 'err' : 'info'} message={msg}
        action={<button type="button" onClick={() => setMsg('')} aria-label="关闭提示" className="icon-btn grid h-8 w-8 shrink-0 place-items-center rounded-[6px] opacity-70 hover:opacity-100"><X className="h-3.5 w-3.5" /></button>} />}

      <div className="flex flex-wrap items-center gap-2 px-0.5 text-xs text-[var(--text-muted)]">
        <span>显示 {visible.length} / {channels.length} 个频道</span>
        <span aria-hidden="true">·</span>
        <span>已启用 {counts.enabled}</span>
      </div>

      {visible.length === 0 ? <Empty text={channels.length === 0 ? '尚未添加订阅频道' : '当前筛选条件下无频道'} action={
        (keyword || tab !== 'all') ? (
          <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={() => { setKeyword(''); setTab('all'); }}>
            <RefreshCw className="h-3.5 w-3.5" /> 重置筛选
          </button>
        ) : (
          <button type="button" className="btn-primary h-8 py-0 text-xs" onClick={openImport}>
            <FileJson className="h-3.5 w-3.5" /> 导入 JSON 频道
          </button>
        )
      } /> : (
        <div className="panel divide-y divide-[var(--border-subtle)] overflow-hidden">
          {visible.map(c => (
            <div key={c.id} className="list-row flex flex-wrap items-center gap-3">
              <div className="grid h-9 w-9 shrink-0 place-items-center rounded-[8px] bg-[var(--surface-hover)] text-[var(--ink)]">
                <Radio className="h-4 w-4" />
              </div>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-semibold">{c.name}</span>
                  <span className="chip border border-[var(--border)] bg-[var(--surface)] text-[var(--text-muted)]">Telegram 频道</span>
                </div>
                <div className="mt-0.5 truncate font-mono text-xs text-[var(--text-muted)]">{c.url}</div>
                {c.error && <div className="mt-1 text-xs text-[var(--danger)]">最近错误：{c.error}</div>}
              </div>
              <div className="text-right text-xs text-[var(--text-muted)]">
                <div>最近抓取：{c.lastFetchAt || '从未'}</div>
                {c.cursor && <div className="flex items-center gap-1"><Zap className="h-3 w-3 text-[var(--brand)]" /> 增量游标 {c.cursor}</div>}
              </div>
              <label className={`flex items-center gap-1.5 text-xs text-[var(--text-secondary)] ${pendingChannel === c.id ? 'cursor-wait opacity-60' : 'cursor-pointer'}`}>
                <input type="checkbox" checked={c.enabled} disabled={pendingChannel !== null} onChange={() => void toggleChannel(c)} />
                启用
              </label>
              <button type="button" className="icon-btn grid h-8 w-8 place-items-center rounded-[6px] text-[var(--text-muted)] transition hover:bg-[var(--danger-bg)] hover:text-[var(--danger)]"
                title="删除频道" aria-label={`删除频道 ${c.name}`} onClick={() => setConfirmChannel(c)}>
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </div>
          ))}
        </div>
      )}

      {importOpen && (
        <Modal onClose={() => setImportOpen(false)} label="批量导入 JSON 频道" className="max-w-2xl">
            <div className="flex items-center justify-between border-b border-[var(--border)] px-5 py-4">
              <div>
                <h3 className="text-sm font-semibold">批量导入 JSON 频道</h3>
              </div>
              <ModalCloseButton label="关闭" className="icon-btn grid h-8 w-8 place-items-center rounded-[6px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]"><X className="h-4 w-4" /></ModalCloseButton>
            </div>

            <div className="space-y-4 p-5">
              <div>
                <div className="mb-1.5 flex items-center justify-between">
                  <label htmlFor="channels-json-input" className="label !mb-0">JSON 内容</label>
                  <div className="flex items-center gap-2">
                    <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={downloadSample}>
                      <Download className="h-3.5 w-3.5" /> 示例文件
                    </button>
                    <button type="button" className="btn-ghost h-8 py-0 text-xs" onClick={() => fileRef.current?.click()}>
                      <Upload className="h-3.5 w-3.5" /> 选择文件
                    </button>
                    <input ref={fileRef} type="file" accept=".json,application/json" className="hidden"
                      onChange={e => { pickFile(e.target.files?.[0]); e.target.value = ''; }} />
                  </div>
                </div>
                <textarea
                  id="channels-json-input"
                  className="input min-h-[210px] resize-y font-mono tabular-nums text-xs leading-relaxed"
                  placeholder={SAMPLE_JSON}
                  value={jsonText}
                  onChange={e => { setJsonText(e.target.value); setImportError(''); setImportResult(null); }}
                  spellCheck={false}
                />
                <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-muted)]">
                  <span>字段：<code className="text-[var(--brand)]">name</code>、<code className="text-[var(--brand)]">id</code>（或 url）</span>
                  {fileName && <span className="chip border border-[var(--border)] bg-[var(--surface-hover)] text-[var(--text-secondary)]">已载入：{fileName}</span>}
                </div>
              </div>

              {importError && <Notice kind="err" message={importError} />}

              {importResult && (
                <div role="status" aria-live="polite" className="surface-inset p-3 text-xs">
                  <div className="flex flex-wrap items-center gap-3">
                    <span className="inline-flex items-center gap-1.5 text-[var(--success)]">
                      <CheckCircle2 className="h-4 w-4" /> 新增 {importResult.imported}
                    </span>
                    <span className="text-[var(--text-secondary)]">跳过重复 {importResult.skipped}</span>
                    <span className="text-[var(--text-secondary)]">共 {importResult.total} 条</span>
                    {importResult.errors.length > 0 && <span className="text-[var(--danger)]">失败 {importResult.errors.length}</span>}
                  </div>
                  {importResult.errors.length > 0 && (
                    <ul className="mt-2 space-y-1 border-t border-[var(--border)] pt-2 text-xs text-[var(--danger)]">
                      {importResult.errors.map((err, i) => <li key={i}>{err}</li>)}
                    </ul>
                  )}
                </div>
              )}

              <div className="flex justify-end gap-2">
                <ModalCloseButton label="关闭" className="btn-ghost h-8 py-0 text-xs">关闭</ModalCloseButton>
                <button type="button" className="btn-primary h-8 py-0 text-xs" onClick={submitImport} disabled={importing}>
                  <FileJson className="h-3.5 w-3.5" /> {importing ? '导入中...' : '确认导入'}
                </button>
              </div>
            </div>
        </Modal>
      )}
      {confirmChannel && (
        <ConfirmDialog label="删除频道" title={`删除「${confirmChannel.name}」？`}
          message="将停止抓取该频道，并移除本地记录，已入库的资源不会被删除，此操作不可恢复。"
          onClose={() => setConfirmChannel(null)} onConfirm={() => removeChannel(confirmChannel)}
          onError={(e: any) => notice(e.message || '删除失败', true)} />
      )}
    </div>
  );
}
