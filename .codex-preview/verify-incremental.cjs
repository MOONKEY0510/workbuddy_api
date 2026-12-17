// 验证账号池增量渲染：数据变化时应只替换变化的行，未变化的行 DOM 引用保持稳定。
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7864/panel/';
const port = 9700 + Math.floor(Math.random() * 200);
const profile = path.join(os.tmpdir(), 'codex-inc-' + process.pid);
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

  const out = await evalJS(`(async () => {
    const rows = [...document.querySelectorAll('#accBody tr')];
    const before = rows.map(tr => tr);
    const n0 = rows.length;
    // 记下第一行的 DOM 引用，稍后验证"未变化的行是否被替换"
    window.__row0 = rows[0];
    // 模拟一次数据变化：只改第 2 个账号的积分
    const d = JSON.parse(JSON.stringify(overviewData));
    d.accounts[1].credits -= 37;
    d.accounts[1].success_count += 1;
    renderAccounts(d.accounts);
    const after = [...document.querySelectorAll('#accBody tr')];
    const row0Same = after[0] === window.__row0;
    const row1Changed = after[1] !== before[1];
    // 再模拟"数据完全没变"的一轮
    const before2 = [...document.querySelectorAll('#accBody tr')];
    renderAccounts(d.accounts);
    const after2 = [...document.querySelectorAll('#accBody tr')];
    const allSame = before2.every((tr, i) => tr === after2[i]);
    // 模拟筛选（顺序/数量变化）
    filterAccounts('good');
    const filtered = document.querySelectorAll('#accBody tr').length;
    filterAccounts('all');
    return JSON.stringify({ n0, afterCount: after.length, row0Same, row1Changed, allSameOnNoChange: allSame, filteredRows: filtered });
  })()`);
  console.log(out);
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  process.exit(0);
})().catch(e => { console.error('FAILED:', e.message); chrome.kill(); process.exit(1); });
