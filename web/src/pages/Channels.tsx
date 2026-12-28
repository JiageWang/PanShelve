import { useEffect, useRef, useState } from 'react';
import { CheckCircle2, Download, FileJson, Radio, RefreshCw, Trash2, Upload, X, Zap } from 'lucide-react';
import { del, get, post, put } from '../lib/api';
import { ConfirmDialog, Empty, Modal } from '../lib/ui';

const SAMPLE_JSON = `[
  { "name": "115网盘资源分享频道", "id": "Lsp115" }
]`;

interface ImportResult {
  total: number;
  imported: number;
  skipped: number;
  errors: string[];
}

export default function ChannelsPage() {
  const [channels, setChannels] = useState<any[]>([]);
  const [msg, setMsg] = useState('');
  const [msgErr, setMsgErr] = useState(false);
  const [scanning, setScanning] = useState(false);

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

  const scan = async () => {
    setScanning(true); notice('正在扫描所有启用频道...');
    try {
      const r = await post('/api/channels/scan');
      notice(`扫描完成：发现 ${r.found} 条，新增 ${r.inserted} 条${r.errors?.length ? `，${r.errors.length} 个频道出错` : ''}`, !!r.errors?.length);
    } catch (err: any) { notice(err.message || '扫描失败', true); }
    finally { setScanning(false); }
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
      <div className="panel p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-[14px] font-semibold">Telegram 订阅频道</h2>
            <p className="mt-1 text-xs text-[var(--text-muted)]">通过粘贴 JSON 或上传 .json 文件批量导入，重复频道自动跳过</p>
          </div>
          <div className="flex flex-wrap gap-2">
            <button className="btn-primary" onClick={openImport}>
              <FileJson className="h-4 w-4" /> 导入 JSON
            </button>
            <button className="btn-ghost" onClick={scan} disabled={scanning}>
              <RefreshCw className={`h-4 w-4 ${scanning ? 'animate-spin' : ''}`} /> {scanning ? '扫描中...' : '立即扫描全部'}
            </button>
          </div>
        </div>
        {msg && <div role="status" className={`notice mt-3 ${msgErr ? 'notice-err' : 'notice-info'}`}>{msg}</div>}
      </div>

      <div className="space-y-2.5">
        {channels.length === 0 ? <Empty text="尚未添加订阅频道，支持 Telegram 公开频道，也可批量导入 JSON" /> : channels.map(c => (
          <div key={c.id} className="panel flex flex-wrap items-center gap-4 p-4 transition hover:border-[var(--border-strong)]">
            <div className="grid h-10 w-10 shrink-0 place-items-center rounded-[10px] bg-[var(--surface-hover)] text-[var(--ink)]">
              <Radio className="h-4.5 w-4.5" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <span className="text-[14px] font-semibold">{c.name}</span>
                <span className="chip border border-[var(--border)] bg-[var(--surface-subtle)] text-[var(--text-muted)]">Telegram 频道</span>
              </div>
              <div className="mt-0.5 truncate font-mono text-[11px] text-[var(--text-muted)]">{c.url}</div>
              {c.error && <div className="mt-1 text-[11px] text-[var(--danger)]">最近错误：{c.error}</div>}
            </div>
            <div className="text-right text-[11px] text-[var(--text-muted)]">
              <div>最近抓取：{c.lastFetchAt || '从未'}</div>
              {c.cursor && <div className="flex items-center gap-1"><Zap className="h-3 w-3 text-[var(--brand)]" /> 增量游标 {c.cursor}</div>}
            </div>
            <label className="flex cursor-pointer items-center gap-1.5 text-xs text-[var(--text-secondary)]">
              <input type="checkbox" checked={c.enabled} onChange={e => { put(`/api/channels/${c.id}`, { enabled: e.target.checked }).then(load); }} />
              启用
            </label>
            <button className="btn-danger h-8 w-8 p-0" title="删除频道" onClick={() => setConfirmChannel(c)}>
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          </div>
        ))}
      </div>

      {importOpen && (
        <Modal onClose={() => setImportOpen(false)} label="批量导入 JSON 频道" className="max-w-2xl">
            <div className="flex items-center justify-between border-b border-[var(--border)] px-5 py-4">
              <div>
                <h3 className="text-[14px] font-semibold">批量导入 JSON 频道</h3>
                <p className="text-xs text-[var(--text-muted)]">粘贴 JSON 或上传 .json 文件，重复频道自动跳过</p>
              </div>
              <button className="grid h-8 w-8 place-items-center rounded-[8px] text-[var(--text-muted)] hover:bg-[var(--surface-hover)] hover:text-[var(--ink)]" aria-label="关闭" onClick={() => setImportOpen(false)}><X className="h-4 w-4" /></button>
            </div>

            <div className="space-y-4 p-5">
              <div>
                <div className="mb-1.5 flex items-center justify-between">
                  <span className="label !mb-0">JSON 内容</span>
                  <div className="flex items-center gap-2">
                    <button className="btn-ghost py-1 text-xs" onClick={downloadSample}>
                      <Download className="h-3.5 w-3.5" /> 示例文件
                    </button>
                    <button className="btn-ghost py-1 text-xs" onClick={() => fileRef.current?.click()}>
                      <Upload className="h-3.5 w-3.5" /> 选择文件
                    </button>
                    <input ref={fileRef} type="file" accept=".json,application/json" className="hidden"
                      onChange={e => { pickFile(e.target.files?.[0]); e.target.value = ''; }} />
                  </div>
                </div>
                <textarea
                  className="input min-h-[210px] resize-y font-mono tabular-nums text-xs leading-relaxed"
                  placeholder={SAMPLE_JSON}
                  value={jsonText}
                  onChange={e => { setJsonText(e.target.value); setImportError(''); setImportResult(null); }}
                  spellCheck={false}
                />
                <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-muted)]">
                  <span>字段：<code className="text-[var(--brand)]">name</code> 频道名称，<code className="text-[var(--brand)]">id</code> 频道标识（自动转为 t.me/s/id）；也兼容 url 字段</span>
                  {fileName && <span className="chip border border-[var(--border)] bg-[var(--surface-hover)] text-[var(--text-secondary)]">已载入：{fileName}</span>}
                </div>
              </div>

              {importError && (
                <div className="rounded-[10px] border border-[var(--danger)]/30 bg-[var(--danger)]/12 px-3 py-2 text-xs text-[var(--danger)]">{importError}</div>
              )}

              {importResult && (
                <div className="rounded-[10px] border border-[var(--border)] bg-[var(--surface-subtle)] p-3 text-xs">
                  <div className="flex flex-wrap items-center gap-3">
                    <span className="inline-flex items-center gap-1.5 text-[var(--success)]">
                      <CheckCircle2 className="h-4 w-4" /> 新增 {importResult.imported}
                    </span>
                    <span className="text-[var(--text-secondary)]">跳过重复 {importResult.skipped}</span>
                    <span className="text-[var(--text-secondary)]">共 {importResult.total} 条</span>
                    {importResult.errors.length > 0 && <span className="text-[var(--danger)]">失败 {importResult.errors.length}</span>}
                  </div>
                  {importResult.errors.length > 0 && (
                    <ul className="mt-2 space-y-1 border-t border-[var(--border)] pt-2 text-[11px] text-[var(--danger)]">
                      {importResult.errors.map((err, i) => <li key={i}>{err}</li>)}
                    </ul>
                  )}
                </div>
              )}

              <div className="flex justify-end gap-2">
                <button className="btn-ghost" onClick={() => setImportOpen(false)}>关闭</button>
                <button className="btn-primary" onClick={submitImport} disabled={importing}>
                  <FileJson className="h-4 w-4" /> {importing ? '导入中...' : '确认导入'}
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
