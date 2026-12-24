// Smoke-тест UI дашборда (work 016a): статика app.html/css/js + детерминированные заглушки /api/*,
// headless Chromium по CDP. Проверяет рендер всех экранов, модалки disable/enable (фокус на
// «Отмена», подтверждение, обновление бейджа), Esc, вкладки, деплой-форму, markdown (таблицы),
// показ одноразового ключа, темы, 360 px (без горизонтального переполнения) и logout.
// Запуск (нужны node >= 22 и chrome-headless-shell):
//   IQD_CHROME=/путь/chrome-headless-shell node work/016-dashboard/ui_smoke.mjs
// Скриншоты — в SHOT_DIR (по умолчанию /tmp/iqd-shot-*.png); это проверка UI без реального Docker.
import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const REPO = process.env.IQD_REPO || path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const ASSETS = path.join(REPO, 'internal/web/assets');
const CHROME = process.env.IQD_CHROME || (process.env.HOME + '/Library/Caches/ms-playwright/chromium_headless_shell-1223/chrome-headless-shell-mac-arm64/chrome-headless-shell');
const SHOT_DIR = process.env.SHOT_DIR || '/tmp';
const NOW = new Date().toISOString();

const products = [
  {
    product_id: 'demo-api', state: 'active', profile: 'web_api', deploy_policy: 'signed', frozen: false,
    active_release: 'rel_0123456789abcdef', version: '1.2.0', slot: 'b', domain: 'demo.example.com',
    containers: { total: 2, running: 2 }, cpu_percent: 12.5, memory_bytes: 48234496, updated_at: NOW,
    last_operation: { operation_id: 'op_1', kind: 'deploy', product_id: 'demo-api', environment: 'production', status: 'SUCCEEDED', step: 'health', started_at: NOW, updated_at: NOW }
  },
  {
    product_id: 'shop-web', state: 'disabled', profile: 'web_api', deploy_policy: 'signed', frozen: false,
    active_release: 'rel_fedcba9876543210', version: '0.9.0', slot: 'a', domain: 'shop.example.com',
    containers: { total: 2, running: 1 }, cpu_percent: 0, memory_bytes: 0, disabled_at: NOW, updated_at: NOW,
    last_operation: { operation_id: 'op_2', kind: 'disable', product_id: 'shop-web', environment: 'production', status: 'SUCCEEDED', step: 'done', started_at: NOW, updated_at: NOW }
  },
  {
    product_id: 'blog', state: 'active', profile: 'static_frontend', deploy_policy: 'signed', frozen: false,
    active_release: 'rel_blog', version: '2.0.0', slot: 'a', domain: '', containers: { total: 1, running: 1 },
    cpu_percent: 0.1, memory_bytes: 1048576, updated_at: NOW
  }
];

function detail(p) {
  const disabled = p.state === 'disabled';
  return {
    ok: true, product: p,
    containers: [
      { name: 'iqd-' + p.product_id + '-app-b', role: 'app', slot: 'b', image: 'redis:7-alpine', version: '1.2.0', status: disabled ? 'exited' : 'running', running: !disabled, health: disabled ? 'none' : 'healthy', restarts: 0, started_at: NOW, uptime_seconds: disabled ? 0 : 3600, cpu_percent: disabled ? 0 : 12.5, memory_bytes: disabled ? 0 : 48234496, memory_limit: 134217728 },
      { name: 'iqd-' + p.product_id + '-db', role: 'db', slot: '', image: 'postgres:16-alpine', status: 'running', running: true, health: 'healthy', restarts: 0, started_at: NOW, uptime_seconds: 7200, cpu_percent: 0.4, memory_bytes: 20971520, memory_limit: 134217728 }
    ],
    db: { mode: 'bundled', engine: 'postgres', schema_version: 3 },
    releases: [
      { release_id: p.active_release, version: p.version, image_digest: 'sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef', created_at: NOW, active: true, schema_version: 3 },
      { release_id: 'rel_old', version: '1.1.0', image_digest: 'sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', created_at: NOW, active: false, schema_version: 2 }
    ],
    operations: [
      { operation_id: 'op_1', kind: 'deploy', product_id: p.product_id, environment: 'production', status: 'SUCCEEDED', step: 'health', started_at: NOW, updated_at: NOW }
    ],
    maintenance: { flag: disabled, custom: false, editable: true },
    domains: p.domain ? [p.domain] : []
  };
}

const operations = [
  { operation_id: 'op_1', kind: 'deploy', product_id: 'demo-api', environment: 'production', status: 'SUCCEEDED', step: 'health', started_at: NOW, updated_at: NOW },
  { operation_id: 'op_need', kind: 'deploy', product_id: 'demo-api', environment: 'production', status: 'NEEDS_HUMAN', step: 'health', started_at: NOW, updated_at: NOW, error: { code: 'HEALTHCHECK_TIMEOUT', reason: 'health не прошёл', required_action: 'проверить логи', doc_ref: 'AQ-MCP-020' } }
];

const docsList = [
  { slug: 'quickstart', title: 'Быстрый старт', group: 'Начало' },
  { slug: 'disable', title: 'Выключение и заглушка', group: 'Продукты и деплой' }
];
const docBodies = {
  quickstart: '# Быстрый старт\n\n## Вход\n\n- Откройте дашборд\n- Введите токен\n\n`secrets/admin.token`\n',
  disable: '# Выключение и заглушка\n\nПродукт получает **503** и страницу «выключен владельцем».\n\n| Поле | Значение |\n|---|---|\n| Retry-After | 60 |\n'
};

function json(res, obj, status = 200) {
  const b = Buffer.from(JSON.stringify(obj));
  res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', 'Content-Length': b.length });
  res.end(b);
}

function readBody(req) {
  return new Promise((resolve) => {
    let s = '';
    req.on('data', (c) => { s += c; });
    req.on('end', () => { try { resolve(s ? JSON.parse(s) : {}); } catch { resolve({}); } });
  });
}

const apiCalls = [];

async function handleApi(req, res, u) {
  const p = u.pathname;
  const m = req.method;
  const body = m === 'GET' ? {} : await readBody(req);
  apiCalls.push(m + ' ' + p);
  if (m === 'POST' && p === '/api/logout') return json(res, { ok: true });
  if (m === 'GET' && p === '/api/session') return json(res, { ok: true, mode: 'admin', admin: true, version: '0.5.0', edge: 'disabled', edge_url: '' });
  if (m === 'GET' && p === '/api/overview') {
    return json(res, {
      ok: true,
      counts: { total: 3, active: 2, disabled: 1, degraded: 0, frozen: 0, failed: 0 },
      products,
      active_operations: [operations[1]],
      recent_audit: [
        { seq: 2, actor_id: 'dashboard', actor_type: 'operator', key_role: 'admin', via: 'dashboard', tool_name: 'product.disable', target: 'shop-web', result: 'ok', timestamp: NOW, trace_id: 'tr_2' },
        { seq: 1, actor_id: 'dashboard', actor_type: 'operator', key_role: 'admin', via: 'dashboard', tool_name: 'product.enable', target: 'demo-api', result: 'ok', timestamp: NOW, trace_id: 'tr_1' }
      ],
      node: {
        executor_ok: true, version: '0.5.0', docker_ok: true, docker_version: '27.3.1',
        edge: { mode: 'disabled', url: '', host: '', reachable: false, checked_at: '' },
        disk: { percent: 42, free_bytes: 18253611008 },
        platform: { os: 'linux', arch: 'amd64', support: 'supported', windows_build: 0, host_network: true, executor_transport: 'unix' }
      }
    });
  }
  if (m === 'GET' && p === '/api/products') return json(res, { ok: true, products });
  let mm = p.match(/^\/api\/products\/([^/]+)$/);
  if (m === 'GET' && mm) {
    const prod = products.find((x) => x.product_id === decodeURIComponent(mm[1]));
    if (!prod) return json(res, { ok: false, code: 'NOT_FOUND', error: 'продукт не найден' }, 404);
    return json(res, detail(prod));
  }
  mm = p.match(/^\/api\/products\/([^/]+)\/(disable|enable|freeze)$/);
  if (m === 'POST' && mm) {
    const prod = products.find((x) => x.product_id === decodeURIComponent(mm[1]));
    if (!prod) return json(res, { ok: false, code: 'NOT_FOUND', error: 'продукт не найден' }, 404);
    if (mm[2] === 'disable') { prod.state = 'disabled'; prod.disabled_at = NOW; return json(res, { ok: true, state: 'disabled', changed_at: NOW }); }
    if (mm[2] === 'enable') { prod.state = 'active'; return json(res, { ok: true, state: 'enabled', healthy: true }); }
    prod.frozen = !!body.frozen; return json(res, { ok: true, frozen: prod.frozen });
  }
  mm = p.match(/^\/api\/products\/([^/]+)\/maintenance-page$/);
  if (m === 'PUT' && mm) return json(res, { ok: true, html: body.html || '', custom: !!(body.html || '').trim() });
  if (m === 'GET' && p === '/api/operations') return json(res, { ok: true, operations });
  mm = p.match(/^\/api\/operations\/([^/]+)$/);
  if (m === 'GET' && mm) {
    const op = operations.find((x) => x.operation_id === decodeURIComponent(mm[1]));
    if (!op) return json(res, { ok: false, code: 'NOT_FOUND', error: 'операция не найдена' }, 404);
    return json(res, { ok: true, operation: op, journal: [
      { step: 'prepare', phase: 'done', detail: 'ok', at: NOW },
      { step: 'health', phase: 'failed', detail: { attempt: 3 }, at: NOW }
    ] });
  }
  mm = p.match(/^\/api\/operations\/([^/]+)\/resolve$/);
  if (m === 'POST' && mm) return json(res, { ok: true, operation_id: decodeURIComponent(mm[1]), status: 'RESOLVED' });
  if (m === 'GET' && p === '/api/releases') return json(res, { ok: true, releases: detail(products[0]).releases });
  if (m === 'POST' && p === '/api/images/resolve') return json(res, { ok: true, ref: body.ref, image: 'redis', digest: 'sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef', size_bytes: 31457280, architecture: 'amd64', os: 'linux', platform: 'linux/amd64' });
  if (m === 'POST' && p === '/api/releases/validate') {
    const pid = body.manifest && body.manifest.product_id;
    if (!pid) return json(res, { ok: true, valid: false, errors: [{ code: 'MANIFEST_INVALID', stage: 'validate', reason: 'нужен product_id', required_action: 'заполните поле', doc_ref: 'AQ-MCP-010' }] });
    return json(res, { ok: true, valid: true, errors: [], manifest_hash: 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb' });
  }
  if (m === 'POST' && p === '/api/releases/register') return json(res, { ok: true, release_id: 'rel_new', version: body.manifest.version, manifest_hash: 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', product_id: body.manifest.product_id, already_registered: false, product_created: false });
  if (m === 'POST' && p === '/api/deploy') return json(res, { ok: true, operation_id: 'op_need', status: 'QUEUED', product_id: body.product_id, release_id: body.release_id });
  if (m === 'POST' && p === '/api/rollback') return json(res, { ok: true, operation_id: 'op_need', status: 'QUEUED', product_id: body.product_id, target_release_id: body.release_id });
  if (m === 'GET' && p === '/api/logs') return json(res, { ok: true, untrusted: true, lines: ['2026-12-24T10:00:00Z INFO started', '2026-12-24T10:00:01Z INFO listening :8080'] });
  if (m === 'GET' && p === '/api/secrets') {
    return json(res, { ok: true, values_returned: false, secrets: [
      { ref: 'demo-api/db_password', latest_version: 2, versions: [{ version: 1, created_at: NOW, revoked: false }, { version: 2, created_at: NOW, revoked: false }] }
    ] });
  }
  if (m === 'POST' && p === '/api/secrets') return json(res, { ok: true, ref: body.ref, version: 3, value_returned: false });
  if (m === 'POST' && p === '/api/secrets/revoke') return json(res, { ok: true, ref: body.ref, version: body.version, revoked: true });
  if (m === 'GET' && p === '/api/grants') return json(res, { ok: true, grants: [{ product_id: 'demo-api', kind: 'domain', value: 'demo.example.com', granted_by: 'dashboard', created_at: NOW }] });
  if (m === 'POST' && p === '/api/grants') return json(res, { ok: true, product_id: body.product_id, kind: body.kind, value: body.value });
  if (m === 'GET' && p === '/api/edge') return json(res, { ok: true, mode: 'disabled', url: '', host: '', reachable: false, checked_at: '', caddy: { enabled: true, container: 'iqd-edge', sites: 2, listen: ':80' } });
  if (m === 'GET' && p === '/api/system') {
    return json(res, { ok: true, healthz: { status: 'ok', version: '0.5.0', edge_mode: 'disabled', ledger: true, platform_support: 'supported' },
      platform: { os: 'linux', arch: 'amd64', support: 'supported', windows_build: 0, host_network: true, executor_transport: 'unix' },
      data_dir: '/var/lib/iqd', ledger_size_bytes: 1048576, disk: { percent: 42, free_bytes: 18253611008 },
      docker: { ok: true, version: '27.3.1', containers: 5, running: 3 }, version: '0.5.0',
      edge: { mode: 'disabled', url: '', host: '', reachable: false, checked_at: '' } });
  }
  if (m === 'GET' && p === '/api/docs') return json(res, { ok: true, docs: docsList });
  mm = p.match(/^\/api\/docs\/([^/]+)$/);
  if (m === 'GET' && mm) {
    const slug = decodeURIComponent(mm[1]);
    const meta = docsList.find((d) => d.slug === slug);
    if (!meta) return json(res, { ok: false, code: 'NOT_FOUND', error: 'документ не найден' }, 404);
    return json(res, { ok: true, slug, title: meta.title, group: meta.group, body: docBodies[slug] || '' });
  }
  if (m === 'GET' && p === '/api/keys') return json(res, { ok: true, keys: [{ key_id: 'k_1', prefix: 'iqd_mcp_ab12', scope: 'operator-all', role: 'operator', expires_at: NOW, revoked: false, created_at: NOW }] });
  if (m === 'POST' && p === '/api/keys') return json(res, { ok: true, key_id: 'k_2', role: 'operator', scope_id: body.scope_id, expires_in_seconds: 2592000, secret: 'iqd_mcp_secret_shown_once_123456', show_once: true });
  mm = p.match(/^\/api\/keys\/([^/]+)\/revoke$/);
  if (m === 'POST' && mm) return json(res, { ok: true, key_id: mm[1], revoked: true });
  if (m === 'GET' && p === '/api/scopes') return json(res, { ok: true, scopes: [{ scope_id: 'sc_1', name: 'operator-all', role: 'operator', products: ['*'], environments: ['*'], capabilities: ['deploy:execute', 'stack:read'], created_by: 'dashboard', created_at: NOW }], capabilities: ['stack:read', 'deploy:execute', 'deploy:rollback', 'release:register', 'secret:write', 'key:admin'] });
  if (m === 'POST' && p === '/api/scopes') return json(res, { ok: true, scope_id: 'sc_2', name: body.name, role: body.role });
  if (m === 'GET' && p === '/api/audit') return json(res, { ok: true, entries: [
    { seq: 2, actor_id: 'dashboard', actor_type: 'operator', key_role: 'admin', via: 'dashboard', tool_name: 'product.disable', target: 'shop-web', result: 'ok', timestamp: NOW, trace_id: 'tr_2', release_version: '', manifest_hash: '' },
    { seq: 1, actor_id: 'key_1', actor_type: 'agent', key_role: 'operator', via: 'mcp', tool_name: 'deploy_release', target: 'demo-api', result: 'error:GRANT_REQUIRED', timestamp: NOW, trace_id: 'tr_1', release_version: '1.2.0', manifest_hash: 'sha256:abc' }
  ] });
  return json(res, { ok: false, code: 'NOT_FOUND', error: 'нет заглушки для ' + m + ' ' + p }, 404);
}

const app = http.createServer(async (req, res) => {
  const u = new URL(req.url, 'http://127.0.0.1');
  if (u.pathname.startsWith('/api/')) return handleApi(req, res, u);
  if (u.pathname === '/' || u.pathname === '/index.html') {
    const b = fs.readFileSync(path.join(ASSETS, 'app.html'));
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8', 'Content-Length': b.length });
    return res.end(b);
  }
  if (u.pathname === '/assets/app.css') {
    const b = fs.readFileSync(path.join(ASSETS, 'app.css'));
    res.writeHead(200, { 'Content-Type': 'text/css; charset=utf-8', 'Content-Length': b.length });
    return res.end(b);
  }
  if (u.pathname === '/assets/app.js') {
    const b = fs.readFileSync(path.join(ASSETS, 'app.js'));
    res.writeHead(200, { 'Content-Type': 'application/javascript; charset=utf-8', 'Content-Length': b.length });
    return res.end(b);
  }
  res.writeHead(404); res.end('not found');
});

await new Promise((r) => app.listen(0, '127.0.0.1', r));
const appPort = app.address().port;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// свободный порт для CDP
const tmp = http.createServer();
await new Promise((r) => tmp.listen(0, '127.0.0.1', r));
const cdpPort = tmp.address().port;
await new Promise((r) => tmp.close(r));

const chrome = spawn(CHROME, [
  '--headless=new', '--no-sandbox', '--disable-gpu', '--hide-scrollbars',
  '--remote-debugging-port=' + cdpPort, '--user-data-dir=/tmp/iqd-smoke-profile-' + process.pid,
  'about:blank'
], { stdio: ['ignore', 'pipe', 'pipe'] });
let chromeErr = '';
chrome.stderr.on('data', (d) => { chromeErr += d.toString(); });

let version = null;
for (let i = 0; i < 100; i++) {
  try {
    const r = await fetch('http://127.0.0.1:' + cdpPort + '/json/version');
    if (r.ok) { version = await r.json(); break; }
  } catch { /* ещё не поднялся */ }
  await sleep(100);
}
if (!version) { console.error('chrome не поднялся:', chromeErr.slice(0, 800)); process.exit(1); }

const tgt = await (await fetch('http://127.0.0.1:' + cdpPort + '/json/new?about:blank', { method: 'PUT' })).json();
const ws = new WebSocket(tgt.webSocketDebuggerUrl);
await new Promise((r, j) => { ws.addEventListener('open', r); ws.addEventListener('error', j); });
let msgId = 0;
const pending = new Map();
const errors = [];
ws.addEventListener('message', (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) {
    const { resolve, reject } = pending.get(m.id);
    pending.delete(m.id);
    if (m.error) reject(new Error(JSON.stringify(m.error))); else resolve(m.result);
    return;
  }
  if (m.method === 'Runtime.exceptionThrown') {
    const d = m.params.exceptionDetails;
    errors.push('exception: ' + (d.exception && d.exception.description ? d.exception.description : d.text));
  }
  if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') {
    errors.push('console.error: ' + m.params.args.map((a) => a.value || a.description || '').join(' '));
  }
  if (m.method === 'Log.entryAdded' && m.params.entry.level === 'error') {
    errors.push('log: ' + m.params.entry.text + ' ' + (m.params.entry.url || ''));
  }
});
function cdp(method, params = {}) {
  const id = ++msgId;
  ws.send(JSON.stringify({ id, method, params }));
  return new Promise((resolve, reject) => pending.set(id, { resolve, reject }));
}
async function evalJS(expr) {
  const r = await cdp('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error('eval: ' + (r.exceptionDetails.exception && r.exceptionDetails.exception.description || r.exceptionDetails.text));
  return r.result ? r.result.value : undefined;
}
async function shot(name, width, height, fullPage = false) {
  await cdp('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: width < 500 });
  await sleep(150);
  let params = { format: 'png' };
  if (fullPage) {
    const m = await cdp('Page.getLayoutMetrics');
    const cs = m.cssContentSize || m.contentSize;
    params = { format: 'png', clip: { x: 0, y: 0, width: Math.min(cs.width, width), height: Math.min(cs.height, 4000), scale: 1 }, captureBeyondViewport: true };
  }
  const s = await cdp('Page.captureScreenshot', params);
  fs.writeFileSync(path.join(SHOT_DIR, 'iqd-shot-' + name + '.png'), Buffer.from(s.data, 'base64'));
}

await cdp('Runtime.enable');
await cdp('Page.enable');
await cdp('Log.enable');
await cdp('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
await cdp('Page.navigate', { url: 'http://127.0.0.1:' + appPort + '/' });
await sleep(900);

const results = {};
results.layoutVisible = await evalJS("!document.getElementById('layout').classList.contains('hidden')");
results.loginHidden = await evalJS("document.getElementById('login').classList.contains('hidden')");
results.ver = await evalJS("document.getElementById('ver').textContent");

// Обзор
results.overview = await evalJS(`(() => {
  const t = document.querySelector('[data-page="overview"]').innerText;
  return { len: t.length, hasBad: /undefined|NaN|\\[object/.test(t), kpis: document.querySelectorAll('#ov-kpis .kpi').length, rows: document.querySelectorAll('#ov-products tr').length, audit: document.querySelectorAll('#ov-audit tr').length, ops: document.querySelectorAll('#ov-ops .op').length, sample: t.slice(0, 300) };
})()`);
await shot('overview', 1440, 900, true);

async function visit(hash, sel, extra) {
  return await evalJS(`(async () => {
    const sleep = (ms) => new Promise(r => setTimeout(r, ms));
    location.hash = ${JSON.stringify(hash)};
    await sleep(420);
    const root = document.querySelector(${JSON.stringify(sel)});
    const t = root ? root.innerText : '';
    ${extra || ''}
    return { len: t.length, hasBad: /undefined|NaN|\\[object Object\\]/.test(t), text: t.slice(0, 500) };
  })()`);
}

results.products = await visit('#/products', '[data-page="products"]');
results.productDemo = await visit('#/products/demo-api', '[data-page="product"]');
await shot('product', 1440, 900, true);
results.productShop = await visit('#/products/shop-web', '[data-page="product"]');
results.productMissing = await visit('#/products/nope', '[data-page="product"]');

// Вкладки карточки
results.productTabs = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  location.hash = '#/products/demo-api';
  await sleep(350);
  const out = {};
  for (const tab of ['logs', 'releases', 'operations', 'secrets', 'settings', 'info']) {
    const b = document.querySelector('#pd-tabs button[data-tab="' + tab + '"]');
    if (!b) { out[tab] = 'NO BUTTON'; continue; }
    b.click();
    await sleep(350);
    const t = document.getElementById('pd-tab-body').innerText;
    out[tab] = { len: t.length, bad: /undefined|NaN|\\[object Object\\]/.test(t) };
  }
  return out;
})()`);

// Модалка выключения → подтверждение → состояние
results.disableFlow = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  location.hash = '#/products/blog';
  await sleep(400);
  const btn = Array.from(document.querySelectorAll('#pd-actions button')).find(b => b.textContent === 'Выключить');
  if (!btn) return { err: 'нет кнопки Выключить' };
  btn.click();
  await sleep(200);
  const modal = document.querySelector('#modal-root .modal');
  const mtext = modal ? modal.innerText : '';
  const okBtn = modal ? modal.querySelector('.actions .btn.danger') : null;
  if (!okBtn) return { err: 'нет кнопки подтверждения', mtext };
  const focused = document.activeElement ? document.activeElement.textContent : '';
  okBtn.click();
  await sleep(700);
  const t = document.querySelector('[data-page="product"]').innerText;
  return { modalText: mtext.slice(0, 320), hasNoDomainWarn: mtext.indexOf('нет домена') >= 0, focusOnCancel: focused === 'Отмена', after: t.slice(0, 260), hasDisabledBadge: t.indexOf('Выключен владельцем') >= 0 };
})()`);
await shot('product-disabled', 1440, 900, true);

results.enableFlow = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  const btn = Array.from(document.querySelectorAll('#pd-actions button')).find(b => b.textContent === 'Включить');
  if (!btn) return { err: 'нет кнопки Включить' };
  btn.click();
  await sleep(200);
  const okBtn = document.querySelector('#modal-root .modal .actions .btn.primary');
  if (!okBtn) return { err: 'нет подтверждения' };
  okBtn.click();
  await sleep(700);
  const t = document.querySelector('[data-page="product"]').innerText;
  return { after: t.slice(0, 200), active: t.indexOf('Работает') >= 0 };
})()`);

results.escModal = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  const btn = Array.from(document.querySelectorAll('#pd-actions button')).find(b => b.textContent === 'Заморозить');
  if (!btn) return 'нет кнопки';
  btn.click();
  await sleep(150);
  const had = !!document.querySelector('#modal-root .modal');
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  await sleep(150);
  return { opened: had, closed: !document.querySelector('#modal-root .modal') };
})()`);

results.ops = await visit('#/operations', '[data-page="operations"]');
results.opDetail = await visit('#/operations/op_need', '[data-page="operations"]');
await shot('operation', 1440, 900, true);
results.opMissing = await visit('#/operations/nope', '[data-page="operations"]');

// Деплой
results.deploy = await visit('#/deploy', '[data-page="deploy"]');
results.deployFlow = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  document.getElementById('img-ref').value = 'redis:7-alpine';
  document.getElementById('img-ref').dispatchEvent(new Event('input', { bubbles: true }));
  document.getElementById('resolve-btn').click();
  await sleep(450);
  const res = document.getElementById('resolve-res').textContent;
  document.getElementById('dep-product').value = 'demo-api';
  document.getElementById('dep-version').value = '1.3.0';
  document.getElementById('validate-btn').click();
  await sleep(450);
  const errs = document.getElementById('manifest-errors').innerText;
  const preview = document.getElementById('manifest-preview').textContent;
  return { res, errs: errs.slice(0, 200), previewLen: preview.length, previewHasDigest: preview.indexOf('sha256:0123456789') >= 0 };
})()`);
await shot('deploy', 1440, 900, true);
results.deployGitTab = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  document.querySelector('#deploy-tabs button[data-src="git"]').click();
  await sleep(150);
  const t = document.getElementById('deploy-git').innerText;
  return { visible: !document.getElementById('deploy-git').classList.contains('hidden'), len: t.length, text: t.slice(0, 160) };
})()`);

results.docs = await visit('#/docs', '[data-page="docs"]');
await shot('docs', 1440, 900, true);
results.docsSlug = await visit('#/docs/disable', '[data-page="docs"]');
results.docsMarkdown = await evalJS(`(() => {
  const b = document.getElementById('doc-body');
  return { h2: b.querySelectorAll('h2').length, table: b.querySelectorAll('table').length, code: b.querySelectorAll('code').length, list: b.querySelectorAll('li').length };
})()`);

// Доступ
results.accessTabs = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  location.hash = '#/access';
  await sleep(400);
  const out = {};
  for (const tab of ['keys', 'scopes', 'grants', 'secrets', 'freeze']) {
    const b = document.querySelector('#access-tabs button[data-at="' + tab + '"]');
    b.click();
    await sleep(420);
    const t = document.getElementById('access-body').innerText;
    out[tab] = { len: t.length, bad: /undefined|NaN|\\[object Object\\]/.test(t) };
  }
  // создать ключ → секрет показывается один раз
  document.querySelector('#access-tabs button[data-at="keys"]').click();
  await sleep(420);
  document.querySelector('#access-body .btn.primary').click();
  await sleep(500);
  const box = document.getElementById('key-secret-box');
  out.keySecretShown = !!(box && !box.classList.contains('hidden') && box.innerText.indexOf('iqd_mcp_secret_shown_once') >= 0);
  return out;
})()`);
await shot('access', 1440, 900, true);

results.audit = await visit('#/audit', '[data-page="audit"]');
await shot('audit', 1440, 900, true);
results.auditExpand = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  const row = document.querySelector('#audit-tbody tr.clickable');
  if (!row) return 'нет строк';
  row.click();
  await sleep(150);
  return { detail: !!document.querySelector('#audit-tbody tr.detail-row') };
})()`);

results.system = await visit('#/system', '[data-page="system"]');
await shot('system', 1440, 900, true);

// Тема
results.theme = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  const b = document.getElementById('theme-btn');
  b.click(); await sleep(80); const t1 = document.documentElement.getAttribute('data-theme');
  b.click(); await sleep(80); const t2 = document.documentElement.getAttribute('data-theme');
  b.click(); await sleep(80); const t3 = document.documentElement.getAttribute('data-theme');
  return [t1, t2, t3];
})()`);
// тёмная тема для скриншота
await evalJS(`(async () => { const sleep = (ms) => new Promise(r => setTimeout(r, ms)); location.hash = '#/overview'; await sleep(400); document.documentElement.setAttribute('data-theme', 'dark'); await sleep(100); })()`);
await shot('overview-dark', 1440, 900, false);
await evalJS(`(async () => { const sleep = (ms) => new Promise(r => setTimeout(r, ms)); document.documentElement.setAttribute('data-theme', 'light'); location.hash = '#/products/demo-api'; await sleep(450); })()`);
await shot('product-dark', 1440, 900, false);

// Мобильная ширина
await evalJS(`(async () => { const sleep = (ms) => new Promise(r => setTimeout(r, ms)); document.documentElement.setAttribute('data-theme', 'auto'); location.hash = '#/overview'; await sleep(450); })()`);
await cdp('Emulation.setDeviceMetricsOverride', { width: 360, height: 780, deviceScaleFactor: 1, mobile: true });
await sleep(300);
results.mobile = await evalJS(`(() => ({ scrollW: document.documentElement.scrollWidth, innerW: window.innerWidth, overflowX: document.documentElement.scrollWidth > window.innerWidth + 1, wraps: Array.from(document.querySelectorAll('[data-page="overview"] .tbl-wrap')).map(w => ({ sw: w.scrollWidth, cw: w.clientWidth, tableW: w.querySelector('table') ? w.querySelector('table').getBoundingClientRect().width : 0, first: w.querySelector('tbody tr') ? w.querySelector('tbody tr').innerText.slice(0, 60) : '' })) }))()`);
await shot('mobile-overview', 360, 780, true);
await evalJS(`(async () => { const sleep = (ms) => new Promise(r => setTimeout(r, ms)); location.hash = '#/products'; await sleep(450); })()`);
results.mobileProducts = await evalJS(`(() => ({ scrollW: document.documentElement.scrollWidth, innerW: window.innerWidth, overflowX: document.documentElement.scrollWidth > window.innerWidth + 1 }))()`);
await shot('mobile-products', 360, 780, true);

// Выход
results.logout = await evalJS(`(async () => {
  const sleep = (ms) => new Promise(r => setTimeout(r, ms));
  document.getElementById('logout-btn').click();
  await sleep(400);
  return { loginShown: !document.getElementById('login').classList.contains('hidden'), layoutHidden: document.getElementById('layout').classList.contains('hidden') };
})()`);

results.errors = errors;
results.apiCalls = apiCalls;
console.log(JSON.stringify(results, null, 2));

ws.close();
chrome.kill();
app.close();
setTimeout(() => process.exit(0), 300);
