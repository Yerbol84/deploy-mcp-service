package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestAssetsServed(t *testing.T) {
	rec := httptest.NewRecorder()
	App()(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("app status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("app content-type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "/assets/app.js") {
		t.Fatal("app.html must reference /assets/app.js")
	}

	for path, wantCT := range map[string]string{
		"/assets/app.css": "text/css",
		"/assets/app.js":  "application/javascript",
	} {
		rec := httptest.NewRecorder()
		Asset()(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, wantCT) {
			t.Fatalf("%s content-type = %q, want %q", path, ct, wantCT)
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("%s is empty", path)
		}
	}

	rec = httptest.NewRecorder()
	Asset()(rec, httptest.NewRequest(http.MethodGet, "/assets/secret.txt", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown asset status = %d, want 404", rec.Code)
	}
}

// TestAssetsNoInlineOrExternal закрепляет канон CSP дашборда:
// default-src 'self'; script-src 'self'; style-src 'self' — никаких inline-скриптов,
// inline-обработчиков, inline-стилей и внешних ресурсов в embedded-ассетах.
func TestAssetsNoInlineOrExternal(t *testing.T) {
	html := string(appHTML)
	js := string(appJS)
	css := string(appCSS)

	if !strings.Contains(html, `<html lang="ru"`) || !strings.Contains(html, `name="viewport"`) || !strings.Contains(html, `charset="utf-8"`) {
		t.Fatal("app.html: missing lang/viewport/charset")
	}

	// Все <script> только с src="/assets/app.js".
	for _, m := range regexp.MustCompile(`<script\b[^>]*>`).FindAllString(html, -1) {
		if !strings.Contains(m, `src="/assets/app.js"`) {
			t.Fatalf("app.html: inline or foreign script tag: %s", m)
		}
	}
	// Все <link>/<script src>/<img src> — только локальные /assets/*.
	for _, m := range regexp.MustCompile(`\s(?:href|src)="([^"]*)"`).FindAllStringSubmatch(html, -1) {
		v := m[1]
		if strings.HasPrefix(v, "#") || strings.HasPrefix(v, "/assets/") {
			continue
		}
		t.Fatalf("app.html: non-local reference %q", v)
	}
	if regexp.MustCompile(`\son[a-z]+\s*=`).MatchString(html) {
		t.Fatal("app.html: inline event handler (on*=) is forbidden by CSP")
	}
	if regexp.MustCompile(`\sstyle\s*=`).MatchString(html) {
		t.Fatal("app.html: inline style attribute is forbidden by CSP")
	}
	if strings.Contains(strings.ToLower(html), "javascript:") {
		t.Fatal("app.html: javascript: URL is forbidden")
	}

	if regexp.MustCompile(`url\(\s*['"]?https?:`).MatchString(css) || strings.Contains(css, "@import") || strings.Contains(css, "expression(") {
		t.Fatal("app.css: external url/@import/expression is forbidden")
	}

	// JS: только DOM API и textContent, без небезопасных sinks и внешних загрузок.
	for _, bad := range []string{"innerHTML", "outerHTML", "document.write", "eval(", "new Function", "javascript:", "XMLHttpRequest", "WebSocket", "importScripts"} {
		if strings.Contains(js, bad) {
			t.Fatalf("app.js: forbidden construct %q", bad)
		}
	}
	if regexp.MustCompile(`\son[a-z]+\s*=`).MatchString(js) {
		t.Fatal("app.js: inline event handler assignment is forbidden")
	}
	if regexp.MustCompile(`fetch\(\s*['"](?:https?:)?//`).MatchString(js) {
		t.Fatal("app.js: external fetch is forbidden")
	}
	// Домены продуктов открываются как ссылки навигации (https://<domain>), это не ресурс.
	if regexp.MustCompile(`\bsrc\s*=\s*['"]https?:`).MatchString(js) {
		t.Fatal("app.js: external resource assignment is forbidden")
	}
	if regexp.MustCompile(`\.href\s*=\s*['"]http://`).MatchString(js) || strings.Contains(js, "http://") {
		t.Fatal("app.js: insecure http:// URL is forbidden")
	}
}

// TestAppJSIDsExist проверяет, что каждый статический $('#id') в app.js есть в app.html
// либо создаётся самим скриптом (el.id = '...').
func TestAppJSIDsExist(t *testing.T) {
	html := string(appHTML)
	js := string(appJS)

	htmlIDs := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		htmlIDs[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`\.id\s*=\s*'([a-zA-Z0-9_-]+)'`).FindAllStringSubmatch(js, -1) {
		htmlIDs[m[1]] = true
	}
	refs := regexp.MustCompile(`\$\(\s*'#([a-zA-Z0-9_-]+)'\s*\)|getElementById\(\s*'([a-zA-Z0-9_-]+)'\s*\)`).FindAllStringSubmatch(js, -1)
	if len(refs) == 0 {
		t.Fatal("no #id references found in app.js")
	}
	for _, m := range refs {
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if !htmlIDs[id] {
			t.Errorf("app.js references #%s, which is neither in app.html nor created by the script", id)
		}
	}
}
