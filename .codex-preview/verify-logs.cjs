// 验证日志增量追加：新增行只 append、溢出行裁剪；频道切换时整块重建。
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7864/panel/';
const port = 9500 + Math.floor(Math.random() * 200);
const profile = path.join(os.tmpdir(), 'codex-log-' + process.pid);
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
  let id = 0; const pending = new Map();
  ws.onmessage = ev => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) { const p = pending.get(m.id); pending.delete(m.id); m.error ? p.rej(new Error(m.error.message)) : p.res(m.result); }
  };
  await new Promise(r => ws.onopen = r);
  const send = (method, params = {}) => new Promise((res, rej) => { const mid = ++id; pending.set(mid, { res, rej }); ws.send(JSON.stringify({ id: mid, method, params })); });
  const evalJS = async (expr) => (await send('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true })).result.value;

  await send('Page.enable'); await send('Runtime.enable');
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
  await send('Page.navigate', { url: BASE + '#logs' });
  await sleep(2200);

  const out = await evalJS(`(() => {
    const box = document.getElementById('logBox');
    const mk = (n, base) => Array.from({length: n}, (_, i) => ({
      ts: new Date(Date.parse(base) + i * 1000).toISOString(),
      ch: 'sys', text: 'line-' + i,
    }));
    const base = '2026-12-17T10:00:00.000Z';
    // 1) 首屏：整块渲染
    patchLogBox(box, mk(10, base));
    const n1 = box.children.length;
    const firstRef = box.firstElementChild;
    const lastRef = box.lastElementChild;
    // 2) 尾部追加 3 行（原有 10 行保持不变）
    patchLogBox(box, mk(13, base));
    const n2 = box.children.length;
    const appendedOnly = box.firstElementChild === firstRef && box.children[9] === lastRef;
    const lastText = box.lastElementChild.textContent.includes('line-12');
    // 3) 环形淘汰：总数不变，最旧的 2 行被裁掉
    const shifted = Array.from({length: 11}, (_, i) => ({
      ts: new Date(Date.parse(base) + (i + 2) * 1000).toISOString(), ch: 'sys', text: 'line-' + (i + 2),
    }));
    patchLogBox(box, shifted);
    const n3 = box.children.length;
    const trimmed = box.firstElementChild.textContent.includes('line-2');
    // 4) 频道切换：整块重建
    logCh = 'task';
    patchLogBox(box, [{ ts: base, ch: 'task', text: 'only-task' }]);
    const n4 = box.children.length;
    const rebuilt = box.firstElementChild.textContent.includes('only-task');
    logCh = 'all';
    return JSON.stringify({ n1, n2, appendedOnly, lastText, n3, trimmed, n4, rebuilt });
  })()`);
  console.log(out);
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  process.exit(0);
})().catch(e => { console.error('FAILED:', e.message); chrome.kill(); process.exit(1); });
