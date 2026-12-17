// 原始 HTTP 请求（不经任何自动解压），精确验证 Content-Encoding / 体积 / ETag / 304。
const net = require('net');
const zlib = require('zlib');

function request(port, path, headers = {}) {
  return new Promise((resolve, reject) => {
    const lines = [`GET ${path} HTTP/1.1`, `Host: 127.0.0.1:${port}`, 'Connection: close'];
    for (const [k, v] of Object.entries(headers)) lines.push(`${k}: ${v}`);
    const sock = net.connect(port, '127.0.0.1', () => sock.write(lines.join('\r\n') + '\r\n\r\n'));
    const chunks = [];
    sock.on('data', c => chunks.push(c));
    sock.on('end', () => {
      const buf = Buffer.concat(chunks);
      const sep = buf.indexOf('\r\n\r\n');
      const head = buf.slice(0, sep).toString('latin1');
      const body = buf.slice(sep + 4);
      const status = Number(head.split('\r\n')[0].split(' ')[1]);
      const h = {};
      for (const l of head.split('\r\n').slice(1)) {
        const i = l.indexOf(':');
        if (i > 0) h[l.slice(0, i).toLowerCase()] = l.slice(i + 1).trim();
      }
      resolve({ status, headers: h, body });
    });
    sock.on('error', reject);
  });
}

(async () => {
  const port = Number(process.argv[2] || 7899);
  const key = process.argv[3] || '';
  const auth = key ? { Authorization: 'Bearer ' + key } : {};
  const out = {};

  for (const [name, p] of [['app.js', '/panel/app.js'], ['console.css', '/panel/ui/console.css'], ['index.html', '/panel/']]) {
    const plain = await request(port, p);
    const br = await request(port, p, { 'Accept-Encoding': 'gzip, deflate, br' });
    const gz = await request(port, p, { 'Accept-Encoding': 'gzip' });
    const hit = await request(port, p, { 'Accept-Encoding': 'br', 'If-None-Match': br.headers.etag });
    out[name] = {
      plain: { status: plain.status, bytes: plain.body.length, enc: plain.headers['content-encoding'] || 'identity' },
      br: { status: br.status, bytes: br.body.length, enc: br.headers['content-encoding'] },
      gzip: { status: gz.status, bytes: gz.body.length, enc: gz.headers['content-encoding'] },
      etag304: { status: hit.status, bytes: hit.body.length },
      saved: (1 - br.body.length / plain.body.length).toFixed(1) + '%',
      vary: br.headers.vary, cacheControl: br.headers['cache-control'],
      // 压缩体可解回原文
      brotliOk: zlib.brotliDecompressSync(br.body).length === plain.body.length,
      gzipOk: zlib.gunzipSync(gz.body).length === plain.body.length,
    };
  }

  if (key) {
    const a = await request(port, '/panel/api/overview', auth);
    const b = await request(port, '/panel/api/overview', Object.assign({ 'If-None-Match': a.headers.etag }, auth));
    out['api/overview'] = {
      first: { status: a.status, bytes: a.body.length, etag: a.headers.etag, cacheControl: a.headers['cache-control'] },
      conditional: { status: b.status, bytes: b.body.length },
    };
    const logs = await request(port, '/panel/api/logs', auth);
    const logs2 = await request(port, '/panel/api/logs', Object.assign({ 'If-None-Match': logs.headers.etag }, auth));
    out['api/logs'] = {
      first: { status: logs.status, bytes: logs.body.length },
      conditional: { status: logs2.status, bytes: logs2.body.length },
    };
  }
  console.log(JSON.stringify(out, null, 2));
})().catch(e => { console.error('FAILED:', e.message); process.exit(1); });
