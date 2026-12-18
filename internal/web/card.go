// Package web — встроенная в бинарник «карточка»: страница состояния IQD без внешних ресурсов
// (CSP: default-src 'self'). Это дашборд в минимальном виде; полноценный UI — ворк 007.
package web

import (
	"html/template"
	"net/http"
)

const cardHTML = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>IQDeployMCP</title>
<style>
:root{color-scheme:dark light}body{font:15px/1.5 system-ui,-apple-system,Segoe UI,sans-serif;margin:0;background:#0d1117;color:#e6edf3}
main{max-width:880px;margin:0 auto;padding:32px 20px}h1{font-size:20px;margin:0 0 4px}
.tag{display:inline-block;padding:2px 8px;border-radius:999px;background:#1f6feb33;color:#79c0ff;font-size:12px}
.card{margin-top:20px;border:1px solid #30363d;border-radius:10px;padding:16px 18px;background:#161b22}
dl{display:grid;grid-template-columns:max-content 1fr;gap:6px 18px;margin:0}dt{color:#8b949e}dd{margin:0;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;word-break:break-all}
.warn{color:#f0883e}a{color:#58a6ff}
</style>
</head>
<body><main>
<h1>IQDeployMCP <span class="tag">v{{.Version}}</span></h1>
<p>Карточка узла. Управление продуктами, релизами и ключами — после первого входа (ворк 007).</p>
<div class="card">
<dl>
<dt>Edge</dt><dd>{{.EdgeMode}}</dd>
<dt>Адрес</dt><dd>{{if .EdgeURL}}{{.EdgeURL}}<br>{{.EdgeURL}}/mcp{{else}}<span class="warn">не опубликован</span>{{end}}</dd>
<dt>MCP</dt><dd>POST /mcp · Authorization: Bearer iqd_mcp_&lt;role&gt;_…</dd>
</dl>
</div>
<div class="card">
<dl>
<dt>/healthz</dt><dd><a href="/healthz">/healthz</a></dd>
<dt>/readyz</dt><dd><a href="/readyz">/readyz</a></dd>
</dl>
</div>
</main></body></html>`

var card = template.Must(template.New("card").Parse(cardHTML))

type cardData struct {
	Version  string
	EdgeMode string
	EdgeURL  string
}

// Card возвращает обработчик GET /.
func Card(version, edgeMode, edgeURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = card.Execute(w, cardData{Version: version, EdgeMode: edgeMode, EdgeURL: edgeURL})
	}
}
