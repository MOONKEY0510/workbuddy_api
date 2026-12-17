// 截图/度量脚本：直连 Chrome DevTools Protocol（Node 24 自带 WebSocket，零依赖）。
// 用法：node .codex-preview/shot.cjs <outDir> <spec...>
//   spec 形如  name:hash:width:height[:theme]   例：accounts:#accounts:1440:900:light
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.BASE || 'http://127.0.0.1:7864/panel/';
const outDir = path.resolve(process.argv[2] || '.codex-preview/out');
const specs = process.argv.slice(3).map(s => {
  const [name, hash, w, h, theme] = s.split(':');
  return { name, hash: hash || '#accounts', w: Number(w || 1440), h: Number(h || 900), theme: theme || 'dark' };
});
fs.mkdirSync(outDir, { recursive: true });

const port = 9333 + Math.floor(Math.random() * 500);
const profile = path.join(os.tmpdir(), 'codex-shot-' + process.pid);

const chrome = spawn(CHROME, [
  '--headless=new', '--disable-gpu', '--hide-scrollbars', '--no-first-run', '--no-default-browser-check',
  '--remote-debugging-port=' + port, '--user-data-dir=' + profile,
  '--force-device-scale-factor=1', 'about:blank',
], { stdio: 'ignore' });

const sleep = ms => new Promise(r => setTimeout(r, ms));

async function getWsUrl() {
  for (let i = 0; i < 60; i++) {
    try {
      const list = await (await fetch('http://127.0.0.1:' + port + '/json/list')).json();
      const page = list.find(t => t.type === 'page');
      if (page) return page.webSocketDebuggerUrl;
    } catch (e) { /* 还没起来 */ }
    await sleep(250);
  }
  throw new Error('chrome did not start');
}

function cdp(wsUrl) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsUrl);
    let id = 0;
    const pending = new Map();
    const events = [];
    ws.onopen = () => resolve({
      send(method, params = {}) {
        const mid = ++id;
        ws.send(JSON.stringify({ id: mid, method, params }));
        return new Promise((res, rej) => pending.set(mid, { res, rej, method }));
      },
      events,
      close() { ws.close(); },
    });
    ws.onerror = e => reject(new Error('ws error: ' + (e.message || 'unknown')));
    ws.onmessage = ev => {
      const msg = JSON.parse(ev.data);
      if (msg.id && pending.has(msg.id)) {
        const { res, rej, method } = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) rej(new Error(method + ': ' + msg.error.message));
        else res(msg.result);
      } else if (msg.method) {
        events.push(msg);
      }
    };
  });
}

(async () => {
  const c = await cdp(await getWsUrl());
  await c.send('Page.enable');
  await c.send('Runtime.enable');
  await c.send('Log.enable');
  await c.send('Network.enable');

  for (const s of specs) {
    await c.send('Emulation.setDeviceMetricsOverride', { width: s.w, height: s.h, deviceScaleFactor: 1, mobile: s.w < 700 });
    await c.send('Page.navigate', { url: BASE + s.hash });
    if (process.env.PANEL_KEY) {
      await c.send('Runtime.evaluate', { expression: `localStorage.setItem('wb2api.key', ${JSON.stringify(process.env.PANEL_KEY)})` });
      await c.send('Page.navigate', { url: BASE + s.hash });
    }
    // 等待首屏数据与图表渲染完成。
    await sleep(1600);
    await c.send('Runtime.evaluate', {
      expression: `localStorage.setItem('wb2api.theme','${s.theme}');
        document.querySelector('#btnTheme')?.click();
        if ('${s.theme}' === 'light') document.querySelector('#btnTheme')?.click();
        document.querySelector('#btnTheme')?.click();
        document.documentElement.dataset.theme='${s.theme}';`,
    });
    await sleep(500);
    const shot = await c.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: true });
    const file = path.join(outDir, s.name + '.png');
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
    const info = await c.send('Runtime.evaluate', {
      expression: `JSON.stringify({
        theme: document.documentElement.dataset.theme,
        title: document.getElementById('ttl')?.textContent,
        rows: document.querySelectorAll('#accBody tr').length,
        nodes: document.getElementsByTagName('*').length,
        scrollW: document.documentElement.scrollWidth,
        clientW: document.documentElement.clientWidth,
        keyVeil: document.getElementById('keyVeil')?.classList.contains('on'),
      })`,
      returnByValue: true,
    });
    console.log(s.name, info.result.value);
    if (process.env.SHOT_LOGIN) {
      await c.send('Runtime.evaluate', { expression: "document.getElementById('keyVeil').classList.add('on')" });
      await sleep(400);
      const sh2 = await c.send('Page.captureScreenshot', { format: 'png' });
      fs.writeFileSync(path.join(outDir, s.name + '-login.png'), Buffer.from(sh2.data, 'base64'));
    }
  }
  const errs = c.events.filter(e => e.method === 'Runtime.exceptionThrown' ||
    (e.method === 'Log.entryAdded' && e.params.entry.level === 'error'));
  if (errs.length) {
    console.log('JS ERRORS:');
    for (const e of errs.slice(0, 10)) {
      console.log(' -', JSON.stringify(e.params.entry ? e.params.entry.text : e.params.exceptionDetails).slice(0, 400));
    }
  } else {
    console.log('no JS errors');
  }
  c.close();
  chrome.kill();
  try { fs.rmSync(profile, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  process.exit(0);
})().catch(e => { console.error('SHOT FAILED:', e.message); chrome.kill(); process.exit(1); });
