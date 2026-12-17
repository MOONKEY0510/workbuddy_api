// 验证 304 下"已运行 N 分钟"仍随时间推进（uptime_sec 不参与 ETag）。
const { spawn } = require('child_process');
const fs = require('fs'); const path = require('path'); const os = require('os');
const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7898/panel/';
const KEY = process.env.PANEL_KEY || '';
const port = 8400 + Math.floor(Math.random() * 150);
const profile = path.join(os.tmpdir(), 'codex-up-' + process.pid);
const chrome = spawn(CHROME, ['--headless=new', '--disable-gpu', '--no-first-run',
  '--remote-debugging-port=' + port, '--user-data-dir=' + profile, 'about:blank'], { stdio: 'ignore' });
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function getWsUrl() {
  for (let i = 0; i < 60; i++) {
    try { const l = await (await fetch('http://127.0.0.1:' + port + '/json/list')).json();
      const p = l.find(t => t.type === 'page'); if (p) return p.webSocketDebuggerUrl; } catch (e) {}
    await sleep(250);
  }
  throw new Error('no chrome');
}
(async () => {
  const ws = new WebSocket(await getWsUrl());
  let id = 0; const pending = new Map();
  ws.onmessage = ev => { const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) { const p = pending.get(m.id); pending.delete(m.id); m.error ? p.rej(new Error(m.error.message)) : p.res(m.result); } };
  await new Promise(r => ws.onopen = r);
  const send = (method, params = {}) => new Promise((res, rej) => { const mid = ++id; pending.set(mid, { res, rej }); ws.send(JSON.stringify({ id: mid, method, params })); });
  const evalJS = async e => (await send('Runtime.evaluate', { expression: e, returnByValue: true, awaitPromise: true })).result.value;
  await send('Page.enable'); await send('Runtime.enable');
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
  await send('Page.navigate', { url: BASE + '#accounts' });
  if (KEY) { await evalJS(`localStorage.setItem('wb2api.key', ${JSON.stringify(KEY)})`); await send('Page.navigate', { url: BASE + '#accounts' }); }
  await sleep(2500);
  const t1 = await evalJS(`document.getElementById('subMeta').textContent`);
  // 伪造"上次拉取是 90 分钟前"，再触发一次 304 轮询，看是否补算
  const t2 = await evalJS(`(async () => {
    const before = document.getElementById('subMeta').textContent;
    overviewFetchedAt = Date.now() - 90 * 60 * 1000;
    await loadOverview(true);
    return JSON.stringify({ before, after: document.getElementById('subMeta').textContent,
      notModified: !!(overviewData && overviewData.__notModified) });
  })()`);
  console.log(JSON.stringify({ first: t1, afterFake90min: JSON.parse(t2) }, null, 2));
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) {}
  process.exit(0);
})().catch(e => { console.error('FAILED:', e.message); chrome.kill(); process.exit(1); });
