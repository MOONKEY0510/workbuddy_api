'use strict';
/* ── 状态 ─────────────────────────────────────────────────────────── */
const LS_KEY = 'wb2api.key', LS_THEME = 'wb2api.theme';
let theme = localStorage.getItem(LS_THEME) || 'auto';   // auto | light | dark
let view = 'accounts';
let overviewData = null, cfgLoaded = null;
let logPin = true, loginState = null, loginTimer = null;
let refTimer = null;
let routesDirty = false;

const $ = id => document.getElementById(id);

/* ── 主题 ─────────────────────────────────────────────────────────── */
/* 两态翻转（浅/深），首次访问跟随系统偏好；点击总是切换可见外观，符合直觉。 */
const systemTheme = matchMedia('(prefers-color-scheme: light)');
function effTheme() {
  return theme === 'auto' ? (systemTheme.matches ? 'light' : 'dark') : theme;
}
function applyTheme() {
  const eff = effTheme();
  document.documentElement.dataset.theme = eff;
  $('icoTheme').innerHTML = eff === 'light'
    ? '<circle cx="8" cy="8" r="3"/><path d="M8 1v2M8 13v2M1 8h2M13 8h2M3.2 3.2l1.4 1.4M11.4 11.4l1.4 1.4M12.8 3.2l-1.4 1.4M4.6 11.4l-1.4 1.4"/>'
    : '<path d="M13.2 9.6A5.6 5.6 0 0 1 6.4 2.8a5.6 5.6 0 1 0 6.8 6.8z"/>';
  $('btnTheme').title = eff === 'light' ? '切换到深色' : '切换到浅色';
}
systemTheme.addEventListener('change', applyTheme);
$('btnTheme').onclick = () => {
  theme = effTheme() === 'light' ? 'dark' : 'light';
  localStorage.setItem(LS_THEME, theme);
  applyTheme();
};
applyTheme();

/* ── 请求 ─────────────────────────────────────────────────────────── */
/* 性能约定（v1.13）：
 *   - GET 请求带 If-None-Match，服务端内容未变回 304 时直接返回上次的数据对象
 *     （etagCache），省掉整包 JSON 的解析与后续重绘；
 *   - 同一 path 的并发 GET 去重（inFlight）：切视图/手点刷新与轮询撞在一起时
 *     只发一次请求；
 *   - key 化请求可取消（opts.key + cancelKey）：切走视图后旧响应不再写 DOM，
 *     也不会让新视图的请求排队在旧请求后面。
 * 写操作（POST）不缓存、不去重。 */
const etagCache = new Map();   // path → { etag, data }
const inFlight = new Map();    // path → Promise
const inflightCtrls = new Map(); // key → AbortController

// 请求被主动取消（切走视图）时抛出；调用方据此静默返回，不弹错误提示。
function isAbort(e) { return !!e && (e.name === 'AbortError' || e.aborted === true); }

async function api(path, opts = {}) {
  const method = (opts.method || 'GET').toUpperCase();
  const isGet = method === 'GET';
  // 带 key 的请求先取消上一条同 key 请求，并把它从去重表里摘掉——否则新请求
  // 会复用那条已被 abort 的 Promise，表现为"刷新后一直转圈 / 拿到旧数据"。
  let ctrl = null;
  // 旧环境 / 测试桩里没有 AbortController：退化为"不取消"，其余优化照常生效。
  if (opts.key && typeof AbortController === 'function') {
    const prev = inflightCtrls.get(opts.key);
    if (prev) {
      if (inFlight.get(path) === prev.promise) inFlight.delete(path);
      inflightCtrls.delete(opts.key);
      try { prev.ctrl.abort(); } catch (_) { /* 忽略 */ }
    }
    ctrl = new AbortController();
  }
  // 并发 GET 去重：轮询与手动刷新撞在一起时只发一次。
  if (isGet && inFlight.has(path)) return inFlight.get(path);
  const run = (async () => {
  const h = Object.assign({}, opts.headers || {});
  const k = localStorage.getItem(LS_KEY);
  if (k && !h.Authorization) h.Authorization = 'Bearer ' + k;
  if (opts.body) h['Content-Type'] = 'application/json';
  const cached = isGet ? etagCache.get(path) : null;
  if (cached) h['If-None-Match'] = cached.etag;
  const init = Object.assign({}, opts, { headers: h });
  if (ctrl) init.signal = ctrl.signal;
  let r;
  try {
    r = await fetch('/panel/api/' + path, init);
  } catch (e) {
    if (ctrl && isAbort(e)) { e.aborted = true; }
    throw e;
  }
  if (r.status === 304 && cached) {
    // 内容未变：复用上次结果并打上 notModified 标记。调用方据此跳过整块重绘——
    // 轮询周期里绝大多数请求都是 304，重绘既费 CPU 又会打断滚动/hover/输入焦点。
    if (cached.data && typeof cached.data === 'object') {
      try { Object.defineProperty(cached.data, '__notModified', { value: true, enumerable: false, configurable: true }); } catch (_) { /* 冻结对象：忽略 */ }
    }
    return cached.data;
  }
  if (r.status === 401) { openKey(); throw new Error('密钥无效或未填写'); }
  const d = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(d.error || ('HTTP ' + r.status));
  if (isGet) {
    const etag = r.headers.get('ETag');
    if (etag) {
      try { Object.defineProperty(d, '__notModified', { value: false, enumerable: false, configurable: true }); } catch (_) { /* 忽略 */ }
      etagCache.set(path, { etag, data: d });
    }
    // 写操作会改数据：清掉 GET 缓存，否则下一次轮询会拿到 304 而不刷新。
  } else {
    etagCache.clear();
  }
  return d;
  })();
  if (isGet) {
    inFlight.set(path, run);
    run.catch(() => {}).finally(() => { if (inFlight.get(path) === run) inFlight.delete(path); });
  }
  if (ctrl) inflightCtrls.set(opts.key, { ctrl, promise: run });
  try { return await run; }
  finally {
    const cur = inflightCtrls.get(opts.key);
    if (ctrl && cur && cur.ctrl === ctrl) inflightCtrls.delete(opts.key);
  }
}
function toast(msg, cls) {
  const el = document.createElement('div');
  el.className = 'tst ' + (cls || '');
  el.textContent = msg;
  $('toasts').appendChild(el);
  // 淡出后再移除：直接 remove() 会让提示"啪"地消失
  setTimeout(() => {
    el.classList.add('out');
    setTimeout(() => el.remove(), 200);
  }, 3400);
}
// ask 页面内确认弹窗（Promise<boolean>）。为什么不用原生对话框：原生 confirm
// 样式随浏览器变化、无法定制（与面板风格脱节），部分内嵌 WebView / IDE 内置
// 浏览器还会把它静默拦掉、直接返回 false——表现为按钮「点了没反应」且无提示。
// 页面内弹窗不受该限制。交互：Enter / 点「确定」= true；Esc / 点「取消」/ 点遮罩 = false。
function ask(msg, okText) {
  return new Promise(resolve => {
    const veil = $('askVeil');
    const ok = $('btnAskOk'), cancel = $('btnAskCancel');
    $('askMsg').textContent = msg;
    ok.textContent = okText || '确定';
    const finish = v => {
      veil.classList.remove('on');
      veil.onclick = null;
      ok.onclick = null;
      cancel.onclick = null;
      document.removeEventListener('keydown', onKey);
      resolve(v);
    };
    const onKey = e => {
      if (e.key === 'Escape') finish(false);
      else if (e.key === 'Enter') finish(true);
    };
    ok.onclick = () => finish(true);
    cancel.onclick = () => finish(false);
    veil.onclick = e => { if (e.target === veil) finish(false); };
    document.addEventListener('keydown', onKey);
    veil.classList.add('on');
    setTimeout(() => ok.focus(), 50);
  });
}
// esc 文本/属性双安全转义。不能只用 div.innerHTML（它转义 <>& 但不转义引号），
// 否则字符串拼进 HTML 属性（如 title="uid: ..."）时引号可闭合属性并注入事件处理器。
// 显式替换 5 个字符：& < > " '（& 必须最先，避免二次转义）。
function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}
function ago(iso) {
  if (!iso || iso.startsWith('0001-')) return '—';
  const s = (Date.now() - new Date(iso)) / 1000;
  if (s < 0) return '刚刚';
  if (s < 60) return Math.floor(s) + ' 秒前';
  if (s < 3600) return Math.floor(s / 60) + ' 分钟前';
  if (s < 86400) return Math.floor(s / 3600) + ' 小时前';
  return Math.floor(s / 86400) + ' 天前';
}
function dur(sec) {
  sec = Math.max(0, Math.round(sec));
  const h = Math.floor(sec / 3600), m = Math.floor(sec % 3600 / 60), s = sec % 60;
  return h ? h + '时' + String(m).padStart(2, '0') + '分' : m ? m + '分' + String(s).padStart(2, '0') + '秒' : s + '秒';
}

// hmClock 把 RFC3339 转成本地 HH:MM（模型级限流的恢复时刻展示用）：当天只给时分，
// 跨天补 "MM-DD"；无值/非法回 "—"。
function hmClock(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  const hm = d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' });
  return d.toDateString() === new Date().toDateString()
    ? hm
    : (d.getMonth() + 1) + '-' + d.getDate() + ' ' + hm;
}

// rlmRows 生成模型级限额（6004）的明细行：**每个模型一行**（并行/垂直排列，便于扫读
// 各自的恢复时刻）；超过 3 个折叠为"…等 N 个模型"（完整清单在状态标签的 title 里）。
// 抽成纯函数便于测试（不依赖 DOM）。
function rlmRows(rlm) {
  if (!rlm || !rlm.length) return '';
  const shown = rlm.slice(0, 3);
  let html = shown.map(r =>
    '<div class="hint rlm-line" title="' + esc(r.model + (r.reason ? '（' + r.reason + '）' : '')) + '">' +
    esc(r.model) + ' · ' + hmClock(r.until) + ' 恢复</div>').join('');
  if (rlm.length > shown.length) {
    html += '<div class="hint rlm-line">…等 ' + rlm.length + ' 个模型</div>';
  }
  return html;
}

// copyText 通用剪贴板（所有「复制」按钮的唯一入口）。两段式：
//   1) clipboard API——只在 secure context（https / localhost）存在，且即便存在也可能
//      被权限策略拒绝（NotAllowedError：文档未聚焦 / 用户拒绝授权）；
//   2) 隐藏 textarea + execCommand('copy') 降级——覆盖「http 访问内网 IP 面板」这一
//      最常见部署形态：此时 navigator.clipboard 为 undefined，直接调用会同步抛
//      TypeError，表现为「点了复制没反应/提示失败」。
// 失败时 reject，由调用方给出「手动选择复制」的兜底提示。
async function copyText(text) {
  text = String(text == null ? '' : text);
  if (!text) throw new Error('nothing to copy');
  if (navigator.clipboard && window.isSecureContext) {
    try { await navigator.clipboard.writeText(text); return; } catch (e) { /* 落到降级 */ }
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', ''); // 防移动端聚焦时弹键盘
  ta.style.cssText = 'position:fixed;top:0;left:0;width:1px;height:1px;padding:0;border:0;opacity:0';
  document.body.appendChild(ta);
  try {
    ta.select();
    ta.setSelectionRange(0, ta.value.length); // iOS 需要显式区间
    if (!document.execCommand('copy')) throw new Error('execCommand copy failed');
  } finally {
    ta.remove();
  }
}

function formatTokenCount(tokens) {
  if (tokens == null || tokens === '') return '—';
  const n = Number(tokens);
  if (!Number.isFinite(n) || n < 0) return '—';
  if (n < 1000) return String(Math.round(n));
  const units = [['k', 1e3], ['m', 1e6], ['b', 1e9]];
  let unit = units[0];
  for (const candidate of units) {
    if (n >= candidate[1]) unit = candidate;
  }
  let value = n / unit[1];
  let rounded = Number(value.toFixed(1));
  // 999999 → 1m，而不是 1000k；四舍五入后自动升级单位。
  const next = units[units.indexOf(unit) + 1];
  if (next && rounded >= 1000) {
    unit = next;
    value = n / unit[1];
    rounded = Number(value.toFixed(1));
  }
  return rounded + unit[0];
}

function formatLatency(ms) {
  if (ms == null || ms === '') return '—';
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0) return '—';
  return n < 1000 ? Math.round(n) + 'ms' : (n / 1000).toFixed(1).replace(/\.0$/, '') + 's';
}
function formatRate(rate) {
  if (rate == null || rate === '') return '—';
  const n = Number(rate);
  if (!Number.isFinite(n) || n < 0) return '—';
  return n.toFixed(1) + 'tok/s';
}

/* ── 密钥门 ───────────────────────────────────────────────────────── */
function openKey() {
  if ($('keyVeil').classList.contains('on')) return;
  setDrawer(false);
  $('keyVeil').classList.add('on');
  $('shell').inert = true;
  $('keyInput').focus();
}
function showKey(visible) {
  $('keyInput').type = visible ? 'text' : 'password';
  $('toggleKey').setAttribute('aria-pressed', String(visible));
  $('toggleKey').setAttribute('aria-label', visible ? '隐藏密钥' : '显示密钥');
}
$('toggleKey').onclick = () => showKey($('keyInput').type === 'password');
$('btnKey').onclick = async () => {
  const v = $('keyInput').value.trim();
  if (!v) { $('keyInput').focus(); return; }
  if ($('btnKey').disabled) return;
  $('btnKey').disabled = true;
  $('keyErr').hidden = true;
  try {
    await api('overview', {headers: {Authorization: 'Bearer ' + v}});
    localStorage.setItem(LS_KEY, v);
    $('keyInput').value = '';
    showKey(false);
    $('keyVeil').classList.remove('on');
    $('shell').inert = false;
    go(view);
    start();
  } catch (e) {
    $('keyErr').textContent = e.message;
    $('keyErr').hidden = false;
  } finally { $('btnKey').disabled = false; }
};
$('keyInput').addEventListener('keydown', e => { if (e.key === 'Enter') $('btnKey').click(); });

/* ── 导航 ────────────────────────────────────────────────────────── */
const TITLES = { accounts: '账号池', usage: '用量分析', calls: '调用记录', packages: '积分构成', taskscenter: '任务中心', models: '模型与档位', keys: '密钥管理', config: '系统配置', logs: '运行日志' };
const narrowNav = matchMedia('(max-width: 900px)');
let compactNav = localStorage.getItem('wb2api.compact') === '1';
function setDrawer(open) {
  const mobile = narrowNav.matches;
  const drawer = mobile && open;
  $('shell').classList.toggle('compact', !mobile && compactNav);
  $('shell').classList.toggle('nav-open', drawer);
  $('main').inert = drawer;
  $('navToggle').setAttribute('aria-expanded', String(mobile ? drawer : !compactNav));
  if (drawer) $('navClose').focus();
}
$('navToggle').onclick = () => {
  if (!narrowNav.matches) {
    compactNav = !compactNav;
    localStorage.setItem('wb2api.compact', compactNav ? '1' : '0');
  }
  setDrawer(true);
};
$('navClose').onclick = $('navShade').onclick = () => { setDrawer(false); $('navToggle').focus(); };
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && $('shell').classList.contains('nav-open')) $('navClose').click();
});
narrowNav.addEventListener('change', () => setDrawer(false));
setDrawer(false);
function go(v) {
  if (v !== view) {
    // 切走视图：取消该视图尚未返回的请求，避免旧响应回来写进已隐藏的 DOM
    // （写 DOM 本身是浪费，更糟的是切回来时会看到过期内容）。
    cancelViewRequests(view);
  }
  view = v;
  setDrawer(false);
  document.querySelectorAll('.view').forEach(s => s.hidden = s.id !== 'view-' + v);
  document.querySelectorAll('.nav a').forEach(a => {
    a.classList.toggle('on', a.dataset.view === v);
    if (a.dataset.view === v) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  });
  $('ttl').textContent = TITLES[v];
  document.title = TITLES[v] + ' · WorkBuddy2API';
  if (v === 'models') {
    if (!routesDirty) loadRouting();
    loadModels();
  }
  if (v === 'config') loadConfig();
  if (v === 'logs') loadLogs();
  if (v === 'usage') loadUsage();
  if (v === 'calls') loadCalls();
  if (v === 'packages') loadPackages();
  if (v === 'taskscenter') reattachQueueView();
  if (v === 'keys') { loadGroups(); loadKeys(); }
}

// cancelViewRequests 中止指定视图的在途请求（每个视图的数据请求统一用 'view:<name>' 作 key）。
function cancelViewRequests(name) {
  // 同一视图可能有多个并发请求（keys + groups、models + probes），key 以
  // 'view:<name>' 开头的一律取消：切走视图后它们的结果已无人消费。
  const prefix = 'view:' + name;
  for (const [key, entry] of Array.from(inflightCtrls.entries())) {
    if (key !== prefix && !key.startsWith(prefix + ':')) continue;
    inflightCtrls.delete(key);
    try { entry.ctrl.abort(); } catch (_) { /* 忽略 */ }
  }
}
document.querySelectorAll('a[data-view]').forEach(a => a.onclick = e => {
  if (e.ctrlKey || e.metaKey || e.shiftKey) return;
  e.preventDefault();
  go(a.dataset.view);
  history.replaceState(null, '', '#' + a.dataset.view);
  window.scrollTo(0, 0);
});

/* ── 账号池 ───────────────────────────────────────────────────────── */
let accountFilter = 'all';
const accountSelected = new Set();
function accountGroupsOf(s) {
  return Array.isArray(s.groups) ? s.groups : [];
}
function accountGroupName(id) {
  const groups = (overviewData && overviewData.groups) || [];
  const hit = groups.find(g => g.id === id);
  return hit ? hit.name : id;
}
function syncAccountSelectionUI() {
  const rows = [...document.querySelectorAll('#accBody input[data-acc-select]')];
  const chosen = rows.filter(input => accountSelected.has(input.value)).length;
  $('accSelected').textContent = '已选 ' + chosen + ' 个账号';
  $('btnBulkClear').disabled = chosen === 0;
  $('btnBulkOpen').disabled = chosen === 0;
  $('accSelectAll').checked = rows.length > 0 && chosen === rows.length;
  $('accSelectAll').indeterminate = chosen > 0 && chosen < rows.length;
}
function accountVisibleUIDs() {
  return [...document.querySelectorAll('#accBody input[data-acc-select]')].map(input => input.value);
}
function accountTimers(s, now) {
  const bl = Math.max(0, (Date.parse(s.breaker_until) - now) / 1000 || 0);
  const dg = Math.max(0, (Date.parse(s.degrade_until) - now) / 1000 || 0);
  const cool = Math.max(s.cool_remaining_sec || 0, bl, dg);
  return { bl, dg, cool, state: s.disabled ? 'bad' : (s.cooling || cool > 0 ? 'warn' : 'good') };
}
function matchesAccount(s, state, filter, query) {
  if (filter !== 'all' && state !== filter) return false;
  const groupFilter = ($('accGroupFilter') && $('accGroupFilter').value) || '';
  if (groupFilter && !accountGroupsOf(s).includes(groupFilter)) return false;
  return !query || [s.nickname, s.uid].some(v => v && v.toLowerCase().includes(query));
}
function filterAccounts(state) {
  accountFilter = state;
  document.querySelectorAll('#view-accounts [data-state]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.state === state)));
  if (overviewData) renderAccounts(overviewData.accounts || []);
}
document.querySelectorAll('#view-accounts [data-state]').forEach(b => b.onclick = () => filterAccounts(b.dataset.state));
/* 搜索防抖 140ms：原先每敲一个字符就整表重排（账号多时逐字卡顿）。
   手动清空/回车不等待。 */
let searchTimer = null;
$('accountSearch').oninput = () => {
  if (searchTimer) clearTimeout(searchTimer);
  const q = $('accountSearch').value.trim();
  if (!q) { searchTimer = null; filterAccounts(accountFilter); return; } // 清空立即生效
  searchTimer = setTimeout(() => { searchTimer = null; filterAccounts(accountFilter); }, 140);
};
$('accountSearch').addEventListener('keydown', ev => {
  if (ev.key === 'Enter' && searchTimer) { clearTimeout(searchTimer); searchTimer = null; filterAccounts(accountFilter); }
});
$('accGroupFilter').onchange = () => filterAccounts(accountFilter);
$('accSelectAll').onchange = () => {
  const checked = $('accSelectAll').checked;
  document.querySelectorAll('#accBody input[data-acc-select]').forEach(input => {
    if (checked) accountSelected.add(input.value); else accountSelected.delete(input.value);
    input.checked = checked;
  });
  syncAccountSelectionUI();
};
$('btnBulkClear').onclick = () => { accountSelected.clear(); renderAccounts((overviewData && overviewData.accounts) || []); };
$('btnBulkOpen').onclick = () => openAccountSettings('');
$('clearFilter').onclick = () => { $('accountSearch').value = ''; filterAccounts('all'); };
$('emptyAdd').onclick = openAdd;

function renderDistribution(d) {
  const percent = n => d.total ? Math.round(n / d.total * 100) + '%' : '—';
  $('pctHealthy').textContent = percent(d.healthy);
  $('pctCooling').textContent = percent(d.cooling);
  $('pctDisabled').textContent = percent(d.disabled);
  $('accPercent').textContent = '可用率 ' + percent(d.healthy);
  const good = d.total ? d.healthy * 100 / d.total : 0;
  const cooling = d.total ? (d.healthy + d.cooling) * 100 / d.total : 0;
  $('donut').style.background = d.total
    ? 'conic-gradient(var(--green) 0 ' + good + '%, var(--orange) ' + good + '% ' + cooling + '%, var(--red) ' + cooling + '% 100%)'
    : '';
  $('sFlight').textContent = (d.accounts || []).reduce((n, s) => n + (s.in_flight || 0), 0);
}

function renderAccounts(all) {
  const tb = $('accBody');
  const query = $('accountSearch').value.trim().toLowerCase();
  const now = Date.now();
  const list = all.map(s => ({ s, ...accountTimers(s, now) }))
    .filter(({ s, state }) => matchesAccount(s, state, accountFilter, query))
    .sort(accountSortCmp);
  $('accCount').textContent = list.length === all.length ? String(all.length) : list.length + ' / ' + all.length;
  $('poolEmpty').hidden = list.length > 0;
  if (!list.length) {
    tb.replaceChildren();
    accRowCache.clear();
    const filtered = !!query || accountFilter !== 'all';
    $('emptyTitle').textContent = filtered ? '没有匹配的账号' : '还没有账号';
    $('emptyHint').textContent = filtered ? '试试其他昵称、UID 或账号状态。' : '登录 WorkBuddy 或导入本地文件，添加第一个账号。';
    $('clearFilter').hidden = !filtered;
    $('emptyAdd').hidden = filtered;
    syncAccountSelectionUI();
    return;
  }
  // 筛选前后同一账号的积分条尺度保持一致。
  const maxCred = Math.max(1, ...all.map(s => s.credits || 0));
  const rows = list.map(({ s, state, bl, dg, cool }) => accountRowHTML(s, state, bl, dg, cool, maxCred));
  // 增量更新（v1.13）：按 uid 复用 <tr>，只有内容真正变化的行才替换节点。
  // 原先每 5s 整表 innerHTML 重建——账号多时既费 CPU，也会打断滚动位置、
  // hover 态与正在输入的焦点。筛选/排序变化时顺序不同，走整表重建。
  patchAccountRows(tb, rows);
  syncAccountSelectionUI();
}

/* accRowCache uid → { html, tr }：上一轮渲染的行内容与节点。 */
const accRowCache = new Map();

/* 排序（v1.13）：点击表头切换 升序 → 降序 → 不排序。
   状态排序按"需要处理"的顺序排前面（冷却/禁用优先），而非字母序。 */
let accSort = { key: '', dir: 0 };
const ACC_SORT_STATE = { good: 0, warn: 1, off: 2 };
function accountSortValue({ s, state, cool }) {
  switch (accSort.key) {
    case 'nickname': return (s.nickname || s.uid || '').toLowerCase();
    case 'state': return ACC_SORT_STATE[state] ?? 9;
    case 'credits': return s.credits || 0;
    case 'success': return s.success_count || 0;
    case 'inflight': return s.in_flight || 0;
    case 'tokens': return (s.token_usage && s.token_usage.total_tokens) || 0;
    case 'last': return s.last_success ? Date.parse(s.last_success) || 0 : 0;
    default: return 0;
  }
}
function accountSortCmp(a, b) {
  if (!accSort.key || !accSort.dir) return 0;
  const va = accountSortValue(a), vb = accountSortValue(b);
  let c;
  if (typeof va === 'string') c = va.localeCompare(vb);
  else c = va - vb;
  if (c === 0) c = a.s.uid.localeCompare(b.s.uid); // 稳定次序：避免同值行每次轮询互换位置
  return accSort.dir > 0 ? c : -c;
}
function syncSortHeaders() {
  document.querySelectorAll('.pool-table thead th[data-sort]').forEach(th => {
    const on = th.dataset.sort === accSort.key && accSort.dir !== 0;
    th.classList.toggle('sorted', on);
    th.setAttribute('aria-sort', on ? (accSort.dir > 0 ? 'ascending' : 'descending') : 'none');
  });
}
document.querySelectorAll('.pool-table thead th[data-sort]').forEach(th => {
  th.tabIndex = 0;
  th.setAttribute('role', 'columnheader');
  const toggle = () => {
    const key = th.dataset.sort;
    if (accSort.key !== key) accSort = { key, dir: 1 };
    else if (accSort.dir === 1) accSort = { key, dir: -1 };
    else accSort = { key: '', dir: 0 };
    syncSortHeaders();
    if (overviewData) renderAccounts(overviewData.accounts || []);
  };
  th.onclick = toggle;
  th.onkeydown = ev => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); toggle(); } };
});
syncSortHeaders();

/* patchAccountRows 把新行列表写进 tbody，尽量复用已有节点。
   顺序一致且内容未变的行原样保留（DOM 引用稳定，事件/hover/焦点都不受影响）。 */
function patchAccountRows(tb, rows) {
  const existing = tb.children;
  let sameOrder = existing.length === rows.length;
  if (sameOrder) {
    for (let i = 0; i < rows.length; i++) {
      if (existing[i].dataset.uid !== rows[i].uid) { sameOrder = false; break; }
    }
  }
  if (!sameOrder) {
    // 顺序或数量变了（筛选、排序、增删账号）：直接整表重建，缓存随之更新。
    tb.innerHTML = rows.map(r => r.html).join('');
    accRowCache.clear();
    for (let i = 0; i < rows.length; i++) accRowCache.set(rows[i].uid, { html: rows[i].html, tr: tb.children[i] });
    return;
  }
  for (let i = 0; i < rows.length; i++) {
    const r = rows[i], tr = existing[i], hit = accRowCache.get(r.uid);
    if (hit && hit.html === r.html) continue; // 内容未变：保留原节点
    const tpl = document.createElement('tbody');
    tpl.innerHTML = r.html;
    const fresh = tpl.firstElementChild;
    if (!fresh) continue;
    // 勾选状态是用户状态而非数据：替换节点时保留当前勾选，避免轮询把勾选抹掉。
    const cur = tr.querySelector('input[data-acc-select]');
    if (cur && cur.checked) { const nc = fresh.querySelector('input[data-acc-select]'); if (nc) nc.checked = true; }
    tr.replaceWith(fresh);
    accRowCache.set(r.uid, { html: r.html, tr: fresh });
  }
}

function accountRowHTML(s, state, bl, dg, cool, maxCred) {
    // 模型级限额台账（6004）：账号整体可用、只是这些模型被上游按模型维度限流——
    // 单独标出（含恢复时刻），避免误读成"整个号被停"；到期自动回到该模型的调度。
    const rlm = (s.rate_limited_models || []).filter(r => r.model);
    const rlmTip = rlm.map(r => r.model + '：' + hmClock(r.until) + ' 恢复' + (r.reason ? '（' + r.reason + '）' : '')).join('\n');
    let cls = '', tag;
    if (s.disabled) { cls = 'off'; tag = '<span class="tag bad">已禁用</span>'; }
    else if (state === 'warn') {
      cls = 'cool';
      const kind = bl > Math.max(s.cool_remaining_sec || 0, dg > 0 ? dg : 0) ? '熔断'
        : (dg > (s.cool_remaining_sec || 0) ? '连败降权' : (s.cool_kind === 'hard_credit' ? '积分冷却' : '限流冷却'));
      tag = '<span class="tag warn">' + kind + ' · ' + dur(cool) + '</span>';
    } else {
      tag = '<span class="tag ok">可用</span>';
      if (rlm.length) {
        tag += '<span class="tag warn" title="上游按模型维度限额：这些模型当前不可用，该账号的其它模型照常参与调度&#10;' +
          esc(rlmTip) + '">模型限流 ×' + rlm.length + '</span>';
      }
    }
    // reason 只在真正处于不可用态时展示：冷却/降权到期后后端可能仍带历史原因，
    // 无条件渲染会让「可用」账号挂一条 "429 rate limit" 的误导性备注。
    const note = (s.reason && (s.disabled || cool > 0))
      ? '<div class="hint" style="font-size:11.5px;color:var(--ink-3);margin-top:3px">' + esc(s.reason) + '</div>' : '';
    // 多模型同时限额：每模型一行（见 rlmRows），带 "限流" 前缀标一行。
    const rlmNote = rlm.length
      ? '<div class="rlm-box" title="' + esc(rlmTip) + '"><span class="rlm-cap">限流</span>' + rlmRows(rlm) + '</div>'
      : '';
    const short = s.uid.length > 12 ? s.uid.slice(0, 5) + '…' + s.uid.slice(-5) : s.uid;
    const nickname = (s.nickname || '').trim();
    const initial = Array.from(nickname || s.uid)[0] || '?';
    const realmTag = s.realm === 'global' ? '<span class="realm-tag">国际版</span>' : '';
    const groupTags = accountGroupsOf(s).map(id =>
      '<span class="tag mute">' + esc(accountGroupName(id)) + '</span>').join('');
    const blockedTags = (s.blocked_models || []).length
      ? '<span class="tag warn" title="' + esc((s.blocked_models || []).map(b => b.model + (b.reason ? ' · ' + b.reason : '')).join('\n')) + '">屏蔽 ' + (s.blocked_models || []).length + ' 个模型</span>'
      : '';
    const priorityTag = s.priority ? '<span class="tag mute">优先级 ' + esc(String(s.priority)) + '</span>' : '';
    const pausedTag = s.paused ? '<span class="tag warn">已暂停</span>' : '';
    const cred = s.credits == null ? '—' : (s.credits_total > 0 ? s.credits + '<span class="of">/' + s.credits_total + '</span>' : String(s.credits));
    const pct = s.credits_total > 0
      ? Math.min(100, Math.round((s.credits || 0) / s.credits_total * 100))
      : Math.round((s.credits || 0) / maxCred * 100);
    // 成本台账 tooltip（model_costs）：每模型实测单价（≤0 = 实测免费），运维据此
    // 看「为什么总选它」——免费号垄断 / 单价排序一眼可见。
    let credTip = s.credits_total > 0 ? '剩余 ' + s.credits + ' / 总额 ' + s.credits_total + '（' + pct + '%）' : '积分（相对池内最高）';
    const costs = (s.model_costs || []).filter(c => c.model);
    if (costs.length) {
      credTip += '\n实测单价（credits/1K）：\n' + costs.map(c =>
        '  ' + c.model + '：' + (c.cost_per_1k <= 0 ? '免费' : c.cost_per_1k)).join('\n');
    }
    const frozen = state !== 'good';
    const tu = s.token_usage || {};
    const req = tu.request_count || 0;
    const totalTok = formatTokenCount(tu.total_tokens);
    const totalTokUnit = totalTok === '—' ? '' : '<em>tok</em>';
    const latency = formatLatency(tu.last_latency_ms);
    const rate = formatRate(tu.last_tokens_per_second);
    const usageTitle = '最近一次：' + req + ' 次 / ' + totalTok + ' / 延迟 ' + latency + ' / ' + rate;
    return { uid: s.uid, html: '<tr class="' + cls + '" data-uid="' + esc(s.uid) + '" title="uid: ' + esc(s.uid) + '">' +
      '<td class="mark"><input type="checkbox" data-acc-select value="' + esc(s.uid) + '"' + (accountSelected.has(s.uid) ? ' checked' : '') + ' aria-label="选择账号 ' + esc(nickname || s.uid) + '"></td>' +
      '<td class="who"><div class="account-name">' +
        '<span class="account-avatar" aria-hidden="true">' + esc(initial) + '</span>' +
        '<div><div class="nm">' + esc(nickname || '未命名') + realmTag + pausedTag + priorityTag + groupTags + blockedTags + '</div>' +
        '<div class="id">' + esc(short) + '</div></div>' +
      '</div></td>' +
      '<td>' + tag + note + rlmNote + '</td>' +
      '<td data-label="积分" class="cred" title="' + esc(credTip) + '"><div class="n">' + cred + '</div><div class="bar"><i style="width:' + pct + '%"></i></div></td>' +
      '<td data-label="成功 / 失败" class="num">' + (s.success_count || 0) + ' <span style="color:var(--ink-3)">/</span> <span style="color:var(--bad)">' + (s.err_total || 0) + '</span></td>' +
      '<td data-label="在途" class="num">' + (s.in_flight || 0) + '</td>' +
      '<td data-label="用量" class="num usage-cell" title="' + esc(usageTitle) + '"><span class="usage-line" aria-label="' + esc(usageTitle) + '">' +
        '<span class="usage-item usage-count"><b>' + req + '</b><em>次</em></span>' +
        '<span class="usage-item usage-total"><b>' + totalTok + '</b>' + totalTokUnit + '</span>' +
        '<span class="usage-item usage-latency"><b>' + latency + '</b></span>' +
        '<span class="usage-item usage-rate"><b>' + rate + '</b></span>' +
      '</span></td>' +
      '<td data-label="最近成功" class="num" style="color:var(--ink-3)">' + ago(s.last_success) + '</td>' +
      '<td class="acts">' +
        '<button class="xs ghost" data-a="settings" data-u="' + esc(s.uid) + '">设置</button>' +
        '<button class="xs ghost" data-a="checkin" data-u="' + esc(s.uid) + '">签到</button>' +
        '<button class="xs ghost" data-a="balance" data-u="' + esc(s.uid) + '">余额</button>' +
        '<button class="xs ghost" data-a="tasks" data-u="' + esc(s.uid) + '">任务</button>' +
        (frozen ? '<button class="xs primary" data-a="revive" data-u="' + esc(s.uid) + '">解冻</button>'
                : '<button class="xs ghost" data-a="disable" data-u="' + esc(s.uid) + '">禁用</button>') +
        '<button class="xs ghost danger" data-a="remove" data-u="' + esc(s.uid) + '">移除</button>' +
      '</td></tr>' };
}

/* uptimeText 顶栏"已运行 N 天 X 小时 Y 分钟"。 */
function uptimeText(sec) {
  const up = Math.max(0, Math.floor(Number(sec) || 0));
  return '已运行 ' + (up >= 86400 ? Math.floor(up / 86400) + ' 天 ' : '') +
    Math.floor(up % 86400 / 3600) + ' 小时 ' + Math.floor(up % 3600 / 60) + ' 分钟';
}
let overviewFetchedAt = 0;

async function loadOverview(quiet) {
  try {
    const d = await api('overview', { key: 'view:accounts' });
    // 304（数据未变）时跳过整块重绘：账号池是轮询最频繁的视图，重建整表会打断
    // 滚动位置、hover 与输入焦点。首次加载（overviewData 为空）照常渲染。
    // uptime_sec 不参与 ETag（它每秒都变，算进去就永远命中不了 304），所以 304 时
    // 补算一次"已运行"，避免顶栏时间冻结。
    if (d.__notModified && overviewData) {
      if (d.version === overviewData.version && Number.isFinite(d.uptime_sec)) {
        $('subMeta').textContent = uptimeText(d.uptime_sec + Math.round((Date.now() - overviewFetchedAt) / 1000));
      }
      syncAccountSelectionUI();
      return;
    }
    overviewFetchedAt = Date.now();
    overviewData = d;
    $('sTotal').textContent = d.total;
    $('sHealthy').textContent = d.healthy;
    $('sCooling').textContent = d.cooling;
    $('sDisabled').textContent = d.disabled;
    const enabled = (d.accounts || []).filter(s => !s.disabled);
    const remSum = enabled.reduce((a, s) => a + (s.credits || 0), 0);
    const totSum = enabled.reduce((a, s) => a + (s.credits_total || 0), 0);
    $('creditRemaining').textContent = remSum.toLocaleString('zh-CN');
    $('creditTotal').hidden = totSum <= 0;
    $('creditTotal').textContent = '/ ' + totSum.toLocaleString('zh-CN');
    $('sSticky').textContent = d.sticky_sessions;
    renderDistribution(d);
    const groupSelect = $('accGroupFilter');
    const currentGroup = groupSelect.value;
    groupSelect.innerHTML = '<option value="">全部分组</option>' +
      ((d.groups || []).map(g => '<option value="' + esc(g.id) + '">' + esc(g.name) + '</option>').join(''));
    groupSelect.value = currentGroup;
    if (groupSelect.value !== currentGroup) groupSelect.value = '';
    if (groupSelect._sync) groupSelect._sync();
    $('navVer').textContent = 'v' + d.version;
    $('navRedis').textContent = d.redis_mode === 'upstash' ? 'Redis 镜像' : '本地内存';
    $('navState').textContent = d.healthy > 0 ? '服务正常' : (d.total ? '无可用账号' : '待添加账号');
    const p = $('navPulse');
    p.className = 'pulse' + (d.healthy > 0 ? '' : ' warn');
    p.title = $('navState').textContent;
    $('accNote').textContent = d.in_flight_full ? d.in_flight_full + ' 个账号在途占满' : '';
    $('subMeta').textContent = uptimeText(d.uptime_sec);
    renderAccounts(d.accounts || []);
  } catch (e) { if (!quiet && !isAbort(e)) toast(e.message, 'err'); }
}

$('accBody').addEventListener('click', async ev => {
  const check = ev.target.closest('input[data-acc-select]');
  if (check) {
    if (check.checked) accountSelected.add(check.value); else accountSelected.delete(check.value);
    syncAccountSelectionUI();
    return;
  }
  const b = ev.target.closest('button[data-a]');
  if (!b) return;
  const u = b.dataset.u, a = b.dataset.a;
  if (a === 'settings') { openAccountSettings(u); return; }
  if (a === 'remove' && !(await ask('移除账号将删除池状态与 auths/ 下的凭证文件，且不可恢复。确认移除？', '移除'))) return;
  if (a === 'disable' && !(await ask('禁用后该账号不再参与选号，需手动解冻才能恢复。确认禁用？', '禁用'))) return;
  b.disabled = true;
  try {
    if (a === 'checkin') {
      const r = await api('accounts/' + encodeURIComponent(u) + '/checkin', { method: 'POST' });
      toast('签到完成' + (r.credits != null ? '，积分 ' + r.credits + (r.credits_total > 0 ? '/' + r.credits_total : '') : '') + (r.checkin_message ? '（' + r.checkin_message + '）' : ''), 'ok');
    } else if (a === 'balance') {
      const r = await api('accounts/' + encodeURIComponent(u) + '/balance', { method: 'POST' });
      toast('余额已更新：' + r.credits + (r.credits_total > 0 ? ' / ' + r.credits_total : ''), 'ok');
    } else if (a === 'revive') {
      await api('accounts/' + encodeURIComponent(u) + '/revive', { method: 'POST' });
      toast('已解冻', 'ok');
    } else if (a === 'disable') {
      await api('accounts/' + encodeURIComponent(u) + '/disable', { method: 'POST' });
      toast('已禁用', 'ok');
    } else if (a === 'tasks') {
      openTasks(u);
    } else if (a === 'remove') {
      const r = await api('accounts/' + encodeURIComponent(u) + '/remove', { method: 'POST' });
      toast(r.file_error ? '已移除（凭证文件删除失败：' + r.file_error + '）' : '已移除', 'ok');
    }
  } catch (e) { toast(e.message, 'err'); }
  finally { b.disabled = false; loadOverview(true); }
});

$('btnCheckinAll').onclick = async () => {
  try { await api('checkin_all', { method: 'POST' }); toast('全部签到已开始，结果见日志', 'ok'); }
  catch (e) { toast(e.message, 'err'); }
};
$('btnKeepaliveAll').onclick = async () => {
  try { await api('keepalive_all', { method: 'POST' }); toast('全部保活已开始，结果见日志', 'ok'); }
  catch (e) { toast(e.message, 'err'); }
};
$('btnTravelAll').onclick = async () => {
  try { await api('travel_all', { method: 'POST' }); toast('旅行巡检已开始（含领养链路），结果见日志', 'ok'); }
  catch (e) { toast(e.message, 'err'); }
};
$('btnActivityAll').onclick = async () => {
  try { await api('activity_all', { method: 'POST' }); toast('活跃上报已开始，结果见日志', 'ok'); }
  catch (e) { toast(e.message, 'err'); }
};

/* ── 账号治理：单号设置与批量操作 ───────────────────────────────── */
function groupOptions(selected = []) {
  const groups = (overviewData && overviewData.groups) || [];
  return groups.map(group => '<option value="' + esc(group.id) + '"' +
    (selected.includes(group.id) ? ' selected' : '') + '>' + esc(group.name) + '</option>').join('');
}
function openAccountSettings(uid) {
  if (!overviewData) return;
  const bulk = !uid;
  $('asBulk').hidden = !bulk;
  $('asUID').value = uid || '';
  $('asTitle').textContent = bulk ? '批量设置（' + accountSelected.size + ' 个账号）' : '账号设置';
  $('asHint').textContent = bulk
    ? '只修改填写的字段；分组为追加，优先级留空表示不修改。'
    : '调整暂停、优先级、分组和此账号不接收的模型。保存后立即参与调度。';
  const account = bulk ? null : (overviewData.accounts || []).find(s => s.uid === uid);
  if (!bulk && !account) return;
  $('asPaused').checked = !!account?.paused;
  $('asPriority').value = account ? String(account.priority || 0) : '';
  $('asGroup').innerHTML = groupOptions(account ? accountGroupsOf(account) : []);
  $('asGroup').disabled = !bulk;
  $('asGroup').title = bulk ? '批量时使用下方「加入分组」' : '可按住 Ctrl/⌘ 多选分组';
  $('asBlocked').value = account ? (account.blocked_models || []).map(item => item.model).join(', ') : '';
  $('asBlocked').disabled = bulk;
  $('asBulkPause').checked = false;
  $('asBulkPriority').value = '';
  $('asBulkGroup').innerHTML = '<option value="">不修改分组</option>' + groupOptions([]);
  $('accountSettingsVeil').classList.add('on');
}
function closeAccountSettings() { $('accountSettingsVeil').classList.remove('on'); }
$('asCancel').onclick = closeAccountSettings;
$('asSave').onclick = async () => {
  const uid = $('asUID').value;
  const button = $('asSave');
  button.disabled = true;
  try {
    if (uid) {
      const priority = Number($('asPriority').value || 0);
      if (!Number.isInteger(priority) || priority < 0 || priority > 99) throw new Error('优先级需为 0 到 99 的整数');
      await api('accounts/' + encodeURIComponent(uid) + '/settings', {
        method: 'POST',
        body: JSON.stringify({
          paused: $('asPaused').checked,
          priority,
          groups: [...$('asGroup').selectedOptions].map(o => o.value),
          blocked_models: routeNames($('asBlocked').value),
        }),
      });
      toast('账号设置已保存', 'ok');
    } else {
      const uids = [...accountSelected];
      const priorityText = $('asBulkPriority').value.trim();
      const priority = priorityText === '' ? null : Number(priorityText);
      if (priority !== null && (!Number.isInteger(priority) || priority < 0 || priority > 99)) throw new Error('优先级需为 0 到 99 的整数');
      const groupID = $('asBulkGroup').value;
      if (!$('asBulkPause').checked && priority === null && !groupID) throw new Error('请至少选择一项要批量修改的设置');
      if ($('asBulkPause').checked) await api('accounts/batch', { method: 'POST', body: JSON.stringify({ action: 'pause', uids }) });
      if (priority !== null) await api('accounts/batch', { method: 'POST', body: JSON.stringify({ action: 'priority', priority, uids }) });
      if (groupID) await api('accounts/batch', { method: 'POST', body: JSON.stringify({ action: 'join_group', group_id: groupID, uids }) });
      toast('已更新 ' + uids.length + ' 个账号', 'ok');
    }
    closeAccountSettings();
    await loadOverview(true);
  } catch (e) { toast(e.message, 'err'); }
  finally { button.disabled = false; }
};

/* ── 分组管理 ─────────────────────────────────────────────────────── */
async function loadGroups() {
  if (!$('groupsGrid')) return;
  try {
    const d = await api('groups', { key: 'view:keys:groups' });
    renderGroups(d.groups || []);
  } catch (e) { if (!isAbort(e)) toast(e.message, 'err'); }
}
function renderGroups(groups) {
  $('groupsNote').textContent = groups.length ? groups.length + ' 个分组' : '暂无分组';
  $('groupsGrid').innerHTML = groups.length ? groups.map(g =>
    '<div class="manage-card"><div class="manage-head"><b>' + esc(g.name) + '</b><span class="tag mute">' + (g.accounts || 0) + ' 个账号</span></div>' +
    '<div class="note">' + esc(g.note || '未填写备注') + '</div>' +
    '<div class="tagline">' + ((g.blocked_models || []).length
      ? (g.blocked_models || []).map(m => '<span class="tag warn">' + esc(m) + '</span>').join('')
      : '<span class="tag ok">未屏蔽模型</span>') + '</div>' +
    '<div class="manage-actions"><button class="xs" data-a="edit" data-id="' + esc(g.id) + '">编辑</button>' +
    '<button class="xs danger ghost" data-a="remove" data-id="' + esc(g.id) + '">删除</button></div></div>').join('')
    : '<div class="empty">还没有分组。创建分组后，可在账号设置和密钥策略中限制账号范围。</div>';
}
function openGroupEditor(id = '') {
  const group = ((overviewData && overviewData.groups) || []).find(g => g.id === id);
  $('groupEditID').value = group ? group.id : '';
  $('groupTitle').textContent = group ? '编辑分组' : '新建分组';
  $('groupName').value = group ? group.name : '';
  $('groupNote').value = group ? (group.note || '') : '';
  $('groupBlocked').value = group ? (group.blocked_models || []).join(', ') : '';
  $('groupErr').hidden = true;
  $('groupVeil').classList.add('on');
  setTimeout(() => $('groupName').focus(), 50);
}
function closeGroupEditor() { $('groupVeil').classList.remove('on'); }
$('btnGroupCreate').onclick = () => openGroupEditor('');
$('groupCancel').onclick = closeGroupEditor;
$('groupSave').onclick = async () => {
  const id = $('groupEditID').value;
  const payload = {
    name: $('groupName').value.trim(),
    note: $('groupNote').value.trim(),
    blocked_models: routeNames($('groupBlocked').value),
  };
  if (!payload.name) { $('groupErr').hidden = false; $('groupErr').textContent = '请填写分组名称'; return; }
  $('groupSave').disabled = true;
  try {
    await api(id ? 'groups/' + encodeURIComponent(id) + '/update' : 'groups', {
      method: 'POST', body: JSON.stringify(payload),
    });
    toast(id ? '分组已更新' : '分组已创建', 'ok');
    closeGroupEditor();
    await loadGroups();
    await loadOverview(true);
  } catch (e) {
    $('groupErr').hidden = false;
    $('groupErr').textContent = e.message;
  } finally { $('groupSave').disabled = false; }
};
$('groupsGrid').addEventListener('click', async ev => {
  const b = ev.target.closest('button[data-a]');
  if (!b) return;
  if (b.dataset.a === 'edit') { openGroupEditor(b.dataset.id); return; }
  if (b.dataset.a === 'remove') {
    if (!(await ask('删除分组后，账号和密钥上的分组关联会同时移除。确认删除？', '删除'))) return;
    b.disabled = true;
    try {
      await api('groups/' + encodeURIComponent(b.dataset.id) + '/delete', { method: 'POST' });
      toast('分组已删除', 'ok');
      await loadGroups();
      await loadOverview(true);
    } catch (e) { toast(e.message, 'err'); }
    finally { b.disabled = false; }
  }
});

/* ── 模型 ─────────────────────────────────────────────────────────── */
/* 实测上限标注：scripts/probe_max_tokens.py --panel-out 写入探测结果，
   /panel/api/model_probes 只读透传。探测键带域前缀（cn:glm-5.2），模型表
   显示裸名，按「精确命中或 :后缀」关联。无数据时本列退回上游声称值。 */
function fmtK(n) { n = Number(n || 0); return n >= 1000 ? Math.round(n / 1000) + 'K' : String(n); }
function probeDays(ts) {
  if (!ts) return null;
  const t = new Date(String(ts).replace(' ', 'T'));
  const d = (Date.now() - t.getTime()) / 86400000;
  return isNaN(d) ? null : Math.floor(d);
}
function outCell(m, pr) {
  if (!pr) return '<td class="num">' + (m.max_output_tokens ? fmtK(m.max_output_tokens) : '—') + '</td>';
  const tip = '声称 ' + (pr.claimed ? fmtK(pr.claimed) : '?') + ' · 实测 ' + (pr.measured ? fmtK(pr.measured) : '?') +
    (pr.note ? ' · ' + pr.note : '') + (pr.tested_at ? ' · 探测于 ' + pr.tested_at : '');
  const days = probeDays(pr.tested_at);
  const stale = days !== null && days > 30 ? ' · ' + days + ' 天前' : '';
  if (pr.verdict === 'clamped' && pr.measured) {
    if (pr.claimed && pr.measured < pr.claimed) {
      const x = pr.claimed / pr.measured;
      const xs = (x >= 10 ? Math.round(x) : Math.round(x * 10) / 10) + '×';
      return '<td class="num" title="' + esc(tip) + '"><span style="color:var(--warn);font-weight:600">' +
        fmtK(pr.measured) + ' ⚠</span><div class="note">钳制 ' + xs + stale + '</div></td>';
    }
    return '<td class="num" title="' + esc(tip) + '"><span style="color:var(--ok)">' + fmtK(pr.measured) +
      (pr.claimed && pr.measured > pr.claimed ? ' ↑' : ' ✓') + '</span></td>';
  }
  if (pr.verdict === 'at_least' && pr.measured)
    return '<td class="num" title="' + esc(tip) + '"><span style="color:var(--ink-3)">≥' + fmtK(pr.measured) + '</span></td>';
  return '<td class="num" title="' + esc(tip) + '"><span style="color:var(--ink-3)">?</span><div class="note">未测出' + stale + '</div></td>';
}

/* rateCell 倍率列：牌价 vs 生效价。上游 credits 是牌价（转正后基准倍率），
   modelPromotions 给当前生效折扣（限时免费 factor=0 / 夜间五折 0.5 等）——
   WorkBuddy 客户端显示的正是生效价。有折扣：生效价大字 + 标签 + 划线牌价，
   悬停带时段说明；无 factor 只有标签（错峰类）：牌价 + 标签。 */
function rateCell(m) {
  const tip = m.promo_note ? ' title="' + esc(m.promo_note) + '"' : '';
  if (m.promo_factor != null && m.promo_credits) {
    const base = m.credits ? ' <s style="color:var(--ink-3);font-size:11.5px">' + esc(m.credits) + '</s>' : '';
    const label = m.promo_label ? ' <span class="tag ok">' + esc(m.promo_label) + '</span>' : '';
    return '<span' + tip + ' style="cursor:help"><b>' + esc(m.promo_credits) + '</b>' + label + base + '</span>';
  }
  if (m.promo_label) {
    return '<span' + tip + ' style="cursor:help">' + (m.credits ? esc(m.credits) : '—') +
      ' <span class="tag warn">' + esc(m.promo_label) + '</span></span>';
  }
  return m.credits ? esc(m.credits) : '—';
}

function routeNames(text) {
  return text.split(/[,，]/).map(s => s.trim()).filter(Boolean);
}
function routeRow(rule) {
  const targets = rule.target ? [rule.target] : rule.targets || [];
  return '<div class="route-row">' +
    '<label class="fld"><span class="lb">客户端模型名</span><input data-match placeholder="claude-*" value="' + esc(rule.match) + '" autocomplete="off"></label>' +
    '<label class="fld"><span class="lb">目标模型 · 从左到右</span><input data-targets list="routeOptions" placeholder="cn:glm-5.2, global:glm-5.2" value="' + esc(targets.join(', ')) + '" autocomplete="off"></label>' +
    '<label class="route-toggle"><input type="checkbox" data-override' + (rule.override_catalog ? ' checked' : '') + '>覆盖目录</label>' +
    '<div class="route-tools"><button class="xs" data-move="up" aria-label="上移规则">↑</button><button class="xs" data-move="down" aria-label="下移规则">↓</button>' +
    '<button class="xs danger ghost" data-move="delete">删除</button></div></div>';
}
function routeMessage(message, error = false) {
  $('routeResult').textContent = message;
  $('routeResult').dataset.error = String(error);
}
function routeControls(busy) {
  $('routeFields').disabled = busy;
  $('routeRefresh').disabled = busy;
  $('routeAdd').disabled = busy;
  $('routeSave').disabled = busy || !routesDirty;
  $('routeEmpty').hidden = $('routeRows').children.length > 0;
  for (const row of $('routeRows').children) {
    row.querySelector('[data-move="up"]').disabled = !row.previousElementSibling;
    row.querySelector('[data-move="down"]').disabled = !row.nextElementSibling;
  }
}
function routeChanged() {
  routesDirty = true;
  routeControls(false);
  routeMessage('更改尚未保存');
}
async function loadRouting() {
  if ($('routeRefresh').disabled) return;
  if (routesDirty && !(await ask('重新加载会丢弃尚未保存的路由修改。继续吗？', '重新加载'))) return;
  routeControls(true);
  try {
    const { config } = await api('routing', { key: 'view:models:routing' });
    $('routeRows').innerHTML = (config.model_routes || []).map(routeRow).join('');
    $('hiddenModels').value = (config.models.hidden || []).join(', ');
    $('blockedModels').value = (config.models.blocked || []).join(', ');
    routesDirty = false;
    routeControls(false);
    routeMessage('规则保存后立即生效，模型名单用逗号分隔。');
  } catch (e) {
    if (isAbort(e)) return;
    $('routeRefresh').disabled = false;
    if (routesDirty) routeControls(false);
    routeMessage(e.message, true);
  }
}
$('routeAdd').onclick = () => {
  $('routeRows').insertAdjacentHTML('beforeend', routeRow({}));
  routeChanged();
  $('routeRows').lastElementChild.querySelector('[data-match]').focus();
};
$('routeRows').addEventListener('click', e => {
  const btn = e.target.closest('[data-move]');
  if (!btn) return;
  const row = btn.closest('.route-row');
  if (btn.dataset.move === 'delete') row.remove();
  if (btn.dataset.move === 'up' && row.previousElementSibling) row.previousElementSibling.before(row);
  if (btn.dataset.move === 'down' && row.nextElementSibling) row.nextElementSibling.after(row);
  routeChanged();
});
$('routeFields').addEventListener('input', routeChanged);
$('routeRefresh').onclick = loadRouting;
$('routeSave').onclick = async () => {
  const rules = [];
  for (const row of $('routeRows').children) {
    const match = row.querySelector('[data-match]').value.trim();
    const targets = routeNames(row.querySelector('[data-targets]').value);
    if (!match || !targets.length || targets.length > 16) {
      routeMessage('第 ' + (rules.length + 1) + ' 条规则需填写模型名和 1 到 16 个目标。', true);
      row.querySelector(match ? '[data-targets]' : '[data-match]').focus();
      return;
    }
    rules.push({ match, targets, override_catalog: row.querySelector('[data-override]').checked });
  }
  const models = { hidden: routeNames($('hiddenModels').value), blocked: routeNames($('blockedModels').value) };
  routeControls(true);
  try {
    await api('config', { method: 'POST', body: JSON.stringify({ model_routes: rules, models }) });
    routesDirty = false;
    routeMessage('已生效 · ' + rules.length + ' 条路由规则');
    loadModels();
  } catch (e) { routeMessage(e.message, true); }
  finally { routeControls(false); }
};
$('mdBody').addEventListener('click', async e => {
  const b = e.target.closest('[data-model-id]');
  if (!b) return;
  try { await copyText(b.dataset.modelId); toast('模型 ID 已复制', 'ok'); }
  catch (_) { toast('复制失败，请手动复制模型 ID', 'err'); }
});

async function loadModels() {
  const tb = $('mdBody');
  tb.innerHTML = '<tr><td colspan="7"><div class="empty">正在向上游查询…</div></td></tr>';
  try {
    // 探测数据是可选增强：拉取失败不影响模型列表本身
    // 两个并发请求用不同的 key：同一个 key 会互相取消（同 key 表示"新一轮覆盖旧一轮"）。
    const [d, pr] = await Promise.all([
      api('models', { key: 'view:models' }),
      api('model_probes', { key: 'view:models:probes' }).catch(() => ({})),
    ]);
    const list = d.models || [];
    $('routeOptions').innerHTML = list.filter(m => !m.hidden).map(m => '<option value="' + esc(m.id) + '"></option>').join('');
    if (!list.length) { tb.innerHTML = '<tr><td colspan="7"><div class="empty">上游未返回模型</div></td></tr>'; return; }
    const probes = pr.probes || {};
    const probeKeys = Object.keys(probes);
    const probeOf = id => probes[id] || probes[probeKeys.find(k => k.endsWith(':' + id))];
    tb.innerHTML = list.map(m => {
      const eff = Array.isArray(m.supported_efforts) ? m.supported_efforts.slice() : [];
      if (m.can_disable_thinking && eff.length && !eff.includes('off')) eff.push('off（可关）');
      const effs = eff.length ? eff.map(e => '<span class="tag warn">' + esc(e) + '</span>').join(' ')
        : '<span style="color:var(--ink-3);font-size:12.5px">' + (m.supports_reasoning ? '固定档 · 默认 ' + esc(m.default_effort || '?') : '不支持思考') + '</span>';
      // 能力徽标：默认模型 / 工具调用 / 视觉 / 纯推理（上游目录全字段透出，缺失不显示）
      const caps = [];
      if (m.hidden) caps.push('<span class="tag bad">已屏蔽</span>');
      if (m.is_default) caps.push('<span class="tag ok">默认</span>');
      if (m.supports_tool_call) caps.push('<span class="tag warn">工具</span>');
      if (m.supports_images) caps.push('<span class="tag warn">视觉</span>');
      if (m.supports_reasoning && !m.can_disable_thinking) caps.push('<span class="tag warn">思考常开</span>');
      const capHtml = caps.length ? '<div class="id" style="margin-top:2px">' + caps.join(' ') + '</div>' : '';
      const tip = m.description ? ' title="' + esc(m.description) + '"' : '';
      return '<tr><td class="mark" aria-hidden="true"><i></i></td><td class="who"' + tip + '><button class="model-copy" data-model-id="' + esc(m.id) + '" title="复制模型 ID">' + esc(m.id) + '</button><div class="id">' + esc(m.name || '') + '</div>' + capHtml + '</td>' +
        '<td class="num">' + rateCell(m) + '</td>' +
        '<td>' + (m.default_effort ? '<span class="tag ok">' + esc(m.default_effort) + '</span>' : '<span style="color:var(--ink-3)">—</span>') + '</td>' +
        '<td class="efs" style="white-space:normal">' + effs + '</td>' +
        '<td class="num">' + (m.context_length ? Math.round(m.context_length / 1000) + 'K' : '—') + '</td>' +
        outCell(m, probeOf(m.id)) + '</tr>';
    }).join('');
    const hit = list.filter(m => probeOf(m.id)).length;
    $('mdNote').textContent = list.length + ' 个模型' + (hit ? ' · ' + hit + ' 个有实测上限' : '') + (d.warnings || []).map(s => ' · ' + s).join('');
  } catch (e) {
    if (isAbort(e)) return;
    $('mdNote').textContent = '目录暂不可用';
    $('routeOptions').innerHTML = '';
    tb.innerHTML = '<tr><td colspan="7"><div class="empty">' + esc(e.message) + '</div></td></tr>';
  }
}
$('btnModels').onclick = loadModels;

/* ── 日志（频道：全部/任务/对话/系统） ─────────────────────────────── */
let logCh = 'all';
$('logChips').addEventListener('click', ev => {
  const b = ev.target.closest('button[data-ch]');
  if (!b) return;
  logCh = b.dataset.ch;
  document.querySelectorAll('#logChips .chip').forEach(c => c.classList.toggle('on', c === b));
  loadLogs();
});
async function loadLogs() {
  const box = $('logBox');
  const atEnd = box.scrollTop + box.clientHeight >= box.scrollHeight - 24;
  try {
    const d = await api('logs', { key: 'view:logs' });
    // 304（缓冲没新行）时直接返回：日志区每次重建都要对 500 行重跑正则分类并
    // 重排 DOM，轮询周期里几乎总是"什么都没变"。
    if (d.__notModified && box.childElementCount) return;
    const entries = (d.entries || []).filter(e => logCh === 'all' || e.ch === logCh);
    // 增量追加（v1.13）：环形缓冲只在尾部追加、头部淘汰，所以正常情况下只需把
    // 新增的几行 append 上去、裁掉溢出的旧行；只有切频道/首屏/缓冲被重置时才整块重建。
    patchLogBox(box, entries);
    if (logPin && atEnd) box.scrollTop = box.scrollHeight;
    const counts = {};
    for (const e of (d.entries || [])) counts[e.ch] = (counts[e.ch] || 0) + 1;
    $('logNote').textContent = logCh === 'all'
      ? '任务 ' + (counts.task || 0) + ' · 对话 ' + (counts.chat || 0) + ' · 系统 ' + (counts.sys || 0)
      : (logCh === 'task' ? '任务' : logCh === 'chat' ? '对话' : '系统') + ' ' + entries.length + ' 行';
  } catch (e) { if (isAbort(e)) return; /* 概览已提示 */ }
}

/* logLineHTML 单行日志的 HTML（分类正则只在生成新行时跑，不在每次轮询时全量重跑）。 */
function logLineHTML(e) {
  const lvl = /error|失败|错误/.test(e.text) ? ' e' : /warn|冷却|熔断/.test(e.text) ? ' w' : '';
  const t = e.ts ? new Date(e.ts).toLocaleTimeString('zh-CN', { hour12: false }) : '';
  const ch = logCh === 'all' ? '<i class="lch c-' + esc(e.ch) + '">' + ({ task: '任务', chat: '对话', sys: '系统' }[e.ch] || e.ch) + '</i>' : '';
  return '<span class="ln' + lvl + '">' + ch + esc(t + ' ' + e.text) + '</span>';
}

/* logTailKey 取一行的尾部指纹（时间戳 + 文本），用于判断"已渲染的最后一行的下一行"。 */
function logKey(e) { return (e.ts || '') + '\u0000' + (e.ch || '') + '\u0000' + e.text; }

function patchLogBox(box, entries) {
  if (!entries.length) {
    box.innerHTML = '<span style="color:var(--ink-3)">暂无日志</span>';
    logState = { ch: logCh, keys: [] };
    return;
  }
  const keys = entries.map(logKey);
  const prev = logState;
  // 频道切换 / 首次渲染 / 已渲染内容与新内容对不上 → 整块重建。
  const canAppend = prev && prev.ch === logCh && prev.keys.length > 0 && prev.keys.length <= keys.length &&
    prev.keys.every((k, i) => k === keys[i]);
  if (!canAppend) {
    box.innerHTML = entries.map(logLineHTML).join('');
    logState = { ch: logCh, keys };
    return;
  }
  // 追加新增行（尾部），裁掉溢出的旧行（头部）。
  const added = keys.slice(prev.keys.length);
  if (added.length) box.insertAdjacentHTML('beforeend', added.map((_, i) => logLineHTML(entries[prev.keys.length + i])).join(''));
  const overflow = box.children.length - entries.length;
  for (let i = 0; i < overflow; i++) box.firstElementChild.remove();
  logState = { ch: logCh, keys };
}
let logState = null;
$('btnLogPin').onclick = () => {
  logPin = !logPin;
  $('btnLogPin').textContent = '自动滚动：' + (logPin ? '开' : '关');
};

/* ── 配置 ─────────────────────────────────────────────────────────── */
const CFG_MAP = {
  listen: ['listen'], api_key: ['api_key'],
  checkin_hours: ['schedule', 'checkin_hours'], checkin_enabled: ['schedule', 'checkin_enabled'], growth_hours: ['schedule', 'growth_hours'], growth_enabled: ['schedule', 'growth_enabled'],
  travel_hours: ['schedule', 'travel_hours'], travel_enabled: ['schedule', 'travel_enabled'],
  activity_hours: ['schedule', 'activity_hours'], activity_enabled: ['schedule', 'activity_enabled'],
  keepalive_hours: ['schedule', 'keepalive_hours'], keepalive_enabled: ['schedule', 'keepalive_enabled'],
  balance_refresh_enabled: ['schedule', 'balance_refresh_enabled'], balance_refresh_minutes: ['schedule', 'balance_refresh_minutes'],
  max_in_flight: ['pool', 'max_in_flight'], max_in_flight_global: ['pool', 'max_in_flight_global'],
  breaker_threshold: ['pool', 'breaker_threshold'],
  degrade_threshold: ['pool', 'degrade_threshold'], degrade_cooldown: ['pool', 'degrade_cooldown'],
  degrade_cooldown_max: ['pool', 'degrade_cooldown_max'],
  cost_explore_interval: ['pool', 'cost_explore_interval'],
  soft_rate: ['cooldown', 'soft_rate'], soft_rate_max: ['cooldown', 'soft_rate_max'],
  model_rate_max: ['cooldown', 'model_rate_max'],
  breaker_cooldown: ['pool', 'breaker_cooldown'], breaker_cooldown_max: ['pool', 'breaker_cooldown_max'],
  idle_weight_per_hour: ['pool', 'idle_weight_per_hour'], idle_weight_max: ['pool', 'idle_weight_max'],
  ttl: ['session_sticky', 'ttl'],
  timeout_seconds: ['upstream', 'timeout_seconds'], header_timeout_seconds: ['upstream', 'header_timeout_seconds'],
  idle_timeout_seconds: ['upstream', 'idle_timeout_seconds'], user_agent: ['upstream', 'user_agent'],
  cache_retention: ['upstream', 'cache_retention'], tls_fingerprint: ['upstream', 'tls_fingerprint'],
  prompt_mode: ['prompt', 'mode'], prompt_file: ['prompt', 'file'],
  sanitize_blacklist_fingerprints: ['features', 'sanitize_blacklist_fingerprints'],
  session_sticky_enabled: ['session_sticky', 'enabled'],
};
function dig(obj, path) { return path.reduce((o, k) => (o == null ? undefined : o[k]), obj); }
function put(obj, path, val) {
  let o = obj;
  for (let i = 0; i < path.length - 1; i++) { if (typeof o[path[i]] !== 'object' || o[path[i]] === null) o[path[i]] = {}; o = o[path[i]]; }
  o[path[path.length - 1]] = val;
}

async function loadConfig() {
  try {
    const d = await api('config', { key: 'view:config' });
    cfgLoaded = d.config;
    $('cfgPath').textContent = d.path || '';
    const f = $('cfgForm');
    for (const [name, path] of Object.entries(CFG_MAP)) {
      const el = f.elements[name];
      if (!el) continue;
      const v = dig(cfgLoaded, path);
      if (el.type === 'checkbox') el.checked = !!v;
      else if (Array.isArray(v)) el.value = v.join(', ');
      else if (typeof v === 'boolean' && el.tagName === 'SELECT') el.value = v ? 'true' : 'false';
      else el.value = v == null ? '' : v;
    }
    markDurationFields(); // 回填后重置校验态（清掉残留红框；现值来自后端必然合法）
    $('cfgNote').textContent = '';
  } catch (e) { if (!isAbort(e)) toast('读取配置失败：' + e.message, 'err'); }
}
function collectConfig() {
  const f = $('cfgForm'), out = {};
  for (const [name, path] of Object.entries(CFG_MAP)) {
    const el = f.elements[name];
    if (!el) continue;
    let v;
    if (el.type === 'checkbox') v = el.checked;
    else if (el.type === 'number') { v = el.value.trim() === '' ? undefined : Number(el.value); }
    else if (el.tagName === 'SELECT' && (el.value === 'true' || el.value === 'false')) v = el.value === 'true';
    else {
      const raw = el.value.trim();
      if (raw === '') v = undefined;
      else if (name.endsWith('_hours')) v = raw.split(/[,，\s]+/).filter(Boolean).map(Number);
      else v = raw;
    }
    if (v !== undefined) put(out, path, v);
  }
  return out;
}
/* Go 时长字段即时校验：空 = 沿用现值（collectConfig 跳过发送）；非空必须是
   ParseDuration 语法（30m / 2h / 600s / 1h30m，可组合可带小数）。与后端
   config.go normalize() 的 time.ParseDuration 同口径，脏值在前端就地标红，
   不再等到保存被拒。 */
const DURATION_RE = /^(0|\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/; // 裸 "0" 合法：Go ParseDuration 接受，模型级上限用它表"不封顶"
const DURATION_FIELDS = ['soft_rate', 'soft_rate_max', 'model_rate_max', 'breaker_cooldown', 'breaker_cooldown_max',
  'degrade_cooldown', 'degrade_cooldown_max', 'cost_explore_interval', 'ttl'];
const DURATION_TIP = '格式应为 Go 时长：30m / 2h / 600s / 1h30m';
function durationBad(name) {
  const el = $('cfgForm').elements[name];
  if (!el) return false;
  const v = el.value.trim();
  return v !== '' && !DURATION_RE.test(v);
}
function markDurationFields() {
  for (const name of DURATION_FIELDS) {
    const el = $('cfgForm').elements[name];
    if (!el) continue;
    const bad = durationBad(name);
    el.classList.toggle('invalid', bad);
    el.title = bad ? DURATION_TIP : '';
  }
}
$('cfgForm').addEventListener('input', ev => {
  if (DURATION_FIELDS.includes(ev.target.name)) markDurationFields();
});
$('btnEye').onclick = () => {
  const el = $('cfgKey');
  const show = el.type === 'password';
  el.type = show ? 'text' : 'password';
  $('btnEye').textContent = show ? '隐藏' : '显示';
};
$('btnCfgReload').onclick = loadConfig;
$('cfgForm').onsubmit = async ev => {
  ev.preventDefault();
  // 时长字段脏值拦截：标红 + toast 点名，不发保存请求（后端同样会拒，这里前置）。
  markDurationFields();
  const firstBad = DURATION_FIELDS.find(durationBad);
  if (firstBad) {
    const el = $('cfgForm').elements[firstBad];
    el.focus();
    toast('「' + (el.closest('.fld')?.querySelector('.lb')?.textContent || firstBad) + '」' + DURATION_TIP, 'err');
    return;
  }
  const btn = $('btnCfgSave');
  btn.disabled = true; btn.textContent = '保存中…';
  try {
    const r = await api('config', { method: 'POST', body: JSON.stringify(collectConfig()) });
    const n = (r.restart_required || []).length;
    toast(n ? '配置已保存，其中 ' + n + ' 项需重启进程生效' : '配置已保存并立即生效', 'ok');
    // 密钥可能已改：本次会话沿用新值，避免下一次轮询被 401。
    const k = $('cfgKey').value.trim();
    if (k) localStorage.setItem(LS_KEY, k);
    loadConfig();
    loadOverview(true);
  } catch (e) { toast('保存失败：' + e.message, 'err'); }
  finally { btn.disabled = false; btn.textContent = '保存配置'; }
};

/* ── 添加账号 ─────────────────────────────────────────────────────── */
function openAdd() {
  $('addVeil').classList.add('on');
  // 重置到登录标签
  switchAddTab('login');
  $('addPick').hidden = false;
  $('addLoad').hidden = true; $('addReady').hidden = true;
  $('addDone').hidden = true; $('addErr').hidden = true;
  $('importDone').hidden = true; $('importErr').hidden = true;
  $('btnCopyUrl').hidden = true; $('btnOpenUrl').hidden = true;
  $('btnStartLogin').hidden = false; $('btnStartLogin').disabled = false;
  stopPoll();
}
function switchAddTab(tab) {
  document.querySelectorAll('#addTabs .tab').forEach(b => b.classList.toggle('on', b.dataset.tab === tab));
  $('addTabLogin').hidden = tab !== 'login';
  $('addTabImport').hidden = tab !== 'import';
}
document.querySelectorAll('#addTabs .tab').forEach(b => {
  b.onclick = () => switchAddTab(b.dataset.tab);
});
function startAddLogin() {
  const realm = (document.querySelector('input[name="addRealm"]:checked') || {}).value || 'cn';
  $('btnStartLogin').disabled = true;
  $('addLoad').hidden = false; $('addErr').hidden = true;
  api('login/start', { method: 'POST', body: JSON.stringify({ realm }) }).then(r => {
    loginState = r.state;
    $('addUrl').textContent = r.url;
    $('addPick').hidden = true; // 选域锁定（会话已按该域发起）
    $('addLoad').hidden = true; $('addReady').hidden = false;
    $('btnStartLogin').hidden = true;
    $('btnCopyUrl').hidden = false; $('btnOpenUrl').hidden = false;
    loginTimer = setInterval(pollLogin, 3000);
  }).catch(e => {
    $('addLoad').hidden = true;
    $('btnStartLogin').disabled = false;
    $('addErr').hidden = false;
    $('addErr').textContent = e.message;
  });
}
function stopPoll() { if (loginTimer) { clearInterval(loginTimer); loginTimer = null; } }
async function pollLogin() {
  if (!loginState) return;
  try {
    const r = await api('login/poll?state=' + encodeURIComponent(loginState));
    if (r.done) {
      stopPoll();
      $('addReady').hidden = true;
      $('addDone').hidden = false;
      $('addDone').textContent = '已添加 ' + (r.nickname || r.uid) + (r.realm === 'global' ? '（国际版）' : '') + (r.credits >= 0 ? ' · 积分 ' + r.credits + (r.credits_total > 0 ? '/' + r.credits_total : '') : '') + '，账号已载入池中';
      setTimeout(() => { closeAdd(); loadOverview(true); }, 1600);
    }
  } catch (e) {
    stopPoll();
    $('addReady').hidden = true;
    $('addErr').hidden = false;
    $('addErr').textContent = e.message + '（关闭后重新添加）';
  }
}
function closeAdd() { stopPoll(); loginState = null; $('addVeil').classList.remove('on'); }
$('btnCloseAdd').onclick = closeAdd;
$('btnStartLogin').onclick = startAddLogin;
$('btnOpenUrl').onclick = () => open($('addUrl').textContent, '_blank');
$('btnCopyUrl').onclick = () => copyText($('addUrl').textContent)
  .then(() => toast('链接已复制', 'ok'), () => toast('复制失败，请手动选择复制', 'err'));
/* 导入 JSON：点击选择与拖拽共用 doImport(file) 入口（FormData 直传 File）。
   dropzone 替代原生 file input——原生样式是浏览器默认的「选择文件 未选择任何文件」。 */
async function doImport(file) {
  if (!file) return;
  if (!/\.json$/i.test(file.name) && file.type !== 'application/json') {
    $('importErr').hidden = false;
    $('importErr').textContent = '仅支持 .json 文件：' + file.name;
    return;
  }
  $('importDone').hidden = true; $('importErr').hidden = true;
  $('importFileName').hidden = false;
  $('importFileName').textContent = file.name + '（' + (file.size / 1024).toFixed(1) + ' KB）';
  const fd = new FormData();
  fd.append('file', file);
  const h = {};
  const k = localStorage.getItem(LS_KEY);
  if (k) h['Authorization'] = 'Bearer ' + k;
  try {
    const r = await fetch('/panel/api/import/cockpit', { method: 'POST', body: fd, headers: h });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || ('HTTP ' + r.status));
    $('importDone').hidden = false;
    $('importDone').textContent = '导入完成：成功 ' + d.imported + ' 个' + (d.skipped ? '，跳过 ' + d.skipped + ' 个' : '');
    if (d.errors && d.errors.length) {
      console.warn('import errors:', d.errors);
      $('importErr').hidden = false;
      $('importErr').textContent = '跳过原因（前 3 条）：' + d.errors.slice(0, 3).join('；')
        + (d.errors.length > 3 ? ' … 共 ' + d.errors.length + ' 条' : '');
    }
    loadOverview(true);
  } catch (e) {
    $('importErr').hidden = false;
    $('importErr').textContent = '导入失败：' + e.message;
  }
  $('importFile').value = ''; // 允许再次选择同一个文件
}
$('importFile').onchange = () => doImport($('importFile').files[0]);
const importDrop = $('importDrop');
importDrop.addEventListener('click', () => $('importFile').click());
importDrop.addEventListener('keydown', ev => {
  if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); $('importFile').click(); }
});
importDrop.addEventListener('dragover', ev => { ev.preventDefault(); importDrop.classList.add('drag'); });
importDrop.addEventListener('dragleave', () => importDrop.classList.remove('drag'));
importDrop.addEventListener('drop', ev => {
  ev.preventDefault();
  importDrop.classList.remove('drag');
  const f = ev.dataTransfer.files && ev.dataTransfer.files[0];
  if (f) doImport(f); // 直接用拖入的 File，不依赖 input.files
});

/* ── select 美化 ─────────────────────────────────────────────────── */
/* 原生下拉弹层是系统样式（Windows Chrome 蓝色高亮），CSS 无法自定义。这里把
   原生 select 视觉隐藏——读写与 change 事件全保留（业务代码零改动）——渲染
   自定义按钮 + fixed 定位弹层（.box 有 overflow:hidden，absolute 弹层会被裁掉，
   fixed + JS 计算位置才能正常展开；底部空间不足时向上弹）。 */
function beautifySelect(sel) {
  if (!sel || sel.dataset.bsel) return;
  sel.dataset.bsel = '1';
  const wrap = document.createElement('span');
  wrap.className = 'bsel';
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'bsel-btn' + (sel.classList.contains('xs') ? ' xs' : '');
  btn.innerHTML = '<span class="cv"></span><span class="ar">▾</span>';
  const list = document.createElement('span');
  list.className = 'bsel-list';
  sel.parentNode.insertBefore(wrap, sel);
  wrap.append(btn, list);
  sel.style.display = 'none';

  const sync = () => {
    const o = sel.selectedOptions && sel.selectedOptions[0];
    btn.querySelector('.cv').textContent = o ? o.textContent.trim() : '';
    [...list.children].forEach(it => it.classList.toggle('on', it.dataset.v === sel.value));
  };
  sel._sync = sync; // 程序化改 sel.value / 重建 options 后调用（如 renderPkTable）
  const close = () => { list.classList.remove('on'); btn.classList.remove('on'); };
  const open = () => {
    list.innerHTML = [...sel.options].map(o =>
      '<span class="bsel-it" data-v="' + esc(o.value) + '">' + esc(o.textContent.trim()) + '</span>').join('');
    sync();
    list.classList.add('on'); btn.classList.add('on');
    const r = btn.getBoundingClientRect();
    list.style.left = r.left + 'px';
    list.style.minWidth = Math.max(r.width, 160) + 'px';
    const need = Math.min(list.scrollHeight || 200, 264);
    if (innerHeight - r.bottom < need + 12) {
      list.style.top = ''; list.style.bottom = (innerHeight - r.top + 4) + 'px';
    } else {
      list.style.bottom = ''; list.style.top = (r.bottom + 4) + 'px';
    }
  };
  btn.addEventListener('click', ev => {
    ev.stopPropagation();
    if (list.classList.contains('on')) close(); else open();
  });
  list.addEventListener('click', ev => {
    const it = ev.target.closest('.bsel-it');
    if (!it) return;
    if (sel.value !== it.dataset.v) {
      sel.value = it.dataset.v;
      sync();
      sel.dispatchEvent(new Event('change')); // 业务 onchange 照常触发
    }
    close();
  });
  document.addEventListener('click', ev => { if (!wrap.contains(ev.target)) close(); });
  sel.addEventListener('change', sync);
  sync();
}
beautifySelect($('usWindow'));   // 用量窗口
beautifySelect($('qcConc'));     // 任务中心并发
beautifySelect($('pkAcct'));     // 包明细账号筛选
beautifySelect($('callsField'));    // 调用记录字段过滤（原生下拉是系统样式，必须走同一组件）
beautifySelect($('callsPageSize')); // 调用记录每页行数

/* ── 顶部动作 ─────────────────────────────────────────────────────── */
$('btnAdd').onclick = openAdd;
$('btnRefresh').onclick = async () => {
  const b = $('btnRefresh');
  b.disabled = true;
  try {
    await api('balance_all', { method: 'POST' });
    await loadOverview(true);
    toast('余额已从上游刷新', 'ok');
  } catch (e) { toast('刷新失败：' + e.message, 'err'); await loadOverview(true); }
  finally { b.disabled = false; }
  if (view === 'logs') loadLogs();
};

/* ── 轮询 ─────────────────────────────────────────────────────────── */
/* 轮询节奏（v1.13）：
   - 页面可见时每 5s 一次（配合 ETag，数据没变就是一次空 304）；
   - 页面隐藏（切到别的标签页）时降到 60s：后台标签页的定时器本就被浏览器节流，
     降到 60s 只是省掉无谓的请求；切回来时立刻补一次，不让用户看到旧数据。 */
const POLL_MS = 5000, POLL_HIDDEN_MS = 60000;
function refreshVisible() {
  if ($('keyVeil').classList.contains('on')) return;
  if (view === 'accounts') loadOverview(true);
  else if (view === 'logs') loadLogs();
  else if (view === 'calls') loadCalls();
  else if (view === 'keys') loadKeys();
  else if (view === 'taskscenter') reattachQueueView();
}
function schedulePoll() {
  if (refTimer) clearInterval(refTimer);
  refTimer = setInterval(refreshVisible, document.hidden ? POLL_HIDDEN_MS : POLL_MS);
}
function start() {
  loadOverview(true);
  schedulePoll();
}
document.addEventListener('visibilitychange', () => {
  if ($('keyVeil').classList.contains('on')) return;
  schedulePoll();
  if (!document.hidden) refreshVisible(); // 切回来立即补一次
});

/* ── 积分任务 ─────────────────────────────────────────────────────── */
let taskUID = null;

// 可自动完成的任务（与后端 autoActions 表一致）：判据为行为事件、可经网关复现。
// 其余任务需在官方客户端内交互，面板只展示指引（行 title 提示）。
// 注意：键含点号（Model_chat_GLM5.2）必须加引号，否则会被解析成属性访问 + 数字字面量。
const AUTO_TASKS = {
  'chat_5': '上报 5 条对话活跃事件（自动补足差额）',
  'first_buddy': '上报解锁 → 同意协议 → 领取第一只 Buddy',
  'Model_chat_GLM5.2': '接受任务 → glm-5.2 真实对话一次 → 对齐模型上报',
  'RichMeow_Chat': '桌面指纹事件链上报（已验证可点亮）',
  'Buddy_App': '上报「进入 Buddy 应用」事件链（已验证可点亮）',
  'Buddy_App_QQ': '上报「进入企鹅教师助手」事件链（已验证可点亮）',
  'automation_1': '上报「定时任务创建」事件（已验证可点亮）',
  'Library_read': '上报「读资料库介绍」事件（已验证可点亮）',
  'template_5': '上报「使用模板创建任务」事件组 ×5（三账号实测点亮）',
  'playbook_prompt': '上报「灵感案例做同款发送 Prompt」事件组（三账号实测点亮）',
  'create_canvas': '上报「设计创意画布创建」事件组（三账号实测点亮，+300 分）',
  'expert_5': '真实专家召唤+使用链 ×5（专家市场+真实 chat，三账号实测点亮）',
  'Expert_team_use_3': '真实专家团召唤+使用链 ×3（三账号实测点亮）',
  'Hp_Appearance': '设置主题 API + 皮肤生效事件（两账号实测点亮）',
  'black_cat': '夜猫子：23:00–08:00 窗口内 glm-5.2 对话补足（窗口外提示等 23 点排程）',
  'Expert_lighthouse': '真实轻量云专家召唤+使用链（真实对话 requestId，两账号实测点亮）',
  'skill_1': '真实对话 + skill_info 技能加载事件（实测点亮）',
  'school_season': '校园日（小程序口径）：accept → mini 对话+activityId 上报 → 领奖（+100c+5e）',
  'Sequential_Tasks_1': '小程序首对话（小程序口径）：accept → mini 对话上报 → 领奖（+100c+5e）',
  'Sequential_Tasks_2': '小程序选专家对话（小程序口径）：市场专家 id → accept → expert_actual_use 上报 → 领奖（+200c+5e）',
  'Sequential_Tasks_3': '小程序五次对话（小程序口径）：accept → mini 对话上报 ×5（自动补差额）→ 领奖（+300c+5e）',
  'Sequential_Tasks_4': '小程序定时任务（预留，每日零点解锁一环）：accept → 定时任务创建事件 → 领奖（判据待解锁验证）',
  'Sequential_Tasks_5': '小程序使用 GLM5.2（预留）：accept → 带模型字段的 mini 对话上报 → 领奖（判据待解锁验证）',
  'Sequential_Tasks_6': '小程序十次对话（预留）：accept → mini 对话上报 ×target（自动补差额）→ 领奖',
  'Sequential_Tasks_7': '体验灵感功能（预留，疑 PC 口径）：accept → 灵感事件组（PC+mp 双形态）→ 领奖（判据待解锁验证）',
  'expert_use_bowangwang': '体验「直播电商教练」：指定专家召唤+真实对话+使用链（2026-11 新版活动任务）',
  'expert_use_douyinyin': '体验「抖音策略师」：指定专家召唤+真实对话+使用链（2026-11 新版活动任务）',
  'expert_use_maidehao': '体验「中国电商运营专家」：指定专家召唤+真实对话+使用链（2026-11 新版活动任务）',
  'expert_use_shangjia_xuanchuan': '体验「商家宣传页与海报设计师」：指定专家召唤+真实对话+使用链（2026-11 新版活动任务）',
  'WorkBuddy_Valorant': '体验「无畏契约拼豆专家」：指定专家召唤+真实对话+使用链（限时活动，11-13 截止）'
};

function openTasks(uid) {
  taskUID = uid;
  $('taskWho').textContent = uid.slice(0, 16);
  $('taskVeil').classList.add('on');
  $('btnTaskReload').hidden = false;
  loadTasks();
}
function closeTasks() { $('taskVeil').classList.remove('on'); taskUID = null; }
$('btnCloseTask').onclick = closeTasks;
$('btnTaskReload').onclick = loadTasks;

// 全部接受：把该账号未接受的任务一次性报名（幂等，跳过已接受/已领取）。
$('btnTaskAcceptAll').onclick = async () => {
  if (!taskUID) return;
  const btn = $('btnTaskAcceptAll');
  btn.disabled = true; btn.textContent = '接受中…';
  try {
    const r = await api('accounts/' + encodeURIComponent(taskUID) + '/tasks/accept_all', { method: 'POST' });
    const n = r.accepted || 0;
    if (r.failed && r.failed.length) {
      toast(`已接受 ${n} 个，${r.failed.length} 个被上游拒绝（可重试）`, 'err');
    } else {
      toast(n ? `已接受 ${n} 个任务` : (r.message || '所有任务均已接受'), 'ok');
    }
  } catch (e) { toast(e.message, 'err'); }
  finally { btn.disabled = false; btn.textContent = '全部接受'; loadTasks(); }
};

// 一键完成全部可自动任务（耗时较长：含真实对话，逐项回读验证）。
$('btnTaskAutoAll').onclick = async () => {
  if (!taskUID) return;
  const btn = $('btnTaskAutoAll');
  if (!(await ask('将依次执行：补报对话事件、领取 Buddy、glm-5.2 对话、尝试上报。\n过程约 1-2 分钟（含真实对话），确认继续？', '开始执行'))) return;
  btn.disabled = true; btn.textContent = '执行中…';
  try {
    const r = await api('accounts/' + encodeURIComponent(taskUID) + '/tasks/auto_all', { method: 'POST' });
    const okN = (r.results || []).filter(x => x.status === 'done').length;
    const skipN = (r.results || []).filter(x => x.status === 'skipped').length;
    const errN = (r.results || []).filter(x => x.status === 'error').length;
    toast(`执行完成：成功 ${okN} 项，跳过 ${skipN} 项${errN ? '，失败 ' + errN + ' 项' : ''}`, errN ? 'err' : 'ok');
    console.log('auto_all results:', r.results);
  } catch (e) { toast(e.message, 'err'); }
  finally { btn.disabled = false; btn.textContent = '一键完成可自动任务'; loadTasks(); }
};

async function loadTasks() {
  if (!taskUID) return;
  const st = $('taskState'), tb = $('taskTable');
  st.hidden = false;
  st.className = 'state';
  st.innerHTML = '<span class="dots">查询中</span>';
  tb.hidden = true;
  try {
    const d = await api('accounts/' + encodeURIComponent(taskUID) + '/tasks');
    const list = d.tasks || [];
    if (!list.length) {
      st.className = 'state';
      st.textContent = '该账号暂无任务';
      return;
    }
    // 有进度或可领取的排前面，已领取沉底——一眼看到"现在该做什么"。
    list.sort((a, b) => (a.claimed - b.claimed) || (b.claimable - a.claimable) || String(a.task_code).localeCompare(String(b.task_code)));
    $('taskBody').innerHTML = list.map(t => {
      // 进度：current 可能缺失（0 或被上游省略）——用 ?? 兜底，避免渲染成 "undefined / N"
      const cur = t.current ?? 0, tgt = t.target ?? 0;
      const prog = tgt ? cur + ' / ' + tgt : (tgt === 0 && cur > 0 ? String(cur) : '—');
      const parts = [];
      if (t.credit) parts.push('+' + t.credit + ' 分');
      if (t.energy) parts.push('+' + t.energy + ' 能');
      if (t.reward_buddy) parts.push('Buddy');
      const reward = parts.length ? parts.join(' ') : '—';
      const badge = t.claimed ? '<span class="tag ok">已领取</span>'
        : t.claimable ? '<span class="tag warn">可领取</span>'
        : t.locked ? '<span class="tag mute">未解锁</span>'
        : t.accept_status === 'accepted' ? '<span class="tag mute">进行中</span>'
        : '<span class="tag mute">未接受</span>';
      const acted = t.claimed || t.locked ? ''
        : t.claimable ? '<button class="xs primary" data-t="claim" data-c="' + esc(t.task_code) + '">领取</button>'
        : AUTO_TASKS[t.task_code] ? '<button class="xs primary" data-t="auto" data-c="' + esc(t.task_code) + '" title="' + esc(AUTO_TASKS[t.task_code]) + '">一键完成</button>'
        : t.accept_status === 'accepted' ? ''
        : '<button class="xs" data-t="accept" data-c="' + esc(t.task_code) + '">接受</button>';
      // 操作指引（description/task_desc）挂 title 提示：如何完成交给用户看
      const tip = [t.title, t.task_desc || t.description, t.jump_url ? '跳转：' + t.jump_url : ''].filter(Boolean).join('\n');
      return '<tr title="' + esc(tip) + '"><td class="mark" aria-hidden="true"><i></i></td>' +
        '<td class="who"><div class="nm">' + esc(t.title || t.task_code) + '</div><div class="id">' + esc(t.task_code) + (t.tag ? ' · ' + esc(t.tag) : '') + '</div></td>' +
        '<td class="num">' + esc(prog) + '</td>' +
        '<td class="num">' + esc(reward) + '</td>' +
        '<td>' + badge + '</td>' +
        '<td class="acts">' + acted + '</td></tr>';
    }).join('');
    st.hidden = true;
    tb.hidden = false;
  } catch (e) {
    st.className = 'state err';
    st.textContent = e.message;
  }
}

$('taskBody').addEventListener('click', async ev => {
  const b = ev.target.closest('button[data-t]');
  if (!b || !taskUID) return;
  const kind = b.dataset.t, code = b.dataset.c;
  b.disabled = true;
  try {
    if (kind === 'auto') {
      // 一键完成：后端执行动作 → 回读进度 → 汇报（耗时可到分钟级，含真实对话）
      b.textContent = '执行中…';
      const r = await api('accounts/' + encodeURIComponent(taskUID) + '/tasks/auto', {
        method: 'POST', body: JSON.stringify({ task_code: code })
      });
      if (r.skipped) {
        toast(r.message || '已跳过', 'ok');
      } else {
        const advanced = r.progress_before !== r.progress_after;
        let msg = r.message || '已执行';
        if (r.progress_after) msg += `（进度 ${r.progress_before} → ${r.progress_after}）`;
        if (r.claimed) msg += '，奖励已自动到账';
        else if (r.claimable) msg += r.claim_error ? '，可点「领取」重试' : '';
        else if (r.attempt && !advanced) msg += '；进度未动，该任务可能需要官方客户端';
        toast(msg, (r.claimed || advanced) ? 'ok' : 'err');
      }
      loadOverview(true);
    } else {
      const path = 'accounts/' + encodeURIComponent(taskUID) + '/tasks/' + (kind === 'claim' ? 'claim' : 'accept');
      const body = kind === 'claim' ? { task_code: code } : { task_codes: [code] };
      await api(path, { method: 'POST', body: JSON.stringify(body) });
      toast(kind === 'claim' ? '已领取奖励' : '已接受任务', 'ok');
      if (kind === 'claim') loadOverview(true);
    }
  } catch (e) { toast(e.message, 'err'); }
  finally { loadTasks(); }
});

/* ── 任务中心：开学季 + 全账号扫描/队列 ──────────────────────────── */
// 开学季任务单元：✓ 已领（绿）｜◐ x/y 进行中（琥珀）｜○ 未做（灰）
function staskHTML(t) {
  if (!t) return '<span class="stask todo"><span class="mark">·</span>—</span>';
  if (t.status === 'claimed') return '<span class="stask ok"><span class="mark">✓</span>已领</span>';
  if (t.status === 'completed') return '<span class="stask warn"><span class="mark">◆</span>可领</span>';
  if (t.status === 'in_progress') {
    const fr = t.target_count ? '<span class="fr">' + t.progress + '/' + t.target_count + '</span>' : '';
    return '<span class="stask warn"><span class="mark">◐</span>' + fr + '</span>';
  }
  return '<span class="stask todo"><span class="mark">○</span>未做</span>';
}
const LUCK_SVG = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4"><path d="M3.2 5.2 5 1.8l3 2.4 3-2.4 1.8 3.4-1.4 2.6 1.4 2.6-3.4 2.2H6l-3.4-2.2 1.4-2.6z" opacity=".9"/><circle cx="8" cy="9" r="1.1" fill="currentColor" stroke="none"/></svg>';
const SCHOOL_TITLES = {
  share_invite: '分享活动 +100c', desktop_chat_1_time: '桌面端体验 +100c（单次）',
  chat_3_times: '和 AI 对话 3 次 +50c', expert_use: '召唤开学季专家 +50c',
  task_student_verify: '学生认证 +100c（需真实认证，不做）',
};

/* ── 精简 QR 编码器（券码二维码用）────────────────────────────────────
   规格子集：byte 模式、ECC L、版本 1-5（全部单纠错块，免块交织）、固定掩码 0。
   完整性：规范允许任选掩码（解码器按格式信息位自行去掩码），固定掩码不影响
   可扫描性；已用 python qrcode 库对多输入多版本做逐像素交叉验证（强制 byte
   模式 + mask 0，5/5 全部 diff=0）。面板 CSP 只允许 self，外链 QR 服务不可用。 */
// qr_gen.js —— 精简 QR 编码器（浏览器用 + node 可跑交叉验证）
// 规格子集：byte 模式、ECC L、版本 1-5（全部单纠错块，免块交织）、固定掩码 0。
// 完整性说明：规范允许编码器任选掩码（解码器按格式信息位自行去掩码），
// 固定掩码不影响可扫描性；券码为短文本，v1-5（26 字节起）绰绰有余。

// GF(256) 对数/指数表（本原多项式 0x11d）
const QR_EXP = new Array(512), QR_LOG = new Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) { QR_EXP[i] = x; QR_LOG[x] = i; x <<= 1; if (x & 0x100) x ^= 0x11d; }
  for (let i = 255; i < 512; i++) QR_EXP[i] = QR_EXP[i - 255];
})();
const gmul = (a, b) => (a && b) ? QR_EXP[QR_LOG[a] + QR_LOG[b]] : 0;

// 各版本参数（下标 = 版本-1）：[数据码字数, 纠错码字数]，ECC L 单块
const QR_V = [[19, 7], [34, 10], [55, 15], [80, 20], [108, 26]];
// 对齐图案中心坐标（v2+；与定位图案重叠的位置在放置时跳过）
const QR_ALIGN = [[], [6, 18], [6, 22], [6, 26], [6, 30]];
const QR_MASK = (r, c) => (r + c) % 2 === 0; // 掩码模式 0

// 生成多项式（最高次系数在前，g[0] 恒为 1）
function qrGenPoly(deg) {
  let g = [1];
  for (let i = 0; i < deg; i++) {
    const a = QR_EXP[i], ng = new Array(g.length + 1).fill(0);
    ng[0] = g[0];
    for (let j = 1; j < g.length; j++) ng[j] = g[j] ^ gmul(a, g[j - 1]);
    ng[g.length] = gmul(a, g[g.length - 1]);
    g = ng;
  }
  return g;
}

// Reed-Solomon 求余（综合除法），返回 deg 个纠错码字
function rsRem(data, deg) {
  const g = qrGenPoly(deg);
  const res = data.concat(new Array(deg).fill(0));
  for (let i = 0; i < data.length; i++) {
    const f = res[i];
    if (f) for (let j = 0; j < g.length; j++) res[i + j] ^= gmul(g[j], f);
  }
  return res.slice(data.length);
}

// 文本 → 码字流（byte 模式：0100 + 8 位计数 + 数据 + 终止符 + 0xEC/0x11 填充）
function qrDataCodewords(text, dataCap) {
  const bytes = Array.from(new TextEncoder().encode(text));
  const bits = [];
  const push = (val, n) => { for (let i = n - 1; i >= 0; i--) bits.push((val >> i) & 1); };
  push(4, 4);            // byte 模式
  push(bytes.length, 8); // v1-9 计数 8 位
  for (const b of bytes) push(b, 8);
  const cap = dataCap * 8;
  push(0, Math.min(4, cap - bits.length));   // 终止符
  while (bits.length % 8) bits.push(0);
  const out = [];
  for (let i = 0; i < bits.length; i += 8) {
    let v = 0; for (const b of bits.slice(i, i + 8)) v = (v << 1) | b;
    out.push(v);
  }
  for (let p = 0; out.length < dataCap; p ^= 1) out.push(p ? 0x11 : 0xEC);
  return out;
}

// 主入口：text → 布尔矩阵（true=深色模块）
function qrMatrix(text) {
  const bytes = Array.from(new TextEncoder().encode(text));
  // 版本选择：需求 ≈ 2 码字头 + 文本长度，取首个放得下的版本
  let ver = 0;
  for (let v = 0; v < QR_V.length; v++) { if (bytes.length + 2 <= QR_V[v][0]) { ver = v + 1; break; } }
  if (!ver) throw new Error('QR: text too long (>' + QR_V[4][0] + ' bytes)');
  const [dataCap, ecCap] = QR_V[ver - 1];
  const n = 17 + 4 * ver;

  const M = Array.from({ length: n }, () => new Array(n).fill(false));
  const F = Array.from({ length: n }, () => new Array(n).fill(false)); // 功能模块占位

  const setF = (r, c, v) => { M[r][c] = v; F[r][c] = true; };
  // 定位图案 + 分隔带
  const finder = (r0, c0) => {
    for (let r = -1; r <= 7; r++) for (let c = -1; c <= 7; c++) {
      const rr = r0 + r, cc = c0 + c;
      if (rr < 0 || cc < 0 || rr >= n || cc >= n) continue;
      const dark = r >= 0 && r <= 6 && c >= 0 && c <= 6 && (r === 0 || r === 6 || c === 0 || c === 6 || (r >= 2 && r <= 4 && c >= 2 && c <= 4));
      setF(rr, cc, dark);
    }
  };
  finder(0, 0); finder(0, n - 7); finder(n - 7, 0);
  // 校正图形（仅贯穿两定位图案之间：8..n-9，不得覆盖定位图案本体）
  for (let r = 8; r <= n - 9; r++) setF(r, 6, r % 2 === 0);
  for (let c = 8; c <= n - 9; c++) setF(6, c, c % 2 === 0);
  // 对齐图案（v2+，跳过与定位重叠处）
  const align = QR_ALIGN[ver - 1] || [];
  for (const ar of align) for (const ac of align) {
    if (F[ar][ac]) continue;
    for (let r = -2; r <= 2; r++) for (let c = -2; c <= 2; c++)
      setF(ar + r, ac + c, Math.max(Math.abs(r), Math.abs(c)) !== 1);
  }
  // 暗模块 + 格式信息（ECC L=01，掩码 0）——BCH(15,5) + 0x5412 异或。
  // 位序遵循规范（与 python qrcode 逐位对齐验证）：bit i 从 LSB 起数，
  // 副本一走左上角 L 形、副本二走右下 L 形。
  let fmt = (1 << 3) | 0; // L<<3 | mask
  let rem = fmt << 10;
  for (let i = 14; i >= 10; i--) if ((rem >> i) & 1) rem ^= 0x537 << (i - 10);
  fmt = ((fmt << 10) | rem) ^ 0x5412; // 15 位
  const fb = i => (fmt >> i) & 1;
  // 副本一（左上）：位 0..5 → (i,8)；6 → (7,8)；7 → (8,8)
  for (let i = 0; i <= 5; i++) setF(i, 8, !!fb(i));
  setF(7, 8, !!fb(6)); setF(8, 8, !!fb(7));
  // 副本一续 + 副本二（右下）：位 8..14 → (n-15+i, 8)；位 0..7 → (8, n-1-i)；8 → (8,7)；9..14 → (8,14-i)
  for (let i = 8; i <= 14; i++) setF(n - 15 + i, 8, !!fb(i));
  for (let i = 0; i <= 7; i++) setF(8, n - 1 - i, !!fb(i));
  setF(8, 7, !!fb(8));
  for (let i = 9; i <= 14; i++) setF(8, 14 - i, !!fb(i));
  // 暗模块（恒为深色，位于副本一垂直段末端）
  setF(n - 8, 8, true);


  // 数据码字 + 纠错码字 → 位流
  const dcw = qrDataCodewords(text, dataCap);
  const cw = dcw.concat(rsRem(dcw, ecCap));
  const bits = [];
  for (const b of cw) for (let i = 7; i >= 0; i--) bits.push((b >> i) & 1);

  // 蛇形放置（成对列，从右向左，跳过第 6 列），写数据时直接异或掩码
  let bi = 0, up = true;
  for (let x = n - 1; x > 0; x -= 2) {
    if (x === 6) x--;
    for (let i = 0; i < n; i++) {
      const r = up ? n - 1 - i : i;
      for (const c of [x, x - 1]) {
        if (F[r][c]) continue;
        const bit = bi < bits.length ? bits[bi++] : 0;
        M[r][c] = bit ? !QR_MASK(r, c) : QR_MASK(r, c);
      }
    }
    up = !up;
  }
  return M;
}

// 矩阵 → SVG（quiet zone 4 模块）
function qrSVG(M, px) {
  const n = M.length, q = 4, total = n + q * 2;
  let s = '<svg viewBox="0 0 ' + total + ' ' + total + '" width="' + px + '" height="' + px + '" shape-rendering="crispEdges" role="img" style="background:#fff">';
  for (let r = 0; r < n; r++) for (let c = 0; c < n; c++)
    if (M[r][c]) s += '<rect x="' + (c + q) + '" y="' + (r + q) + '" width="1" height="1"/>';
  return s + '</svg>';
}

/* ── 开学季券码查询（弹窗，仿活动页 #/prizes?tab=vouchers）──────────── */

function vcCard(v) {
  const expired = v.valid_to && new Date(v.valid_to) < new Date();
  return '<div class="vc' + (expired ? ' expired' : '') + '">' +
    '<div class="hd"><span class="nm">' + esc(v.prize_name || v.sku_code || '券') + '</span>' +
    (expired ? '<span class="tag bad">已过期</span>' : '<span class="tag ok">可使用</span>') + '</div>' +
    '<div class="meta">' +
      (v.valid_to ? '有效期至 ' + esc(v.valid_to) : '长期有效') +
      (v.granted_at ? ' · ' + esc(v.granted_at.slice(0, 10)) + ' 抽中' : '') +
    '</div>' +
    '<div class="sep"></div>' +
    '<div class="ft"><span class="lab">券码</span><code>' + esc(v.code || '-') + '</code>' +
    '<span class="acts">' +
      (v.code ? '<button class="xs ghost" data-qr="' + esc(v.code) + '">二维码</button>' : '') +
      '<button class="xs ghost" data-copy="' + esc(v.code || '') + '">复制</button>' +
    '</span></div>' +
    '</div>';
}

async function loadSchoolVouchers() {
  const body = $('vcBody');
  $('vcVeil').classList.add('on');
  body.innerHTML = '<div class="state"><span class="dots">查询中</span></div>';
  $('vcNote').textContent = '';
  try {
    const d = await api('school/vouchers');
    const arr = d.accounts || [];
    const ok = arr.filter(a => !a.error);
    const total = ok.reduce((n, a) => n + (a.vouchers || []).length, 0);
    body.innerHTML = ok.filter(a => (a.vouchers || []).length).map(a =>
      '<div class="vc-acct"><span class="nm">' + esc(a.nickname || a.uid) + '</span>' +
      '<span>' + a.vouchers.length + ' 张</span></div>' +
      a.vouchers.map(vcCard).join('')
    ).join('') || '<div class="empty"><div class="big">🎟️</div>还没有抽到券</div>';
    $('vcNote').textContent = total ? total + ' 张券 · ' + ok.filter(a => !(a.vouchers || []).length).length + ' 个账号未抽中' : '';
    const errs = arr.filter(a => a.error);
    if (errs.length) {
      body.insertAdjacentHTML('beforeend', '<div class="note" style="color:var(--warn);margin-top:8px">查询失败：' +
        errs.map(a => esc(a.nickname || a.uid.slice(0, 8)) + '（' + esc(a.error) + '）').join('、') + '</div>');
    }
    body.querySelectorAll('button[data-copy]').forEach(b => b.onclick = async () => {
      try { await copyText(b.dataset.copy); toast('券码已复制', 'ok'); }
      catch (e) { toast('复制失败，请手动选择券码', 'err'); }
    });
    // 二维码：券码本体编码为 QR（到店出示扫描），点击切换显示/隐藏
    body.querySelectorAll('button[data-qr]').forEach(b => b.onclick = () => {
      const card = b.closest('.vc');
      const old = card.querySelector('.vc-qr');
      if (old) { old.remove(); return; }
      const box = document.createElement('div');
      box.className = 'vc-qr';
      try { box.innerHTML = qrSVG(qrMatrix(b.dataset.qr), 148); }
      catch (e) { box.innerHTML = '<span class="note">二维码生成失败：' + esc(e.message) + '</span>'; }
      card.appendChild(box);
    });
  } catch (e) {
    body.innerHTML = '<div class="state err">' + esc(e.message) + '</div>';
  }
}
$('btnSchoolVouchers').onclick = loadSchoolVouchers;
$('btnVcClose').onclick = () => $('vcVeil').classList.remove('on');
$('btnVcRefresh').onclick = loadSchoolVouchers;

/* 成长任务队列。lastQueueSeq 记录本页启动过的队列代次：执行结束后的残留 items
   （running=false 但 seq 停在旧值）不再回写视图——否则扫描结果 3 秒后被上一轮
   队列状态覆盖。 */
let queueTimer = null, lastQueueSeq = 0;
const GROWTH_TITLES = {}; // code → 展示名（扫描时从任务列表带出）
$('btnScanAll').onclick = async () => {
  const b = $('btnScanAll');
  // 停掉队列轮询：显式扫描 = 切到待办视图。否则在途队列的下一 tick 会把扫描
  // 结果冲掉重渲染回队列视图（服务端执行不受影响，只是不再实时回写本视图）。
  if (queueTimer) { clearInterval(queueTimer); queueTimer = null; }
  b.disabled = true; b.textContent = '扫描中…';
  try {
    const d = await api('tasks/scan_all', { method: 'POST' });
    renderQueue(groupItems(d), null, '没有待办任务 🎉', '全部账号的成长任务与开学季活动都已完成，明日再来。');
  } catch (e) { toast(e.message, 'err'); }
  finally { b.disabled = false; b.textContent = '扫描待办'; }
};
$('btnRunQueue').onclick = async () => {
  const conc = Number($('qcConc').value) || 1;
  if (!(await ask('扫描全部账号待办并排队执行（账号并发 ' + conc + '，账号内串行）。\n含真实对话的任务耗时较长，确认继续？', '开始执行'))) return;
  const b = $('btnRunQueue');
  b.disabled = true; b.textContent = '启动中…';
  try {
    const r = await api('tasks/run_queue', { method: 'POST', body: JSON.stringify({ concurrency: conc }) });
    if (!r.started) { toast(r.message || '没有待办任务', 'ok'); return; }
    lastQueueSeq = r.seq || 0;
    toast('队列已启动：' + r.total + ' 项（并发 ' + conc + '）', 'ok');
    startQueuePolling();
  } catch (e) { toast(e.message, 'err'); }
  finally { b.disabled = false; b.textContent = '执行全部待办'; }
};
// 扫描结果 → 分组条目（无执行状态）
function groupItems(d) {
  const groups = [];
  for (const a of (d.accounts || [])) {
    const rows = [];
    for (const t of (a.growth || [])) {
      GROWTH_TITLES[t.task_code] = t.title || t.task_code;
      rows.push({ kind: 'growth', code: t.task_code, prog: t.target ? t.current + '/' + t.target : '—', status: 'scan' });
    }
    if (rows.length) groups.push({ uid: a.uid, nick: a.nickname, rows });
  }
  return groups;
}
const ST_WORDS = { done: '完成', running: '执行中', error: '失败', skipped: '跳过', pending: '排队', scan: '待执行' };
function qrowHTML(it) {
  const isSchool = it.kind === 'school';
  const title = isSchool ? '开学季闭环' : (GROWTH_TITLES[it.code] || it.code);
  const dotCls = it.status === 'scan' ? 'wait' : it.status === 'running' ? 'run' : it.status === 'error' ? 'err' : it.status === 'skipped' ? 'skip' : it.status === 'done' ? 'done' : 'wait';
  const stWord = it.status === 'scan' ? '待执行' : (ST_WORDS[it.status] || it.status);
  return '<div class="qrow" title="' + esc(it.message || '') + '">' +
    '<span class="code">' + esc(it.code) + '</span>' +
    '<span class="name"><span class="t">' + esc(title) + '</span>' + (isSchool ? '<span class="tag mute">开学季</span>' : '') + '</span>' +
    '<span class="prog">' + esc(it.prog || '') + '</span>' +
    '<span class="st"><span class="qdot ' + dotCls + '"></span>' + stWord + '</span>' +
    '<span class="msg">' + esc(it.message || '') + '</span>' +
    '</div>';
}
function renderQueue(groups, progress, emptyTitle, emptyDesc) {
  const empty = $('tcEmpty'), list = $('qcList');
  if (!groups.length) {
    empty.style.display = '';
    if (emptyTitle) empty.querySelector('.t').textContent = emptyTitle;
    if (emptyDesc) empty.querySelector('.d').textContent = emptyDesc;
    list.innerHTML = '';
    $('qProg').hidden = true; $('qcSummary').textContent = '';
    return;
  }
  empty.style.display = 'none';
  empty.style.display = 'none';
  let total = 0;
  list.innerHTML = groups.map(g => {
    total += g.rows.length;
    return '<div class="qgroup"><header><span class="nm">' + esc(g.nick || g.uid.slice(0, 12)) + '</span><span class="cnt">' + g.rows.length + ' 项待办</span></header>' +
      g.rows.map(qrowHTML).join('') + '</div>';
  }).join('');
  $('qcSummary').textContent = total + ' 项';
  updateProgress(progress);
}
function updateProgress(q) {
  if (!q || !q.items) { $('qProg').hidden = true; return; }
  const total = q.items.length;
  const done = q.items.filter(it => it.status === 'done' || it.status === 'error' || it.status === 'skipped').length;
  $('qProg').hidden = false;
  $('qBarFill').style.width = (total ? Math.round(done / total * 100) : 0) + '%';
  $('qProgText').textContent = (q.running ? '执行中 ' : '已结束 ') + done + ' / ' + total;
}
// 队列状态 → 分组（执行时轮询）
function groupsFromQueue(items) {
  const by = new Map();
  for (const it of items) {
    if (!by.has(it.uid)) by.set(it.uid, { uid: it.uid, nick: it.nickname, rows: [] });
    by.get(it.uid).rows.push({
      kind: it.kind, code: it.code,
      prog: it.kind === 'school' ? '—' : '',
      status: it.status, message: it.message,
    });
  }
  return Array.from(by.values());
}
function startQueuePolling() {
  if (queueTimer) clearInterval(queueTimer);
  queueTimer = setInterval(async () => {
    let q;
    try { q = await api('tasks/queue'); } catch (e) { return; }
    if (!q.started) return;
    // 只渲染本页启动过的那轮队列（刷新页面后不再接管旧队列）。
    if (lastQueueSeq && q.seq !== lastQueueSeq) return;
    if (q.running) {
      renderQueue(groupsFromQueue(q.items || []), q);
      return;
    }
    // 结束：终态只渲染这一次，随即停表。此后残留的 items（running=false）不再
    // 回写视图——曾把用户刚点开的「扫描待办」结果在下一个 tick 冲掉。
    renderQueue(groupsFromQueue(q.items || []), q);
    clearInterval(queueTimer); queueTimer = null;
    toast('任务队列执行结束', 'ok');
  }, 3000);
}
// reattachQueueView 切回任务中心视图时恢复队列进度：仅当本页启动的队列仍在
// 执行才重新开轮询（残留态/别页队列不接管——视图不被旧结果冲掉）。
function reattachQueueView() {
  // 全程异步：go() 在顶层（app.js ~143 行）被调用时，本文件下方 let/const
  //（queueTimer/lastQueueSeq 等）尚未初始化——同步读取即 TDZ ReferenceError
  // 使整个脚本中断。await 之后才碰它们（旧 pollQueueOnce 正是靠开头的 await
  // 侥幸安全）。queueTimer 的"已在跑"判定也挪到 await 后，语义不变。
  (async () => {
    try {
      const q = await api('tasks/queue');
      if (queueTimer) return; // 轮询已在跑（跨视图不中断）
      if (q.started && q.running && (!lastQueueSeq || q.seq === lastQueueSeq)) startQueuePolling();
    } catch (e) { /* 静默 */ }
  })();
}

/* ── 用量 ─────────────────────────────────────────────────────────── */
/* 图表用原生 SVG 手绘：面板是 go:embed 单文件、无构建步骤，引入图表库
   就得带上打包器，得不偿失。这里只需要堆叠柱状图，二十行足够。 */

function fmtTok(n) {
  n = Number(n || 0);
  if (n >= 1e9) return (n / 1e9).toFixed(2) + 'B';
  if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}
function fmtMs(ms) {
  ms = Number(ms || 0);
  if (!ms) return '—';
  if (ms >= 1000) return (ms / 1000).toFixed(2) + 's';
  return Math.round(ms) + 'ms';
}
function fmtRate(r) { return r ? Number(r).toFixed(1) + ' tok/s' : '—'; }
/* fmtCredits 积分消耗：小值保留精度（免费/零点几积分很常见），大值走 k/m 缩写。 */
function fmtCredits(n) {
  n = Number(n || 0);
  if (!n) return '0';
  if (n < 10) return String(Number(n.toFixed(2)));
  if (n < 1000) return String(Number(n.toFixed(1)));
  return fmtTok(n);
}
/* fmtInt 千分位整数（明细卡用：总量要看得到精确值） */
function fmtInt(n) { return Number(n || 0).toLocaleString('en-US'); }

function usStat(v, k, cls) {
  return '<div class="stat ' + (cls || '') + '"><div class="v">' + esc(v) +
         '</div><div class="k">' + esc(k) + '</div></div>';
}

function usBar(prompt, completion, total) {
  const t = Number(total || 0);
  if (!t) return '';
  const pp = Math.max(0, Math.min(100, Number(prompt || 0) / t * 100));
  const pc = Math.max(0, Math.min(100, Number(completion || 0) / t * 100));
  return '<span class="us-wrapbar">' +
    '<span class="bar bar-p" style="width:' + (pp * 0.8).toFixed(1) + 'px" title="prompt"></span>' +
    '<span class="bar bar-c" style="width:' + Math.max(2, pc * 0.8).toFixed(1) + 'px" title="completion"></span>' +
    '</span>';
}

/* cacheCell 缓存命中列：命中 token 量 + 占 prompt 的百分比。
 * 上游没上报（cached=0 且有请求）显示 0，完全无请求显示 —。 */
function cacheCell(a) {
  const prompt = Number(a.prompt_tokens || 0);
  const cached = Number(a.cached_tokens || 0);
  if (prompt <= 0) return '—';
  const pct = Math.round(cached / prompt * 100);
  return fmtTok(cached) + '<span class="cch-p"> ' + pct + '%</span>';
}

/* usRow 生成一行。mid 是插在「名称」之后、请求数之前的额外单元格（如「域」列）。
   withPerf 控制是否追加延迟/速率两列——只有「按账号」表的表头带这两列；
   模型表与域表没有，多输出会造成列错位。早先靠「mid 是否为 undefined」隐式
   判断，调用方稍一改动就会错列，故改为显式参数。 */
function usRow(name, sub, a, mid, withPerf) {
  return '<tr>' +
    '<td class="mark" aria-hidden="true"></td>' +
    '<td>' + esc(name) + (sub ? '<div class="note">' + esc(sub) + '</div>' : '') + '</td>' +
    (mid || '') +
    '<td class="num">' + fmtTok(a.requests) + '</td>' +
    '<td class="num">' + (a.errors ? '<span style="color:var(--warn)">' + fmtTok(a.errors) + '</span>' : '—') + '</td>' +
    '<td class="num">' + fmtTok(a.prompt_tokens) + '</td>' +
    '<td class="num">' + cacheCell(a) + '</td>' +
    '<td class="num">' + fmtTok(a.completion_tokens) + '</td>' +
    '<td class="num">' + fmtTok(a.total_tokens) + '</td>' +
    '<td class="num">' + fmtCredits(a.credits) + '</td>' +
    (withPerf
      ? '<td class="num">' + fmtMs(a.avg_latency_ms) + '</td>' +
        '<td class="num">' + fmtRate(a.avg_tokens_per_second) + '</td>'
      : '') +
    '</tr>';
}

function renderUsage(d) {
  const t = d.totals || {};
  $('usStats').innerHTML =
    usStat(fmtTok(t.requests), '请求数') +
    usStat(fmtTok(t.total_tokens), '总 token') +
    usStat(fmtTok(t.prompt_tokens), '输入') +
    usStat(fmtTok(t.completion_tokens), '输出') +
    usStat(fmtCredits(t.credits), '积分消耗') +
    usStat(t.errors ? String(t.errors) : '0', '失败尝试', t.errors ? 'warn' : '') +
    usStat(fmtMs(t.avg_latency_ms), '平均延迟');

  // 卡片、三张表与时序图全部按所选窗口统计（切窗口数字随之变化）；
  // 「全部历史」含 90 天前折叠出的日桶。这里标注当前口径与数据起点。
  const winLabel = ($('usWindow') && $('usWindow').selectedOptions[0]) ?
    $('usWindow').selectedOptions[0].textContent.trim() : '';
  $('usNote').textContent =
    (winLabel ? winLabel + ' · ' : '') +
    (d.buckets || 0) + ' 个分桶' +
    (d.since ? ' · 数据自 ' + d.since.replace('T', ' ') : '') +
    (d.file_bytes ? ' · 文件 ' + (d.file_bytes / 1024).toFixed(1) + ' KB' : '');

  $('usAccBody').innerHTML = (d.by_account || []).map(x =>
    usRow(x.key.slice(0, 8), x.extra || '', x,
      '<td class="num">' + esc(x.realm || '') + '</td>', true)
  ).join('') || '<tr><td colspan="12" class="empty">暂无数据</td></tr>';

  $('usModelBody').innerHTML = (d.by_model || []).map(x =>
    usRow(x.key, '', x, '', false)).join('') || '<tr><td colspan="9" class="empty">暂无数据</td></tr>';

  $('usRealmBody').innerHTML = (d.by_realm || []).map(x =>
    usRow(x.key, '', x, '', false)).join('') || '<tr><td colspan="9" class="empty">暂无数据</td></tr>';

  renderUsageChart(d.series || []);
  renderUsageDetail(t);
}

/* renderUsageDetail Token 消耗明细卡（输入/输出 + 缓存命中 + 思考过程）。
 * 上游没报缓存/思考字段时对应行显示 0，命中率显示 "—"（不伪造 0%）。 */
function renderUsageDetail(t) {
  const host = $('usDetail');
  if (!host) return;
  const prompt = Number(t.prompt_tokens || 0), comp = Number(t.completion_tokens || 0);
  const cached = Number(t.cached_tokens || 0), write = Number(t.cache_write_tokens || 0);
  const reason = Number(t.reasoning_tokens || 0);
  const miss = Math.max(0, prompt - cached - write);
  const hasCache = (cached + write) > 0;
  const rate = hasCache && prompt > 0 ? (cached / prompt * 100) : null;
  const pct = v => prompt > 0 ? (v / prompt * 100).toFixed(1) + '%' : '0%';
  const seg = (v, cls) => v > 0 ? '<i class="' + cls + '" style="width:' +
    Math.max(0.6, v / Math.max(1, prompt) * 100).toFixed(2) + '%"></i>' : '';
  const row = (label, v, cls) =>
    '<div class="row"><i class="sw ' + (cls || '') + '"></i>' + label + '<b>' + fmtInt(v) + '</b></div>';
  host.innerHTML =
    '<div class="hd"><span class="lb">Token 消耗明细</span><span class="grow"></span>' +
      '<span class="note">总计 <b class="num">' + fmtInt(t.total_tokens) + '</b></span></div>' +
    '<div class="cols">' +
      '<div class="grp">' +
        '<div class="t"><i class="sw sw-p"></i>输入<b>' + fmtInt(prompt) + '</b></div>' +
        row('缓存命中', cached, 's-ok') +
        row('缓存未命中', miss, 's-bad') +
        row('缓存写入', write, 's-warn') +
      '</div>' +
      '<div class="grp">' +
        '<div class="t"><i class="sw sw-c"></i>输出<b>' + fmtInt(comp) + '</b></div>' +
        row('思考过程', reason, '') +
        row('回复内容', Math.max(0, comp - reason), '') +
      '</div>' +
    '</div>' +
    '<div class="rate">' +
      '<span class="lb">' + (rate === null ? '缓存命中率' : '⚡ 缓存命中率') + '</span>' +
      '<b>' + (rate === null ? '—' : rate.toFixed(1) + '%') + '</b>' +
      '<div class="bar">' + seg(cached, 'b-ok') + seg(write, 'b-warn') + seg(miss, 'b-bad') + '</div>' +
      '<div class="legend"><span><i class="s-ok"></i>命中 ' + pct(cached) + '</span>' +
        '<span><i class="s-warn"></i>写入 ' + pct(write) + '</span>' +
        '<span><i class="s-bad"></i>未命中 ' + pct(miss) + '</span></div>' +
    '</div>' +
    (!hasCache && prompt > 0 ? '<div class="miss">上游本次窗口未上报缓存明细，命中/写入按 0 记。</div>' : '');
}

/* renderUsageChart 画堆叠柱状图。
 *
 * x 轴是**真实时间轴**，不是按序号等距。这一点很重要：数据里存在 1 小时的
 * 间隔，也存在 6~8 小时的断档（没请求的时段不产生桶），等距排布会把 8 小时
 * 画得和 1 小时一样宽，让「什么时候用的」完全失真。
 *
 * 尺寸策略：viewBox 宽 = 容器实际像素宽（1:1），高度固定 200，因此
 *   - 文字/柱子在任何屏幕宽度下都是同样的像素大小（不会被拉伸放大，
 *     也不会像 preserveAspectRatio="none" 那样把圆角和字压扁）；
 *   - 大屏只增加"画布宽度"（能容纳更多柱子），不放大字号。
 * 容器宽度变化（窗口缩放）由 resize 监听重绘，见下方 chartResize。
 *
 * 时间轴用本地时间解析（后端返回的就是本地时区），day 点按当天 00:00 参与定位，
 * 与 hour 点在同一个连续轴上——日桶本来就是他那天所有小时的聚合。
 */

/* parsePointTime 把后端的 t 解析成毫秒时间戳。 */
function parsePointTime(p) {
  // hour: "2026-09-16T13"  day: "2026-09-16"
  const s = p.t.length === 13 ? p.t + ':00:00' : p.t + 'T00:00:00';
  const d = new Date(s);
  return isNaN(d.getTime()) ? null : d.getTime();
}

// niceMax 把纵轴上限抬到「好看的刻度」（1/2/5 × 10^n），柱子顶部不会顶到画布边缘，
// 刻度标签也不出现 127/255 这类零碎值。
function niceMax(v) {
  if (!(v > 0)) return 1;
  const exp = Math.pow(10, Math.floor(Math.log10(v)));
  const n = v / exp;
  const step = n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10;
  return step * exp;
}

let lastUsageSeries = null;

function renderUsageChart(series) {
  lastUsageSeries = series; // resize 重绘用（见 chartResize）
  const host = $('usChart');

  // 丢掉时间解析不出来的点，而不是让 NaN 传染整张图。
  const pts = [];
  for (const p of series) {
    const t = parsePointTime(p);
    if (t === null) continue;
    const pt = Number(p.prompt_tokens || 0);
    const ct = Number(p.completion_tokens || 0);
    pts.push({ t, scope: p.scope, raw: p.t, pt, ct, tt: Number(p.total_tokens || 0) || (pt + ct),
               req: p.requests || 0, cr: Number(p.credits || 0) });
  }
  if (!pts.length) {
    host.innerHTML = '<div class="us-empty">暂无用量数据。发起一次对话后再刷新。</div>';
    return;
  }

  // 1:1 像素映射：viewBox 宽 = 容器宽，高度固定。容器拿不到宽度（首帧/隐藏视图）
  // 时退回 760，图表只是窄一点，不会变形。
  const H = 220, PL = 58, PR = 18, PT = 18, PB = 34;
  const W = Math.max(320, Math.round(Number(host.clientWidth) || 760));
  const iw = W - PL - PR, ih = H - PT - PB;
  const yBase = PT + ih;

  const t0 = pts[0].t;
  const t1 = pts[pts.length - 1].t;
  const span = Math.max(1, t1 - t0);
  // 单点没有时间跨度：居中放置，否则图形会贴在左边缘、右侧留一大片空白。
  const single = pts.length === 1;

  const rawMax = Math.max(1, ...pts.map(p => p.tt));
  const max = niceMax(rawMax);

  const xOf = t => single ? PL + iw / 2 : PL + (t - t0) / span * iw;
  const yOf = v => yBase - ih * (Math.max(0, v) / max);

  const xs = pts.map(p => xOf(p.t));
  const yTot = pts.map(p => yOf(p.tt));
  const yPr = pts.map(p => yOf(p.pt));

  // 折线用直线段 + 圆角接合：小时桶是离散聚合值，直线最诚实，也不会像三次
  // 贝塞尔那样在端点外插、把曲线甩出绘图区。
  const linePath = (ys) => {
    let d = '';
    for (let i = 0; i < ys.length; i++) {
      d += (i === 0 ? 'M' : 'L') + xs[i].toFixed(2) + ' ' + ys[i].toFixed(2);
    }
    return d;
  };
  const areaOf = (ys) => {
    if (ys.length < 2) return '';
    return linePath(ys) + 'L' + xs[xs.length - 1].toFixed(2) + ' ' + yBase +
           'L' + xs[0].toFixed(2) + ' ' + yBase + 'Z';
  };

  let out = '<svg viewBox="0 0 ' + W + ' ' + H + '" role="img" ' +
            'preserveAspectRatio="xMidYMid meet">';

  // 渐变填充：面积图的主角，从色块顶部淡出到透明
  // 注意：stop-color 必须走 CSS 类（.sp-p/.sp-c），不能写成 stop-color="var(--...)"
  // ——var() 只在 CSS 声明里生效，写在呈现属性上是无效值，渐变会整个失效。
  out += '<defs>' +
    '<linearGradient id="ugP" x1="0" y1="0" x2="0" y2="1">' +
      '<stop class="sp-p" offset="0%" stop-opacity=".32"/>' +
      '<stop class="sp-p" offset="100%" stop-opacity="0"/></linearGradient>' +
    '<linearGradient id="ugC" x1="0" y1="0" x2="0" y2="1">' +
      '<stop class="sp-c" offset="0%" stop-opacity=".28"/>' +
      '<stop class="sp-c" offset="100%" stop-opacity="0"/></linearGradient>' +
    '</defs>';

  // 绘图区底板：把「数据范围」框出来，浅色主题下网格线不再悬空
  out += '<rect class="plot" x="' + PL + '" y="' + PT + '" width="' + iw +
         '" height="' + ih + '" rx="10"/>';

  // y 轴网格 + 刻度（0 / 25 / 50 / 75 / 100% 于 niceMax 之上）
  for (let i = 0; i <= 4; i++) {
    const y = PT + ih - (ih * i / 4);
    out += '<line class="gl" x1="' + PL + '" y1="' + y.toFixed(1) + '" x2="' + (W - PR) +
           '" y2="' + y.toFixed(1) + '"/>';
    out += '<text class="tk" x="' + (PL - 8) + '" y="' + (y + 3.5).toFixed(1) +
           '" text-anchor="end">' + fmtTok(max * i / 4) + '</text>';
  }

  // 跨天分隔线（画在面积之下，不打断曲线）
  let prevDay = null;
  for (const p of pts) {
    const d = new Date(p.t).getDate();
    if (prevDay !== null && d !== prevDay) {
      const x = xOf(p.t).toFixed(1);
      out += '<line class="gl gl-v" x1="' + x + '" y1="' + PT + '" x2="' + x + '" y2="' +
             (PT + ih) + '"/>';
    }
    prevDay = d;
  }

  // 面积（completion 在底层、prompt 叠上面）+ 折线
  out += '<path class="area" d="' + areaOf(yTot) + '" fill="url(#ugC)"/>';
  out += '<path class="area" d="' + areaOf(yPr) + '" fill="url(#ugP)"/>';
  if (!single) {
    out += '<path class="ln ln-c" d="' + linePath(yTot) + '"/>';
    out += '<path class="ln ln-p" d="' + linePath(yPr) + '"/>';
  }

  // 数据点：空心圆点（描边 = 系列色），hover 时由 crosshair + tooltip 接管
  const showDots = pts.length <= 120;
  if (showDots) {
    for (let i = 0; i < pts.length; i++) {
      out += '<circle class="dot dot-c" cx="' + xs[i].toFixed(2) + '" cy="' + yTot[i].toFixed(2) +
             '" r="3"/>';
      out += '<circle class="dot dot-p" cx="' + xs[i].toFixed(2) + '" cy="' + yPr[i].toFixed(2) +
             '" r="3"/>';
    }
  }

  // 稀疏时在最高点上方标总量（点太多会互相压住）
  if (pts.length <= 16) {
    for (let i = 0; i < pts.length; i++) {
      if (pts[i].tt <= 0) continue;
      out += '<text class="vl" x="' + xs[i].toFixed(1) + '" y="' + (yTot[i] - 8).toFixed(1) +
             '" text-anchor="middle">' + fmtTok(pts[i].tt) + '</text>';
    }
  }

  // x 轴基线
  out += '<line class="ax" x1="' + PL + '" y1="' + yBase + '" x2="' + (W - PR) +
         '" y2="' + yBase + '"/>';

  // 悬停十字线（默认隐藏，mousemove 里定位）
  out += '<line class="xh" x1="0" y1="' + PT + '" x2="0" y2="' + yBase + '"/>';

  // x 轴刻度：按真实时间等距取 6 个位置，取该位置**最近的实际数据点**做标签，
  // 所以标签永远落在有数据的点上，不会指到空档里。
  const TICKS = Math.min(6, pts.length);
  const usedLabel = new Set();
  for (let k = 0; k < TICKS; k++) {
    const target = t0 + span * (TICKS === 1 ? 0.5 : k / (TICKS - 1));
    let bi = 0, best = Infinity;
    for (let i = 0; i < pts.length; i++) {
      const d = Math.abs(pts[i].t - target);
      if (d < best) { best = d; bi = i; }
    }
    if (usedLabel.has(bi)) continue;
    usedLabel.add(bi);
    const p = pts[bi];
    const d = new Date(p.t);
    const lab = p.scope === 'day'
      ? (d.getMonth() + 1) + '-' + String(d.getDate()).padStart(2, '0')
      : String(d.getHours()).padStart(2, '0') + ':00';
    // 首尾标签靠边对齐，避免被裁掉
    const cx = xOf(p.t);
    const anchor = cx < PL + 14 ? 'start' : (cx > W - PR - 14 ? 'end' : 'middle');
    out += '<text class="tk" x="' + Math.max(PL, Math.min(W - PR, cx)).toFixed(1) +
           '" y="' + (yBase + 18) + '" text-anchor="' + anchor + '">' + esc(lab) + '</text>';
  }
  out += '</svg>';
  host.innerHTML = out;

  // ---- 悬停交互：十字线 + 浮动卡片（比原生 <title> 快且信息全） ----
  const svg = host.querySelector('svg');
  if (!svg || typeof svg.addEventListener !== 'function') return;
  let tip = host.querySelector('.us-tip');
  if (!tip || !tip.classList) {
    tip = document.createElement('div');
    tip.className = 'us-tip';
    host.appendChild(tip);
  }
  const xh = svg.querySelector('.xh');
  const onMove = ev => {
    const r = svg.getBoundingClientRect();
    const scale = (r.width || W) / W; // 理论上恒为 1（1:1 映射），兜底防缩放
    const mx = (ev.clientX - r.left) * scale;
    let bi = -1, best = Infinity;
    for (let i = 0; i < pts.length; i++) {
      const d = Math.abs(xs[i] - mx);
      if (d < best) { best = d; bi = i; }
    }
    if (bi < 0 || best > iw / 2) {
      tip.classList.remove('on');
      if (xh) xh.style.opacity = '0';
      return;
    }
    const p = pts[bi];
    tip.innerHTML =
      '<div class="t">' + esc(p.raw) + (p.scope === 'day' ? '（全天）' : '') + '</div>' +
      '<div class="r"><i class="sw" style="background:var(--accent)"></i>输入<b>' + fmtTok(p.pt) + '</b></div>' +
      '<div class="r"><i class="sw" style="background:var(--ok)"></i>输出<b>' + fmtTok(p.ct) + '</b></div>' +
      '<div class="r"><i class="sw" style="background:var(--ink-3)"></i>合计 token<b>' + fmtTok(p.tt) + '</b></div>' +
      '<div class="r"><i class="sw sw-m"></i>请求 / 积分<b>' + p.req + ' / ' + fmtCredits(p.cr) + '</b></div>';
    tip.classList.add('on');
    // 十字线 + 卡片定位（卡片左右夹在绘图区内，不溢出容器）
    const cx = xs[bi];
    if (xh) { xh.setAttribute('x1', cx.toFixed(1)); xh.setAttribute('x2', cx.toFixed(1)); xh.style.opacity = '.9'; }
    tip.style.left = (Math.max(PL + 60, Math.min(W - PL - 60, cx)) / scale) + 'px';
    tip.style.top = (PT / scale) + 'px';
  };
  const onLeave = () => { tip.classList.remove('on'); if (xh) xh.style.opacity = '0'; };
  svg.addEventListener('mousemove', onMove);
  svg.addEventListener('mouseleave', onLeave);
}

/* 窗口尺寸变化后按新宽度重绘（viewBox 宽依赖容器像素宽）。
   防抖 160ms：拖动窗口时不会每像素重排一次 DOM。 */
let chartResizeTimer = null;
addEventListener('resize', () => {
  if (chartResizeTimer) clearTimeout(chartResizeTimer);
  chartResizeTimer = setTimeout(() => {
    if (view === 'usage' && lastUsageSeries) renderUsageChart(lastUsageSeries);
  }, 160);
});

function fmtTokTip(v) { return fmtTok(v); }

async function loadUsage() {
  const hours = ($('usWindow') && $('usWindow').value) || 72;
  try {
    const d = await api('usage?hours=' + encodeURIComponent(hours), { key: 'view:usage' });
    renderUsage(d);
    if (d.__notModified && lastUsageSeries) return;
  } catch (e) {
    if (isAbort(e)) return;
    $('usChart').innerHTML = '<div class="us-empty">读取用量失败：' + esc(e.message) + '</div>';
  }
}

if ($('btnUsage')) $('btnUsage').onclick = loadUsage;
if ($('usWindow')) $('usWindow').onchange = loadUsage;

/* ── 积分补偿领取（官方「用量管理」同款入口，全账号批量）───────────────── */
/* 上游成功响应无 data（{"code":0,"msg":"OK"}），金额不透出；
   「领取前/后/差额」由后端在领取前后各刷新一次余额得出。 */
const compStatusText = {
  claimed: '领取成功',
  unchanged: '无新增（已领过或异步到账）',
  skipped: '跳过',
  error: '失败',
};
function renderCompensation(rows) {
  const wrap = $('compWrap');
  if (!wrap) return;
  wrap.hidden = !(rows && rows.length);
  if (!rows || !rows.length) { $('compBody').innerHTML = ''; return; }
  $('compBody').innerHTML = rows.map(it => {
    const st = it.status || 'error';
    const showNum = st === 'claimed' || st === 'unchanged';
    const markStyle = (st === 'unchanged' || st === 'skipped') ? ' style="background:var(--ink-3)"' : '';
    const delta = it.delta > 0 ? '+' + fmtInt(it.delta) : '—';
    return '<tr class="' + (st === 'error' ? 'off' : '') + '">' +
      '<td class="mark" aria-hidden="true"><i' + markStyle + '></i></td>' +
      '<td>' + esc(it.nickname || (it.uid || '').slice(0, 8)) +
        '<div class="note">' + esc(it.realm || '') + '</div></td>' +
      '<td class="num">' + (showNum ? fmtInt(it.before) : '—') + '</td>' +
      '<td class="num">' + (showNum ? fmtInt(it.after) : '—') + '</td>' +
      '<td class="num">' + delta + '</td>' +
      '<td>' + esc(compStatusText[st] || st) + (it.error ? ' · ' + esc(it.error) : '') + '</td></tr>';
  }).join('');
}
async function claimCompensationAll() {
  if (!(await ask('将对全部账号领取一次活动补偿；已领过或无可领的账号不会有新增。继续？', '领取'))) return;
  const b = $('btnCompClaim');
  b.disabled = true; b.textContent = '领取中…';
  try {
    const d = await api('compensation/claim', { method: 'POST' });
    renderCompensation(d.accounts);
    const parts = [];
    if (d.claimed) parts.push(d.claimed + ' 个到账 +' + fmtInt(d.delta_total));
    if (d.unchanged) parts.push(d.unchanged + ' 个无新增');
    if (d.failed) parts.push(d.failed + ' 个失败');
    if (d.skipped) parts.push(d.skipped + ' 个跳过');
    toast('补偿领取完成：' + (parts.join('，') || '无变化'), d.failed ? 'err' : 'ok');
    loadOverview(true); // 后端已刷新余额，账号池数字同步
  } catch (e) {
    toast('补偿领取失败：' + e.message, 'err');
  } finally {
    b.disabled = false; b.textContent = '一键领取（全部账号）';
  }
}
if ($('btnCompClaim')) $('btnCompClaim').onclick = claimCompensationAll;

/* ── 调用记录（逐请求明细流水）───────────────────────────────────── */
/* 每行是一次账号尝试：谁、哪个模型、成没成、多少 token、命中多少缓存、
   扣了多少积分、耗时多久。服务端是纯内存环形缓冲（最近 N 条，重启即空）。 */
/* 过滤（字段 + 关键字 + 成功/失败）与失败详情展开都在本地做——数据量 ≤300 条，
   再打一次后端反而增加往返；失败详情需要后端在 calls.Entry 里带 kind/err/status。 */
let callsData = { entries: [], cap: 300 };
const callsOpen = new Set();                       // 已展开详情的失败行（seq），刷新后保持
const callsFilter = { state: 'all', field: '', q: '' };
// 分页（本地切片：数据 ≤300 条，无需后端分页）。页码 1-based；每页行数由 select 决定。
let callsPage = 1;
let callsPageSize = 30;
let callsPages = 1;

// 失败分类 → 可读文案（词表与 internal/upstream 的 ErrKind.String() 对齐）
const CALLS_KIND = {
  soft_rate: '上游限流', hard_credit: '积分/额度不足', session_dead: '会话失效',
  not_found: '上游 404', server: '上游 5xx', content_blocked: '内容策略拦截',
  bad_params: '请求参数错误', account_fault: '账号级故障', model_blocked: '模型不可用',
  waf_block: 'WAF 拦截', prompt_too_long: '上下文超限', image_invalid: '图片无效',
  client: '客户端/业务错误', transport: '网络传输错误', upstream_parse: '上游响应解析失败',
  client_abort: '客户端中断（非账号问题）', upstream_truncated: '上游断流',
  upstream_error: '上游流内错误', tool_mismatch: '工具记录不匹配（需新建会话）',
  queue_wait: '上游排队（非账号问题）',
};
const callsKindName = k => CALLS_KIND[k] || k || '未知';

function callsTime(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  return d.toLocaleTimeString('zh-CN', { hour12: false });
}
function callsFullTime(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return String(iso);
  return d.toLocaleString('zh-CN', { hour12: false });
}

// callsFields 一行参与过滤的字段文本（字段下拉的取值面，"全部字段"= 全部字段的并集）。
function callsFields(e) {
  return {
    who: (e.nick || '') + ' ' + (e.uid || ''),
    model: e.model || '',
    realm: e.realm || '',
    status: e.status ? String(e.status) : '',
    kind: callsKindName(e.kind),
    err: e.err || '',
    state: e.ok ? '成功' : '失败',
  };
}
function callsMatch(e) {
  if (callsFilter.state === 'ok' && !e.ok) return false;
  // 「只看失败」= 只看真失败：客户端中断（client_abort，Codex/CC-Switch 主动断开、
  // 用户 Esc）不是失败，也不该混进待排查列表——否则一屏全是这类行，真失败被淹没。
  if (callsFilter.state === 'fail' && (e.ok || e.kind === 'client_abort')) return false;
  const q = callsFilter.q.trim().toLowerCase();
  if (!q) return true;
  const f = callsFields(e);
  if (callsFilter.field) return String(f[callsFilter.field] || '').toLowerCase().includes(q);
  return Object.keys(f).some(k => String(f[k]).toLowerCase().includes(q));
}

// callsDetail 失败详情行（点击失败行展开）：分类 / HTTP 状态 / 上游原文 /
// 账号与模型 / 完整时间与耗时——排障时一眼定位"为什么失败"。
function callsDetail(e) {
  const who = e.nick ? e.nick + '（' + e.uid + '）' : (e.uid || '—');
  return '<tr class="detail"><td colspan="13"><dl class="dl">' +
    '<dt>失败分类</dt><dd>' + esc(callsKindName(e.kind)) +
      (e.kind ? ' <span class="note">' + esc(e.kind) + '</span>' : '') + '</dd>' +
    '<dt>HTTP 状态</dt><dd class="mono">' + (e.status ? esc(String(e.status)) : '—') + '</dd>' +
    '<dt>错误原文</dt><dd class="err">' +
      esc(e.err || '（上游未返回错误体：可能是网络传输错误，或客户端主动断开）') + '</dd>' +
    '<dt>账号</dt><dd class="mono">' + esc(who) + '</dd>' +
    '<dt>模型</dt><dd class="mono">' + esc(e.model || '—') + '</dd>' +
    '<dt>时间</dt><dd>' + esc(callsFullTime(e.t)) + '</dd>' +
    '<dt>耗时</dt><dd>' + fmtMs(e.latency_ms) + '</dd>' +
    '</dl></td></tr>';
}

function callsRow(e, open) {
  const who = e.nick || (e.uid || '').slice(0, 8);
  const cls = e.ok ? '' : ' class="fail' + (open ? ' open' : '') + '"';
  const st = e.ok
    ? '<span class="tag ok">成功</span>'
    : '<span class="tag bad">失败</span><div class="cl-more">' +
      (e.status ? 'HTTP ' + esc(String(e.status)) + ' · ' : '') + esc(callsKindName(e.kind)) +
      (open ? ' · 收起' : ' · 查看') + '</div>';
  const num = (v, cls2) => {
    const n = Number(v || 0);
    return '<td class="num' + (n ? ' ' + cls2 : ' zero') + '">' + (n ? fmtInt(n) : '0') + '</td>';
  };
  return '<tr' + cls + ' data-seq="' + esc(String(e.seq)) + '">' +
    '<td class="mark" aria-hidden="true"><i></i></td>' +
    '<td class="t" title="' + esc(callsFullTime(e.t)) + '">' + callsTime(e.t) + '</td>' +
    '<td class="who"><div class="nm">' + esc(who) + '</div></td>' +
    '<td>' + esc(e.realm || '') + '</td>' +
    '<td class="mdl">' + esc(e.model || '—') + '</td>' +
    '<td>' + st + '</td>' +
    '<td class="num">' + fmtMs(e.latency_ms) + '</td>' +
    num(e.prompt_tokens, '') +
    num(e.cached_tokens, 'cch') +
    num(e.reasoning_tokens, 'rsn') +
    num(e.completion_tokens, '') +
    num(e.total_tokens, '') +
    '<td class="num">' + fmtCredits(e.credits) + '</td>' +
    '</tr>';
}

// callsPageWindow 生成页码窗口：首尾常驻 + 当前页 ±1，中间折叠为省略号。
// 阈值 10：300 条缓冲在 30/页时正好 10 页，全部平铺比「1 2 … 10」更好点。
function callsPageWindow(cur, total) {
  if (total <= 10) return Array.from({ length: total }, (_, i) => i + 1);
  const out = [];
  for (let p = 1; p <= total; p++) {
    if (p === 1 || p === total || Math.abs(p - cur) <= 1) {
      if (out[out.length - 1] !== p) out.push(p);
    } else if (out[out.length - 1] !== '…') {
      out.push('…');
    }
  }
  return out;
}

// callsPagerHTML 页码条：‹ 1 … 5 [6] 7 … 13 ›（单页时返回空串，只留「每页行数」）。
function callsPagerHTML() {
  const total = callsPages;
  if (total <= 1) return '';
  const parts = ['<button class="pg" data-p="' + (callsPage - 1) + '"' +
    (callsPage <= 1 ? ' disabled' : '') + ' title="上一页">‹</button>'];
  callsPageWindow(callsPage, total).forEach(p => {
    if (p === '…') parts.push('<span class="gap">…</span>');
    else parts.push('<button class="pg' + (p === callsPage ? ' on' : '') + '" data-p="' + p + '">' + p + '</button>');
  });
  parts.push('<button class="pg" data-p="' + (callsPage + 1) + '"' +
    (callsPage >= total ? ' disabled' : '') + ' title="下一页">›</button>');
  return parts.join('');
}

function renderCalls() {
  const tb = $('callsBody');
  if (!tb) return;
  const all = callsData.entries || [];
  const cap = callsData.cap || 300;
  // 清理滚动出缓冲的展开态，避免 Set 无界增长
  const alive = new Set(all.map(e => String(e.seq)));
  for (const k of Array.from(callsOpen)) if (!alive.has(k)) callsOpen.delete(k);

  const list = all.filter(callsMatch);
  // 切片：页码越界（筛选/新数据使页数变少）时收敛到最后一页，而不是显示空表。
  callsPages = Math.max(1, Math.ceil(list.length / callsPageSize));
  if (callsPage > callsPages) callsPage = callsPages;
  if (callsPage < 1) callsPage = 1;
  const from = (callsPage - 1) * callsPageSize;
  const slice = list.slice(from, from + callsPageSize);

  const html = [];
  slice.forEach(e => {
    const open = !e.ok && callsOpen.has(String(e.seq));
    html.push(callsRow(e, open));
    if (open) html.push(callsDetail(e));
  });
  tb.innerHTML = html.length ? html.join('') : '<tr><td colspan="13"><div class="empty"><div class="big">' +
    (all.length ? '没有匹配的记录' : '还没有调用记录') + '</div>' +
    (all.length ? '换一个关键字，或点「清除筛选」看全部 ' + all.length + ' 条'
      : '发起一次对话后，这里会逐条列出每次请求的明细（最近 ' + cap + ' 条，仅内存保存）') +
    '</div></td></tr>';
  $('callsNote').textContent = list.length === all.length
    ? all.length + ' 条 · 最近 ' + cap + ' 条上限'
    : '显示 ' + list.length + ' / ' + all.length + ' 条';
  const total = $('callsTotal');
  if (total) {
    total.textContent = list.length === all.length
      ? '总计 ' + all.length + ' 条'
      : '筛选后 ' + list.length + ' 条 / 共 ' + all.length + ' 条';
  }
  const pager = $('callsPager');
  if (pager) pager.innerHTML = callsPagerHTML();
  const hint = $('callsHint');
  if (hint) hint.textContent = list.some(e => !e.ok) ? '点失败行可展开失败详情' : '';
}

async function loadCalls() {
  if (!$('callsBody')) return;
  try {
    const d = await api('calls', { key: 'view:calls' });
    callsData = { entries: d.entries || [], cap: d.cap || 300 };
    renderCalls();
    if (d.__notModified && callsData.entries.length) return;
  } catch (e) { if (isAbort(e)) return; /* 概览已提示 */ }
}
if ($('btnCalls')) $('btnCalls').onclick = loadCalls;
// 事件委托：tbody 每次重绘，监听挂在容器上不丢；过滤控件不重绘，输入焦点保持。
if ($('callsBody')) $('callsBody').addEventListener('click', ev => {
  const tr = ev.target.closest('tr.fail');
  if (!tr) return;
  const key = tr.dataset.seq || '';
  if (callsOpen.has(key)) callsOpen.delete(key); else callsOpen.add(key);
  renderCalls();
});
// 过滤条件变化一律回到第 1 页（否则会出现"筛选后停在一个空页"）。
if ($('callsChips')) $('callsChips').addEventListener('click', ev => {
  const btn = ev.target.closest('button.chip');
  if (!btn) return;
  callsFilter.state = btn.dataset.st || 'all';
  callsPage = 1;
  $('callsChips').querySelectorAll('.chip').forEach(b => b.classList.toggle('on', b === btn));
  renderCalls();
});
if ($('callsField')) $('callsField').onchange = ev => { callsFilter.field = ev.target.value; callsPage = 1; renderCalls(); };
if ($('callsQuery')) $('callsQuery').oninput = ev => { callsFilter.q = ev.target.value; callsPage = 1; renderCalls(); };
if ($('callsClear')) $('callsClear').onclick = () => {
  callsFilter.state = 'all'; callsFilter.field = ''; callsFilter.q = '';
  callsPage = 1;
  // 程序化改 value 不会触发 change，美化下拉的按钮文本要手动同步（beautifySelect 挂的 _sync）。
  if ($('callsField')) { $('callsField').value = ''; if ($('callsField')._sync) $('callsField')._sync(); }
  if ($('callsQuery')) $('callsQuery').value = '';
  if ($('callsChips')) $('callsChips').querySelectorAll('.chip').forEach(b => b.classList.toggle('on', b.dataset.st === 'all'));
  renderCalls();
};
// 页码：委托监听（页码条每次重绘，挂容器上才不丢）。
if ($('callsPager')) $('callsPager').addEventListener('click', ev => {
  const b = ev.target.closest('button.pg');
  if (!b || b.disabled) return;
  const p = Number(b.dataset.p);
  if (!Number.isFinite(p) || p < 1 || p > callsPages || p === callsPage) return;
  callsPage = p;
  renderCalls();
  // 翻页后把表格带回视野（分页条在表格下方，不滚动会看不出内容已换页）。
  const tbl = $('callsBody').closest('table');
  if (tbl && tbl.scrollIntoView) tbl.scrollIntoView({ block: 'nearest' });
});
// 每页行数（默认值来自 HTML 的 selected 项）。
if ($('callsPageSize')) {
  callsPageSize = Number($('callsPageSize').value) || 30;
  $('callsPageSize').onchange = ev => {
    const n = Number(ev.target.value);
    if (Number.isFinite(n) && n > 0) callsPageSize = n;
    callsPage = 1;
    renderCalls();
  };
}

/* ── Key 管理（托管 API 密钥）────────────────────────────────────── */
/* 与主密钥（面板登录用，配置页维护）分工：托管密钥只用于调用 /v1/*、/mcp 与 /status，
   不能登录面板。这里只做增删改查；密钥校验发生在网关出站鉴权路径。 */
let keysData = { keys: [] };
const revealedKeys = new Set(); // 已展开显示的密钥 id（重绘后保持展开态）
function maskKey(v) {
  v = String(v || '');
  return v.length <= 15 ? v : v.slice(0, 10) + '••••' + v.slice(-4);
}
async function loadKeys() {
  if (!$('keysBody')) return;
  try {
    // 密钥接口本身就带 groups（渲染权限列要用分组名），不再单独请求 groups：
    // go('keys') 会同时调 loadGroups()，两处并发打同一个 key 会互相取消。
    const d = await api('keys', { key: 'view:keys' });
    if (overviewData && d.groups) overviewData.groups = d.groups;
    // 304（数据未变）时跳过重绘：密钥列表含掩码/展开态，重建会打断操作。
    if (d.__notModified && keysData.keys.length) return;
    keysData = d;
    renderKeys(d);
  } catch (e) { if (isAbort(e)) return; /* 概览已提示（401 等由 api() 统一处理） */ }
}
function renderKeys(d) {
  const tb = $('keysBody');
  if (!tb) return;
  const list = (d && d.keys) || [];
  $('keysNote').textContent = list.length
    ? list.length + ' 枚 · 启用 ' + list.filter(k => k.enabled).length + ' 枚'
    : '暂无密钥';
  const warn = $('keysWarn');
  if (warn) {
    // 主密钥为空 = 网关不鉴权（任何请求直接放行），此时托管密钥没有意义。
    if (d && d.auth_required === false) {
      warn.hidden = false;
      warn.textContent = '主密钥为空：当前网关不鉴权，任何请求都会直接放行（托管密钥不生效）。请先在「配置」页设置 API 密钥。';
    } else warn.hidden = true;
  }
  tb.innerHTML = list.length ? list.map(k => {
    const groupLabels = (k.groups || []).map(id => {
      const hit = ((d.groups || overviewData?.groups || [])).find(g => g.id === id);
      return hit ? hit.name : id;
    });
    const policy = [
      groupLabels.length ? '分组 ' + groupLabels.join('、') : '',
      (k.models || []).length ? '模型 ' + k.models.join(', ') : '',
      (k.allowed_targets || []).length ? '上游 ' + k.allowed_targets.join(', ') : '',
      k.default_target ? '默认 ' + k.default_target : '',
    ].filter(Boolean).join(' · ');
    const shown = revealedKeys.has(k.id);
    const today = k.today || {};
    const used = k.used || {};
    const usageText = (today.requests || 0) + (k.daily_limit?.requests ? '/' + k.daily_limit.requests : '') +
      ' 次 · ' + (today.tokens || 0) + (k.daily_limit?.tokens ? '/' + k.daily_limit.tokens : '') + ' tok' +
      (k.total_limit?.requests ? '；累计 ' + (used.requests || 0) + '/' + k.total_limit.requests + ' 次' : '') +
      (k.total_limit?.tokens ? ' · ' + (used.tokens || 0) + '/' + k.total_limit.tokens + ' tok' : '') +
      (k.total_limit?.credits ? ' · 积分 ' + fmtCredits(used.credits || 0) + '/' + fmtCredits(k.total_limit.credits) : '');
    // 到期列：已过期是徽标（HTML 片段），未过期是相对时间（纯文本，需转义）。
    const expired = !!k.expires_at && k.expired;
    const expiry = !k.expires_at ? '<span style="color:var(--ink-3)">长期有效</span>'
      : (expired ? '<span class="tag bad">已过期</span>' : '<span style="color:var(--ink-3)">' + esc(ago(k.expires_at)) + '</span>');
    return '<tr class="' + (k.enabled ? '' : 'off') + '">' +
      '<td class="mark" aria-hidden="true"><i></i></td>' +
      '<td class="who"><div class="nm">' + esc(k.name) + '</div><div class="id">' + esc(k.id) + '</div></td>' +
      '<td><span class="keyval' + (shown ? '' : ' masked') + '">' + esc(shown ? k.value : maskKey(k.value)) + '</span></td>' +
      '<td>' + (k.enabled ? (k.expired ? '<span class="tag bad">已过期</span>' : '<span class="tag ok">启用</span>') : '<span class="tag mute">已停用</span>') +
        '<div class="id">' + esc(policy || '无额外限制') + '</div></td>' +
      '<td title="' + esc(usageText) + '">' + esc(usageText) + '</td>' +
      '<td>' + expiry + '</td>' +
      '<td class="acts">' +
        '<button class="xs ghost" data-a="reveal" data-id="' + esc(k.id) + '">' + (shown ? '隐藏' : '显示') + '</button>' +
        '<button class="xs ghost" data-a="copy" data-id="' + esc(k.id) + '">复制</button>' +
        '<button class="xs ghost" data-a="edit" data-id="' + esc(k.id) + '">策略</button>' +
        '<button class="xs ghost" data-a="regenerate" data-id="' + esc(k.id) + '">重置</button>' +
        '<button class="xs ghost" data-a="toggle" data-id="' + esc(k.id) + '">' + (k.enabled ? '停用' : '启用') + '</button>' +
        '<button class="xs ghost danger" data-a="remove" data-id="' + esc(k.id) + '">删除</button>' +
      '</td></tr>';
  }).join('') : '<tr><td colspan="7"><div class="empty"><div class="big">还没有托管密钥</div>' +
    '点上方「新建密钥」，把生成的密钥填到客户端的 api_key（OpenAI SDK / CLI）即可调用</div></td></tr>';
}
function keyByID(id) { return (keysData.keys || []).find(k => k.id === id); }
$('keysBody').addEventListener('click', async ev => {
  const b = ev.target.closest('button[data-a]');
  if (!b) return;
  const id = b.dataset.id, a = b.dataset.a, k = keyByID(id);
  if (!k) return;
  if (a === 'reveal') {
    if (revealedKeys.has(id)) revealedKeys.delete(id); else revealedKeys.add(id);
    renderKeys(keysData);
    return;
  }
  if (a === 'copy') {
    try { await copyText(k.value); toast('密钥已复制', 'ok'); }
    catch (e) { toast('复制失败，请点「显示」后手动选择', 'err'); }
    return;
  }
  if (a === 'edit') {
    openKeyEditor(k);
    return;
  }
  if (a === 'regenerate') {
    if (!(await ask('重置后旧密钥立即失效，新的完整密钥只会在本次列表中展开。确认继续？', '重置'))) return;
    b.disabled = true;
    try {
      const result = await api('keys/' + encodeURIComponent(id) + '/regenerate', { method: 'POST' });
      revealedKeys.add(id);
      try { await copyText(result.key.value); } catch (e) { /* 列表仍可手动复制 */ }
      toast('密钥已重置', 'ok');
    } catch (e) { toast(e.message, 'err'); }
    finally { b.disabled = false; loadKeys(); }
    return;
  }
  if (a === 'toggle') {
    b.disabled = true;
    try {
      await api('keys/' + encodeURIComponent(id) + '/update', {
        method: 'POST', body: JSON.stringify({ name: k.name, enabled: !k.enabled }),
      });
      toast(k.enabled ? '已停用（该密钥立即失效）' : '已启用', 'ok');
    } catch (e) { toast(e.message, 'err'); }
    finally { b.disabled = false; loadKeys(); }
    return;
  }
  if (a === 'remove') {
    if (!(await ask('删除后该密钥立即失效且不可恢复。确认删除「' + k.name + '」？', '删除'))) return;
    b.disabled = true;
    try {
      await api('keys/' + encodeURIComponent(id) + '/remove', { method: 'POST' });
      revealedKeys.delete(id);
      toast('已删除', 'ok');
    } catch (e) { toast(e.message, 'err'); }
    finally { b.disabled = false; loadKeys(); }
  }
});
if ($('btnKeysReload')) $('btnKeysReload').onclick = loadKeys;

/* 新建密钥走弹窗：先填名称再生成。避免「误点一下就直接产出一枚
   『未命名』密钥」——密钥是发给客户端的凭证，名称是日后辨认与撤销的唯一线索。 */
function openKeyNew() {
  $('keyNewName').value = '';
  $('keyNewErr').hidden = true;
  $('keyNewVeil').classList.add('on');
  setTimeout(() => $('keyNewName').focus(), 60);
}
function closeKeyNew() { $('keyNewVeil').classList.remove('on'); }
async function submitKeyNew() {
  const name = ($('keyNewName').value || '').trim();
  if (!name) {
    $('keyNewErr').hidden = false;
    $('keyNewErr').textContent = '请先输入名称（用于日后辨认与撤销）';
    $('keyNewName').focus();
    return;
  }
  const b = $('btnKeyNewOk');
  b.disabled = true; b.textContent = '创建中…';
  try {
    const r = await api('keys', { method: 'POST', body: JSON.stringify({ name }) });
    revealedKeys.add(r.key.id); // 新建即展开：列表里可直接核对 / 手动复制
    closeKeyNew();
    let copied = false;
    try { await copyText(r.key.value); copied = true; }
    catch (e) { /* 剪贴板不可用（非 HTTPS 等）：列表已展开，手动选择复制 */ }
    toast(copied ? '密钥「' + name + '」已创建并复制到剪贴板' : '密钥「' + name + '」已创建（点「显示」查看完整值）', 'ok');
    loadKeys();
  } catch (e) {
    $('keyNewErr').hidden = false;
    $('keyNewErr').textContent = e.message;
  } finally { b.disabled = false; b.textContent = '创建'; }
}
if ($('btnKeyCreate')) $('btnKeyCreate').onclick = openKeyNew;
if ($('btnKeyNewCancel')) $('btnKeyNewCancel').onclick = closeKeyNew;
if ($('btnKeyNewOk')) $('btnKeyNewOk').onclick = submitKeyNew;
if ($('keyNewName')) $('keyNewName').addEventListener('keydown', e => {
  if (e.key === 'Enter') submitKeyNew();
  if (e.key === 'Escape') closeKeyNew();
});

/* ── API 密钥策略编辑 ─────────────────────────────────────────────── */
function groupIDList(text) {
  const groups = (overviewData && overviewData.groups) || [];
  return routeNames(text).map(name =>
    groups.find(group => group.name.toLowerCase() === name.toLowerCase() || group.id === name)?.id
  ).filter(Boolean);
}
function populateGroupPicker() {
  const select = $('keGroupsPick');
  const groups = (overviewData && overviewData.groups) || [];
  select.innerHTML = groups.map(group =>
    '<option value="' + esc(group.id) + '">' + esc(group.name) + '</option>').join('');
}
function keyEditorInput() {
  const number = id => Number($(id).value || 0);
  return {
    name: $('keName').value.trim(),
    note: $('keNote').value.trim(),
    enabled: $('keEnabled').checked,
    expires_at: $('keExpires').value ? new Date($('keExpires').value).toISOString() : null,
    daily_limit: { requests: number('keDailyReq'), tokens: number('keDailyTok'), credits: number('keDailyCred') },
    total_limit: { requests: number('keTotalReq'), tokens: number('keTotalTok'), credits: number('keTotalCred') },
    models: routeNames($('keModels').value),
    groups: [...$('keGroupsPick').selectedOptions].map(o => o.value),
    allowed_targets: routeNames($('keTargets').value),
    default_target: $('keDefaultTarget').value,
  };
}
function openKeyEditor(key) {
  $('keID').value = key.id;
  $('keName').value = key.name || '';
  $('keNote').value = key.note || '';
  $('keEnabled').checked = !!key.enabled;
  $('keExpires').value = key.expires_at ? new Date(key.expires_at).toISOString().slice(0, 16) : '';
  const limits = [['DailyReq', 'daily_limit', 'requests'], ['DailyTok', 'daily_limit', 'tokens'],
    ['DailyCred', 'daily_limit', 'credits'], ['TotalReq', 'total_limit', 'requests'],
    ['TotalTok', 'total_limit', 'tokens'], ['TotalCred', 'total_limit', 'credits']];
  for (const [id, scope, field] of limits) $(('ke' + id)).value = (key[scope] && key[scope][field]) || '';
  $('keModels').value = (key.models || []).join(', ');
  $('keTargets').value = (key.allowed_targets || []).join(', ');
  $('keDefaultTarget').value = key.default_target || '';
  populateGroupPicker();
  $('keGroupsPick').selectedOptions.forEach(option => option.selected = false);
  const selected = key.groups || [];
  [...$('keGroupsPick').options].forEach(option => option.selected = selected.includes(option.value));
  $('keyEditErr').hidden = true;
  $('keyEditVeil').classList.add('on');
}
function closeKeyEditor() { $('keyEditVeil').classList.remove('on'); }
$('keyEditCancel').onclick = closeKeyEditor;
$('keyEditSave').onclick = async () => {
  const input = keyEditorInput();
  if (!input.name) {
    $('keyEditErr').hidden = false;
    $('keyEditErr').textContent = '请填写密钥名称';
    return;
  }
  const button = $('keyEditSave');
  button.disabled = true;
  try {
    await api('keys/' + encodeURIComponent($('keID').value) + '/update', {
      method: 'POST', body: JSON.stringify(input),
    });
    toast('密钥策略已保存', 'ok');
    closeKeyEditor();
    await loadKeys();
  } catch (e) {
    $('keyEditErr').hidden = false;
    $('keyEditErr').textContent = e.message;
  } finally { button.disabled = false; }
};

/* ── 积分构成 ─────────────────────────────────────────────────────── */
/* 一个账号的余额是若干积分包之和。包按来源命名（「国内运营裂变包」「拉新权益包」
   「个人体验版」…），面额从 6 到 1500 不等，且**按次发放**。所以两个任务完成度
   完全一致的账号，余额可能差上千——差别只在包里。这里把逐包明细摊开，并给每个
   包名一个稳定配色，跨账号对比时同色即同类。 */

const PK_COLORS = ['#4f8cff', '#25b08b', '#e8a33d', '#c96bd6', '#e2607a',
                   '#5aa9e6', '#8fbf3f', '#b58b5a', '#7d8fa8', '#d4785c'];

function pkColor(i) { return PK_COLORS[i % PK_COLORS.length]; }

/* pkBySource 把包按名称归并，得到「来源 → 面额/余额/个数」。这是对比的关键视图：
   两个号的差异一定体现在某几个来源的面额上。 */
function pkBySource(packs) {
  const m = new Map();
  for (const p of packs) {
    // 分组键用 code + name，而不是只 name：上游给「首登赠送」和普通活动包用了
    // **同一个 PackageName 和同一个 PackageCode**，只按 name 会把两类混成一类，
    // 那正是当初「两个号为何差 1500」看不出来的原因。这里至少把 code 带进键里，
    // 并在卡片上显示最早的发放时间。
    const k = (p.package_code || '') + '|' + (p.name || '(未命名)');
    const e = m.get(k) || {
      key: k, name: p.name || '(未命名)', code: p.package_code || '',
      n: 0, remain: 0, size: 0, used: 0, minEnd: '', minCreated: '',
    };
    e.n += 1;
    e.remain += Number(p.remain || 0);
    e.size += Number(p.size || 0);
    e.used += Number(p.used || 0);
    const t = (p.end_time || '').slice(0, 10);
    if (t && (!e.minEnd || t < e.minEnd)) e.minEnd = t;
    const c = (p.created_at || '').slice(0, 10);
    if (c && (!e.minCreated || c < e.minCreated)) e.minCreated = c;
    m.set(k, e);
  }
  return [...m.values()].sort((a, b) => b.size - a.size);
}

let pkData = { accounts: [] };
const pkOpen = new Set();  // 展开的来源组：uid|groupKey
let pkTableUid = '';       // 包明细表筛选：'' = 全部账号
let pkColorMap = new Map(); // 来源键 → 颜色（renderPackages 重建；卡片与明细表共用）
function pkColorOf(k) { return pkColorMap.get(k) || pkColor(0); }

// pkDaysLeft 包到期剩余天数（无法解析 → null）。end_time 形如
// "2026-10-18 08:55:20"（空格分隔），先换 T 再喂 Date——否则部分浏览器（Safari）
// 直接解析返回 NaN。
function pkDaysLeft(end) {
  if (!end) return null;
  const t = new Date(String(end).replace(' ', 'T')).getTime();
  if (isNaN(t)) return null;
  return Math.max(0, Math.ceil((t - Date.now()) / 86400000));
}

// pkSub 包的来源短标（sub_product_code / package_code 去掉冗长前缀）。
function pkSub(p) {
  return (p.sub_product_code || '').replace(/^sp_tcaca_codebuddyide_?/, '') ||
         (p.package_code || '').replace(/^TCACA_/, '');
}

function renderPackages(d) {
  const list = (d.accounts || []);
  pkData = d;
  if (!list.length) {
    $('pkSummary').innerHTML = '<div class="empty">没有账号</div>';
    $('pkExpiry').innerHTML = '<div class="empty">没有账号</div>';
    $('pkTableBody').innerHTML = '<tr><td colspan="8"><div class="empty">没有账号</div></td></tr>';
    $('pkAcct').innerHTML = '<option value="">全部账号</option>';
    return;
  }

  // 来源键 → 稳定色号：按全部账号里该来源的总面额降序分配，跨账号同色即同类。
  const szByKey = new Map();
  for (const a of list) for (const s of pkBySource(a.packages || [])) {
    szByKey.set(s.key, (szByKey.get(s.key) || 0) + Number(s.size || 0));
  }
  const names = [...szByKey.keys()].sort((x, y) => szByKey.get(y) - szByKey.get(x));
  pkColorMap = new Map(names.map((k, i) => [k, pkColor(i)]));

  renderPkCards(list);
  renderPkExpiry(list);
  renderPkTable();
  $('pkNote').textContent = list.length + ' 个账号 · 实时查询上游';
}

/* 账号卡片：来源分组（色点 + 名称 + 个数 + 剩余/总额 + 进度条），点击组展开逐包
   明细（名称 / 剩余 / 额度 / 到期时间，参照官方客户端的配额查询卡片）；
   点卡片标题行则在下方「包明细」表筛选该账号。 */
function renderPkCards(list) {
  $('pkSummary').innerHTML = list.map(a => {
    if (a.error) {
      return '<div class="pk-card"><div class="who"><span class="nm">' +
        esc(a.nickname || a.uid.slice(0, 8)) + '</span>' +
        '<span class="realm">' + esc(a.realm || '') + '</span></div>' +
        '<div class="err">查询失败：' + esc(a.error) + '</div></div>';
    }
    const srcs = pkBySource(a.packages || []);
    const groups = srcs.map(s => {
      const open = pkOpen.has(a.uid + '|' + s.key);
      const pct = Math.min(100, Number(s.remain || 0) / Math.max(1, Number(s.size || 0)) * 100);
      // 进度条语义对齐用量明细卡：剩余充足绿、偏低黄、见底红。
      const barCls = pct >= 50 ? '' : (pct >= 20 ? ' class="warn"' : ' class="bad"');
      const items = open ? (a.packages || [])
        .filter(p => ((p.package_code || '') + '|' + (p.name || '(未命名)')) === s.key)
        .map(p => {
          const dl = pkDaysLeft(p.end_time);
          const dlTxt = dl == null ? '' : '（' + dl + ' 天）';
          return '<div class="pk-item">' +
            '<span class="nm" title="' + esc(p.name || '') +
            (pkSub(p) ? ' · ' + esc(pkSub(p)) : '') + '">' + esc(p.name || '(未命名)') + '</span>' +
            '<span class="rv">' + fmtInt(p.remain) + '<span class="of"> / ' + fmtInt(p.size) + '</span></span>' +
            '<span class="exp">' + esc((p.end_time || '').slice(0, 16).replace('T', ' ') || '—') + dlTxt + '</span></div>';
        }).join('') : '';
      return '<div class="pk-grp" data-uid="' + esc(a.uid) + '" data-key="' + esc(s.key) +
        '" title="点击' + (open ? '收起' : '展开') + '该来源的逐包明细">' +
        '<div class="hd"><i style="background:' + pkColorOf(s.key) + '"></i>' +
        '<span class="nm">' + esc(s.name.replace(/^CodeBuddy/, '')) + '</span>' +
        '<span class="cnt">(' + s.n + ')</span>' +
        '<span class="rv">' + fmtInt(s.remain) + '<span class="of"> / ' + fmtInt(s.size) + '</span></span></div>' +
        '<div class="pbar"><i' + barCls + ' style="width:' + pct.toFixed(1) + '%"></i></div>' +
        (open ? '<div class="items">' + items + '</div>' : '') +
        '</div>';
    }).join('');
    return '<div class="pk-card" data-uid="' + esc(a.uid) + '">' +
      '<div class="who" title="点击在下方「包明细」中只看该账号"><span class="nm">' +
      esc(a.nickname || a.uid.slice(0, 8)) + '</span>' +
      '<span class="realm">' + esc(a.realm || '') + '</span></div>' +
      '<div class="big">' + fmtTok(a.remain) + '</div>' +
      '<div class="sub">共 ' + fmtTok(a.size) + ' · ' + (a.packages || []).length + ' 个包</div>' +
      groups +
      '</div>';
  }).join('');
}

/* 到期分布：横向分段柱状图（每段 = 一个包）。行 = 剩余天数（≤30 天逐天一行，
   更长的并入「30+ 天」，最快到期的排最上面）；灰色轨道代表本行额度总量，
   绿段 = 各包剩余 / 本行额度（额度未动即占满，消耗越多灰缺口越大），
   右侧为当天到期的可用积分合计。 */
function renderPkExpiry(list) {
  const byDay = new Map();
  let noEnd = 0, noEndRemain = 0, beyond = false;
  for (const a of list) {
    if (a.error) continue;
    for (const p of (a.packages || [])) {
      // 已用完的包不参与分布：这张图回答的是"还能用的积分什么时候过期"，
      // 剩余 0 的包只会留下值为 0 的空行。
      const r = Number(p.remain || 0);
      if (r <= 0) continue;
      const dl = pkDaysLeft(p.end_time);
      if (dl == null) { noEnd++; noEndRemain += r; continue; }
      if (dl > 30) beyond = true;
      const day = Math.min(dl, 30);
      const arr = byDay.get(day) || [];
      arr.push({ a, p });
      byDay.set(day, arr);
    }
  }
  const days = [...byDay.keys()].sort((x, y) => x - y);
  let html = days.map(day => {
    const items = byDay.get(day);
    const total = items.reduce((s, e) => s + Number(e.p.remain || 0), 0);
    // 填充基准 = **本行**的额度总量：绿段 = 各包剩余 / 本行额度。
    // 额度未动 → 绿段占满整条轨道；消耗越多，灰色缺口越大（行与行之间不做全局归一）。
    const totalSize = Math.max(1, items.reduce((s, e) => s + Number(e.p.size || 0), 0));
    const segs = items.map(e => {
      const r = Number(e.p.remain || 0);
      // 极小值也留最小可见宽度（否则小额包在轨道上完全看不见）。
      const w = Math.max(0.6, r / totalSize * 100);
      const who = e.a.nickname || e.a.uid.slice(0, 8);
      const dl = pkDaysLeft(e.p.end_time);
      // 悬停信息放 data-*（自定义悬浮卡消费），不再用原生 title。
      return '<i style="width:' + w.toFixed(2) + '%"' +
        ' data-who="' + esc(who) + '" data-realm="' + esc(e.a.realm || '') + '"' +
        ' data-name="' + esc(e.p.name || '(未命名)') + '"' +
        ' data-remain="' + r + '" data-size="' + Number(e.p.size || 0) + '" data-used="' + Number(e.p.used || 0) + '"' +
        ' data-end="' + esc(e.p.end_time || '') + '" data-days="' + (dl == null ? -1 : dl) + '"></i>';
    }).join('');
    const lbl = (day === 30 && beyond) ? '30+ 天' : day + ' 天';
    return '<div class="pkx-row"><span class="lbl">' + lbl + '</span>' +
      '<span class="bar">' + segs + '</span>' +
      '<span class="val">' + fmtInt(total) + '</span></div>';
  }).join('');
  if (noEnd) {
    html += '<div class="pkx-row"><span class="lbl">无到期</span><span class="bar"></span>' +
      '<span class="val">' + fmtInt(noEndRemain) + '</span></div>';
  }
  if (!html) html = '<div class="empty">没有可用积分（包已用完，或查询不到到期时间）</div>';
  $('pkExpiry').innerHTML = html;
  // 悬停卡：innerHTML 会把它清掉，每次渲染后懒重建。
  if (!$('pkExpiry').querySelector('.pk-tip')) {
    const t = document.createElement('div');
    t.className = 'pk-tip';
    $('pkExpiry').appendChild(t);
  }
}

/* 到期分布悬停卡：事件委托绑在 #pkExpiry 容器（静态元素，段行重渲染不受影响）。
   跟随鼠标，靠近右/下边缘时翻转到不溢出的一侧；到期临近色与明细表同口径
   （≤3 天红、≤7 天黄）。 */
if ($('pkExpiry')) {
  const host = $('pkExpiry');
  let tip = null, cur = null;
  const ensureTip = () => {
    if (!tip || !host.contains(tip)) {
      tip = host.querySelector('.pk-tip');
      if (!tip) { tip = document.createElement('div'); tip.className = 'pk-tip'; host.appendChild(tip); }
    }
    return tip;
  };
  const moveTip = ev => {
    if (!tip || !tip.classList.contains('on')) return;
    const pad = 14;
    let x = ev.clientX + pad, y = ev.clientY + pad;
    const w = tip.offsetWidth || 240, h = tip.offsetHeight || 130;
    if (x + w > innerWidth - 8) x = ev.clientX - w - pad;
    if (y + h > innerHeight - 8) y = ev.clientY - h - pad;
    tip.style.left = x + 'px';
    tip.style.top = y + 'px';
  };
  const hide = () => { cur = null; if (tip) tip.classList.remove('on'); };
  host.addEventListener('mouseover', ev => {
    const seg = ev.target.closest('.pkx-row .bar i');
    if (!seg) return;
    cur = seg;
    const d = seg.dataset;
    const t = ensureTip();
    const dl = Number(d.days) || 0;
    const size = Number(d.size || 0);
    const pct = size > 0 ? Math.min(100, Number(d.remain || 0) / size * 100) : 0;
    const dcol = dl <= 3 ? 'var(--bad)' : (dl <= 7 ? 'var(--warn)' : 'var(--ok)');
    t.innerHTML =
      '<div class="nm">' + esc(d.name || '(未命名)') + '</div>' +
      '<div class="t">' + esc(d.who) + (d.realm ? ' · ' + esc(d.realm) : '') + '</div>' +
      '<div class="r">剩余 / 额度<b>' + fmtInt(d.remain) + ' / ' + fmtInt(size) + '</b></div>' +
      '<div class="r">已用<b>' + fmtInt(d.used) + '</b></div>' +
      '<div class="r">到期（' + dl + ' 天）<b>' + esc((d.end || '').slice(0, 16).replace('T', ' ')) + '</b></div>' +
      '<div class="pbar"><i style="width:' + pct.toFixed(1) + '%;background:' + dcol + '"></i></div>';
    t.classList.add('on');
    moveTip(ev);
  });
  host.addEventListener('mousemove', ev => {
    if (cur && ev.target.closest('.pkx-row .bar i') === cur) moveTip(ev);
  });
  host.addEventListener('mouseout', ev => {
    if (ev.target.closest && ev.target.closest('.pkx-row .bar i')) hide();
  });
}

/* 包明细：专门的逐包列表，**按需加载**——默认不渲染任何行（选中账号或点
   账号卡片标题后才显示）；「全部账号」视图按到期升序（最快作废的最上面），
   单账号视图按面额降序（对齐「这个号手里有哪些大额包」的查看习惯）。 */
const PK_ALL = '__all__'; // 包明细「全部账号」哨兵（与空值「未选择」区分）

function renderPkTable() {
  const list = (pkData.accounts || []).filter(a => !a.error);
  const sel = $('pkAcct');
  // 账号筛选下拉：仅在账号集合变化时重建（保留当前选中，刷新不打断阅读）。
  // 默认不选（value=''）→ 表格不渲染任何行：包明细按需加载，不一次性摊开全部。
  if (sel.options.length !== list.length + 2) {
    sel.innerHTML = '<option value="">选择账号…</option>' +
      '<option value="' + PK_ALL + '">全部账号</option>' + list.map(a =>
        '<option value="' + esc(a.uid) + '">' +
        esc(a.nickname || a.uid.slice(0, 8)) + ' · ' + esc(a.realm || '') + '</option>').join('');
  }
  if (pkTableUid && pkTableUid !== PK_ALL && !list.some(a => a.uid === pkTableUid)) pkTableUid = '';
  sel.value = pkTableUid;
  if (sel._sync) sel._sync(); // 程序化赋值后同步自定义下拉的按钮文本/选中态

  const tb = $('pkTableBody');
  if (!pkTableUid) {
    tb.innerHTML = '<tr><td colspan="8"><div class="empty"><div class="big">选择账号查看包明细</div>' +
      '在上方下拉选择账号（或点「账号对比」卡片的标题行）；选「全部账号」则一次列出所有包</div></td></tr>';
    $('pkTableNote').textContent = '未选择账号';
    return;
  }

  const rows = [];
  for (const a of list) {
    if (pkTableUid !== PK_ALL && a.uid !== pkTableUid) continue;
    for (const p of (a.packages || [])) rows.push({ a, p });
  }
  const single = pkTableUid !== PK_ALL;
  if (single) rows.sort((x, y) => Number(y.p.size || 0) - Number(x.p.size || 0));
  else rows.sort((x, y) => {
    const dx = pkDaysLeft(x.p.end_time), dy = pkDaysLeft(y.p.end_time);
    return (dx == null ? 99999 : dx) - (dy == null ? 99999 : dy);
  });

  tb.innerHTML = rows.length ? rows.map(r => {
    const p = r.p, a = r.a;
    const k = (p.package_code || '') + '|' + (p.name || '(未命名)');
    const sub = pkSub(p);
    const dl = pkDaysLeft(p.end_time);
    // 到期临近提示：≤3 天红、≤7 天黄。
    const dlStyle = dl == null ? '' : (dl <= 3 ? ' style="color:var(--bad)"' : (dl <= 7 ? ' style="color:var(--warn)"' : ''));
    const dlTxt = dl == null ? '' : '<span class="cch-p">（' + dl + ' 天）</span>';
    return '<tr' + (Number(p.remain || 0) <= 0 ? ' class="off"' : '') + '>' +
      '<td class="mark" aria-hidden="true"><i style="background:' + pkColorOf(k) + '"></i></td>' +
      '<td>' + esc(a.nickname || a.uid.slice(0, 8)) +
        '<div class="note">' + esc(a.realm || '') + '</div></td>' +
      '<td>' + esc(p.name || '(未命名)') +
        (sub ? '<div class="note">' + esc(sub) + '</div>' : '') + '</td>' +
      '<td class="num">' + fmtInt(p.size) + '</td>' +
      '<td class="num">' + fmtInt(p.remain) + '</td>' +
      '<td class="num">' + fmtInt(p.used) + '</td>' +
      '<td class="num">' + esc((p.created_at || '').slice(0, 16).replace('T', ' ') || '—') + '</td>' +
      '<td class="num"' + dlStyle + '>' + esc((p.end_time || '').slice(0, 10) || '—') + dlTxt + '</td>' +
      '</tr>';
  }).join('') : '<tr><td colspan="8"><div class="empty">没有积分包</div></td></tr>';

  const acct = single ? list.find(a => a.uid === pkTableUid) : null;
  $('pkTableNote').textContent = acct
    ? (acct.nickname || acct.uid.slice(0, 8)) + ' · 剩余 ' + fmtTok(acct.remain) +
      ' / 总额 ' + fmtTok(acct.size) + ' · ' + rows.length + ' 个包（按面额降序）'
    : '全部账号 · ' + rows.length + ' 个包（按到期升序）';
}

async function loadPackages() {
  $('pkSummary').innerHTML = '<div class="empty">查询中…（逐账号向上游实时查询）</div>';
  $('pkExpiry').innerHTML = '';
  $('pkTableBody').innerHTML = '';
  try {
    const d = await api('packages', { key: 'view:packages' });
    renderPackages(d);
    if (d.__notModified && pkData) return;
  } catch (e) {
    if (isAbort(e)) return;
    $('pkSummary').innerHTML = '<div class="empty">读取失败：' + esc(e.message) + '</div>';
  }
}

// 卡片交互：点来源组标题展开/收起逐包明细；点卡片标题筛选明细表。
$('pkSummary').addEventListener('click', ev => {
  if (ev.target.closest('.pk-item')) return; // 展开区内的点击不折叠
  const grp = ev.target.closest('.pk-grp');
  if (grp) {
    const k = grp.dataset.uid + '|' + grp.dataset.key;
    if (pkOpen.has(k)) pkOpen.delete(k); else pkOpen.add(k);
    renderPackages(pkData);
    return;
  }
  const who = ev.target.closest('.pk-card .who');
  if (who) {
    const uid = who.closest('.pk-card').dataset.uid;
    if (!uid) return;
    pkTableUid = uid;
    renderPkTable();
    const box = $('pkTableBox');
    if (box) box.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }
});
if ($('pkAcct')) $('pkAcct').onchange = () => { pkTableUid = $('pkAcct').value || ''; renderPkTable(); };

if ($('btnPk')) $('btnPk').onclick = loadPackages;

/* ── 命令面板（Ctrl/⌘+K 或 /）───────────────────────────────────────
   一次性入口：跳视图、搜账号、触发常用动作。键盘全程可达（↑↓ 选择、Enter 执行、
   Esc 关闭）。结果按"视图 → 账号 → 操作"分组，最多 30 条，避免长列表拖慢渲染。 */
const CMD_VIEWS = [
  ['accounts', '账号池', 'i-accounts'], ['usage', '用量分析', 'i-usage'],
  ['calls', '调用记录', 'i-calls'], ['packages', '积分构成', 'i-packages'],
  ['taskscenter', '任务中心', 'i-taskscenter'], ['models', '模型与档位', 'i-models'],
  ['keys', '密钥管理', 'i-keys'], ['config', '系统配置', 'i-config'], ['logs', '运行日志', 'i-logs'],
];
const CMD_ACTIONS = [
  { t: '添加账号', s: '登录或导入', run: () => openAdd() },
  { t: '刷新全部余额', s: '从上游拉取', run: () => $('btnRefresh').click() },
  { t: '切换明暗主题', s: '外观', run: () => $('btnTheme').click() },
  { t: '全部签到', s: '批量操作', run: () => $('btnCheckinAll').click() },
  { t: '全部保活', s: '批量操作', run: () => $('btnKeepaliveAll').click() },
];
let cmdItems = [], cmdIndex = 0, cmdOpen = false;
function cmdRender(q) {
  const list = $('cmdList');
  const query = (q || '').trim().toLowerCase();
  const hit = s => !query || String(s).toLowerCase().includes(query);
  const items = [];
  for (const [id, name, icon] of CMD_VIEWS) {
    if (hit(name) || hit(id)) items.push({ g: '视图', t: name, s: '', icon, run: () => go(id) });
  }
  for (const a of ((overviewData && overviewData.accounts) || [])) {
    const nm = (a.nickname || '').trim() || '未命名';
    if (hit(nm) || hit(a.uid)) {
      items.push({
        g: '账号', t: nm, s: a.uid.slice(0, 12), icon: 'i-accounts',
        run: () => { go('accounts'); $('accountSearch').value = nm; filterAccounts('all'); },
      });
    }
    if (items.length > 30) break;
  }
  for (const act of CMD_ACTIONS) {
    if (hit(act.t) || hit(act.s)) items.push({ g: '操作', t: act.t, s: act.s, icon: 'i-arrow', run: act.run });
  }
  cmdItems = items.slice(0, 30);
  cmdIndex = 0;
  if (!cmdItems.length) {
    list.innerHTML = '<div class="cmd-empty">没有匹配的结果</div>';
    return;
  }
  let html = '', lastG = '';
  cmdItems.forEach((it, i) => {
    if (it.g !== lastG) { lastG = it.g; html += '<div class="cmd-grp">' + esc(it.g) + '</div>'; }
    html += '<div class="cmd-it' + (i === cmdIndex ? ' on' : '') + '" role="option" data-i="' + i + '">' +
      '<svg class="glyph" aria-hidden="true" viewBox="0 0 24 24"><use href="#' + it.icon + '"/></svg>' +
      '<span class="t">' + esc(it.t) + '</span>' +
      (it.s ? '<span class="s">' + esc(it.s) + '</span>' : '') + '</div>';
  });
  list.innerHTML = html;
}
function cmdSync() {
  document.querySelectorAll('#cmdList .cmd-it').forEach((el, i) => el.classList.toggle('on', i === cmdIndex));
  const cur = document.querySelector('#cmdList .cmd-it.on');
  if (cur && cur.scrollIntoView) cur.scrollIntoView({ block: 'nearest' });
}
function cmdShow() {
  if (cmdOpen) return;
  cmdOpen = true;
  $('cmdVeil').classList.add('on');
  $('cmdInput').value = '';
  cmdRender('');
  setTimeout(() => $('cmdInput').focus(), 30);
}
function cmdHide() {
  if (!cmdOpen) return;
  cmdOpen = false;
  $('cmdVeil').classList.remove('on');
}
function cmdRun(i) {
  const it = cmdItems[i];
  cmdHide();
  if (it && it.run) it.run();
}
if ($('cmdVeil')) {
  $('cmdInput').addEventListener('input', () => cmdRender($('cmdInput').value));
  $('cmdInput').addEventListener('keydown', ev => {
    if (ev.key === 'ArrowDown') { ev.preventDefault(); cmdIndex = Math.min(cmdItems.length - 1, cmdIndex + 1); cmdSync(); }
    else if (ev.key === 'ArrowUp') { ev.preventDefault(); cmdIndex = Math.max(0, cmdIndex - 1); cmdSync(); }
    else if (ev.key === 'Enter') { ev.preventDefault(); cmdRun(cmdIndex); }
    else if (ev.key === 'Escape') { ev.preventDefault(); cmdHide(); }
  });
  $('cmdList').addEventListener('click', ev => {
    const el = ev.target.closest('.cmd-it');
    if (el) cmdRun(Number(el.dataset.i));
  });
  $('cmdVeil').addEventListener('click', ev => { if (ev.target === $('cmdVeil')) cmdHide(); });
  document.addEventListener('keydown', ev => {
    // 单键快捷键：焦点在"能打字"的元素里时不拦截，避免影响正常输入。
    // 用 activeElement 判定——合成事件里 ev.target 可能是 document，不可靠。
    const ae = document.activeElement;
    const tag = (ae && ae.tagName) || '';
    // SELECT 也算：原生下拉里敲字母是"按首字母找选项"，不能让快捷键抢走。
    const isTextInput = tag === 'TEXTAREA' || tag === 'SELECT' ||
      (tag === 'INPUT' && !/^(checkbox|radio|button|submit|reset|range|file)$/.test(ae.type || ''));
    const typing = !!ae && (ae.isContentEditable || isTextInput);
    const mod = ev.ctrlKey || ev.metaKey;
    if (mod && (ev.key === 'k' || ev.key === 'K')) { ev.preventDefault(); cmdOpen ? cmdHide() : cmdShow(); return; }
    // 单键快捷键：输入框聚焦时不拦截，避免影响正常打字。
    if (typing || mod || ev.altKey || $('keyVeil').classList.contains('on')) return;
    if (ev.key === '/') { ev.preventDefault(); cmdShow(); }
    else if (ev.key === 'n' || ev.key === 'N') { ev.preventDefault(); openAdd(); }
    else if (ev.key === 'r' || ev.key === 'R') { ev.preventDefault(); $('btnRefresh').click(); }
    else if (ev.key === 't' || ev.key === 'T') { ev.preventDefault(); $('btnTheme').click(); }
    else if (ev.key >= '1' && ev.key <= '9') {
      const v = CMD_VIEWS[Number(ev.key) - 1];
      if (v) { ev.preventDefault(); go(v[0]); }
    }
  });
}
// 先注册各视图的控件，再处理直接打开的带锚点链接。
function viewFromHash() {
  const id = location.hash.slice(1);
  return Object.hasOwn(TITLES, id) ? id : 'accounts';
}
addEventListener('hashchange', () => go(viewFromHash()));
go(viewFromHash());
start();
