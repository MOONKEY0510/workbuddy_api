// 验证批量选择：勾选 → 已选计数 → 全选 → 清除 → 轮询不丢勾选。
const { spawn } = require('child_process');
const fs = require('fs'); const path = require('path'); const os = require('os');
const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const port = 8600 + Math.floor(Math.random() * 150);
const profile = path.join(os.tmpdir(), 'codex-sel-' + process.pid);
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
  await send('Page.navigate', { url: 'http://127.0.0.1:7864/panel/#accounts' });
  await sleep(2200);
  console.log(await evalJS(`(() => {
    const boxes = [...document.querySelectorAll('#accBody input[data-acc-select]')];
    const visible = boxes.filter(b => b.offsetParent !== null).length;
    const note = () => document.getElementById('accSelected').textContent;
    const bulkEnabled = () => !document.getElementById('btnBulkOpen').disabled;
    const before = note();
    boxes[0].click();
    const afterOne = note(), bulkAfterOne = bulkEnabled();
    document.getElementById('accSelectAll').click();
    const afterAll = note();
    const checkedAll = boxes.filter(b => b.checked).length;
    // 轮询重绘后勾选是否保持（增量渲染的保持性）
    renderAccounts(overviewData.accounts);
    const keptAfterRender = [...document.querySelectorAll('#accBody input[data-acc-select]')].filter(b => b.checked).length;
    document.getElementById('btnBulkClear').click();
    const afterClear = note();
    return JSON.stringify({ totalBoxes: boxes.length, visible, before, afterOne, bulkAfterOne, afterAll, checkedAll, keptAfterRender, afterClear });
  })()`));
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) {}
  process.exit(0);
})().catch(e => { console.error('FAILED:', e.message); chrome.kill(); process.exit(1); });
