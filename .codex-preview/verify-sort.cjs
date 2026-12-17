// 验证账号池排序：点击表头切换 升序 → 降序 → 不排序；未变化的行 DOM 引用稳定。
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7864/panel/';
const port = 9200 + Math.floor(Math.random() * 200);
const profile = path.join(os.tmpdir(), 'codex-sort-' + process.pid);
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
  await send('Page.navigate', { url: BASE + '#accounts' });
  await sleep(2200);

  const out = await evalJS(`(() => {
    const th = document.querySelector('.pool-table thead th[data-sort="credits"]');
    const credits = () => [...document.querySelectorAll('#accBody tr')].map(tr => Number(tr.querySelector('.cred .n').textContent.split('/')[0]));
    const original = credits();
    th.click();
    const asc = credits();
    const ariaAsc = th.getAttribute('aria-sort');
    th.click();
    const desc = credits();
    const ariaDesc = th.getAttribute('aria-sort');
    th.click();
    const none = credits();
    const ariaNone = th.getAttribute('aria-sort');
    const isAsc = asc.every((v, i) => i === 0 || asc[i-1] <= v);
    const isDesc = desc.every((v, i) => i === 0 || desc[i-1] >= v);
    const restored = JSON.stringify(none) === JSON.stringify(original);
    // 排序后再渲染一轮：未变化的行应复用节点
    th.click();
    const before = [...document.querySelectorAll('#accBody tr')];
    renderAccounts(overviewData.accounts);
    const after = [...document.querySelectorAll('#accBody tr')];
    const reused = before.every((tr, i) => tr === after[i]);
    return JSON.stringify({ original, asc, desc, none, isAsc, isDesc, restored, ariaAsc, ariaDesc, ariaNone, reusedAfterSort: reused });
  })()`);
  console.log(out);
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  process.exit(0);
})().catch(e => { console.error('FAILED:', e.message); chrome.kill(); process.exit(1); });
