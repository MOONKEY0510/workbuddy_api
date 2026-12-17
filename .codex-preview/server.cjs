// 预览服务：真实前端资源（internal/panel）+ 模拟 API 数据，仅用于本地截图验证。
// 用法：node .codex-preview/server.cjs [port]
const http = require('http');
const fs = require('fs');
const path = require('path');
const zlib = require('zlib');
const crypto = require('crypto');

const ROOT = path.resolve(__dirname, '..', 'internal', 'panel');
const PORT = Number(process.argv[2] || 7864);

const now = Date.now();
const iso = (msOffset) => new Date(now + msOffset).toISOString();

const groups = [
  { id: 'g-main', name: '主力账号', note: '日常调度', blocked_models: [], accounts: 4 },
  { id: 'g-backup', name: '备用池', note: '高峰兜底', blocked_models: ['preview-*'], accounts: 3 },
];

const accounts = [
  { uid: 'workb-0001-aaa', nickname: '星河工作室', realm: 'cn', credits: 1800, credits_total: 2500,
    success_count: 3012, err_total: 1, in_flight: 1, priority: 0, groups: ['g-main'],
    last_success: iso(-13000), token_usage: { request_count: 3013, total_tokens: 1500000, last_latency_ms: 1100, last_tokens_per_second: 39.4 } },
  { uid: 'workb-0002-bbb', nickname: 'Skyline Studio', realm: 'global', credits: 1694, credits_total: 2500,
    success_count: 2869, err_total: 2, in_flight: 1, priority: 5, groups: ['g-main'],
    last_success: iso(-120000), token_usage: { request_count: 2871, total_tokens: 1500000, last_latency_ms: 1150, last_tokens_per_second: 38.1 } },
  { uid: 'workb-0003-ccc', nickname: '云端助手', realm: 'cn', credits: 1588, credits_total: 2500,
    success_count: 2726, err_total: 3, in_flight: 1, priority: 0, groups: ['g-main'],
    cooling: true, cool_kind: 'soft_rate', cool_remaining_sec: 327, reason: '429 rate limit',
    last_success: iso(-240000), token_usage: { request_count: 2729, total_tokens: 1400000, last_latency_ms: 1090, last_tokens_per_second: 39.4 } },
  { uid: 'workb-0004-ddd', nickname: 'North Studio', realm: 'global', credits: 1482, credits_total: 2500,
    success_count: 2583, err_total: 4, in_flight: 1, priority: 0, groups: ['g-backup'],
    disabled: true, disabled_reason: '12153 session dead',
    last_success: iso(-360000), token_usage: { request_count: 2587, total_tokens: 1400000, last_latency_ms: 1100, last_tokens_per_second: 39.4 } },
  { uid: 'workb-0005-eee', nickname: '新项目测试账号', realm: 'cn', credits: 1376, credits_total: 2500,
    success_count: 2440, err_total: 5, in_flight: 0, priority: 0, groups: ['g-backup'],
    last_success: iso(-480000), token_usage: { request_count: 2445, total_tokens: 1400000, last_latency_ms: 1100, last_tokens_per_second: 39.4 } },
  { uid: 'workb-0006-fff', nickname: '深度学习实验室', realm: 'cn', credits: 2210, credits_total: 3000,
    success_count: 1880, err_total: 0, in_flight: 2, priority: 2, groups: ['g-main'],
    last_success: iso(-60000), token_usage: { request_count: 1882, total_tokens: 980000, last_latency_ms: 980, last_tokens_per_second: 42.0 },
    rate_limited_models: [{ model: 'glm-5.2', until: iso(1800000), reason: '6004 model rate limit' }] },
  { uid: 'workb-0007-ggg', nickname: 'Edge Runner', realm: 'global', credits: 640, credits_total: 2000,
    success_count: 912, err_total: 12, in_flight: 0, priority: 0, groups: ['g-backup'], paused: true,
    last_success: iso(-900000), token_usage: { request_count: 924, total_tokens: 520000, last_latency_ms: 1320, last_tokens_per_second: 31.5 } },
  { uid: 'workb-0008-hhh', nickname: '测试号-长名字-用来检查换行与截断表现', realm: 'cn', credits: 3000, credits_total: 3000,
    success_count: 415, err_total: 0, in_flight: 0, priority: 9, groups: ['g-backup'],
    last_success: iso(-1800000), token_usage: { request_count: 415, total_tokens: 210000, last_latency_ms: 860, last_tokens_per_second: 46.2 } },
];

const enabled = accounts.filter(a => !a.disabled);
const overview = () => ({
  version: '1.12.14-zhima', uptime_sec: 83470, auth_required: true, redis_mode: 'noop',
  sticky_sessions: 28,
  total: accounts.length, healthy: enabled.filter(a => !a.cooling).length,
  cooling: enabled.filter(a => a.cooling).length, disabled: accounts.filter(a => a.disabled).length,
  paused: accounts.filter(a => a.paused).length, in_flight_full: 0,
  accounts, groups,
});

const logs = Array.from({ length: 40 }, (_, i) => ({
  ts: iso(-(40 - i) * 7000),
  ch: i % 5 === 0 ? 'task' : (i % 5 === 1 || i % 5 === 2 ? 'chat' : 'sys'),
  text: i % 5 === 0 ? `checkin workb-000${(i % 4) + 1}: 已签到 +50c`
    : (i % 5 === 3 ? `| #0${i} | glm-5.2 | stream | 200 | uid=workb-0001 | TTFB=120ms |` : `scheduler: 余额后台刷新每 5m0s（#${i}）`),
}));

const calls = Array.from({ length: 90 }, (_, i) => {
  const ok = i % 7 !== 3;
  const a = accounts[i % accounts.length];
  return {
    seq: 1000 - i, t: iso(-i * 45000), uid: a.uid, nick: a.nickname, realm: a.realm,
    model: ['glm-5.2', 'claude-sonnet-4', 'gpt-5', 'glm-5.2-air'][i % 4],
    api_key: i % 3 === 0 ? 'Claude Code' : '', ok,
    status: ok ? 200 : [429, 500, 403][i % 3],
    latency_ms: 700 + (i * 137) % 2400,
    prompt_tokens: 1200 + (i * 311) % 9000, completion_tokens: 300 + (i * 97) % 2200,
    total_tokens: 1500 + (i * 408) % 11000, cached_tokens: (i * 211) % 5000,
    cache_write_tokens: (i * 53) % 900, reasoning_tokens: (i * 71) % 1200,
    credits: ok ? Number(((i * 0.37) % 9).toFixed(4)) : 0,
    err: ok ? '' : ['upstream rate limit exceeded', 'connection reset by peer', 'content policy blocked'][i % 3],
    kind: ok ? '' : ['soft_rate', 'transport', 'content_blocked'][i % 3],
  };
});

const usageAgg = (requests, errors, prompt, comp) => ({
  requests, errors, prompt_tokens: prompt, completion_tokens: comp, total_tokens: prompt + comp,
  credits: Number((requests * 0.42).toFixed(2)), cached_tokens: Math.round(prompt * 0.36),
  cache_write_tokens: Math.round(prompt * 0.06), reasoning_tokens: Math.round(comp * 0.28),
  avg_latency_ms: 1120, avg_tokens_per_second: 39.4,
});

const series = Array.from({ length: 72 }, (_, i) => {
  const d = new Date(now - (71 - i) * 3600000);
  const p = d.getHours();
  const wave = Math.max(0, Math.round(Math.sin((p - 6) / 24 * Math.PI * 2) * 30 + 30 + (i % 5) * 4));
  const prompt = wave * 4200, comp = wave * 1500;
  return {
    t: d.toISOString().slice(0, 13), scope: 'hour',
    requests: wave, errors: wave > 40 ? 2 : 0, prompt_tokens: prompt, completion_tokens: comp,
    total_tokens: prompt + comp, credits: Number((wave * 0.42).toFixed(2)),
    cached_tokens: Math.round(prompt * 0.36), cache_write_tokens: Math.round(prompt * 0.06),
    reasoning_tokens: Math.round(comp * 0.28), avg_latency_ms: 1100, avg_tokens_per_second: 39,
  };
});

const usage = () => ({
  totals: usageAgg(3013, 27, 2840000, 930000),
  by_realm: [
    { key: 'cn', realm: 'cn', ...usageAgg(1820, 12, 1720000, 560000) },
    { key: 'global', realm: 'global', ...usageAgg(1193, 15, 1120000, 370000) },
  ],
  by_account: accounts.slice(0, 6).map((a, i) => ({
    key: a.uid.slice(0, 8), realm: a.realm, extra: a.nickname,
    ...usageAgg(700 - i * 90, 6 - (i % 5), 620000 - i * 70000, 210000 - i * 22000),
  })),
  by_model: [
    { key: 'glm-5.2', ...usageAgg(1420, 9, 1500000, 520000) },
    { key: 'claude-sonnet-4', ...usageAgg(880, 11, 820000, 260000) },
    { key: 'gpt-5', ...usageAgg(510, 5, 400000, 110000) },
    { key: 'glm-5.2-air', ...usageAgg(203, 2, 120000, 40000) },
  ],
  series, buckets: series.length, file_bytes: 184320,
  since: new Date(now - 90 * 86400000).toISOString(), generated: iso(0),
});

const packages = () => ({
  accounts: accounts.slice(0, 6).map((a, i) => ({
    uid: a.uid, nickname: a.nickname, realm: a.realm,
    remain: a.credits, size: a.credits_total,
    packages: [
      { name: '专业版月度', package_code: 'TCACA_pro_month', sub_product_code: 'sp_tcaca_codebuddyide_pro',
        size: 2000, remain: Math.round(a.credits * 0.62), used: 2000 - Math.round(a.credits * 0.62),
        created_at: iso(-20 * 86400000), end_time: iso((9 + i * 4) * 86400000) },
      { name: '活动赠送', package_code: 'TCACA_promo', sub_product_code: 'sp_tcaca_codebuddyide_promo',
        size: 500, remain: Math.round(a.credits * 0.38), used: 500 - Math.round(a.credits * 0.38),
        created_at: iso(-5 * 86400000), end_time: iso((2 + i) * 86400000) },
    ],
  })),
});

const keys = () => ({
  keys: [
    { id: 'k-1', name: 'Claude Code', note: '主力开发机', value: 'sk-wb-abcdef1234567890abcdef1234567890', enabled: true, expired: false,
      created_at: iso(-30 * 86400000), last_used: iso(-300000), expires_at: '', day: '2026-12-17',
      daily_limit: { requests: 500, tokens: 0, credits: 0 }, total_limit: { requests: 0, tokens: 0, credits: 0 },
      models: ['glm-5.2', 'claude-sonnet-4'], groups: ['g-main'], allowed_targets: ['workbuddy:cn'], default_target: 'workbuddy:cn',
      used: { requests: 12480, tokens: 52300000, credits: 4210.5 }, today: { requests: 128, tokens: 612000, credits: 44.2 } },
    { id: 'k-2', name: '家里电脑', value: 'sk-wb-99887766554433221100998877665544', enabled: true, expired: false,
      created_at: iso(-12 * 86400000), last_used: iso(-7200000), expires_at: iso(20 * 86400000), day: '2026-12-17',
      daily_limit: { requests: 100, tokens: 0, credits: 0 }, total_limit: { requests: 0, tokens: 0, credits: 0 },
      groups: ['g-backup'],
      used: { requests: 620, tokens: 2100000, credits: 310 }, today: { requests: 12, tokens: 41000, credits: 4.1 } },
    { id: 'k-3', name: '同事 A', value: 'sk-wb-11223344556677889900112233445566', enabled: false, expired: true,
      created_at: iso(-60 * 86400000), expires_at: iso(-2 * 86400000), day: '2026-12-17',
      daily_limit: { requests: 0, tokens: 0, credits: 0 }, total_limit: { requests: 1000, tokens: 0, credits: 0 },
      used: { requests: 1000, tokens: 3900000, credits: 480 }, today: { requests: 0, tokens: 0, credits: 0 } },
  ],
  auth_required: true, groups, targets: ['workbuddy:cn', 'workbuddy:global'],
});

const models = () => ({
  models: [
    { id: 'cn:glm-5.2', name: 'GLM-5.2', default_effort: 'high', supported_efforts: ['low', 'medium', 'high'],
      can_disable_thinking: true, supports_reasoning: true, supports_images: true, supports_tool_call: true,
      credits: 2, context_length: 128000, is_default: true, description: '主力模型' },
    { id: 'global:claude-sonnet-4', name: 'Claude Sonnet 4', default_effort: 'medium', supported_efforts: ['low', 'medium', 'high'],
      can_disable_thinking: false, supports_reasoning: true, supports_images: true, supports_tool_call: true,
      credits: 5, context_length: 200000, description: '国际版' },
    { id: 'cn:gpt-5', name: 'GPT-5', default_effort: 'medium', supported_efforts: ['low', 'medium', 'high'],
      can_disable_thinking: true, supports_reasoning: true, supports_images: false, supports_tool_call: true,
      credits: 4, context_length: 400000 },
  ],
  warnings: [],
});

const config = () => ({
  listen: ':7863', api_key: 'sk-demo',
  schedule: { checkin_enabled: true, checkin_hours: [9, 21], keepalive_enabled: true, keepalive_hours: [22],
    travel_enabled: false, travel_hours: [9], activity_enabled: true, activity_hours: [10],
    balance_refresh_enabled: true, balance_refresh_minutes: 5, growth_enabled: true, growth_hours: [1] },
  pool: { max_in_flight: 3, max_in_flight_global: 2, breaker_threshold: 3, degrade_threshold: 5,
    degrade_cooldown: '10m', degrade_cooldown_max: '2h', breaker_cooldown: '30m', breaker_cooldown_max: '6h',
    idle_weight_per_hour: 0.5, idle_weight_max: 5, cost_explore_interval: '30m' },
  cooldown: { soft_rate: '600s', soft_rate_max: '2h', model_rate_max: '0' },
  session_sticky: { enabled: true, ttl: '30m' },
  upstream: { timeout_seconds: 120, header_timeout_seconds: 120, idle_timeout_seconds: 300, user_agent: '', cache_retention: 'long', tls_fingerprint: true },
  prompt: { mode: 'custom', file: '' },
  features: { sanitize_blacklist_fingerprints: true },
});

const routes = {
  config: {
    model_routes: [
      { match: 'sonnet', targets: ['global:claude-sonnet-4'], override_catalog: false },
      { match: 'gpt-5*', targets: ['cn:gpt-5', 'global:gpt-5'], override_catalog: true },
    ],
    models: { hidden: ['preview-*'], blocked: ['global:beta-*'] },
  },
};

const queue = { running: false, total: 0, conc: 1, started: false, started_at: '0001-01-01T00:00:00Z', seq: 0, items: [] };

const api = {
  overview, logs: () => ({ entries: logs }), calls: () => ({ entries: calls, cap: 300 }),
  usage, packages, keys, groups: () => ({ groups }), models, model_probes: () => ({ probes: {}, exists: false }),
  config: () => ({ ok: true, path: 'D:/config.json', config: config() }),
  routing: () => routes, 'tasks/queue': () => queue,
};

function send(res, status, body, ctype) {
  const raw = Buffer.isBuffer(body) ? body : Buffer.from(JSON.stringify(body));
  const etag = '"' + crypto.createHash('sha256').update(raw).digest('hex').slice(0, 32) + '"';
  res.setHeader('Content-Type', ctype || 'application/json');
  res.setHeader('ETag', etag);
  if (status === 200 && res.req.headers['if-none-match'] === etag) { res.writeHead(304); return res.end(); }
  res.writeHead(status, { 'Content-Length': raw.length });
  res.end(raw);
}

const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml' };

const server = http.createServer((req, res) => {
  const url = new URL(req.url, 'http://x');
  const p = decodeURIComponent(url.pathname);
  if (p.startsWith('/panel/api/')) {
    const name = p.slice('/panel/api/'.length).split('?')[0];
    const fn = api[name];
    if (!fn) return send(res, 404, { ok: false, error: 'not found: ' + name });
    return send(res, 200, fn());
  }
  let file = null;
  if (p === '/panel' || p === '/panel/') file = path.join(ROOT, 'index.html');
  else if (p === '/panel/app.js') file = path.join(ROOT, 'app.js');
  else if (p.startsWith('/panel/ui/')) file = path.join(ROOT, 'ui', path.basename(p.slice('/panel/ui/'.length)));
  if (!file || !fs.existsSync(file)) { res.writeHead(404); return res.end('not found'); }
  const raw = fs.readFileSync(file);
  const enc = req.headers['accept-encoding'] || '';
  let body = raw, ce = null;
  if (/\bbr\b/.test(enc) && raw.length > 1024) { body = zlib.brotliCompressSync(raw); ce = 'br'; }
  else if (/\bgzip\b/.test(enc) && raw.length > 1024) { body = zlib.gzipSync(raw); ce = 'gzip'; }
  if (ce) res.setHeader('Content-Encoding', ce);
  res.setHeader('Content-Type', MIME[path.extname(file)] || 'application/octet-stream');
  res.writeHead(200, { 'Content-Length': body.length });
  res.end(body);
});

server.listen(PORT, '127.0.0.1', () => console.log('preview on http://127.0.0.1:' + PORT + '/panel/'));
