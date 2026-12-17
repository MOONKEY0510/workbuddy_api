// 性能度量：统计轮询周期内的网络请求数、响应体积、DOM 重建量与重绘耗时。
// 用法：node .codex-preview/perf.cjs [hash]
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7864/panel/';
const hash = process.argv[2] || '#accounts';
const port = 9900 + Math.floor(Math.random() * 300);
const profile = path.join(os.tmpdir(), 'codex-perf-' + process.pid);
const chrome = spawn(CHROME, ['--headless=new', '--disable-gpu', '--no-first-run',
  '--remote-debugging-port=' + port, '--user-data-dir=' + profile, 'about:blank'], { stdio: 'ignore' });
const sleep = ms => new Promise(r => setTimeout(r, ms));

async function getWsUrl() {
  for (let i = 0; i < 60; i++) {
    try {
      const list = await (await fetch('http://127.0.0.1:' + port + '/json/list')).json();
      const page = list.find(t => t.type === 'page');
      if (page) return page.webSocketDebuggerUrl;
    } catch (e) { /* 等待 */ }
    await sleep(250);
  }
  throw new Error('chrome did not start');
}

(async () => {
  const ws = new WebSocket(await getWsUrl());
  let id = 0; const pending = new Map(); const events = [];
  ws.onmessage = ev => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) { const p = pending.get(m.id); pending.delete(m.id); m.error ? p.rej(new Error(m.error.message)) : p.res(m.result); }
    else if (m.method) events.push(m);
  };
  await new Promise(r => ws.onopen = r);
  const send = (method, params = {}) => new Promise((res, rej) => { const mid = ++id; pending.set(mid, { res, rej }); ws.send(JSON.stringify({ id: mid, method, params })); });

  await send('Page.enable'); await send('Network.enable'); await send('Runtime.enable');
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
  await send('Page.navigate', { url: BASE + hash });
  if (process.env.PANEL_KEY) {
    await send('Runtime.evaluate', { expression: `localStorage.setItem('wb2api.key', ${JSON.stringify(process.env.PANEL_KEY)})` });
    await send('Page.navigate', { url: BASE + hash });
  }
  await sleep(2500);

  // 注入度量：包裹 tbody 的 innerHTML 写入，统计重建次数与耗时。
  await send('Runtime.evaluate', { expression: `
    window.__perf = { innerHTMLWrites: 0, innerHTMLMs: 0, rows: 0 };
    const desc = Object.getOwnPropertyDescriptor(Element.prototype, 'innerHTML');
    Object.defineProperty(Element.prototype, 'innerHTML', {
      configurable: true,
      get() { return desc.get.call(this); },
      set(v) {
        const t0 = performance.now();
        desc.set.call(this, v);
        window.__perf.innerHTMLMs += performance.now() - t0;
        window.__perf.innerHTMLWrites++;
      },
    });
    window.__perfStart = performance.now();
  ` });
  events.length = 0;
  await sleep(16000); // 覆盖 3 个 5s 轮询周期
  const res = await send('Runtime.evaluate', { expression: 'JSON.stringify(window.__perf)', returnByValue: true });
  const perf = JSON.parse(res.result.value);

  const reqs = events.filter(e => e.method === 'Network.requestWillBeSent');
  const fins = events.filter(e => e.method === 'Network.loadingFinished');
  const resp = events.filter(e => e.method === 'Network.responseReceived');
  let bytes = 0;
  for (const f of fins) { const r = reqs.find(q => q.params.requestId === f.params.requestId); if (r && r.params.request.url.includes('/panel/api/')) bytes += f.params.encodedDataLength; }
  const codes = {};
  for (const r of resp) { if (r.params.response.url.includes('/panel/api/')) { const c = r.params.response.status; codes[c] = (codes[c] || 0) + 1; } }
  console.log(JSON.stringify({
    view: hash, seconds: 16,
    apiRequests: Object.values(codes).reduce((a, b) => a + b, 0),
    statusCodes: codes,
    apiBytesTransferred: bytes,
    innerHTMLWrites: perf.innerHTMLWrites,
    innerHTMLMs: Math.round(perf.innerHTMLMs),
  }, null, 2));
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  process.exit(0);
})().catch(e => { console.error('PERF FAILED:', e.message); chrome.kill(); process.exit(1); });
