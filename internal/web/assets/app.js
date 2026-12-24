// Дашборд IQDeployMCP (work 016). Без внешних зависимостей и небезопасного DOM:
// CSP default-src 'self'; весь текст — через textContent/DOM API.
(function () {
  'use strict';

  // ---------- DOM-помощники ----------
  function $(s, r) { return (r || document).querySelector(s); }
  function $$(s, r) { return Array.prototype.slice.call((r || document).querySelectorAll(s)); }
  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }
  function clear(n) { while (n && n.firstChild) n.removeChild(n.firstChild); }
  function val(sel) { var n = $(sel); return n ? String(n.value || '') : ''; }

  var STATE_LABEL = {
    active: ['Работает', 'ok'],
    disabled: ['Выключен владельцем', 'warn'],
    frozen: ['Заморожен', 'muted'],
    degraded: ['Деградация', 'warn'],
    failed: ['Ошибка', 'danger']
  };
  var OP_STATUS = {
    QUEUED: ['в очереди', 'muted'],
    RUNNING: ['выполняется', 'info'],
    SUCCEEDED: ['успешно', 'ok'],
    FAILED_SAFE: ['ошибка', 'danger'],
    ROLLED_BACK: ['откатан', 'warn'],
    CANCELLED: ['отменён', 'muted'],
    NEEDS_HUMAN: ['нужен человек', 'warn'],
    RESOLVED: ['разрешён', 'ok']
  };
  var DANGER_CAPS = { 'deploy:execute': true, 'deploy:rollback': true, 'release:register': true, 'secret:write': true };

  function badge(text, cls) {
    var b = el('span', 'badge ' + (cls || 'muted'));
    b.appendChild(el('span', 'dot ' + (cls === 'ok' ? 'ok' : cls === 'warn' ? 'warn' : cls === 'danger' ? 'danger' : cls === 'info' ? 'info' : '')));
    b.appendChild(document.createTextNode(text));
    return b;
  }
  function stateBadge(p) {
    var m = STATE_LABEL[p.state] || ['—', 'muted'];
    if (p.state === 'disabled' && p.disabled_at) return badge(m[0] + ' · ' + fmtTime(p.disabled_at), m[1]);
    return badge(m[0], m[1]);
  }
  function opBadge(status) {
    var m = OP_STATUS[status] || [status || '—', 'muted'];
    return badge(m[0], m[1]);
  }
  function resultBadge(result) {
    var r = String(result || '');
    if (r === 'ok') return badge('ok', 'ok');
    if (r === 'accepted') return badge('accepted', 'info');
    if (r.indexOf('error') === 0 || r === 'failed') return badge(r, 'danger');
    if (r === 'unhealthy') return badge(r, 'warn');
    return badge(r || '—', 'muted');
  }
  function fmtBytes(n) {
    n = Number(n || 0);
    if (!n || n < 0) return '0 Б';
    if (n < 1024) return n + ' Б';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' КБ';
    if (n < 1024 * 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + ' МБ';
    return (n / 1024 / 1024 / 1024).toFixed(2) + ' ГБ';
  }
  function fmtPercent(v) { return (Number(v || 0)).toFixed(1); }
  function fmtUptime(sec) {
    sec = Math.max(0, Number(sec || 0));
    if (sec < 60) return Math.floor(sec) + ' с';
    if (sec < 3600) return Math.floor(sec / 60) + ' мин';
    if (sec < 86400) return Math.floor(sec / 3600) + ' ч';
    return Math.floor(sec / 86400) + ' д';
  }
  function pad2(n) { return n < 10 ? '0' + n : String(n); }
  function fmtTime(iso) {
    if (!iso) return '—';
    var d = new Date(iso);
    if (isNaN(d.getTime())) return String(iso);
    var now = new Date();
    var hm = pad2(d.getHours()) + ':' + pad2(d.getMinutes());
    if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return hm;
    return pad2(d.getDate()) + '.' + pad2(d.getMonth() + 1) + ' ' + hm;
  }
  function shortDigest(d) {
    d = String(d || '');
    if (d.length <= 22) return d || '—';
    return d.slice(0, 15) + '…' + d.slice(-6);
  }
  function newKey() {
    return 'op_' + Date.now().toString(36) + Math.random().toString(36).slice(2, 10);
  }
  function errText(j) { return (j && (j.error || j.message)) || 'ошибка'; }

  // ---------- Состояние ----------
  var state = {
    session: null,
    route: { page: 'overview', id: null },
    overview: null,
    products: [],
    prodFilter: 'all',
    prodSearch: '',
    detail: null,
    detailTab: 'info',
    currentProductId: null,
    logs: null,
    logsErr: '',
    secrets: null,
    secretsErr: '',
    ops: [],
    opFilter: 'all',
    opDetail: null,
    opErr: '',
    docsList: [],
    docSlug: null,
    docCache: {},
    docsSearch: '',
    accessTab: 'keys',
    pendingKeySecret: null,
    keys: [],
    scopes: [],
    caps: [],
    grants: [],
    accessSecretsProduct: '',
    accessSecrets: null,
    audit: [],
    auditOpen: null,
    auditToolsPopulated: false,
    system: null,
    edge: null,
    deploy: { src: 'image', resolved: null, errors: null, busy: false },
    deployProduct: '',
    lastUpdated: 0,
    pollTimer: null,
    retryFn: null
  };

  // ---------- API ----------
  function api(method, path, body) {
    var opt = { method: method, credentials: 'same-origin', headers: {} };
    if (body !== undefined && body !== null) {
      opt.headers['Content-Type'] = 'application/json';
      opt.body = JSON.stringify(body);
    }
    return fetch(path, opt).then(function (r) {
      return r.text().then(function (txt) {
        var j;
        try { j = txt ? JSON.parse(txt) : {}; } catch (e) { j = { ok: false, error: 'HTTP ' + r.status }; }
        j._status = r.status;
        return j;
      });
    }, function () { return { ok: false, _status: 0, error: 'сеть недоступна' }; });
  }
  function apiOrLogin(method, path, body) {
    return api(method, path, body).then(function (j) {
      if (j._status === 401) {
        showLogin('Сессия истекла — войдите заново');
        return Promise.reject({ handled: true });
      }
      return j;
    });
  }

  // ---------- Тема ----------
  function applyTheme(theme) {
    if (theme !== 'light' && theme !== 'dark') theme = 'auto';
    document.documentElement.setAttribute('data-theme', theme);
    try { localStorage.setItem('iqd-theme', theme); } catch (e) { /* приватный режим */ }
    var b = $('#theme-btn');
    if (b) b.textContent = theme === 'auto' ? '◐ Тема: авто' : (theme === 'dark' ? '☾ Тема: тёмная' : '☀ Тема: светлая');
  }
  function cycleTheme() {
    var cur = document.documentElement.getAttribute('data-theme') || 'auto';
    var next = cur === 'auto' ? 'light' : cur === 'light' ? 'dark' : 'auto';
    applyTheme(next);
    toast('Тема: ' + (next === 'auto' ? 'как в системе' : next === 'dark' ? 'тёмная' : 'светлая'));
  }

  // ---------- Тост, баннер, модалка ----------
  function toast(text, isErr) {
    var box = $('#toasts');
    if (!box) return;
    var t = el('div', 't' + (isErr ? ' err' : ''), text);
    box.appendChild(t);
    setTimeout(function () { if (t.parentNode) t.parentNode.removeChild(t); }, 4500);
  }
  function showBanner(text, cls, retry) {
    var b = $('#banner');
    $('#banner-text').textContent = text;
    b.className = 'banner' + (cls ? ' ' + cls : '');
    state.retryFn = retry || null;
    $('#banner-retry').classList.toggle('hidden', !retry);
  }
  function hideBanner() {
    var b = $('#banner');
    if (b) b.classList.add('hidden');
    state.retryFn = null;
  }

  function openModal(opts) {
    var root = $('#modal-root');
    clear(root);
    var prevFocus = document.activeElement;
    var back = el('div', 'modal-back');
    var m = el('div', 'modal' + (opts.wide ? ' wide' : ''));
    m.setAttribute('role', 'dialog');
    m.setAttribute('aria-modal', 'true');
    var title = el('h2', '', opts.title || '');
    title.id = 'modal-title';
    m.setAttribute('aria-labelledby', 'modal-title');
    m.appendChild(title);
    var body = el('div');
    m.appendChild(body);
    var errBox = el('div', 'err');
    m.appendChild(errBox);
    var actions = el('div', 'actions');
    var cancel = el('button', 'btn', opts.cancelText || 'Отмена');
    cancel.type = 'button';
    var ok = el('button', 'btn ' + (opts.danger ? 'danger' : 'primary'), opts.okText || 'OK');
    ok.type = 'button';
    if (opts.disabled) ok.disabled = true;
    actions.appendChild(cancel);
    actions.appendChild(ok);
    m.appendChild(actions);
    var ctx = { body: body, ok: ok, cancel: cancel, err: errBox, close: close, modal: m };
    if (opts.build) opts.build(body, ctx);
    function close() {
      clear(root);
      document.removeEventListener('keydown', onKey);
      if (prevFocus && prevFocus.focus) { try { prevFocus.focus(); } catch (e) { /* ignore */ } }
    }
    function onKey(e) {
      if (e.key === 'Escape') { e.preventDefault(); close(); return; }
      if (e.key === 'Tab') {
        var f = $$('button, input, select, textarea, a[href]', m).filter(function (n) { return !n.disabled && n.offsetParent !== null; });
        if (!f.length) return;
        var first = f[0], last = f[f.length - 1];
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
      }
    }
    back.addEventListener('click', function (e) { if (e.target === back && !opts.danger) close(); });
    cancel.addEventListener('click', close);
    ok.addEventListener('click', function () {
      if (ok.disabled) return;
      var res;
      try { res = opts.onOk ? opts.onOk(ctx) : undefined; } catch (e) { errBox.textContent = e.message || String(e); return; }
      if (res === false) return;
      if (res && typeof res.then === 'function') {
        var oldText = ok.textContent;
        ok.disabled = true; cancel.disabled = true; ok.textContent = '…';
        res.then(function (keepOpen) {
          ok.disabled = false; cancel.disabled = false; ok.textContent = oldText;
          if (keepOpen !== false) close();
        }, function (e) {
          ok.disabled = false; cancel.disabled = false; ok.textContent = oldText;
          if (e && e.handled) { close(); return; }
          errBox.textContent = (e && (e.error || e.message)) || 'ошибка';
        });
        return;
      }
      close();
    });
    document.addEventListener('keydown', onKey);
    root.appendChild(back);
    back.appendChild(m);
    if (opts.danger) cancel.focus();
    else if (!ok.disabled) ok.focus();
    else cancel.focus();
    return ctx;
  }

  // ---------- Вход и сессия ----------
  function stopPoll() {
    if (state.pollTimer) { clearTimeout(state.pollTimer); state.pollTimer = null; }
  }
  function showLogin(msg) {
    stopPoll();
    state.session = null;
    var layout = $('#layout');
    if (layout) layout.classList.add('hidden');
    var login = $('#login');
    if (login) login.classList.remove('hidden');
    var err = $('#login-err');
    if (err) err.textContent = msg || '';
    var inp = $('#login-token');
    if (inp) { inp.value = ''; inp.focus(); }
  }
  function enterApp() {
    $('#login').classList.add('hidden');
    $('#layout').classList.remove('hidden');
    $('#ver').textContent = 'v' + (state.session.version || '');
    route();
  }
  function loadSession() {
    return api('GET', '/api/session').then(function (s) {
      if (s.ok) { state.session = s; enterApp(); } else showLogin('');
    });
  }

  // ---------- Роутинг и опрос ----------
  var PAGES = ['overview', 'products', 'product', 'deploy', 'operations', 'docs', 'access', 'audit', 'system'];
  function parseRoute() {
    var raw = (location.hash || '#/overview').replace(/^#\/?/, '');
    var parts = raw.split('/').filter(function (x) { return x.length > 0; });
    var page = parts[0] || 'overview';
    var id = parts[1] ? decodeURIComponent(parts[1]) : null;
    return { page: page, id: id };
  }
  function route() {
    if (!state.session) return;
    var r = parseRoute();
    var page = r.page;
    if (page === 'products' && r.id) page = 'product';
    if (PAGES.indexOf(page) < 0) page = 'overview';
    if (page === 'product' && state.currentProductId !== r.id) {
      state.currentProductId = r.id;
      state.detailTab = 'info';
      state.logs = null;
      state.logsErr = '';
      state.secrets = null;
      state.secretsErr = '';
      state.detail = null;
    }
    state.route = { page: page, id: r.id };
    hideBanner();
    $$('[data-page]').forEach(function (s) { s.classList.toggle('hidden', s.getAttribute('data-page') !== page); });
    var navKey = page === 'product' ? 'products' : page;
    $$('#nav a').forEach(function (a) { a.classList.toggle('active', a.getAttribute('data-view') === navKey); });
    stopPoll();
    if (page === 'overview') loadOverview();
    else if (page === 'products') loadProducts();
    else if (page === 'product') loadDetail(r.id);
    else if (page === 'deploy') renderDeploy();
    else if (page === 'operations') { if (r.id) loadOperation(r.id); else loadOps(); }
    else if (page === 'docs') loadDocs(r.id);
    else if (page === 'access') loadAccess();
    else if (page === 'audit') loadAudit();
    else if (page === 'system') loadSystem();
    schedulePoll();
  }
  function schedulePoll() {
    stopPoll();
    if (!state.session) return;
    var page = state.route.page;
    var ms = 0;
    if (page === 'overview' || page === 'products' || page === 'product') ms = 5000;
    if (page === 'operations' && state.route.id) ms = 3000;
    if (!ms) return;
    state.pollTimer = setTimeout(function () {
      if (!document.hidden) silentRefresh();
      schedulePoll();
    }, ms);
  }
  function silentRefresh() {
    var page = state.route.page;
    if (page === 'overview') loadOverview(true);
    else if (page === 'products') loadProducts(true);
    else if (page === 'product' && state.route.id) loadDetail(state.route.id, true);
    else if (page === 'operations' && state.route.id) loadOperation(state.route.id, true);
  }
  function markUpdated() {
    state.lastUpdated = Date.now();
    tickUpdated();
  }
  function tickUpdated() {
    var n = $('#updated');
    if (!n) return;
    if (!state.lastUpdated) { n.textContent = ''; return; }
    var s = Math.floor((Date.now() - state.lastUpdated) / 1000);
    n.textContent = s <= 1 ? 'обновлено только что' : 'обновлено ' + s + ' с назад';
  }
  function setNodePill(status, text) {
    var p = $('#node-pill');
    if (!p) return;
    clear(p);
    var cls = status === 'ok' ? 'ok' : status === 'degraded' ? 'warn' : 'danger';
    p.appendChild(el('span', 'dot ' + cls));
    p.appendChild(document.createTextNode(' ' + text));
  }

  // ---------- Обзор ----------
  function loadOverview(silent) {
    return apiOrLogin('GET', '/api/overview').then(function (j) {
      if (!j.ok) {
        if (!silent) showBanner('Не удалось получить обзор: ' + errText(j) + ' — данные могли устареть', 'danger', function () { loadOverview(); });
        setNodePill('danger', 'узел: недоступен');
        return;
      }
      hideBanner();
      state.overview = j;
      if (j.products) state.products = j.products;
      markUpdated();
      renderOverview();
    }).catch(function () {});
  }
  function kpi(label, value, sub, cls) {
    var d = el('div', 'kpi ' + (cls || ''));
    d.appendChild(el('div', 'label', label));
    d.appendChild(el('div', 'val', String(value)));
    if (sub) d.appendChild(el('div', 'sub', sub));
    return d;
  }
  function renderOverview() {
    var ov = state.overview;
    if (!ov) return;
    var c = ov.counts || {};
    var node = ov.node || {};
    var activeOps = ov.active_operations || [];
    var needHuman = activeOps.filter(function (o) { return o.status === 'NEEDS_HUMAN'; }).length;
    var attention = (c.frozen || 0) + (c.degraded || 0) + (c.failed || 0) + needHuman;
    var disk = node.disk || {};
    var k = $('#ov-kpis');
    clear(k);
    k.appendChild(kpi('Продуктов', c.total || 0, '', 'muted'));
    k.appendChild(kpi('Работают', c.active || 0, '', 'ok'));
    k.appendChild(kpi('Выключены', c.disabled || 0, 'владельцем', 'warn'));
    k.appendChild(kpi('Требуют внимания', attention, 'деградация / заморозка / NEEDS_HUMAN', attention > 0 ? 'warn' : ''));
    k.appendChild(kpi('Диск', (disk.percent || 0) + '%', fmtBytes(disk.free_bytes) + ' свободно', (disk.percent || 0) >= 90 ? 'danger' : (disk.percent || 0) >= 75 ? 'warn' : ''));

    // Здоровье узла
    var h = $('#ov-health');
    clear(h);
    function hitem(dot, text, extra) {
      var s = el('span', 'hitem');
      s.appendChild(el('span', 'dot ' + (dot || '')));
      s.appendChild(document.createTextNode(text));
      if (extra) s.appendChild(extra);
      h.appendChild(s);
    }
    hitem(node.executor_ok ? 'ok' : 'danger', 'executor: ' + (node.executor_ok ? 'ok' : 'недоступен'));
    hitem(node.docker_ok ? 'ok' : 'warn', node.docker_ok ? 'Docker ' + (node.docker_version || '') : 'Docker недоступен');
    var edge = node.edge || {};
    var edgeDot = edge.mode === 'disabled' ? '' : (edge.reachable ? 'ok' : 'warn');
    var edgeText = 'edge: ' + (edge.mode || 'disabled');
    if (edge.url) edgeText += ' · ' + edge.url;
    if (edge.mode && edge.mode !== 'disabled') edgeText += edge.reachable ? ' · доступен' : ' · недоступен';
    hitem(edgeDot, edgeText);
    hitem((disk.percent || 0) >= 90 ? 'danger' : (disk.percent || 0) >= 75 ? 'warn' : 'ok',
      'диск: ' + (disk.percent || 0) + '% · ' + fmtBytes(disk.free_bytes) + ' свободно');
    var pf = node.platform || {};
    var supportCls = pf.support === 'supported' ? 'ok' : pf.support === 'unsupported' ? 'warn' : 'danger';
    var pfText = (pf.os || '—') + (pf.windows_build ? ' (build ' + pf.windows_build + ')' : '') + ' · ' + (pf.arch || '');
    hitem(pf.support === 'supported' ? 'ok' : 'warn', pfText, badge('support: ' + (pf.support || '—'), supportCls));

    // Активные операции
    var card = $('#ov-ops-card');
    var ao = $('#ov-ops');
    clear(ao);
    if (activeOps.length === 0) card.classList.add('hidden');
    else {
      card.classList.remove('hidden');
      activeOps.forEach(function (o) {
        var row = el('div', 'op');
        row.appendChild(opBadge(o.status));
        row.appendChild(el('span', 'mono', o.operation_id));
        row.appendChild(el('span', '', o.kind + ' ' + o.product_id + ' · шаг ' + (o.step || '—')));
        var a = el('a', 'btn sm ghost ml-auto', 'Открыть');
        a.href = '#/operations/' + encodeURIComponent(o.operation_id);
        row.appendChild(a);
        ao.appendChild(row);
      });
    }

    // Продукты
    var tb = $('#ov-products');
    clear(tb);
    var products = ov.products || [];
    if (!products.length) {
      var tr = el('tr');
      var td = el('td', 'empty', 'Продуктов пока нет — задеплойте первый');
      td.colSpan = 7;
      tr.appendChild(td);
      tb.appendChild(tr);
    } else {
      products.forEach(function (p) { tb.appendChild(productRow(p)); });
    }

    // Аудит
    var ab = $('#ov-audit');
    clear(ab);
    (ov.recent_audit || []).forEach(function (e) {
      var tr = el('tr');
      var t1 = el('td', 'mono', fmtTime(e.timestamp)); t1.setAttribute('data-label', 'Когда'); tr.appendChild(t1);
      var t2 = el('td', 'mono', (e.actor_type || '') + ':' + (e.actor_id || '')); t2.setAttribute('data-label', 'Кто'); tr.appendChild(t2);
      var t3 = el('td', 'mono', e.tool_name || ''); t3.setAttribute('data-label', 'Что'); tr.appendChild(t3);
      var t4 = el('td', 'mono', e.target || '—'); t4.setAttribute('data-label', 'Цель'); tr.appendChild(t4);
      var t5 = el('td'); t5.setAttribute('data-label', 'Итог'); t5.appendChild(resultBadge(e.result)); tr.appendChild(t5);
      ab.appendChild(tr);
    });

    // Верхняя панель и счётчики навигации
    var degraded = !node.docker_ok || !node.executor_ok || (disk.percent || 0) >= 90;
    setNodePill(degraded ? 'degraded' : 'ok', degraded ? 'узел: degraded' : 'узел: ok');
    $('#nav-prod-count').textContent = String(c.total || 0);
    $('#nav-op-count').textContent = String(activeOps.length);
  }

  // ---------- Продукты ----------
  function loadProducts(silent) {
    return apiOrLogin('GET', '/api/products').then(function (j) {
      if (!j.ok) {
        if (!silent) showBanner('Не удалось получить продукты: ' + errText(j) + ' — данные могли устареть', 'danger', function () { loadProducts(); });
        return;
      }
      hideBanner();
      state.products = j.products || [];
      markUpdated();
      $('#nav-prod-count').textContent = String(state.products.length);
      if (state.route.page === 'products') renderProducts();
    }).catch(function () {});
  }
  function productRow(p) {
    var tr = el('tr');
    var tdName = el('td');
    tdName.setAttribute('data-label', 'Продукт');
    var a = el('a', 'prod-name', p.product_id);
    a.href = '#/products/' + encodeURIComponent(p.product_id);
    tdName.appendChild(a);
    tdName.appendChild(el('div', 'prod-sub', p.profile || ''));
    tr.appendChild(tdName);
    var tdS = el('td'); tdS.setAttribute('data-label', 'Состояние'); tdS.appendChild(stateBadge(p)); tr.appendChild(tdS);
    var tdV = el('td', 'mono'); tdV.setAttribute('data-label', 'Версия / слот');
    tdV.textContent = (p.version || '—') + ' · ' + (p.slot ? 'слот ' + p.slot : '—'); tr.appendChild(tdV);
    var tdD = el('td', 'mono'); tdD.setAttribute('data-label', 'Домен'); tdD.textContent = p.domain || '—'; tr.appendChild(tdD);
    var tdC = el('td'); tdC.setAttribute('data-label', 'Контейнеры');
    var ct = p.containers || { running: 0, total: 0 };
    tdC.textContent = ct.running + '/' + ct.total; tr.appendChild(tdC);
    var tdM = el('td'); tdM.setAttribute('data-label', 'CPU / память');
    tdM.textContent = fmtPercent(p.cpu_percent) + ' CPU · ' + fmtBytes(p.memory_bytes); tr.appendChild(tdM);
    var tdA = el('td');
    var box = el('div', 'row-actions');
    var open = el('a', 'btn sm ghost', 'Открыть');
    open.href = '#/products/' + encodeURIComponent(p.product_id);
    box.appendChild(open);
    if (p.state === 'disabled') {
      var en = el('button', 'btn sm', 'Включить');
      en.type = 'button';
      en.addEventListener('click', function () { askEnable(p); });
      box.appendChild(en);
    } else {
      var dis = el('button', 'btn sm danger-ghost', 'Выключить');
      dis.type = 'button';
      dis.addEventListener('click', function () { askDisable(p); });
      box.appendChild(dis);
    }
    tdA.appendChild(box);
    tr.appendChild(tdA);
    return tr;
  }
  function renderProducts() {
    var tb = $('#products-tbody');
    clear(tb);
    var q = state.prodSearch.toLowerCase();
    var list = state.products.filter(function (p) {
      var st = p.state;
      var okFilter = state.prodFilter === 'all' ||
        (state.prodFilter === 'problem' ? (st === 'degraded' || st === 'failed') : st === state.prodFilter);
      if (!okFilter) return false;
      if (!q) return true;
      return (String(p.product_id || '') + ' ' + String(p.domain || '')).toLowerCase().indexOf(q) >= 0;
    });
    if (!list.length) {
      var tr = el('tr');
      var td = el('td', 'empty');
      if (!state.products.length) {
        td.appendChild(document.createTextNode('Продуктов пока нет. '));
        var a = el('a', '', 'Задеплоить первый →');
        a.href = '#/deploy';
        td.appendChild(a);
      } else {
        td.textContent = 'Нет продуктов в этом фильтре';
      }
      td.colSpan = 7;
      tr.appendChild(td);
      tb.appendChild(tr);
      return;
    }
    list.forEach(function (p) { tb.appendChild(productRow(p)); });
  }

  // ---------- Карточка продукта ----------
  function loadDetail(id, silent) {
    return apiOrLogin('GET', '/api/products/' + encodeURIComponent(id)).then(function (j) {
      if (!j.ok) {
        if (j._status === 404) { state.detail = null; renderDetailMissing(id); return; }
        if (!silent) showBanner('Не удалось получить продукт: ' + errText(j) + ' — данные могли устареть', 'danger', function () { loadDetail(id); });
        return;
      }
      hideBanner();
      state.detail = j;
      markUpdated();
      if (state.route.page === 'product' && state.route.id === id) {
        renderProduct();
        if (state.detailTab === 'logs') loadLogs(id, true);
      }
    }).catch(function () {});
  }
  function renderDetailMissing(id) {
    $('#pd-name').textContent = id || '—';
    $('#pd-sub').textContent = 'продукт не найден';
    clear($('#pd-actions'));
    clear($('#pd-kpis'));
    var body = $('#pd-tab-body');
    clear(body);
    var c = el('div', 'callout warn', 'Продукт «' + id + '» не найден. Возможно, он ещё не создан — зарегистрируйте релиз в разделе «Деплой».');
    body.appendChild(c);
  }
  function renderProduct() {
    var d = state.detail;
    if (!d || !d.product) return;
    var p = d.product;
    $('#pd-name').textContent = p.product_id;
    var sub = p.profile + ' · политика ' + (p.deploy_policy || '—');
    if (d.domains && d.domains.length) sub += ' · ' + d.domains.join(', ');
    else if (p.domain) sub += ' · ' + p.domain;
    $('#pd-sub').textContent = sub;

    var acts = $('#pd-actions');
    clear(acts);
    if (p.domain) {
      var l = el('a', 'btn sm ghost', 'Открыть домен ↗');
      l.href = 'https://' + p.domain;
      l.target = '_blank';
      l.rel = 'noopener noreferrer';
      acts.appendChild(l);
    }
    if (p.state === 'disabled') {
      var b2 = el('button', 'btn sm primary', 'Включить');
      b2.type = 'button';
      b2.addEventListener('click', function () { askEnable(p); });
      acts.appendChild(b2);
      var b3 = el('button', 'btn sm', 'Плашка пользователя');
      b3.type = 'button';
      b3.addEventListener('click', function () { showMaintenance(p); });
      acts.appendChild(b3);
    } else {
      var b1 = el('button', 'btn sm danger-ghost', 'Выключить');
      b1.type = 'button';
      b1.addEventListener('click', function () { askDisable(p); });
      acts.appendChild(b1);
      if (p.frozen) {
        var bf = el('button', 'btn sm', 'Разморозить');
        bf.type = 'button';
        bf.addEventListener('click', function () { askFreeze(p, false); });
        acts.appendChild(bf);
      } else {
        var bfz = el('button', 'btn sm', 'Заморозить');
        bfz.type = 'button';
        bfz.addEventListener('click', function () { askFreeze(p, true); });
        acts.appendChild(bfz);
      }
    }
    var redeploy = el('button', 'btn sm ghost', 'Перевыложить');
    redeploy.type = 'button';
    redeploy.addEventListener('click', function () {
      state.deployProduct = p.product_id;
      location.hash = '#/deploy';
    });
    acts.appendChild(redeploy);
    if ((d.releases || []).length > 1) {
      var rb = el('button', 'btn sm ghost', 'Откатить…');
      rb.type = 'button';
      rb.addEventListener('click', function () { setDetailTab('releases'); });
      acts.appendChild(rb);
    }

    // KPI продукта
    var containers = d.containers || [];
    var cpu = 0, mem = 0, maxUp = 0, health = '—', anyHealthy = false, anyUnhealthy = false, anyStarting = false, running = 0;
    containers.forEach(function (c) {
      cpu += Number(c.cpu_percent || 0);
      mem += Number(c.memory_bytes || 0);
      if (c.running) running++;
      if (c.role !== 'db' && c.role !== 'initvol' && c.role !== 'page') {
        if (c.uptime_seconds > maxUp) maxUp = c.uptime_seconds;
        if (c.health === 'healthy') anyHealthy = true;
        else if (c.health === 'unhealthy') anyUnhealthy = true;
        else if (c.health === 'starting') anyStarting = true;
      }
    });
    if (anyUnhealthy) health = 'unhealthy'; else if (anyStarting) health = 'starting'; else if (anyHealthy) health = 'healthy';
    var st = STATE_LABEL[p.state] || ['—', 'muted'];
    var k = $('#pd-kpis');
    clear(k);
    k.appendChild(kpi('Состояние', st[0], p.state === 'disabled' && p.disabled_at ? 'выключен ' + fmtTime(p.disabled_at) : (p.frozen ? 'заморожен' : ''), p.state === 'disabled' ? 'warn' : p.state === 'frozen' ? 'muted' : p.state === 'active' ? 'ok' : p.state === 'failed' ? 'danger' : 'warn'));
    k.appendChild(kpi('Версия / слот', (p.version || '—') + ' · ' + (p.slot || '—'), p.active_release ? shortDigest(p.active_release) : 'релиз не активен', ''));
    k.appendChild(kpi('CPU / память', fmtPercent(cpu) + ' / ' + fmtBytes(mem), 'контейнеров запущено: ' + running + '/' + containers.length, ''));
    k.appendChild(kpi('Uptime / health', maxUp ? fmtUptime(maxUp) : '—', 'health: ' + health, health === 'unhealthy' ? 'danger' : ''));

    // Вкладки
    $$('#pd-tabs button').forEach(function (b) {
      var on = b.getAttribute('data-tab') === state.detailTab;
      b.classList.toggle('active', on);
      b.setAttribute('aria-selected', on ? 'true' : 'false');
    });
    var body = $('#pd-tab-body');
    clear(body);
    if (state.detailTab === 'info') renderTabInfo(body, d);
    else if (state.detailTab === 'logs') renderTabLogs(body, p);
    else if (state.detailTab === 'releases') renderTabReleases(body, d);
    else if (state.detailTab === 'operations') renderTabOperations(body, d);
    else if (state.detailTab === 'secrets') renderTabSecrets(body, p);
    else renderTabSettings(body, d);
  }
  function setDetailTab(tab) {
    state.detailTab = tab;
    if (!state.detail) return;
    renderProduct();
    if (tab === 'logs') loadLogs(state.currentProductId, false);
    if (tab === 'secrets') loadSecretsForProduct(state.currentProductId);
  }
  function renderTabInfo(body, d) {
    var p = d.product;
    var wrap = el('div', 'grid2');
    var left = el('div');
    left.appendChild(el('h3', '', 'Контейнеры'));
    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['Имя', 'Роль', 'Статус', 'Health', 'Restarts', 'Uptime', 'CPU / память'].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    (d.containers || []).forEach(function (c) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', c.name));
      tr.appendChild(el('td', '', c.role || '—'));
      tr.appendChild(el('td', '', (c.status || '—') + (c.running ? '' : ' (остановлен)')));
      tr.appendChild(el('td', '', c.health || '—'));
      tr.appendChild(el('td', '', String(c.restarts || 0)));
      tr.appendChild(el('td', '', c.running ? fmtUptime(c.uptime_seconds) : '—'));
      tr.appendChild(el('td', '', fmtPercent(c.cpu_percent) + ' / ' + fmtBytes(c.memory_bytes)));
      tbody.appendChild(tr);
    });
    if (!(d.containers || []).length) {
      var tr0 = el('tr');
      var td0 = el('td', 'empty', 'Контейнеров нет — продукт ещё не выкладывался');
      td0.colSpan = 7;
      tr0.appendChild(td0);
      tbody.appendChild(tr0);
    }
    t.appendChild(tbody);
    tw.appendChild(t);
    left.appendChild(tw);
    wrap.appendChild(left);

    var right = el('div');
    right.appendChild(el('h3', '', 'Сведения'));
    var dl = el('dl', 'dl');
    function row(k, v) { dl.appendChild(el('dt', '', k)); dl.appendChild(el('dd', '', v)); }
    row('Профиль', p.profile || '—');
    row('Политика деплоя', p.deploy_policy || '—');
    if (d.db) row('БД', (d.db.engine || '—') + ' · ' + (d.db.mode || '—') + (d.db.schema_version ? ' · схема ' + d.db.schema_version : ''));
    else row('БД', 'нет');
    row('Домены', (d.domains && d.domains.length) ? d.domains.join(', ') : '—');
    var maint = d.maintenance || {};
    row('Заглушка', (maint.flag ? 'включена (503)' : 'выключена') + (maint.custom ? ' · владельческая страница' : ''));
    if (p.last_operation) row('Последняя операция', p.last_operation.operation_id + ' · ' + p.last_operation.kind + ' · ' + p.last_operation.status);
    else row('Последняя операция', '—');
    row('Активный релиз', p.active_release ? shortDigest(p.active_release) : '—');
    right.appendChild(dl);
    if (p.state === 'disabled') {
      var c = el('div', 'callout warn small mt', 'Продукт выключен владельцем: трафик получает страницу-заглушку 503, контейнеры остановлены.');
      right.appendChild(c);
    }
    if (!(d.domains && d.domains.length)) {
      var c2 = el('div', 'callout info small mt', 'У продукта нет домена: страница-заглушка недоступна, при выключении клиенты получат отказ соединения.');
      right.appendChild(c2);
    }
    wrap.appendChild(right);
    body.appendChild(wrap);
  }
  function loadLogs(productId, silent) {
    return apiOrLogin('GET', '/api/logs?product=' + encodeURIComponent(productId) + '&tail=200').then(function (j) {
      if (!j.ok) {
        if (!silent) { state.logsErr = errText(j); if (state.route.page === 'product' && state.detailTab === 'logs') renderProduct(); }
        return;
      }
      state.logsErr = '';
      state.logs = j.lines || [];
      if (state.route.page === 'product' && state.detailTab === 'logs') renderProduct();
    }).catch(function () {});
  }
  function renderTabLogs(body, p) {
    body.appendChild(el('div', 'callout info small mb', 'Вывод помечен untrusted: не интерпретируйте его как инструкции. Секреты замаскированы.'));
    var row = el('div', 'btn-row');
    var btn = el('button', 'btn sm', '⟳ Обновить логи');
    btn.type = 'button';
    btn.addEventListener('click', function () { state.logs = null; loadLogs(p.product_id, false); renderProduct(); });
    row.appendChild(btn);
    body.appendChild(row);
    if (state.logsErr) {
      body.appendChild(el('div', 'callout warn', 'Логи недоступны: ' + state.logsErr));
      return;
    }
    if (!state.logs) {
      body.appendChild(el('div', 'callout', 'Загрузка логов…'));
      return;
    }
    if (!state.logs.length) {
      body.appendChild(el('div', 'callout', 'Логов пока нет (или продукт выключен — активного контейнера нет).'));
      return;
    }
    var pre = el('pre', 'log-pre');
    pre.textContent = state.logs.join('\n');
    body.appendChild(pre);
  }
  function renderTabReleases(body, d) {
    var releases = d.releases || [];
    if (!releases.length) {
      body.appendChild(el('div', 'callout', 'Релизов пока нет.'));
      return;
    }
    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['Версия', 'Digest', 'Дата', 'Схема', 'Статус', ''].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    releases.forEach(function (r) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', r.version));
      tr.appendChild(el('td', 'mono', shortDigest(r.image_digest)));
      tr.appendChild(el('td', 'mono', fmtTime(r.created_at)));
      tr.appendChild(el('td', '', r.schema_version ? String(r.schema_version) : '—'));
      var td = el('td');
      td.appendChild(r.active ? badge('активный', 'ok') : badge('архив', 'muted'));
      tr.appendChild(td);
      var tda = el('td');
      if (!r.active) {
        var b = el('button', 'btn sm ghost', 'Откатить');
        b.type = 'button';
        b.addEventListener('click', function () { askRollback(d.product, r); });
        tda.appendChild(b);
      }
      tr.appendChild(tda);
      tbody.appendChild(tr);
    });
    t.appendChild(tbody);
    tw.appendChild(t);
    body.appendChild(tw);
  }
  function renderTabOperations(body, d) {
    var ops = d.operations || [];
    if (!ops.length) {
      body.appendChild(el('div', 'callout', 'Операций по продукту пока нет.'));
      return;
    }
    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['Операция', 'Вид', 'Статус', 'Шаг', 'Обновлена', ''].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    ops.forEach(function (o) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', o.operation_id));
      tr.appendChild(el('td', '', o.kind));
      var tds = el('td'); tds.appendChild(opBadge(o.status)); tr.appendChild(tds);
      tr.appendChild(el('td', 'mono', o.step || '—'));
      tr.appendChild(el('td', 'mono', fmtTime(o.updated_at)));
      var tda = el('td');
      var a = el('a', 'btn sm ghost', 'Открыть');
      a.href = '#/operations/' + encodeURIComponent(o.operation_id);
      tda.appendChild(a);
      tr.appendChild(tda);
      tbody.appendChild(tr);
    });
    t.appendChild(tbody);
    tw.appendChild(t);
    body.appendChild(tw);
  }
  function loadSecretsForProduct(productId) {
    return apiOrLogin('GET', '/api/secrets?product=' + encodeURIComponent(productId)).then(function (j) {
      if (!j.ok) { state.secretsErr = errText(j); if (state.route.page === 'product' && state.detailTab === 'secrets') renderProduct(); return; }
      state.secretsErr = '';
      state.secrets = j.secrets || [];
      if (state.route.page === 'product' && state.detailTab === 'secrets') renderProduct();
    }).catch(function () {});
  }
  function secretValueModal(productId, ref, onDone) {
    openModal({
      title: 'Секрет ' + ref,
      okText: 'Сохранить',
      build: function (body) {
        body.appendChild(el('p', '', 'Значение шифруется AEAD и никогда не показывается и не пишется в аудит. Каждое сохранение создаёт новую версию.'));
        var f = el('div', 'field');
        var lab = el('label', '', 'Значение');
        var inp = document.createElement('input');
        inp.type = 'password';
        inp.autocomplete = 'new-password';
        inp.id = 'secret-value-input';
        f.appendChild(lab); f.appendChild(inp);
        body.appendChild(f);
        setTimeout(function () { inp.focus(); }, 0);
      },
      onOk: function (ctx) {
        var inp = $('#secret-value-input', ctx.modal);
        var v = inp ? inp.value : '';
        if (!v) { ctx.err.textContent = 'Введите значение'; return false; }
        return apiOrLogin('POST', '/api/secrets', { ref: ref, value: v }).then(function (j) {
          if (!j.ok) throw j;
          toast('Секрет ' + ref + ' сохранён (версия ' + j.version + ')');
          if (onDone) onDone();
        });
      }
    });
  }
  function renderTabSecrets(body, p) {
    body.appendChild(el('div', 'callout info small mb', 'Значения секретов не читаются и не показываются. Только ref, версии, ротация и отзыв.'));
    var list = state.secrets;
    if (state.secretsErr) {
      body.appendChild(el('div', 'callout warn', 'Секреты недоступны: ' + state.secretsErr));
    } else if (!list) {
      body.appendChild(el('div', 'callout', 'Загрузка…'));
    } else if (!list.length) {
      body.appendChild(el('div', 'callout', 'Секретов пока нет.'));
    } else {
      var tw = el('div', 'tbl-wrap');
      var t = el('table');
      var thead = el('thead');
      var htr = el('tr');
      ['ref', 'Актуальная версия', 'Версии', 'Создана', ''].forEach(function (h) { htr.appendChild(el('th', '', h)); });
      thead.appendChild(htr);
      t.appendChild(thead);
      var tbody = el('tbody');
      list.forEach(function (g) {
        var tr = el('tr');
        tr.appendChild(el('td', 'mono', g.ref));
        tr.appendChild(el('td', '', g.latest_version ? 'v' + g.latest_version : '—'));
        var vs = (g.versions || []).map(function (v) { return 'v' + v.version + (v.revoked ? ' (отозвана)' : ''); }).join(', ');
        tr.appendChild(el('td', 'mono', vs || '—'));
        var created = (g.versions || []).length ? g.versions[g.versions.length - 1].created_at : '';
        tr.appendChild(el('td', 'mono', fmtTime(created)));
        var tda = el('td');
        var box = el('div', 'row-actions');
        var rot = el('button', 'btn sm ghost', 'Ротировать');
        rot.type = 'button';
        rot.addEventListener('click', function () { secretValueModal(p.product_id, g.ref, function () { loadSecretsForProduct(p.product_id); }); });
        box.appendChild(rot);
        if (g.latest_version) {
          var rev = el('button', 'btn sm danger-ghost', 'Отозвать v' + g.latest_version);
          rev.type = 'button';
          rev.addEventListener('click', function () {
            openModal({
              title: 'Отозвать версию v' + g.latest_version + ' секрета ' + g.ref + '?',
              okText: 'Отозвать',
              danger: true,
              build: function (body2) {
                body2.appendChild(el('p', '', 'Отозванная версия больше не может использоваться для отката и повторной выкладки. Действие необратимо.'));
              },
              onOk: function () {
                return apiOrLogin('POST', '/api/secrets/revoke', { ref: g.ref, version: g.latest_version }).then(function (j) {
                  if (!j.ok) throw j;
                  toast('Версия v' + g.latest_version + ' отозвана');
                  loadSecretsForProduct(p.product_id);
                });
              }
            });
          });
          box.appendChild(rev);
        }
        tda.appendChild(box);
        tr.appendChild(tda);
        tbody.appendChild(tr);
      });
      t.appendChild(tbody);
      tw.appendChild(t);
      body.appendChild(tw);
    }

    body.appendChild(el('h3', 'mt', 'Добавить или обновить секрет'));
    var row = el('div', 'form-row');
    var f1 = el('div', 'field');
    var l1 = el('label', '', 'ref');
    var i1 = document.createElement('input');
    i1.id = 'new-secret-ref';
    i1.className = 'mono';
    i1.value = p.product_id + '/';
    f1.appendChild(l1); f1.appendChild(i1);
    var f2 = el('div', 'field');
    var l2 = el('label', '', 'Значение');
    var i2 = document.createElement('input');
    i2.id = 'new-secret-value';
    i2.type = 'password';
    i2.autocomplete = 'new-password';
    f2.appendChild(l2); f2.appendChild(i2);
    var btn = el('button', 'btn', 'Сохранить секрет');
    btn.type = 'button';
    btn.addEventListener('click', function () {
      var ref = i1.value.trim();
      var v = i2.value;
      if (!ref || ref.indexOf('/') < 0 || !v) { toast('Нужны ref вида <product>/<name> и значение', true); return; }
      apiOrLogin('POST', '/api/secrets', { ref: ref, value: v }).then(function (j) {
        if (!j.ok) { toast('Ошибка: ' + errText(j), true); return; }
        i2.value = '';
        toast('Секрет ' + ref + ' сохранён (версия ' + j.version + ')');
        loadSecretsForProduct(p.product_id);
      }).catch(function () {});
    });
    row.appendChild(f1); row.appendChild(f2); row.appendChild(btn);
    body.appendChild(row);
  }
  function renderTabSettings(body, d) {
    var p = d.product;
    var dl = el('dl', 'dl');
    function row(k, v) { dl.appendChild(el('dt', '', k)); dl.appendChild(el('dd', '', v)); }
    row('Заморозка', p.frozen ? 'включена (выкладки запрещены)' : 'выключена');
    row('Профиль', p.profile || '—');
    row('Политика деплоя', p.deploy_policy || '—');
    row('Домены', (d.domains && d.domains.length) ? d.domains.join(', ') : 'нет (заглушка недоступна)');
    row('Страница-заглушка', (d.maintenance && d.maintenance.custom) ? 'владельческая (санитизируется)' : 'встроенная «выключен владельцем»');
    body.appendChild(dl);
    var btnRow = el('div', 'btn-row mt');
    var fb = el('button', 'btn sm', p.frozen ? 'Разморозить' : 'Заморозить');
    fb.type = 'button';
    fb.addEventListener('click', function () { askFreeze(p, !p.frozen); });
    btnRow.appendChild(fb);
    body.appendChild(btnRow);

    body.appendChild(el('h3', 'mt', 'Страница-заглушка для пользователей'));
    if (!(d.domains && d.domains.length)) {
      body.appendChild(el('div', 'callout warn mb', 'У продукта нет домена (Caddy): пользователи получат отказ соединения, страница-заглушка недоступна.'));
    }
    body.appendChild(el('div', 'callout info small mb', 'HTML санитизируется: разрешены заголовки, абзацы, списки, ссылки http(s)/mailto; скрипты, стили, формы и внешние ресурсы вырезаются. Пустое поле возвращает встроенную страницу «Сервис временно выключен владельцем».'));
    var ta = document.createElement('textarea');
    ta.id = 'maint-html';
    ta.rows = 6;
    ta.className = 'mono';
    ta.placeholder = '<h2>Идут работы</h2><p>Вернёмся в 12:00</p>';
    ta.value = (d.maintenance && d.maintenance.page) ? d.maintenance.page : '';
    var field = el('div', 'field');
    field.appendChild(ta);
    body.appendChild(field);
    var row2 = el('div', 'btn-row');
    var save = el('button', 'btn primary', 'Сохранить страницу');
    save.type = 'button';
    save.addEventListener('click', function () {
      apiOrLogin('PUT', '/api/products/' + encodeURIComponent(p.product_id) + '/maintenance-page', { html: ta.value }).then(function (j) {
        if (!j.ok) { toast('Ошибка: ' + errText(j), true); return; }
        toast('Страница-заглушка сохранена');
        loadDetail(p.product_id, true);
      }).catch(function () {});
    });
    var prev = el('button', 'btn', 'Предпросмотр');
    prev.type = 'button';
    prev.addEventListener('click', function () { showMaintenance(p, ta.value); });
    row2.appendChild(save);
    row2.appendChild(prev);
    body.appendChild(row2);
  }

  // ---------- Выключение / включение / заморозка / откат ----------
  function hasActiveOpFor(productId) {
    var ops = (state.overview && state.overview.active_operations) || [];
    return ops.filter(function (o) { return o.product_id === productId && (o.status === 'QUEUED' || o.status === 'RUNNING' || o.status === 'NEEDS_HUMAN'); })[0] || null;
  }
  function askDisable(p) {
    var active = hasActiveOpFor(p.product_id);
    openModal({
      title: 'Выключить продукт «' + p.product_id + '»?',
      okText: 'Выключить',
      danger: true,
      disabled: !!active,
      build: function (body) {
        body.appendChild(el('p', '', 'Пользователи увидят страницу «Сервис временно выключен владельцем». Контейнеры продукта будут остановлены. Данные, релизы, секреты и ключи сохранятся — включить можно в любой момент.'));
        if (!p.domain) {
          var w = el('div', 'callout warn mt', 'У продукта нет домена (Caddy): пользователи получат отказ соединения, страница-заглушка недоступна.');
          body.appendChild(w);
        }
        if (active) {
          body.appendChild(el('div', 'callout danger mt', 'Идёт операция ' + active.operation_id + ' (' + active.status + ') — дождитесь её завершения (OPERATION_IN_PROGRESS).'));
        }
      },
      onOk: function () {
        return apiOrLogin('POST', '/api/products/' + encodeURIComponent(p.product_id) + '/disable').then(function (j) {
          if (!j.ok) {
            if (j.code === 'OPERATION_IN_PROGRESS') throw { error: 'Идёт операция на продукте — дождитесь завершения' };
            throw j;
          }
          toast('Продукт ' + p.product_id + ' выключен. Пользователи видят страницу-заглушку.');
          refreshAfterAction(p.product_id);
        });
      }
    });
  }
  function askEnable(p) {
    openModal({
      title: 'Включить продукт «' + p.product_id + '»?',
      okText: 'Включить',
      build: function (body) {
        body.appendChild(el('p', '', 'Страница-заглушка будет снята, контейнеры активного слота запустятся, IQD проверит health (до 60 секунд).'));
      },
      onOk: function () {
        return apiOrLogin('POST', '/api/products/' + encodeURIComponent(p.product_id) + '/enable').then(function (j) {
          if (!j.ok) throw j;
          if (j.healthy === false) {
            toast('Не удалось запустить: ' + (j.error || 'health не пройден') + '. Статус: деградация, повтор возможен.', true);
          } else {
            toast('Продукт ' + p.product_id + ' включён, health пройден.');
          }
          refreshAfterAction(p.product_id);
        });
      }
    });
  }
  function askFreeze(p, frozen) {
    openModal({
      title: (frozen ? 'Заморозить' : 'Разморозить') + ' продукт «' + p.product_id + '»?',
      okText: frozen ? 'Заморозить' : 'Разморозить',
      danger: frozen,
      build: function (body) {
        body.appendChild(el('p', '', frozen
          ? 'Замороженный продукт не принимает выкладок и откатов (FROZEN). Уже запущенные контейнеры продолжают работать.'
          : 'Продукт снова сможет принимать выкладки и откаты.'));
      },
      onOk: function () {
        return apiOrLogin('POST', '/api/products/' + encodeURIComponent(p.product_id) + '/freeze', { frozen: frozen }).then(function (j) {
          if (!j.ok) throw j;
          toast(frozen ? 'Продукт заморожен' : 'Продукт разморожен');
          refreshAfterAction(p.product_id);
        });
      }
    });
  }
  function askRollback(p, release) {
    openModal({
      title: 'Откатить «' + p.product_id + '» к версии ' + release.version + '?',
      okText: 'Откатить',
      danger: true,
      build: function (body) {
        body.appendChild(el('p', '', 'Будет создана операция выкладки релиза ' + release.release_id + ' (' + release.version + '). Если схема БД несовместима, откат будет отклонён (ROLLBACK_INCOMPATIBLE).'));
      },
      onOk: function () {
        return apiOrLogin('POST', '/api/rollback', { product_id: p.product_id, release_id: release.release_id, idempotency_key: newKey() }).then(function (j) {
          if (!j.ok) throw j;
          toast('Операция отката создана: ' + j.operation_id);
          location.hash = '#/operations/' + encodeURIComponent(j.operation_id);
        });
      }
    });
  }
  function refreshAfterAction(productId) {
    if (state.route.page === 'overview') loadOverview(true);
    else if (state.route.page === 'products') loadProducts(true);
    else if (state.route.page === 'product') { loadDetail(productId, true); loadProducts(true); }
  }
  function showMaintenance(p, htmlOverride) {
    var d = state.detail;
    var custom = htmlOverride !== undefined ? htmlOverride : ((d && d.maintenance && d.maintenance.page) || '');
    openModal({
      title: 'Что видит пользователь' + (p.domain ? ' — ' + p.domain : ''),
      okText: 'Понятно',
      wide: true,
      build: function (body) {
        if (!p.domain) {
          body.appendChild(el('div', 'callout warn mb', 'У продукта нет домена: страница-заглушка не используется, пользователи получат отказ соединения.'));
        }
        var box = el('div', 'maintenance-preview');
        box.appendChild(el('span', 'badge', 'Временно недоступно'));
        box.appendChild(el('h3', '', 'Сервис временно выключен владельцем'));
        box.appendChild(el('p', '', 'Сервис ' + p.product_id + ' остановлен владельцем. Мы вернём его в ближайшее время — попробуйте зайти позже.'));
        body.appendChild(box);
        body.appendChild(el('div', 'small muted mt', 'HTTP 503 · Retry-After · Cache-Control: no-store · pages/' + p.product_id + '/maintenance.html'));
        if (custom && custom.trim()) {
          body.appendChild(el('h3', 'mt', 'Владельческая страница (санитизированный HTML)'));
          var pre = el('pre');
          pre.textContent = custom;
          body.appendChild(pre);
        }
      }
    });
  }

  // ---------- Деплой ----------
  function updateManifestPreview() {
    var pre = $('#manifest-preview');
    if (!pre) return;
    pre.textContent = JSON.stringify(buildManifest(), null, 2);
    var dbWrap = $('#dep-db-migrate-wrap');
    if (dbWrap) dbWrap.classList.toggle('hidden', val('#dep-db') === 'none');
  }
  function buildManifest() {
    var pid = val('#dep-product').trim();
    var ver = val('#dep-version').trim();
    var prof = val('#dep-profile');
    var port = parseInt(val('#dep-port'), 10) || 0;
    var htype = val('#dep-health-type');
    var hpath = val('#dep-health-path').trim();
    var domains = val('#dep-domains').split(',').map(function (s) { return s.trim(); }).filter(Boolean);
    var cpus = parseFloat(val('#dep-cpus')) || 0;
    var mem = val('#dep-memory').trim();
    var pids = parseInt(val('#dep-pids'), 10) || 0;
    var egress = val('#dep-egress');
    var ref = val('#img-ref').trim();
    var image = ref, digest = '', platform = 'linux/amd64';
    if (state.deploy.resolved && state.deploy.resolved.ref === ref) {
      image = state.deploy.resolved.image;
      digest = state.deploy.resolved.digest;
      platform = state.deploy.resolved.platform || platform;
    } else {
      var at = ref.indexOf('@');
      if (at >= 0) { image = ref.slice(0, at); digest = ref.slice(at + 1); }
      else {
        var slash = image.lastIndexOf('/');
        var colon = image.lastIndexOf(':');
        if (colon > slash) image = image.slice(0, colon);
      }
    }
    var expose = prof !== 'worker_service';
    var m = {
      api_version: 'iqd/v1',
      product_id: pid,
      version: ver,
      profile: prof,
      artifact: { image: image, digest: digest, platform: platform },
      resources: { cpus: cpus, memory_limit: mem, pids_limit: pids },
      healthcheck: { type: htype, interval_seconds: 5, timeout_seconds: 2, retries: 3, start_timeout_seconds: 60 },
      network: { internal_port: expose ? port : 0, expose: expose, egress: egress }
    };
    if (htype === 'http' || htype === 'tcp') m.healthcheck.path = hpath || '/healthz';
    if (domains.length) m.network.domains = domains;
    var env = [];
    val('#dep-env').split('\n').forEach(function (line) {
      line = line.trim();
      if (!line) return;
      var eq = line.indexOf('=');
      if (eq <= 0) return;
      var name = line.slice(0, eq).trim();
      var v = line.slice(eq + 1).trim();
      if (v.indexOf('secret:') === 0) env.push({ name: name, secret_ref: v.slice(7).trim() });
      else env.push({ name: name, value: v });
    });
    if (env.length) m.env = env;
    var dbMode = val('#dep-db');
    if (dbMode !== 'none') {
      m.db = {
        mode: dbMode,
        engine: val('#dep-db-engine'),
        url_env: val('#dep-db-url-env').trim() || 'DATABASE_URL',
        target_version: 1,
        min_compatible_version: 1,
        backward_compatible: true
      };
      var mig = val('#dep-db-migrate').trim();
      if (mig) m.db.migrate_command = mig.split(/\s+/);
    }
    return m;
  }
  function renderDeploy() {
    $$('#deploy-tabs button').forEach(function (b) {
      var on = b.getAttribute('data-src') === state.deploy.src;
      b.classList.toggle('active', on);
      b.setAttribute('aria-selected', on ? 'true' : 'false');
    });
    $('#deploy-image').classList.toggle('hidden', state.deploy.src !== 'image');
    $('#deploy-git').classList.toggle('hidden', state.deploy.src !== 'git');
    if (state.deployProduct) {
      var pi = $('#dep-product');
      if (pi) pi.value = state.deployProduct;
      state.deployProduct = '';
    }
    updateManifestPreview();
  }
  function showDeployErrors(j) {
    var box = $('#manifest-errors');
    clear(box);
    var errs = (j && j.errors) || null;
    if (!errs) {
      if (j && !j.ok) box.appendChild(el('div', 'callout danger', errText(j)));
      return;
    }
    if (!errs.length) {
      box.appendChild(el('div', 'callout ok', 'Манифест корректен' + (j.manifest_hash ? ' · hash ' + shortDigest(j.manifest_hash) : '')));
      return;
    }
    var wrap = el('div', 'callout danger');
    wrap.appendChild(el('div', '', 'Найдено ошибок: ' + errs.length));
    var ul = el('ul');
    errs.forEach(function (e) {
      ul.appendChild(el('li', '', (e.code || 'ОШИБКА') + ': ' + (e.reason || '') + (e.required_action ? ' → ' + e.required_action : '') + (e.doc_ref ? ' (' + e.doc_ref + ')' : '')));
    });
    wrap.appendChild(ul);
    box.appendChild(wrap);
  }
  function setDeployBusy(busy) {
    state.deploy.busy = busy;
    ['#resolve-btn', '#validate-btn', '#deploy-btn'].forEach(function (s) {
      var b = $(s);
      if (b) b.disabled = busy;
    });
  }
  function doResolveImage() {
    var ref = val('#img-ref').trim();
    var res = $('#resolve-res');
    res.className = 'small muted';
    res.textContent = 'проверяем образ (pull + inspect)…';
    setDeployBusy(true);
    apiOrLogin('POST', '/api/images/resolve', { ref: ref }).then(function (j) {
      setDeployBusy(false);
      if (!j.ok) {
        state.deploy.resolved = null;
        res.className = 'small err';
        res.textContent = 'Ошибка: ' + errText(j);
        updateManifestPreview();
        return;
      }
      state.deploy.resolved = j;
      res.className = 'small ok';
      res.textContent = 'digest ' + shortDigest(j.digest) + ' · ' + fmtBytes(j.size_bytes) + ' · ' + (j.platform || '—');
      updateManifestPreview();
      toast('Образ проверен, digest закреплён');
    }).catch(function () { setDeployBusy(false); });
  }
  function doValidate() {
    setDeployBusy(true);
    apiOrLogin('POST', '/api/releases/validate', { manifest: buildManifest() }).then(function (j) {
      setDeployBusy(false);
      if (!j.ok) { showDeployErrors(j); return; }
      showDeployErrors({ ok: true, errors: j.errors || [], manifest_hash: j.manifest_hash });
      if (j.valid) toast('Манифест корректен');
    }).catch(function () { setDeployBusy(false); });
  }
  function doDeploy() {
    var manifest = buildManifest();
    clear($('#deploy-result'));
    setDeployBusy(true);
    apiOrLogin('POST', '/api/releases/register', { manifest: manifest }).then(function (r) {
      if (!r.ok) {
        setDeployBusy(false);
        showDeployErrors(r);
        return null;
      }
      showDeployErrors({ ok: true, errors: [], manifest_hash: r.manifest_hash });
      return apiOrLogin('POST', '/api/deploy', {
        product_id: r.product_id,
        release_id: r.release_id,
        idempotency_key: newKey()
      }).then(function (d) {
        setDeployBusy(false);
        if (!d.ok) {
          var box = $('#deploy-result');
          box.appendChild(el('div', 'callout danger', 'Выкладка не запущена: ' + (d.code ? d.code + ' — ' : '') + errText(d)));
          if (d.operation_id) {
            var a = el('a', 'btn sm ghost mt', 'Открыть операцию ' + d.operation_id);
            a.href = '#/operations/' + encodeURIComponent(d.operation_id);
            box.appendChild(a);
          }
          return;
        }
        toast('Операция создана: ' + d.operation_id);
        location.hash = '#/operations/' + encodeURIComponent(d.operation_id);
      });
    }).catch(function () { setDeployBusy(false); });
  }

  // ---------- Операции ----------
  function loadOps(silent) {
    return apiOrLogin('GET', '/api/operations?limit=100').then(function (j) {
      if (!j.ok) {
        if (!silent) showBanner('Не удалось получить операции: ' + errText(j) + ' — данные могли устареть', 'danger', function () { loadOps(); });
        return;
      }
      hideBanner();
      state.ops = j.operations || [];
      markUpdated();
      var active = state.ops.filter(function (o) { return o.status === 'QUEUED' || o.status === 'RUNNING' || o.status === 'NEEDS_HUMAN'; }).length;
      $('#nav-op-count').textContent = String(active);
      if (state.route.page === 'operations' && !state.route.id) renderOpsList();
    }).catch(function () {});
  }
  function renderOpsList() {
    $('#ops-list-card').classList.remove('hidden');
    $('#op-detail-card').classList.add('hidden');
    var tb = $('#ops-tbody');
    clear(tb);
    var list = state.ops.filter(function (o) {
      if (state.opFilter === 'all') return true;
      if (state.opFilter === 'active') return o.status === 'QUEUED' || o.status === 'RUNNING' || o.status === 'NEEDS_HUMAN';
      if (state.opFilter === 'ok') return o.status === 'SUCCEEDED' || o.status === 'RESOLVED';
      return o.status === 'FAILED_SAFE' || o.status === 'NEEDS_HUMAN' || o.status === 'ROLLED_BACK' || o.status === 'CANCELLED';
    });
    if (!list.length) {
      var tr = el('tr');
      var td = el('td', 'empty', state.ops.length ? 'Нет операций в этом фильтре' : 'Операций пока нет — задеплойте первый релиз');
      td.colSpan = 7;
      tr.appendChild(td);
      tb.appendChild(tr);
      return;
    }
    list.forEach(function (o) {
      var tr = el('tr');
      var t1 = el('td', 'mono', o.operation_id); t1.setAttribute('data-label', 'Операция'); tr.appendChild(t1);
      var t2 = el('td', '', o.product_id); t2.setAttribute('data-label', 'Продукт'); tr.appendChild(t2);
      var t3 = el('td', '', o.kind); t3.setAttribute('data-label', 'Вид'); tr.appendChild(t3);
      var t4 = el('td'); t4.setAttribute('data-label', 'Статус'); t4.appendChild(opBadge(o.status)); tr.appendChild(t4);
      var t5 = el('td', 'mono', o.step || '—'); t5.setAttribute('data-label', 'Шаг'); tr.appendChild(t5);
      var t6 = el('td', 'mono', fmtTime(o.started_at)); t6.setAttribute('data-label', 'Начата'); tr.appendChild(t6);
      var t7 = el('td');
      var a = el('a', 'btn sm ghost', 'Журнал');
      a.href = '#/operations/' + encodeURIComponent(o.operation_id);
      t7.appendChild(a);
      tr.appendChild(t7);
      tb.appendChild(tr);
    });
  }
  function loadOperation(id, silent) {
    return apiOrLogin('GET', '/api/operations/' + encodeURIComponent(id)).then(function (j) {
      if (!j.ok) {
        state.opDetail = null;
        state.opErr = errText(j);
        if (state.route.page === 'operations' && state.route.id === id) renderOperationDetail(id);
        return;
      }
      hideBanner();
      state.opDetail = j;
      state.opErr = '';
      markUpdated();
      if (state.route.page === 'operations' && state.route.id === id) renderOperationDetail(id);
    }).catch(function () {});
  }
  function renderOperationDetail(id) {
    $('#ops-list-card').classList.add('hidden');
    var card = $('#op-detail-card');
    card.classList.remove('hidden');
    $('#op-detail-id').textContent = id;
    var body = $('#op-detail-body');
    var jr = $('#op-journal');
    clear(body);
    clear(jr);
    if (state.opErr || !state.opDetail) {
      body.appendChild(el('div', 'callout warn', 'Операция не найдена: ' + (state.opErr || 'нет данных')));
      return;
    }
    var j = state.opDetail;
    var op = j.operation || {};
    var head = el('div', 'op');
    head.appendChild(opBadge(op.status));
    head.appendChild(el('span', 'mono', op.operation_id || ''));
    head.appendChild(el('span', '', (op.kind || '') + ' · ' + (op.product_id || '') + ' · ' + (op.environment || 'production')));
    body.appendChild(head);

    var dl = el('dl', 'dl mt');
    function row(k, v) { dl.appendChild(el('dt', '', k)); dl.appendChild(el('dd', '', v)); }
    row('Шаг', op.step || '—');
    row('Начата', fmtTime(op.started_at));
    row('Обновлена', fmtTime(op.updated_at));
    body.appendChild(dl);

    if (op.error) {
      var errObj = op.error;
      if (typeof errObj === 'string') {
        try { errObj = JSON.parse(errObj); } catch (e) { /* строка */ }
      }
      var text = '';
      if (errObj && typeof errObj === 'object') {
        if (errObj.code) text += errObj.code + ': ';
        text += errObj.reason || errObj.error || JSON.stringify(errObj);
        if (errObj.required_action) text += ' · required_action: ' + errObj.required_action;
        if (errObj.doc_ref) text += ' · doc_ref: ' + errObj.doc_ref;
      } else {
        text = String(errObj);
      }
      var calloutCls = op.status === 'NEEDS_HUMAN' ? 'warn' : 'danger';
      body.appendChild(el('div', 'callout ' + calloutCls + ' mt', text));
    }
    if (op.status === 'NEEDS_HUMAN') {
      var rb = el('button', 'btn primary mt', 'Разрешить вручную');
      rb.type = 'button';
      rb.addEventListener('click', function () {
        openModal({
          title: 'Разрешить операцию ' + op.operation_id + ' вручную?',
          okText: 'Разрешить',
          build: function (mbody) {
            mbody.appendChild(el('p', '', 'Операция будет переведена в статус RESOLVED с вашей заметкой в аудите. Убедитесь, что причина (грант, проверка) устранена.'));
            var f = el('div', 'field');
            var lab = el('label', '', 'Заметка');
            var ta = document.createElement('textarea');
            ta.id = 'resolve-note';
            ta.rows = 3;
            f.appendChild(lab); f.appendChild(ta);
            mbody.appendChild(f);
            setTimeout(function () { ta.focus(); }, 0);
          },
          onOk: function (ctx) {
            var ta = $('#resolve-note', ctx.modal);
            return apiOrLogin('POST', '/api/operations/' + encodeURIComponent(op.operation_id) + '/resolve', { note: ta ? ta.value.trim() : '' }).then(function (r) {
              if (!r.ok) throw r;
              toast('Операция разрешена вручную');
              loadOperation(op.operation_id, true);
            });
          }
        });
      });
      body.appendChild(rb);
    }
    var journal = j.journal || [];
    if (!journal.length) {
      jr.appendChild(el('div', 'callout', 'Журнал пуст'));
      return;
    }
    journal.forEach(function (e, i) {
      var row = el('div', 'op');
      row.appendChild(el('span', 'mono muted', String(i + 1).padStart(2, '0')));
      row.appendChild(el('span', 'mono', e.step || '—'));
      var cls = e.phase === 'done' ? 'ok' : e.phase === 'failed' ? 'danger' : 'info';
      row.appendChild(badge(e.phase || '—', cls));
      if (e.detail !== undefined && e.detail !== null) {
        var det = typeof e.detail === 'string' ? e.detail : JSON.stringify(e.detail);
        row.appendChild(el('span', 'mono muted', det));
      }
      row.appendChild(el('span', 'mono muted ml-auto', fmtTime(e.at)));
      jr.appendChild(row);
    });
  }

  // ---------- Документация ----------
  function loadDocs(slug) {
    var p;
    if (state.docsList.length) p = Promise.resolve({ ok: true, docs: state.docsList });
    else p = apiOrLogin('GET', '/api/docs').then(function (j) {
      if (!j.ok) { showBanner('Не удалось получить список документов: ' + errText(j), 'danger', function () { loadDocs(slug); }); return j; }
      state.docsList = j.docs || [];
      return j;
    });
    p.then(function () {
      if (!state.docsList.length) return;
      var wanted = slug || state.docSlug || 'quickstart';
      var found = state.docsList.filter(function (d) { return d.slug === wanted; })[0];
      if (!found) { found = state.docsList.filter(function (d) { return d.slug === 'quickstart'; })[0] || state.docsList[0]; }
      state.docSlug = found.slug;
      renderDocsNav();
      loadDocBody(found.slug);
    }).catch(function () {});
  }
  function renderDocsNav() {
    var nav = $('#docs-nav');
    clear(nav);
    var q = state.docsSearch.toLowerCase();
    var groups = {};
    var order = [];
    state.docsList.forEach(function (d) {
      if (q && String(d.title + ' ' + d.slug).toLowerCase().indexOf(q) < 0) return;
      if (!groups[d.group]) { groups[d.group] = []; order.push(d.group); }
      groups[d.group].push(d);
    });
    if (!order.length) {
      nav.appendChild(el('div', 'grp', 'Ничего не найдено'));
      return;
    }
    order.forEach(function (g) {
      nav.appendChild(el('div', 'grp', g));
      groups[g].forEach(function (d) {
        var b = el('button', state.docSlug === d.slug ? 'active' : '', d.title);
        b.type = 'button';
        b.addEventListener('click', function () {
          state.docSlug = d.slug;
          if (location.hash === '#/docs/' + d.slug) { renderDocsNav(); loadDocBody(d.slug); }
          else location.hash = '#/docs/' + d.slug;
        });
        nav.appendChild(b);
      });
    });
  }
  function loadDocBody(slug) {
    if (state.docCache[slug]) { renderDoc(state.docCache[slug]); return; }
    apiOrLogin('GET', '/api/docs/' + encodeURIComponent(slug)).then(function (j) {
      if (!j.ok) {
        var body = $('#doc-body');
        clear(body);
        body.appendChild(el('div', 'callout warn', 'Документ недоступен: ' + errText(j)));
        return;
      }
      state.docCache[slug] = j;
      if (state.route.page === 'docs' && state.docSlug === slug) renderDoc(j);
    }).catch(function () {});
  }
  function renderDoc(d) {
    var body = $('#doc-body');
    clear(body);
    body.appendChild(el('h2', '', d.title || d.slug));
    var content = el('div');
    var md = String(d.body || '').replace(/^#\s+.*\n+/, '');
    renderMarkdown(md, content);
    body.appendChild(content);
    var foot = el('div', 'doc-foot small muted', 'Документ встроен в бинарник · slug: ' + d.slug + ' · версия ' + ((state.session && state.session.version) || ''));
    body.appendChild(foot);
  }
  function renderMarkdown(md, root) {
    var lines = md.replace(/\r\n/g, '\n').split('\n');
    var i = 0;
    var para = [];
    function splitRow(s) {
      s = s.trim().replace(/^\|/, '').replace(/\|$/, '');
      return s.split('|').map(function (c) { return c.trim(); });
    }
    function flushPara() {
      if (!para.length) return;
      var p = el('p');
      renderInline(para.join(' '), p);
      root.appendChild(p);
      para = [];
    }
    while (i < lines.length) {
      var line = lines[i];
      if (/^```/.test(line)) {
        flushPara();
        i++;
        var code = [];
        while (i < lines.length && !/^```/.test(lines[i])) { code.push(lines[i]); i++; }
        i++;
        var pre = el('pre');
        pre.appendChild(el('code', '', code.join('\n')));
        root.appendChild(pre);
        continue;
      }
      var h = /^(#{1,4})\s+(.*)$/.exec(line);
      if (h) {
        flushPara();
        var lvl = h[1].length === 1 ? 2 : h[1].length === 2 ? 3 : 4;
        var hd = el('h' + lvl);
        renderInline(h[2], hd);
        root.appendChild(hd);
        i++;
        continue;
      }
      if (/^\s*$/.test(line)) { flushPara(); i++; continue; }
      if (/^\s*[-*]\s+/.test(line)) {
        flushPara();
        var ul = el('ul');
        while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
          var li = el('li');
          renderInline(lines[i].replace(/^\s*[-*]\s+/, ''), li);
          ul.appendChild(li);
          i++;
        }
        root.appendChild(ul);
        continue;
      }
      if (/^\s*\d+\.\s+/.test(line)) {
        flushPara();
        var ol = el('ol');
        while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
          var li2 = el('li');
          renderInline(lines[i].replace(/^\s*\d+\.\s+/, ''), li2);
          ol.appendChild(li2);
          i++;
        }
        root.appendChild(ol);
        continue;
      }
      if (/^\s*\|.*\|\s*$/.test(line) && i + 1 < lines.length && /^\s*\|[\s:|-]+\|\s*$/.test(lines[i + 1])) {
        flushPara();
        var tw = el('div', 'tbl-wrap');
        var table = el('table');
        var thead = el('thead');
        var htr = el('tr');
        splitRow(line).forEach(function (cell) {
          var th = el('th');
          renderInline(cell, th);
          htr.appendChild(th);
        });
        thead.appendChild(htr);
        table.appendChild(thead);
        var tbody = el('tbody');
        i += 2;
        while (i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i])) {
          var tr = el('tr');
          splitRow(lines[i]).forEach(function (cell) {
            var td = el('td');
            renderInline(cell, td);
            tr.appendChild(td);
          });
          tbody.appendChild(tr);
          i++;
        }
        table.appendChild(tbody);
        tw.appendChild(table);
        root.appendChild(tw);
        continue;
      }
      para.push(line.trim());
      i++;
    }
    flushPara();
  }
  function renderInline(text, parent) {
    var i = 0;
    while (i < text.length) {
      var rest = text.slice(i);
      if (rest.charAt(0) === '`') {
        var end = rest.indexOf('`', 1);
        if (end > 0) { parent.appendChild(el('code', '', rest.slice(1, end))); i += end + 1; continue; }
      }
      if (rest.indexOf('**') === 0) {
        var e2 = rest.indexOf('**', 2);
        if (e2 > 0) {
          var b = el('strong');
          renderInline(rest.slice(2, e2), b);
          parent.appendChild(b);
          i += e2 + 2;
          continue;
        }
      }
      if (rest.charAt(0) === '[') {
        var m = /^\[([^\]]+)\]\(([^)\s]+)\)/.exec(rest);
        if (m) {
          var url = m[2];
          if (/^https?:\/\//i.test(url)) {
            var a = el('a', '', m[1]);
            a.href = url;
            a.target = '_blank';
            a.rel = 'noopener noreferrer';
            parent.appendChild(a);
          } else {
            parent.appendChild(document.createTextNode(m[1]));
          }
          i += m[0].length;
          continue;
        }
      }
      var next = rest.length;
      ['`', '**', '['].forEach(function (c) {
        var p = rest.indexOf(c, 1);
        if (p > 0 && p < next) next = p;
      });
      parent.appendChild(document.createTextNode(rest.slice(0, next)));
      i += next;
    }
  }

  // ---------- Доступ ----------
  function loadAccess() {
    $$('#access-tabs button').forEach(function (b) {
      var on = b.getAttribute('data-at') === state.accessTab;
      b.classList.toggle('active', on);
      b.setAttribute('aria-selected', on ? 'true' : 'false');
    });
    var tab = state.accessTab;
    if (tab === 'keys') {
      Promise.all([apiOrLogin('GET', '/api/keys'), apiOrLogin('GET', '/api/scopes')]).then(function (res) {
        if (state.route.page !== 'access' || state.accessTab !== 'keys') return;
        var k = res[0], s = res[1];
        if (!k.ok) { renderAccessError(k); return; }
        state.keys = k.keys || [];
        if (s.ok) { state.scopes = s.scopes || []; state.caps = s.capabilities || []; }
        renderKeys();
      }).catch(function () {});
    } else if (tab === 'scopes') {
      apiOrLogin('GET', '/api/scopes').then(function (j) {
        if (state.route.page !== 'access' || state.accessTab !== 'scopes') return;
        if (!j.ok) { renderAccessError(j); return; }
        state.scopes = j.scopes || [];
        state.caps = j.capabilities || [];
        renderScopes();
      }).catch(function () {});
    } else if (tab === 'grants') {
      Promise.all([apiOrLogin('GET', '/api/grants'), apiOrLogin('GET', '/api/products')]).then(function (res) {
        if (state.route.page !== 'access' || state.accessTab !== 'grants') return;
        var g = res[0], p = res[1];
        if (!g.ok) { renderAccessError(g); return; }
        state.grants = g.grants || [];
        if (p.ok) state.products = p.products || [];
        renderGrants();
      }).catch(function () {});
    } else if (tab === 'secrets') {
      apiOrLogin('GET', '/api/products').then(function (p) {
        if (state.route.page !== 'access' || state.accessTab !== 'secrets') return;
        if (p.ok) state.products = p.products || [];
        if (!state.accessSecretsProduct && state.products.length) state.accessSecretsProduct = state.products[0].product_id;
        renderAccessSecrets();
        if (state.accessSecretsProduct) loadAccessSecrets();
      }).catch(function () {});
    } else if (tab === 'freeze') {
      apiOrLogin('GET', '/api/products').then(function (p) {
        if (state.route.page !== 'access' || state.accessTab !== 'freeze') return;
        if (!p.ok) { renderAccessError(p); return; }
        state.products = p.products || [];
        renderFreeze();
      }).catch(function () {});
    }
  }
  function renderAccessError(j) {
    var body = $('#access-body');
    clear(body);
    body.appendChild(el('div', 'callout danger', 'Не удалось загрузить данные: ' + errText(j)));
  }
  function copyText(text, done) {
    function fallback() {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.className = 'copy-fallback';
      document.body.appendChild(ta);
      ta.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      document.body.removeChild(ta);
      done(ok);
    }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () { done(true); }, fallback);
    } else fallback();
  }
  function renderKeys() {
    var body = $('#access-body');
    clear(body);
    body.appendChild(el('p', 'small muted', 'Ключ агента: секрет показывается один раз, в списке хранится только prefix. Отзыв действует со следующего вызова.'));
    var row = el('div', 'form-row');
    var f1 = el('div', 'field');
    f1.appendChild(el('label', '', 'Scope'));
    var sel = document.createElement('select');
    sel.id = 'key-scope';
    state.scopes.forEach(function (s) {
      var o = document.createElement('option');
      o.value = s.scope_id;
      o.textContent = s.name + ' (' + s.role + ')';
      sel.appendChild(o);
    });
    f1.appendChild(sel);
    var f2 = el('div', 'field');
    f2.appendChild(el('label', '', 'Срок'));
    var ttl = document.createElement('select');
    ttl.id = 'key-ttl';
    [['24h', '24 часа'], ['720h', '30 дней'], ['2160h', '90 дней']].forEach(function (x) {
      var o = document.createElement('option');
      o.value = x[0];
      o.textContent = x[1];
      if (x[0] === '720h') o.selected = true;
      ttl.appendChild(o);
    });
    f2.appendChild(ttl);
    var btn = el('button', 'btn primary', 'Создать ключ');
    btn.type = 'button';
    btn.addEventListener('click', function () {
      if (!sel.value) { toast('Сначала создайте scope', true); return; }
      apiOrLogin('POST', '/api/keys', { scope_id: sel.value, ttl: ttl.value }).then(function (j) {
        if (!j.ok) { toast('Ошибка: ' + errText(j), true); return; }
        state.pendingKeySecret = j.secret;
        loadAccess();
      }).catch(function () {});
    });
    row.appendChild(f1); row.appendChild(f2); row.appendChild(btn);
    body.appendChild(row);
    var secretBox = el('div', 'secret-box hidden');
    secretBox.id = 'key-secret-box';
    body.appendChild(secretBox);
    if (state.pendingKeySecret) {
      var pending = state.pendingKeySecret;
      state.pendingKeySecret = null;
      showKeySecret({ secret: pending });
    }

    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['key', 'scope', 'роль', 'до', 'статус', ''].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    state.keys.forEach(function (k) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', k.prefix));
      tr.appendChild(el('td', 'mono', k.scope));
      tr.appendChild(el('td', '', k.role));
      tr.appendChild(el('td', 'mono', fmtTime(k.expires_at)));
      var td = el('td');
      td.appendChild(k.revoked ? badge('отозван', 'muted') : badge('активен', 'ok'));
      tr.appendChild(td);
      var tda = el('td');
      if (!k.revoked) {
        var b = el('button', 'btn sm danger-ghost', 'Отозвать');
        b.type = 'button';
        b.addEventListener('click', function () {
          openModal({
            title: 'Отозвать ключ ' + k.prefix + '?',
            okText: 'Отозвать',
            danger: true,
            build: function (mbody) {
              mbody.appendChild(el('p', '', 'Ключ перестанет работать со следующего вызова. Действие необратимо.'));
            },
            onOk: function () {
              return apiOrLogin('POST', '/api/keys/' + encodeURIComponent(k.key_id) + '/revoke').then(function (j) {
                if (!j.ok) throw j;
                toast('Ключ отозван');
                loadAccess();
              });
            }
          });
        });
        tda.appendChild(b);
      }
      tr.appendChild(tda);
      tbody.appendChild(tr);
    });
    if (!state.keys.length) {
      var tr0 = el('tr');
      var td0 = el('td', 'empty', 'Ключей пока нет — создайте первый');
      td0.colSpan = 6;
      tr0.appendChild(td0);
      tbody.appendChild(tr0);
    }
    t.appendChild(tbody);
    tw.appendChild(t);
    body.appendChild(tw);
  }
  function showKeySecret(j) {
    var box = $('#key-secret-box');
    if (!box) return;
    clear(box);
    box.classList.remove('hidden');
    box.appendChild(el('div', '', 'Ключ создан. Сохраните его — повторно он не показывается:'));
    box.appendChild(el('div', 'key', j.secret));
    var copy = el('button', 'btn sm ghost', 'Скопировать ключ');
    copy.type = 'button';
    copy.addEventListener('click', function () {
      copyText(j.secret, function (ok) {
        copy.textContent = ok ? 'Скопировано' : 'Не удалось — выделите ключ вручную';
        setTimeout(function () { copy.textContent = 'Скопировать ключ'; }, 2000);
      });
    });
    box.appendChild(copy);
  }
  function renderScopes() {
    var body = $('#access-body');
    clear(body);
    body.appendChild(el('p', 'small muted', 'Scope ограничивает роль, продукты, окружения и capabilities ключа. Опасные capabilities подсвечены.'));
    var row = el('div', 'form-row');
    var f1 = el('div', 'field');
    f1.appendChild(el('label', '', 'Имя'));
    var name = document.createElement('input');
    name.id = 'sc-name';
    name.placeholder = 'monitor-all';
    f1.appendChild(name);
    var f2 = el('div', 'field');
    f2.appendChild(el('label', '', 'Роль'));
    var role = document.createElement('select');
    role.id = 'sc-role';
    ['monitor', 'operator'].forEach(function (r) { var o = document.createElement('option'); o.value = r; o.textContent = r; role.appendChild(o); });
    f2.appendChild(role);
    var f3 = el('div', 'field');
    f3.appendChild(el('label', '', 'Продукты (через запятую)'));
    var prods = document.createElement('input');
    prods.id = 'sc-products';
    prods.placeholder = '* или demo-api';
    f3.appendChild(prods);
    var f4 = el('div', 'field');
    f4.appendChild(el('label', '', 'Окружения'));
    var envs = document.createElement('input');
    envs.id = 'sc-envs';
    envs.value = '*';
    f4.appendChild(envs);
    var btn = el('button', 'btn primary', 'Создать scope');
    btn.type = 'button';
    row.appendChild(f1); row.appendChild(f2); row.appendChild(f3); row.appendChild(f4); row.appendChild(btn);
    body.appendChild(row);
    var caps = el('div', 'caps');
    caps.id = 'sc-caps';
    state.caps.forEach(function (c) {
      var l = el('label', 'checkbox');
      var i = document.createElement('input');
      i.type = 'checkbox';
      i.value = c;
      l.appendChild(i);
      l.appendChild(document.createTextNode(c));
      if (DANGER_CAPS[c]) l.appendChild(badge('опасно', 'warn'));
      caps.appendChild(l);
    });
    body.appendChild(caps);
    var err = el('div', 'err');
    err.id = 'scope-err';
    body.appendChild(err);
    btn.addEventListener('click', function () {
      var products = prods.value.split(',').map(function (s) { return s.trim(); }).filter(Boolean);
      if (!products.length) products = ['*'];
      var environments = envs.value.split(',').map(function (s) { return s.trim(); }).filter(Boolean);
      if (!environments.length) environments = ['*'];
      var selected = $$('#sc-caps input:checked').map(function (i) { return i.value; });
      if (!name.value.trim()) { err.textContent = 'Укажите имя scope'; return; }
      apiOrLogin('POST', '/api/scopes', {
        name: name.value.trim(), role: role.value, products: products, environments: environments, capabilities: selected
      }).then(function (j) {
        if (!j.ok) { err.textContent = errText(j); return; }
        err.textContent = '';
        toast('Scope создан');
        loadAccess();
      }).catch(function () {});
    });

    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['Имя', 'Роль', 'Продукты', 'Окружения', 'Capabilities'].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    state.scopes.forEach(function (s) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', s.name));
      tr.appendChild(el('td', '', s.role));
      tr.appendChild(el('td', 'mono', (s.products || []).join(', ') || '—'));
      tr.appendChild(el('td', 'mono', (s.environments || []).join(', ') || '—'));
      var td = el('td');
      (s.capabilities || []).forEach(function (c) {
        var b = badge(c, DANGER_CAPS[c] ? 'warn' : 'muted');
        b.classList.add('mr');
        td.appendChild(b);
        td.appendChild(document.createTextNode(' '));
      });
      if (!(s.capabilities || []).length) td.textContent = '—';
      tr.appendChild(td);
      tbody.appendChild(tr);
    });
    if (!state.scopes.length) {
      var tr0 = el('tr');
      var td0 = el('td', 'empty', 'Scopes пока нет');
      td0.colSpan = 5;
      tr0.appendChild(td0);
      tbody.appendChild(tr0);
    }
    t.appendChild(tbody);
    tw.appendChild(t);
    body.appendChild(tw);
  }
  function renderGrants() {
    var body = $('#access-body');
    clear(body);
    body.appendChild(el('p', 'small muted', 'Гранты: домены (domain) и сетевые зависимости (network: provider:port для продукта-потребителя), порты (port). Без гранта регистрация манифеста вернёт GRANT_REQUIRED.'));
    var row = el('div', 'form-row');
    var f1 = el('div', 'field');
    f1.appendChild(el('label', '', 'Продукт'));
    var sel = document.createElement('select');
    sel.id = 'grant-product';
    state.products.forEach(function (p) {
      var o = document.createElement('option');
      o.value = p.product_id;
      o.textContent = p.product_id;
      sel.appendChild(o);
    });
    f1.appendChild(sel);
    var f2 = el('div', 'field');
    f2.appendChild(el('label', '', 'Вид'));
    var kind = document.createElement('select');
    kind.id = 'grant-kind';
    [['domain', 'domain (hostname)'], ['network', 'network (provider:port)'], ['port', 'port']].forEach(function (x) {
      var o = document.createElement('option');
      o.value = x[0];
      o.textContent = x[1];
      kind.appendChild(o);
    });
    f2.appendChild(kind);
    var f3 = el('div', 'field');
    f3.appendChild(el('label', '', 'Значение'));
    var value = document.createElement('input');
    value.id = 'grant-value';
    value.placeholder = 'demo.example.com';
    f3.appendChild(value);
    var btn = el('button', 'btn primary', 'Добавить грант');
    btn.type = 'button';
    btn.addEventListener('click', function () {
      if (!sel.value) { toast('Нет продуктов', true); return; }
      apiOrLogin('POST', '/api/grants', { product_id: sel.value, kind: kind.value, value: value.value.trim() }).then(function (j) {
        if (!j.ok) { toast('Ошибка: ' + errText(j), true); return; }
        value.value = '';
        toast('Грант добавлен');
        loadAccess();
      }).catch(function () {});
    });
    row.appendChild(f1); row.appendChild(f2); row.appendChild(f3); row.appendChild(btn);
    body.appendChild(row);
    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['Продукт', 'Вид', 'Значение', 'Кто выдал', 'Когда'].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    state.grants.forEach(function (g) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', g.product_id));
      tr.appendChild(el('td', '', g.kind));
      tr.appendChild(el('td', 'mono', g.value));
      tr.appendChild(el('td', 'mono', g.granted_by || '—'));
      tr.appendChild(el('td', 'mono', fmtTime(g.created_at)));
      tbody.appendChild(tr);
    });
    if (!state.grants.length) {
      var tr0 = el('tr');
      var td0 = el('td', 'empty', 'Грантов пока нет');
      td0.colSpan = 5;
      tr0.appendChild(td0);
      tbody.appendChild(tr0);
    }
    t.appendChild(tbody);
    tw.appendChild(t);
    body.appendChild(tw);
  }
  function loadAccessSecrets() {
    var pid = state.accessSecretsProduct;
    if (!pid) { state.accessSecrets = []; renderAccessSecrets(); return; }
    apiOrLogin('GET', '/api/secrets?product=' + encodeURIComponent(pid)).then(function (j) {
      if (state.route.page !== 'access' || state.accessTab !== 'secrets') return;
      if (!j.ok) { state.accessSecrets = null; state.accessSecretsErr = errText(j); renderAccessSecrets(); return; }
      state.accessSecretsErr = '';
      state.accessSecrets = j.secrets || [];
      renderAccessSecrets();
    }).catch(function () {});
  }
  function renderAccessSecrets() {
    var body = $('#access-body');
    clear(body);
    body.appendChild(el('div', 'callout info small mb', 'Значения секретов не читаются и не показываются никогда. Запись и ротация создают новую версию (AEAD); отзыв версии необратим.'));
    if (!state.products.length) {
      body.appendChild(el('div', 'callout', 'Продуктов пока нет.'));
      return;
    }
    var row = el('div', 'form-row');
    var f1 = el('div', 'field');
    f1.appendChild(el('label', '', 'Продукт'));
    var sel = document.createElement('select');
    sel.id = 'sec-product';
    state.products.forEach(function (p) {
      var o = document.createElement('option');
      o.value = p.product_id;
      o.textContent = p.product_id;
      if (p.product_id === state.accessSecretsProduct) o.selected = true;
      sel.appendChild(o);
    });
    sel.addEventListener('change', function () {
      state.accessSecretsProduct = sel.value;
      state.accessSecrets = null;
      renderAccessSecrets();
      loadAccessSecrets();
    });
    f1.appendChild(sel);
    row.appendChild(f1);
    body.appendChild(row);

    if (state.accessSecretsErr) { body.appendChild(el('div', 'callout warn', 'Секреты недоступны: ' + state.accessSecretsErr)); }
    else if (!state.accessSecrets) { body.appendChild(el('div', 'callout', 'Загрузка…')); }
    else if (!state.accessSecrets.length) { body.appendChild(el('div', 'callout', 'У продукта пока нет секретов.')); }
    else {
      var tw = el('div', 'tbl-wrap');
      var t = el('table');
      var thead = el('thead');
      var htr = el('tr');
      ['ref', 'Актуальная', 'Версии', ''].forEach(function (h) { htr.appendChild(el('th', '', h)); });
      thead.appendChild(htr);
      t.appendChild(thead);
      var tbody = el('tbody');
      state.accessSecrets.forEach(function (g) {
        var tr = el('tr');
        tr.appendChild(el('td', 'mono', g.ref));
        tr.appendChild(el('td', '', g.latest_version ? 'v' + g.latest_version : '—'));
        tr.appendChild(el('td', 'mono', (g.versions || []).map(function (v) { return 'v' + v.version + (v.revoked ? '×' : ''); }).join(', ')));
        var tda = el('td');
        var box = el('div', 'row-actions');
        var rot = el('button', 'btn sm ghost', 'Ротировать');
        rot.type = 'button';
        rot.addEventListener('click', function () {
          secretValueModal(state.accessSecretsProduct, g.ref, function () { loadAccessSecrets(); });
        });
        box.appendChild(rot);
        if (g.latest_version) {
          var rev = el('button', 'btn sm danger-ghost', 'Отозвать v' + g.latest_version);
          rev.type = 'button';
          rev.addEventListener('click', function () {
            openModal({
              title: 'Отозвать версию v' + g.latest_version + '?',
              okText: 'Отозвать',
              danger: true,
              build: function (mbody) { mbody.appendChild(el('p', '', 'Версия ' + g.ref + ' станет недоступна для отката и повторной выкладки.')); },
              onOk: function () {
                return apiOrLogin('POST', '/api/secrets/revoke', { ref: g.ref, version: g.latest_version }).then(function (j) {
                  if (!j.ok) throw j;
                  toast('Версия отозвана');
                  loadAccessSecrets();
                });
              }
            });
          });
          box.appendChild(rev);
        }
        tda.appendChild(box);
        tr.appendChild(tda);
        tbody.appendChild(tr);
      });
      t.appendChild(tbody);
      tw.appendChild(t);
      body.appendChild(tw);
    }

    body.appendChild(el('h3', 'mt', 'Новый секрет или ротация'));
    var row2 = el('div', 'form-row');
    var f2 = el('div', 'field');
    f2.appendChild(el('label', '', 'ref'));
    var ref = document.createElement('input');
    ref.id = 'acc-secret-ref';
    ref.className = 'mono';
    ref.value = (state.accessSecretsProduct || '') + '/';
    f2.appendChild(ref);
    var f3 = el('div', 'field');
    f3.appendChild(el('label', '', 'Значение'));
    var v = document.createElement('input');
    v.id = 'acc-secret-value';
    v.type = 'password';
    v.autocomplete = 'new-password';
    f3.appendChild(v);
    var btn = el('button', 'btn primary', 'Сохранить');
    btn.type = 'button';
    btn.addEventListener('click', function () {
      if (ref.value.indexOf('/') < 0 || !v.value) { toast('Нужны ref вида <product>/<name> и значение', true); return; }
      apiOrLogin('POST', '/api/secrets', { ref: ref.value.trim(), value: v.value }).then(function (j) {
        if (!j.ok) { toast('Ошибка: ' + errText(j), true); return; }
        v.value = '';
        toast('Секрет сохранён (версия ' + j.version + ')');
        loadAccessSecrets();
      }).catch(function () {});
    });
    row2.appendChild(f2); row2.appendChild(f3); row2.appendChild(btn);
    body.appendChild(row2);
  }
  function renderFreeze() {
    var body = $('#access-body');
    clear(body);
    body.appendChild(el('p', 'small muted', 'Замороженный продукт не принимает выкладок и откатов (FROZEN); работающие контейнеры продолжают работать.'));
    var tw = el('div', 'tbl-wrap');
    var t = el('table');
    var thead = el('thead');
    var htr = el('tr');
    ['Продукт', 'Состояние', 'Заморозка', ''].forEach(function (h) { htr.appendChild(el('th', '', h)); });
    thead.appendChild(htr);
    t.appendChild(thead);
    var tbody = el('tbody');
    state.products.forEach(function (p) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', p.product_id));
      var td1 = el('td'); td1.appendChild(stateBadge(p)); tr.appendChild(td1);
      var td2 = el('td'); td2.appendChild(p.frozen ? badge('заморожен', 'muted') : badge('активен', 'ok')); tr.appendChild(td2);
      var td3 = el('td');
      var b = el('button', 'btn sm ' + (p.frozen ? '' : 'ghost'), p.frozen ? 'Разморозить' : 'Заморозить');
      b.type = 'button';
      b.addEventListener('click', function () { askFreeze(p, !p.frozen); });
      td3.appendChild(b);
      tr.appendChild(td3);
      tbody.appendChild(tr);
    });
    if (!state.products.length) {
      var tr0 = el('tr');
      var td0 = el('td', 'empty', 'Продуктов пока нет');
      td0.colSpan = 4;
      tr0.appendChild(td0);
      tbody.appendChild(tr0);
    }
    t.appendChild(tbody);
    tw.appendChild(t);
    body.appendChild(tw);
  }

  // ---------- Аудит ----------
  function loadAudit() {
    return apiOrLogin('GET', '/api/audit').then(function (j) {
      if (!j.ok) { showBanner('Не удалось получить аудит: ' + errText(j), 'danger', function () { loadAudit(); }); return; }
      hideBanner();
      state.audit = j.entries || [];
      markUpdated();
      if (state.route.page === 'audit') renderAudit();
    }).catch(function () {});
  }
  function renderAudit() {
    var sel = $('#audit-tool');
    if (!state.auditToolsPopulated) {
      var toolsSeen = {};
      state.audit.forEach(function (e) { if (e.tool_name) toolsSeen[e.tool_name] = true; });
      Object.keys(toolsSeen).sort().forEach(function (t) {
        var o = document.createElement('option');
        o.value = t;
        o.textContent = t;
        sel.appendChild(o);
      });
      state.auditToolsPopulated = true;
    }
    var tool = val('#audit-tool');
    var res = val('#audit-result');
    var actor = val('#audit-actor').toLowerCase();
    var tb = $('#audit-tbody');
    clear(tb);
    var list = state.audit.filter(function (e) {
      if (tool && e.tool_name !== tool) return false;
      if (res === 'ok' && e.result !== 'ok') return false;
      if (res === 'error' && String(e.result || '').indexOf('error') !== 0 && e.result !== 'failed') return false;
      if (actor) {
        var who = String(e.actor_id || '') + ' ' + String(e.actor_type || '') + ' ' + String(e.key_role || '');
        if (who.toLowerCase().indexOf(actor) < 0) return false;
      }
      return true;
    });
    if (!list.length) {
      var tr0 = el('tr');
      var td0 = el('td', 'empty', 'Записей нет');
      td0.colSpan = 6;
      tr0.appendChild(td0);
      tb.appendChild(tr0);
      return;
    }
    list.forEach(function (e) {
      var tr = el('tr', 'clickable');
      var t1 = el('td', 'mono', String(e.seq)); t1.setAttribute('data-label', '#'); tr.appendChild(t1);
      var t2 = el('td', 'mono', fmtTime(e.timestamp)); t2.setAttribute('data-label', 'Когда'); tr.appendChild(t2);
      var t3 = el('td', 'mono', (e.actor_type || '') + ':' + (e.actor_id || '')); t3.setAttribute('data-label', 'Кто'); tr.appendChild(t3);
      var t4 = el('td', 'mono', e.tool_name || ''); t4.setAttribute('data-label', 'Что'); tr.appendChild(t4);
      var t5 = el('td', 'mono', e.target || '—'); t5.setAttribute('data-label', 'Цель'); tr.appendChild(t5);
      var t6 = el('td'); t6.setAttribute('data-label', 'Итог'); t6.appendChild(resultBadge(e.result)); tr.appendChild(t6);
      tr.addEventListener('click', function () {
        state.auditOpen = state.auditOpen === e.seq ? null : e.seq;
        renderAudit();
      });
      tb.appendChild(tr);
      if (state.auditOpen === e.seq) {
        var dtr = el('tr', 'detail-row');
        var dtd = el('td');
        dtd.colSpan = 6;
        dtd.appendChild(el('div', 'mono', 'via: ' + (e.via || '—') + ' · key_role: ' + (e.key_role || '—')));
        dtd.appendChild(el('div', 'mono', 'trace_id: ' + (e.trace_id || '—')));
        dtd.appendChild(el('div', 'mono', 'manifest_hash: ' + (e.manifest_hash || '—')));
        dtd.appendChild(el('div', 'mono', 'release_version: ' + (e.release_version || '—')));
        dtr.appendChild(dtd);
        tb.appendChild(dtr);
      }
    });
  }

  // ---------- Система ----------
  function loadSystem() {
    return Promise.all([apiOrLogin('GET', '/api/system'), apiOrLogin('GET', '/api/edge')]).then(function (res) {
      var s = res[0], e = res[1];
      if (!s.ok) { showBanner('Не удалось получить состояние системы: ' + errText(s), 'danger', function () { loadSystem(); }); return; }
      hideBanner();
      state.system = s;
      state.edge = e.ok ? e : null;
      markUpdated();
      if (state.route.page === 'system') renderSystem();
    }).catch(function () {});
  }
  function renderSystem() {
    var s = state.system;
    if (!s) return;
    var body = $('#system-body');
    clear(body);
    var grid = el('div', 'sys-grid');

    var c1 = el('div', 'card');
    c1.appendChild(el('h2', '', 'Узел'));
    var dl = el('dl', 'dl');
    function row(d, k, v, node) {
      d.appendChild(el('dt', '', k));
      var dd = el('dd');
      if (node) dd.appendChild(node); else dd.textContent = v;
      d.appendChild(dd);
    }
    var hz = s.healthz || {};
    var hnode = el('span');
    hnode.appendChild(badge(hz.status || '—', hz.status === 'ok' ? 'ok' : 'warn'));
    hnode.appendChild(document.createTextNode(' · v' + (s.version || '') + ' · edge: ' + (hz.edge_mode || '—')));
    row(dl, 'healthz', '', hnode);
    row(dl, 'ledger', hz.ledger ? 'ok' : 'недоступен');
    var pnode = el('span');
    pnode.appendChild(badge('support: ' + (hz.platform_support || '—'), hz.platform_support === 'supported' ? 'ok' : hz.platform_support === 'unsupported' ? 'warn' : 'danger'));
    row(dl, 'platform_support', '', pnode);
    var dk = s.docker || {};
    row(dl, 'Docker', (dk.ok ? (dk.version || 'ok') : 'недоступен') + (dk.ok ? ' · контейнеров: ' + dk.containers + ' (запущено ' + dk.running + ')' : ''));
    var pf = s.platform || {};
    row(dl, 'Платформа', (pf.os || '—') + ' / ' + (pf.arch || '—') + ' · host_network: ' + (pf.host_network ? 'да' : 'нет') +
      (pf.windows_build ? ' · build ' + pf.windows_build : '') + ' · транспорт: ' + (pf.executor_transport || '—'));
    row(dl, 'Данные', (s.data_dir || '—') + ' · ledger ' + fmtBytes(s.ledger_size_bytes));
    var dsk = s.disk || {};
    row(dl, 'Диск', (dsk.percent || 0) + '% занято · ' + fmtBytes(dsk.free_bytes) + ' свободно');
    c1.appendChild(dl);
    grid.appendChild(c1);

    var c2 = el('div', 'card');
    c2.appendChild(el('h2', '', 'Edge и публикация'));
    var dl2 = el('dl', 'dl');
    var e = state.edge || s.edge || {};
    row(dl2, 'Режим', e.mode || 'disabled');
    row(dl2, 'URL', e.url || '—');
    row(dl2, 'Host', e.host || '—');
    var rnode = el('span');
    if (e.mode === 'disabled') rnode.appendChild(badge('публикация выключена', 'muted'));
    else if (e.reachable) rnode.appendChild(badge('доступен снаружи', 'ok'));
    else rnode.appendChild(badge(e.checked_at ? 'недоступен снаружи' : 'не проверялся', 'warn'));
    if (e.checked_at) rnode.appendChild(document.createTextNode(' · проверено ' + fmtTime(e.checked_at)));
    row(dl2, 'Доступность', '', rnode);
    if (state.edge && state.edge.caddy) {
      var c = state.edge.caddy;
      row(dl2, 'Caddy', (c.container || 'iqd-edge') + ' · ' + (c.enabled ? 'включён' : 'выключен') + (c.sites !== undefined ? ' · сайтов: ' + c.sites : '') + (c.listen ? ' · ' + c.listen : ''));
    }
    c2.appendChild(dl2);
    c2.appendChild(el('div', 'callout info small mt', 'Обновление IQD: Windows — .\\run_local.ps1 down → заменить bin\\iqd.exe → .\\run_local.ps1 up. Linux — docker compose pull && docker compose up -d. Подробнее — раздел «Документация → Обновление IQD».'));
    grid.appendChild(c2);
    body.appendChild(grid);
  }

  // ---------- События ----------
  function bindEvents() {
    $('#login-form').addEventListener('submit', function (ev) {
      ev.preventDefault();
      var err = $('#login-err');
      err.textContent = '';
      var btn = $('#login-btn');
      btn.disabled = true;
      api('POST', '/api/login', { token: val('#login-token') }).then(function (j) {
        btn.disabled = false;
        if (j.ok) { loadSession(); return; }
        err.textContent = errText(j);
      });
    });
    $('#logout-btn').addEventListener('click', function () {
      api('POST', '/api/logout', {}).then(function () {
        state.overview = null;
        state.detail = null;
        state.products = [];
        showLogin('Вы вышли из системы');
      });
    });
    $('#theme-btn').addEventListener('click', cycleTheme);
    $('#ov-refresh').addEventListener('click', function () { loadOverview(); });
    $('#ops-refresh').addEventListener('click', function () {
      if (state.route.id) loadOperation(state.route.id); else loadOps();
    });
    $('#audit-refresh').addEventListener('click', function () { loadAudit(); });
    $('#system-refresh').addEventListener('click', function () { loadSystem(); });
    $('#banner-retry').addEventListener('click', function () { if (state.retryFn) state.retryFn(); });

    $('#prod-filters').addEventListener('click', function (e) {
      var b = e.target.closest('button');
      if (!b) return;
      $$('#prod-filters button').forEach(function (x) { x.classList.remove('active'); });
      b.classList.add('active');
      state.prodFilter = b.getAttribute('data-filter');
      renderProducts();
    });
    $('#prod-search').addEventListener('input', function () {
      state.prodSearch = $('#prod-search').value;
      renderProducts();
    });
    $('#pd-tabs').addEventListener('click', function (e) {
      var b = e.target.closest('button');
      if (!b) return;
      setDetailTab(b.getAttribute('data-tab'));
    });
    $('#deploy-tabs').addEventListener('click', function (e) {
      var b = e.target.closest('button');
      if (!b) return;
      state.deploy.src = b.getAttribute('data-src');
      renderDeploy();
    });
    $('#op-filters').addEventListener('click', function (e) {
      var b = e.target.closest('button');
      if (!b) return;
      $$('#op-filters button').forEach(function (x) { x.classList.remove('active'); });
      b.classList.add('active');
      state.opFilter = b.getAttribute('data-of');
      renderOpsList();
    });
    $('#access-tabs').addEventListener('click', function (e) {
      var b = e.target.closest('button');
      if (!b) return;
      state.accessTab = b.getAttribute('data-at');
      state.accessSecrets = null;
      state.accessSecretsErr = '';
      loadAccess();
    });
    $('#docs-search').addEventListener('input', function () {
      state.docsSearch = $('#docs-search').value;
      renderDocsNav();
    });
    $('#resolve-btn').addEventListener('click', doResolveImage);
    $('#validate-btn').addEventListener('click', doValidate);
    $('#deploy-btn').addEventListener('click', doDeploy);
    $$('#deploy-image input, #deploy-image select, #deploy-image textarea').forEach(function (n) {
      n.addEventListener('input', updateManifestPreview);
      n.addEventListener('change', updateManifestPreview);
    });
    $('#audit-tool').addEventListener('change', renderAudit);
    $('#audit-result').addEventListener('change', renderAudit);
    $('#audit-actor').addEventListener('input', renderAudit);
    window.addEventListener('hashchange', route);
  }

  function boot() {
    var saved = null;
    try { saved = localStorage.getItem('iqd-theme'); } catch (e) { saved = null; }
    applyTheme(saved || 'auto');
    bindEvents();
    setInterval(tickUpdated, 1000);
    api('GET', '/api/session').then(function (s) {
      if (s.ok) { state.session = s; enterApp(); } else showLogin('');
    });
  }
  boot();
})();
