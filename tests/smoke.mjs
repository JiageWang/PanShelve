import { createRequire } from 'node:module';

const BASE = process.env.SMOKE_BASE || 'http://127.0.0.1:18199';
const require = createRequire(import.meta.url);
let cookie = '';
let passed = 0;

// 冒烟用例使用伪造分享链接；展示前会实时探测链接有效性。可在启动服务前执行：
//   SMOKE_DB=/path/to/app.db node tests/smoke.mjs --seed
// 预置「已探测有效」缓存，使筛选断言可重复执行（服务启动时加载该缓存）。
function seedValidLinkCache() {
  if (!process.argv.includes('--seed')) return;
  const dbPath = process.env.SMOKE_DB;
  if (!dbPath) return;
  const { DatabaseSync } = require('node:sqlite');
  const db = new DatabaseSync(dbPath);
  const now = Math.floor(Date.now() / 1000);
  const keys = [
    'quark:abc123', 'baidu:1xyz123', 'pan115:abc987',
    'aliyun:sMgdpgeE4cX', 'quark:760f0ad76fba', 'quark:size20gb',
  ];
  const stmt = db.prepare('INSERT OR REPLACE INTO link_checks (fingerprint, valid, reason, checked_at) VALUES (?, 1, ?, ?)');
  for (const key of keys) stmt.run(key, 'smoke-seeded', now);
  db.close();
}
seedValidLinkCache();
if (process.argv.includes('--seed')) {
  console.log('已预置冒烟链接有效性缓存');
  process.exit(0);
}

async function req(path, opts = {}) {
  const res = await fetch(BASE + path, {
    ...opts,
    headers: {
      ...(opts.body ? { 'Content-Type': 'application/json' } : {}),
      ...(cookie ? { Cookie: cookie } : {}),
      ...opts.headers,
    },
  });
  // 登录/登出会同时清除历史 cmh_token，需逐个解析 Set-Cookie，只跟踪当前认证 Cookie
  const cookies = typeof res.headers.getSetCookie === 'function'
    ? res.headers.getSetCookie()
    : [res.headers.get('set-cookie') || ''];
  for (const raw of cookies) {
    if (!raw.startsWith('panshelve_token=')) continue;
    cookie = raw.split(';')[0];
    if (raw.includes('Max-Age=0') || cookie === 'panshelve_token=') cookie = '';
  }
  const text = await res.text();
  let data;
  try { data = JSON.parse(text); } catch { data = text; }
  if (!res.ok) throw new Error(`${opts.method || 'GET'} ${path} -> ${res.status}: ${text.slice(0, 200)}`);
  return data;
}

function check(name, cond, extra = '') {
  if (!cond) throw new Error(`断言失败: ${name} ${extra}`);
  passed++;
  console.log(`  ✓ ${name}${extra ? ' — ' + extra : ''}`);
}

async function main() {
  console.log('PanShelve 冒烟测试:', BASE);

  const health = await req('/api/health');
  check('健康检查', health.ok === true);

  const html = await req('/');
  check('内嵌前端首页', typeof html === 'string' && html.includes('PanShelve') && html.includes('favicon.png'));

  const iconRes = await fetch(BASE + '/panshelve-icon.png');
  const favRes = await fetch(BASE + '/favicon.png');
  check('内嵌 PanShelve 图标与 favicon', iconRes.ok && favRes.ok && (iconRes.headers.get('content-type') || '').includes('image/png'));

  let oldBookmark = false;
  try {
    const legacy = await req('/auth/collector.js');
    oldBookmark = typeof legacy === 'string' && (legacy.startsWith('javascript:') || legacy.includes('/api/auth/auto/'));
  } catch { oldBookmark = false; }
  check('已无书签/插件授权入口', !oldBookmark);

  let authFail = false;
  try { await req('/api/settings'); } catch { authFail = true; }
  check('未登录接口拦截', authFail);

  const login = await req('/api/auth/login', {
    method: 'POST', body: JSON.stringify({ username: 'admin', password: process.env.SMOKE_PASSWORD || 'admin123' }),
  });
  check('账号密码登录（HttpOnly Cookie，无明文令牌）', !!cookie && !login.token && login.user.username === 'admin');

  const settings = await req('/api/settings');
  check('默认配置', settings.naming.movie === '{title}.{year}.{resolution}' && settings.naming.tv.includes('S{season:02d}E{episode:02d}') && !settings.mediaPaths);
  check('默认媒体根目录', settings.paths?.movieRoot === '/PanShelve/movies' && settings.paths?.tvRoot === '/PanShelve/tv', JSON.stringify(settings.paths));
  check('本地根目录映射默认与 compose 一致', settings.paths?.localMovieRoot === '/media/downloads/movies' && settings.paths?.localTVRoot === '/media/downloads/tv', JSON.stringify(settings.paths));
  check('strm 目录默认与 compose 一致', settings.strm?.localMovieRoot === '/media/strm/movies' && settings.strm?.localTVRoot === '/media/strm/tv', JSON.stringify(settings.strm));
  check('无僵尸设置块', !settings.mediaPaths && !settings.mediaServer && !settings.matchRules);

  // 自定义电影/剧集根目录与本地映射：路径清洗与新路径预览生效，随后恢复默认
  const custom = await req('/api/settings', {
    method: 'PUT', body: JSON.stringify({ ...settings, paths: {
      movieRoot: ' 我的网盘/../媒体/电影// ', tvRoot: '媒体/剧集/',
      localMovieRoot: ' /Volumes/../本地电影// ', localTVRoot: 'D:\\Media\\TV\\',
    } }),
  });
  check('自定义媒体根目录与清洗', custom.paths?.movieRoot === '/媒体/电影' && custom.paths?.tvRoot === '/媒体/剧集' &&
    custom.paths?.localMovieRoot === '/本地电影' && custom.paths?.localTVRoot === 'D:/Media/TV', JSON.stringify(custom.paths));
  const customPreview = await req('/api/settings/naming/preview', {
    method: 'POST', body: JSON.stringify({ mediaType: 'tv', template: settings.naming.tv }),
  });
  check('预览路径跟随自定义剧集根目录', String(customPreview.fullPath || '').startsWith('媒体/剧集/'), JSON.stringify(customPreview));
  await req('/api/settings', {
    method: 'PUT', body: JSON.stringify({ ...settings, paths: { ...settings.paths, movieRoot: '/PanShelve/movies', tvRoot: '/PanShelve/tv', localMovieRoot: '/media/downloads/movies', localTVRoot: '/media/downloads/tv' } }),
  });

  const namingPresets = await req('/api/settings/naming/presets');
  check('命名模板预设与变量', !!namingPresets.default?.movie && Object.keys(namingPresets.presets || {}).length >= 3 && (namingPresets.variables || []).includes('{title}'));
  const namingPreview = await req('/api/settings/naming/preview', {
    method: 'POST', body: JSON.stringify({ mediaType: 'movie', template: '自定义/{title} ({year})/{title} [{resolution}]' }),
  });
  check('文件名模板与 Jellyfin 目录解耦', namingPreview.dirs?.join('/') === '沙丘2 (2024)' && namingPreview.fileName === '沙丘2 [2160p].mkv' && namingPreview.fullPath === 'PanShelve/movies/沙丘2 (2024)/沙丘2 [2160p].mkv', JSON.stringify(namingPreview));
  const tvPreview = await req('/api/settings/naming/preview', {
    method: 'POST', body: JSON.stringify({ mediaType: 'tv', template: '{title}.{resolution}.S{season:02d}E{episode:02d}' }),
  });
  check('剧集 Jellyfin 两层目录与文件名模板', tvPreview.dirs?.join('/') === '怪奇物语 (2016)/Season 01' && tvPreview.fileName === '怪奇物语.2160p.S01E03.mkv' && tvPreview.fullPath === 'PanShelve/tv/怪奇物语 (2016)/Season 01/怪奇物语.2160p.S01E03.mkv', JSON.stringify(tvPreview));

  const ch = await req('/api/channels', {
    method: 'POST', body: JSON.stringify({ name: '测试频道', url: '@test_channel' }),
  });
  check('添加订阅频道（仅 Telegram）', ch.id > 0 && ch.type === 'telegram' && ch.url === 'https://t.me/s/test_channel');

  const imported = await req('/api/channels/import', {
    method: 'POST',
    body: JSON.stringify({ content: '[{"name": "115网盘资源分享频道", "id": "Lsp115"}, {"name": "重复频道", "id": "lsp115"}]' }),
  });
  check('JSON 频道导入与去重',
    imported.total === 2 && imported.imported === 1 && imported.skipped === 1 &&
    imported.channels[0].url === 'https://t.me/s/Lsp115',
    `imported=${imported.imported} skipped=${imported.skipped}`);

  const importedAgain = await req('/api/channels/import', {
    method: 'POST',
    body: JSON.stringify([{ name: '115网盘资源分享频道', id: 'Lsp115' }]),
  });
  check('重复导入幂等', importedAgain.imported === 0 && importedAgain.skipped === 1);

  const parsed = await req('/api/search/parse', {
    method: 'POST',
    body: JSON.stringify({ text: '沙丘2 2160p 国英双语 https://pan.quark.cn/s/abc123?pwd=x9k2' }),
  });
  check('分享链接解析与评分', parsed.length === 1 && parsed[0].driveType === 'quark' && parsed[0].passcode === 'x9k2' && parsed[0].score > 40,
    `score=${parsed[0]?.score}`);

  await req('/api/search/parse', {
    method: 'POST',
    body: JSON.stringify({ text: '星际穿越 1080p WEB-DL 国语 https://pan.baidu.com/s/1xyz123' }),
  });
  await req('/api/search/parse', {
    method: 'POST',
    body: JSON.stringify({ text: '盗梦空间 720p 英语 https://115.com/s/abc987' }),
  });

  const filteredDrive = await req('/api/search?online=false&driveType=quark');
  check('筛选：按网盘类型', filteredDrive.length === 1 && filteredDrive[0].driveType === 'quark');

  const filteredRes = await req('/api/search?online=false&resolution=2160p');
  check('筛选：按分辨率', filteredRes.length === 1 && filteredRes[0].tags.resolution === '2160p');

  const filteredBoth = await req('/api/search?online=false&driveType=quark,pan115&resolution=2160p,720p');
  check('筛选：多维组合', filteredBoth.length === 2 && filteredBoth.every(r => ['quark', 'pan115'].includes(r.driveType)));

  const sorted = await req('/api/search?online=false&sort=size_desc');
  check('排序：体积降序', sorted.length >= 3 && sorted.every((r, i) => i === 0 || sorted[i - 1].sizeBytes >= r.sizeBytes));

  const resources = await req('/api/search?online=false');
  check('本地资源索引', resources.length >= 3 && resources[0].score >= parsed[0].score);

  const gluedParsed = await req('/api/search/parse', {
    method: 'POST',
    body: JSON.stringify({ text: '沙丘3 2160p https://www.aliyundrive.com/s/sMgdpgeE4cX夸克备用：https://pan.quark.cn/s/760f0ad76fba🔍' }),
  });
  const quarkGlued = gluedParsed.find(r => r.driveType === 'quark');
  const aliGlued = gluedParsed.find(r => r.driveType === 'aliyun');
  check('链接粘连修复：夸克与阿里云各自纯净链接',
    gluedParsed.length === 2 && quarkGlued?.shareUrl === 'https://pan.quark.cn/s/760f0ad76fba' &&
    aliGlued?.shareUrl === 'https://www.aliyundrive.com/s/sMgdpgeE4cX',
    `quark=${quarkGlued?.shareUrl} aliyun=${aliGlued?.shareUrl}`);

  await req('/api/search/parse', {
    method: 'POST',
    body: JSON.stringify({ text: '星际穿越 2160p 20GB https://pan.quark.cn/s/size20gb' }),
  });
  const sizeHit = await req('/api/search?online=false&keyword=星际穿越&minSizeMB=10240&maxSizeGB=30');
  const sizeMiss = await req('/api/search?online=false&keyword=星际穿越&maxSizeGB=1');
  check('体积筛选：上下限生效', sizeHit.length === 1 && sizeMiss.length === 0,
    `hit=${sizeHit.length} miss=${sizeMiss.length}`);

  const qr = await req('/api/auth/qr/start', {
    method: 'POST', body: JSON.stringify({ type: 'quark', name: '扫码夸克' }),
  });
  check('扫码登录：服务端生成真实二维码',
    !!qr.id && qr.url === '/auth/qr/' + qr.id &&
    typeof qr.qr === 'string' && qr.qr.startsWith('data:image/png;base64,') && qr.qr.length > 500,
    `png=${qr.qr?.length}`);

  const qrPage = await req(qr.url);
  check('扫码登录：纯二维码视图（固定尺寸，无调节控件）',
    typeof qrPage === 'string' && qrPage.includes('id="qr"') && !qrPage.includes('type="range"') &&
    qrPage.includes('--qr-size:240px') && !qrPage.includes('<iframe') &&
    !qrPage.includes('javascript:'));

  const qrStatus = await req('/api/auth/qr/' + qr.id);
  check('扫码登录：等待扫码状态', qrStatus.status === 'waiting' && qrStatus.message.includes('夸克 App'));

  const otherQRs = [];
  for (const typ of ['baidu', 'pan115', 'aliyun']) {
    const q = await req('/api/auth/qr/start', { method: 'POST', body: JSON.stringify({ type: typ }) });
    otherQRs.push(!!q.id && typeof q.qr === 'string' && q.qr.startsWith('data:image/png;base64,') && q.qr.length > 500);
  }
  check('扫码登录：百度/115/阿里云盘均生成真实二维码', otherQRs.every(Boolean), `results=${otherQRs}`);

  const auto = await req('/api/auth/browser/auto', {
    method: 'POST', body: JSON.stringify({ type: 'quark', name: '自动获取夸克' }),
  });
  check('浏览器自动获取：无需书签插件', typeof auto.ok === 'boolean' && (auto.ok ? !!auto.source : auto.canLaunch === true));

  const manual = await req('/api/drives', {
    method: 'POST', body: JSON.stringify({ type: 'quark', name: '手动夸克', cookie: '__pus=test_pus; __puus=test_puus' }),
  });
  check('手动输入凭据', manual.account.id > 0);

  let emptyUpdateRejected = false;
  try {
    await req(`/api/drives/${manual.account.id}/credentials`, { method: 'PUT', body: JSON.stringify({}) });
  } catch (e) { emptyUpdateRejected = e.message.includes('凭据为空'); }
  check('空凭据更新被拒绝（防检测按钮清空登录态）', emptyUpdateRejected);

  const checkRes = await req(`/api/drives/${manual.account.id}/check`, { method: 'POST' });
  check('检测接口不清空已保存 Cookie', !String(checkRes.message || '').includes('缺少夸克 Cookie'));
  check('检测接口返回小写 valid/message 且不泄露凭据',
    typeof checkRes.valid === 'boolean' && typeof checkRes.message === 'string' &&
    !('Refreshed' in checkRes) && !('refreshed' in checkRes));

  const drives = await req('/api/drives');
  check('网盘账号列表', drives.some(a => a.name === '手动夸克') && !drives.some(a => a.credentials?.cookie));

  const chList = await req('/api/channels');
  check('订阅频道列表接口', Array.isArray(chList) && chList.length >= 1);

  const logs = await req('/api/logs?limit=10');
  check('系统日志', Array.isArray(logs) && logs.length > 0);

  let previewRejected = false;
  try { await req('/api/jobs/preview', { method: 'POST', body: JSON.stringify({}) }); }
  catch (e) { previewRejected = e.message.includes('缺少资源 ID'); }
  check('转存预览接口参数校验', previewRejected);

  let deleteJobRegistered = false;
  try { await req('/api/jobs/999999', { method: 'DELETE' }); }
  catch (e) { deleteJobRegistered = /-> 404|-> 400/.test(e.message); }
  check('任务删除接口已注册', deleteJobRegistered);

  const localPreviewUnauth = await fetch(BASE + '/api/medialib/local-preview?key=' + '0'.repeat(40));
  check('本地地址预览接口需登录', localPreviewUnauth.status === 401);
  let localSaveRejected = false;
  try { await req('/api/medialib/save-local', { method: 'POST', body: JSON.stringify({ key: 'bad' }) }); }
  catch (e) { localSaveRejected = e.message.includes('无效的媒体库标识'); }
  check('一键保存到本地地址接口已注册并校验标识', localSaveRejected);

  // 安全回归：SSE 鉴权、播放列表令牌、伪造反代头、CORS 收敛
  const sseUnauth = await fetch(BASE + '/api/events');
  check('未登录 SSE 返回 401', sseUnauth.status === 401);
  const plUnauth = await fetch(BASE + '/api/strm/playlist.m3u');
  check('未登录/无令牌播放列表返回 401', plUnauth.status === 401);
  const svc = await req('/api/strm/service');
  check('服务信息含可轮换访问令牌', typeof svc.playlistToken === 'string' && svc.playlistToken.length > 20 && svc.playlistUrl.includes('?t='));
  const plAuth = await fetch(BASE + '/api/strm/playlist.m3u?t=' + encodeURIComponent(svc.playlistToken));
  check('持令牌播放列表正常返回', plAuth.status === 200 && (await plAuth.text()).startsWith('#EXTM3U'));
  const forged = await fetch(BASE + '/api/strm/service', {
    headers: { Cookie: cookie, 'X-Forwarded-Host': 'evil.example', 'X-Forwarded-Proto': 'https' },
  });
  const forgedInfo = await forged.json();
  check('不信任伪造的 X-Forwarded-Host', !JSON.stringify(forgedInfo).includes('evil.example'));
  const evilCors = await fetch(BASE + '/api/health', { headers: { Origin: 'https://evil.example' } });
  check('恶意来源无 CORS 放行', !evilCors.headers.get('access-control-allow-origin'));
  const logout = await req('/api/auth/logout', { method: 'POST' });
  check('登出清除 HttpOnly Cookie', logout.ok === true && cookie === '');

  console.log(`\n全部通过：${passed} 项断言`);
}

main().catch(err => { console.error('✗', err.message); process.exit(1); });
