// 验证命令面板：唤起、搜索、键盘导航、执行跳转、Esc 关闭。
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7864/panel/';
const port = 9000 + Math.floor(Math.random() * 200);
const profile = path.join(os.tmpdir(), 'codex-cmd-' + process.pid);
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
    const key = (k, opts) => document.dispatchEvent(new KeyboardEvent('keydown', Object.assign({ key: k, bubbles: true }, opts || {})));
    const veil = document.getElementById('cmdVeil');
    key('k', { ctrlKey: true });
    const opened = veil.classList.contains('on');
    const initialCount = document.querySelectorAll('#cmdList .cmd-it').length;
    const input = document.getElementById('cmdInput');
    input.value = '用量';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    const filtered = [...document.querySelectorAll('#cmdList .cmd-it .t')].map(e => e.textContent);
    // 键盘下移再回车
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
    const idxAfterDown = cmdIndex;
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }));
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    const closed = !veil.classList.contains('on');
    const viewAfter = document.getElementById('ttl').textContent;
    // 单键快捷键：数字键跳视图
    key('3');
    const viewAfterNum = document.getElementById('ttl').textContent;
    // 输入框聚焦时不拦截单键
    go('accounts');
    document.getElementById('accountSearch').focus();
    const focused = document.activeElement === document.getElementById('accountSearch');
    const before = document.getElementById('ttl').textContent;
    key('5');
    const unchangedWhileTyping = document.getElementById('ttl').textContent === before;
    // 勾选框聚焦时单键仍可用（不是"打字"场景）
    const before2 = document.getElementById('ttl').textContent;
    document.getElementById('accSelectAll').focus();
    key('5');
    const worksOnCheckbox = document.getElementById('ttl').textContent !== before2;
    go('accounts');
    // Esc 关闭
    key('k', { ctrlKey: true });
    const reopened = veil.classList.contains('on');
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    const escClosed = !veil.classList.contains('on');
    return JSON.stringify({ opened, initialCount, filtered, idxAfterDown, closed, viewAfter, viewAfterNum, focused, unchangedWhileTyping, worksOnCheckbox, reopened, escClosed });
  })()`);
  console.log(out);
  // 截一张命令面板的图
  await evalJS(`(() => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true })); })()`);
  await sleep(500);
  const shot = await send('Page.captureScreenshot', { format: 'png' });
  fs.writeFileSync(path.join(__dirname, 'out', 'cmd.png'), Buffer.from(shot.data, 'base64'));
  ws.close(); chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  process.exit(0);
})().catch(e => { console.error('FAILED:', e.message); chrome.kill(); process.exit(1); });
