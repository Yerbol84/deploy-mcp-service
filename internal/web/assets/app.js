// Дашборд IQDeployMCP: без внешних зависимостей и сборки (CSP: script-src 'self').
(function () {
  'use strict';
  var $ = function (s) { return document.querySelector(s); };
  var el = function (t, c, x) {
    var n = document.createElement(t);
    if (c) n.className = c;
    if (x !== undefined) n.textContent = x;
    return n;
  };
  var esc = function (s) { var d = el('span', '', String(s)); return d.innerHTML; };
  function api(method, path, body) {
    var opt = { method: method, credentials: 'same-origin', headers: {} };
    if (body !== undefined) { opt.headers['Content-Type'] = 'application/json'; opt.body = JSON.stringify(body); }
    return fetch(path, opt).then(function (r) {
      return r.json().catch(function () { return { ok: false, error: 'HTTP ' + r.status }; })
        .then(function (j) { j._status = r.status; return j; });
    });
  }
  function fail(where, j) { el(where, 'err', (j && (j.error || j.message)) || 'ошибка'); }

  function showLogin() {
    $('#login').classList.remove('hidden');
    $('#app').classList.add('hidden');
  }
  function showApp(s) {
    $('#login').classList.add('hidden');
    $('#app').classList.remove('hidden');
    $('#who').textContent = 'владелец · v' + s.version;
    renderConn(s);
    loadScopes();
    loadKeys();
    loadAudit();
  }

  function renderConn(s) {
    var base = s.edge_url || location.origin;
    var dl = $('#conn');
    dl.innerHTML = '';
    var rows = [
      ['Endpoint', base],
      ['MCP', 'POST ' + base + '/mcp'],
      ['Заголовок', 'Authorization: Bearer iqd_mcp_<role>_<prefix>_<secret>'],
      ['Транспорт', 'Streamable HTTP, stateless (JSON-RPC 2.0)'],
      ['Карточка', base + '/'],
    ];
    rows.forEach(function (r) {
      dl.appendChild(el('dt', '', r[0]));
      dl.appendChild(el('dd', '', r[1]));
    });
  }

  function loadScopes() {
    api('GET', '/api/scopes').then(function (j) {
      if (!j.ok) return;
      var sel = $('#key-scope'); sel.innerHTML = '';
      var tb = $('#scopes tbody'); tb.innerHTML = '';
      var caps = $('#sc-caps'); caps.innerHTML = '';
      (j.capabilities || []).forEach(function (c) {
        var l = el('label'); var i = document.createElement('input');
        i.type = 'checkbox'; i.value = c; l.appendChild(i); l.appendChild(document.createTextNode(c));
        caps.appendChild(l);
      });
      (j.scopes || []).forEach(function (s) {
        var o = document.createElement('option'); o.value = s.scope_id;
        o.textContent = s.name + ' (' + s.role + ')'; sel.appendChild(o);
        var tr = el('tr');
        tr.appendChild(el('td', 'mono', s.name));
        tr.appendChild(el('td', '', s.role));
        tr.appendChild(el('td', 'mono', (s.products || []).join(', ')));
        tr.appendChild(el('td', 'mono', (s.capabilities || []).join(', ') || '—'));
        tb.appendChild(tr);
      });
    });
  }

  function loadKeys() {
    api('GET', '/api/keys').then(function (j) {
      if (!j.ok) return;
      var tb = $('#keys tbody'); tb.innerHTML = '';
      (j.keys || []).forEach(function (k) {
        var tr = el('tr');
        tr.appendChild(el('td', 'mono', k.prefix));
        tr.appendChild(el('td', 'mono', k.scope));
        tr.appendChild(el('td', '', k.role));
        tr.appendChild(el('td', 'mono', k.expires_at || ''));
        var td = el('td', '');
        if (k.revoked) { td.appendChild(el('span', 'muted', 'отозван')); }
        else {
          var b = el('button', 'ghost', 'Отозвать');
          b.addEventListener('click', function () {
            api('POST', '/api/keys/' + encodeURIComponent(k.key_id) + '/revoke').then(function () { loadKeys(); loadAudit(); });
          });
          td.appendChild(b);
        }
        tr.appendChild(td);
        tb.appendChild(tr);
      });
    });
  }

  function loadAudit() {
    api('GET', '/api/audit').then(function (j) {
      if (!j.ok) return;
      var tb = $('#audit tbody'); tb.innerHTML = '';
      (j.entries || []).slice(0, 60).forEach(function (e) {
        var tr = el('tr');
        tr.appendChild(el('td', 'mono', e.seq));
        tr.appendChild(el('td', 'mono', e.actor_type + ':' + (e.actor_id || '')));
        tr.appendChild(el('td', 'mono', e.tool_name));
        tr.appendChild(el('td', 'mono', e.target || ''));
        tr.appendChild(el('td', '', e.result));
        tr.appendChild(el('td', 'mono', e.timestamp || ''));
        tb.appendChild(tr);
      });
    });
  }

  $('#login-form').addEventListener('submit', function (ev) {
    ev.preventDefault();
    $('#login-err').textContent = '';
    api('POST', '/api/login', { token: $('#login-token').value }).then(function (j) {
      if (j.ok) return api('GET', '/api/session').then(function (s) { if (s.ok) showApp(s); });
      fail('#login-err', j);
    });
  });

  function copyText(text, done) {
    function fallback() {
      var ta = document.createElement('textarea');
      ta.value = text; ta.setAttribute('readonly', '');
      ta.className = 'copy-fallback';
      document.body.appendChild(ta); ta.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      ta.remove(); done(ok);
    }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () { done(true); }, fallback);
    } else { fallback(); }
  }

  $('#key-form').addEventListener('submit', function (ev) {
    ev.preventDefault();
    api('POST', '/api/keys', { scope_id: $('#key-scope').value, ttl: $('#key-ttl').value }).then(function (j) {
      var box = $('#key-secret'); box.innerHTML = '';
      if (!j.ok) { box.classList.remove('hidden'); fail(box, j); return; }
      box.classList.remove('hidden');
      box.appendChild(el('div', '', 'Ключ создан. Сохраните его — повторно он не показывается:'));
      box.appendChild(el('div', 'key', j.secret));
      var copy = el('button', 'ghost key-copy', 'Скопировать ключ');
      copy.type = 'button';
      copy.addEventListener('click', function () {
        copyText(j.secret, function (ok) {
          copy.textContent = ok ? 'Скопировано' : 'Не удалось — выделите ключ вручную';
          setTimeout(function () { copy.textContent = 'Скопировать ключ'; }, 2000);
        });
      });
      box.appendChild(copy);
      loadKeys(); loadAudit();
    });
  });

  $('#scope-form').addEventListener('submit', function (ev) {
    ev.preventDefault();
    var products = $('#sc-products').value.split(',').map(function (s) { return s.trim(); }).filter(Boolean);
    if (!products.length) products = ['*'];
    var caps = Array.prototype.slice.call(document.querySelectorAll('#sc-caps input:checked')).map(function (i) { return i.value; });
    api('POST', '/api/scopes', {
      name: $('#sc-name').value.trim(), role: $('#sc-role').value,
      products: products, environments: ['*'], capabilities: caps
    }).then(function (j) {
      var err = $('#scope-err');
      if (j.ok) { if (err) err.textContent = ''; $('#sc-name').value = ''; loadScopes(); loadAudit(); }
      else if (err) err.textContent = j.error || 'Не удалось создать scope'; else alert(j.error || '');
    });
  });

  api('GET', '/api/session').then(function (s) {
    $('#ver').textContent = 'v' + (s.version || '');
    if (s.ok) showApp(s); else showLogin();
  });
})();
