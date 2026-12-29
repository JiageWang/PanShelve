// 开发热部署启动器：Vite HMR + Go 后端自动重编译重启，无需额外安装工具。
import { spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readdirSync, watch, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { extname, join, resolve } from 'node:path';

const ROOT = resolve(import.meta.dirname, '..');
const PORT = process.env.PORT || '8099';
const API_TARGET = `http://127.0.0.1:${PORT}`;
const BIN_DIR = join(tmpdir(), 'panshelve-dev');
const BIN = join(BIN_DIR, process.platform === 'win32' ? 'panshelve-dev.exe' : 'panshelve-dev');

// //go:embed all:web/dist 要求目录非空；全新检出尚未构建前端时写入占位页面。
const distIndex = join(ROOT, 'web', 'dist', 'index.html');
if (!existsSync(distIndex)) {
  mkdirSync(join(ROOT, 'web', 'dist'), { recursive: true });
  writeFileSync(distIndex, '<!doctype html><title>PanShelve dev</title>\n');
}

const children = new Set();
let shuttingDown = false;

function stopChild(child) {
  return new Promise(done => {
    if (!child || child.exitCode !== null) return done();
    child.expectedStop = true;
    child.once('exit', () => done());
    if (process.platform === 'win32') {
      spawnSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
    } else {
      child.kill('SIGTERM');
      setTimeout(() => { if (child.exitCode === null) child.kill('SIGKILL'); }, 1500);
    }
    setTimeout(done, 2000);
  });
}

function start(name, cmd, args, env, prefix, cwd = ROOT) {
  const child = spawn(cmd, args, {
    cwd,
    env: { ...process.env, ...env },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  children.add(child);
  const pipe = (buf, stream) => {
    for (const line of buf.toString().split(/\r?\n/)) {
      if (line.trim()) stream.write(`${prefix} ${line}\n`);
    }
  };
  child.stdout.on('data', d => pipe(d, process.stdout));
  child.stderr.on('data', d => pipe(d, process.stderr));
  child.on('exit', code => {
    children.delete(child);
    if (code && !shuttingDown && !child.expectedStop) console.log(`${prefix} exited (${code})`);
  });
  return child;
}

// 前端由 Vite 提供 HMR，/api 代理到 Go 后端，无需反复构建 web/dist
const viteBin = join(ROOT, 'node_modules', 'vite', 'bin', 'vite.js');
start('web', process.execPath, [viteBin, '--host', '0.0.0.0', '--port', '5173'],
  { VITE_API_TARGET: API_TARGET }, '[web]', join(ROOT, 'web'));

let goProc = null;
let building = false;
let pending = false;

async function rebuild() {
  if (building) { pending = true; return; }
  building = true;
  console.log('[go] rebuilding...');
  if (goProc) {
    await stopChild(goProc);
    goProc = null;
  }
  mkdirSync(BIN_DIR, { recursive: true });
  const res = spawnSync('go', ['build', '-o', BIN, '.'], { cwd: ROOT, stdio: 'inherit' });
  if (res.status === 0) {
    goProc = start('go', BIN, [], { PORT }, '[go]');
  } else {
    console.log('[go] build failed, waiting for changes');
  }
  building = false;
  if (pending) { pending = false; void rebuild(); }
}

let debounce = null;
function scheduleRebuild() {
  clearTimeout(debounce);
  debounce = setTimeout(() => void rebuild(), 250);
}

const watchers = new Map();
function watchGoSources() {
  const dirs = new Set([ROOT, join(ROOT, 'internal')]);
  const walk = d => {
    for (const e of readdirSync(d, { withFileTypes: true })) {
      if (e.isDirectory()) { const p = join(d, e.name); dirs.add(p); walk(p); }
    }
  };
  walk(join(ROOT, 'internal'));
  for (const d of dirs) {
    if (watchers.has(d)) continue;
    try {
      watchers.set(d, watch(d, (_event, filename) => {
        const name = String(filename || '');
        if (extname(name) === '.go' || (d === ROOT && (name === 'go.mod' || name === 'go.sum'))) {
          scheduleRebuild();
        }
      }));
    } catch { /* 目录不可监听时忽略 */ }
  }
}

watchGoSources();
void rebuild();
console.log(`\n  PanShelve dev: http://localhost:5173  (API -> ${API_TARGET})\n`);

async function shutdown() {
  if (shuttingDown) return;
  shuttingDown = true;
  clearTimeout(debounce);
  for (const w of watchers.values()) w.close();
  await Promise.all([...children].map(stopChild));
  process.exit(0);
}
process.on('SIGINT', () => void shutdown());
process.on('SIGTERM', () => void shutdown());
