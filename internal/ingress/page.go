package ingress

import (
	"html"
	"os"
	"path/filepath"
	"strings"
)

// Страница-заглушка «выключен владельцем» и флаги продукта (ADR-115, IQD-DASH-005).

// maxPageBytes — предельный размер владельческой страницы-заглушки.
const maxPageBytes = 64 << 10

// pageAllowedTags — белый список тегов заглушки. Всё остальное (script, style, iframe,
// object, form, img, svg, link, meta…) вырезается вместе с атрибутами.
var pageAllowedTags = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "p": true, "br": true, "hr": true,
	"strong": true, "b": true, "em": true, "i": true, "u": true, "small": true,
	"ul": true, "ol": true, "li": true, "blockquote": true, "code": true, "pre": true,
	"div": true, "span": true, "section": true, "main": true, "header": true, "footer": true,
	"a": true,
}

// pageVoidTags — теги без закрывающей части.
var pageVoidTags = map[string]bool{"br": true, "hr": true}

// pageRawSkipTags — теги, содержимое которых вырезается целиком (скрипты, стили, вставки).
var pageRawSkipTags = map[string]bool{"script": true, "style": true, "iframe": true, "object": true,
	"noscript": true, "template": true, "svg": true, "math": true, "textarea": true, "title": true}

// pageAutoClose — теги, которые браузер закрывает при повторе (не вкладываются сами в себя).
var pageAutoClose = map[string]bool{"p": true, "li": true}

// SanitizePageHTML оставляет только безопасное подмножество HTML: теги из белого списка,
// без атрибутов (кроме <a href="http(s)://…|mailto:…">), без комментариев и скриптов.
// Текст вне тегов сохраняется как текст (он не интерпретируется браузером как разметка,
// потому что угловые скобки в нём уже не встречаются после разбора).
func SanitizePageHTML(in string) string {
	if len(in) > maxPageBytes {
		in = in[:maxPageBytes]
	}
	var b strings.Builder
	var stack []string
	i := 0
	for i < len(in) {
		lt := strings.IndexByte(in[i:], '<')
		if lt < 0 {
			b.WriteString(in[i:])
			break
		}
		b.WriteString(in[i : i+lt])
		i += lt
		if strings.HasPrefix(in[i:], "<!--") {
			end := strings.Index(in[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		gt := strings.IndexByte(in[i:], '>')
		if gt < 0 {
			break // незакрытый «тег» — остаток отбрасываем
		}
		token := strings.TrimSpace(in[i+1 : i+gt])
		i += gt + 1
		if token == "" || strings.HasPrefix(token, "!") || strings.HasPrefix(token, "?") {
			continue
		}
		closing := strings.HasPrefix(token, "/")
		if closing {
			token = strings.TrimSpace(token[1:])
		}
		name := token
		attr := ""
		if sp := strings.IndexAny(name, " \t\r\n/"); sp >= 0 {
			attr = strings.TrimSpace(name[sp+1:])
			name = name[:sp]
		}
		name = strings.ToLower(name)
		if !closing && pageRawSkipTags[name] {
			// Содержимое скриптов/стилей/вставок не переносим в результат вовсе.
			endTag := "</" + name
			low := strings.ToLower(in[i:])
			if idx := strings.Index(low, endTag); idx >= 0 {
				if gt := strings.IndexByte(low[idx:], '>'); gt >= 0 {
					i += idx + gt + 1
				} else {
					i = len(in)
				}
			} else {
				i = len(in)
			}
			continue
		}
		if !pageAllowedTags[name] {
			continue
		}
		if closing {
			if name == "a" && len(stack) > 0 && stack[len(stack)-1] == "span" {
				stack = stack[:len(stack)-1]
				b.WriteString("</span>")
				continue
			}
			if len(stack) > 0 && stack[len(stack)-1] == name {
				stack = stack[:len(stack)-1]
				b.WriteString("</" + name + ">")
			}
			continue
		}
		if pageVoidTags[name] {
			b.WriteString("<" + name + ">")
			continue
		}
		if pageAutoClose[name] && len(stack) > 0 && stack[len(stack)-1] == name {
			stack = stack[:len(stack)-1]
			b.WriteString("</" + name + ">")
		}
		if name == "a" {
			if href, ok := safeHref(attr); ok {
				stack = append(stack, "a")
				b.WriteString(`<a href="` + escapeAttr(href) + `" rel="noopener noreferrer">`)
			} else {
				// Ссылка без безопасного href — обычный текст в span, без кликабельности.
				stack = append(stack, "span")
				b.WriteString("<span>")
			}
			continue
		}
		stack = append(stack, name)
		b.WriteString("<" + name + ">")
	}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		b.WriteString("</" + n + ">")
	}
	return b.String()
}

// safeHref выделяет из атрибутов значение href и пропускает только http(s) и mailto.
func safeHref(attr string) (string, bool) {
	low := strings.ToLower(attr)
	idx := strings.Index(low, "href")
	if idx < 0 {
		return "", false
	}
	rest := attr[idx+4:]
	rest = strings.TrimLeft(rest, " \t\r\n")
	if !strings.HasPrefix(rest, "=") {
		return "", false
	}
	rest = strings.TrimLeft(rest[1:], " \t\r\n")
	var val string
	if strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, "'") {
		q := rest[0]
		rest = rest[1:]
		end := strings.IndexByte(rest, q)
		if end < 0 {
			return "", false
		}
		val = rest[:end]
	} else {
		if sp := strings.IndexAny(rest, " \t\r\n"); sp >= 0 {
			val = rest[:sp]
		} else {
			val = rest
		}
	}
	val = html.UnescapeString(strings.TrimSpace(val))
	lv := strings.ToLower(val)
	if strings.HasPrefix(lv, "https://") || strings.HasPrefix(lv, "http://") || strings.HasPrefix(lv, "mailto:") {
		return val, true
	}
	return "", false
}

func escapeAttr(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// OwnerDisabledHTML — встроенная страница «Сервис временно выключен владельцем».
// Без скриптов, форм и внешних ресурсов; {{product}} подставляется при рендере.
const OwnerDisabledHTML = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{product}} — сервис временно выключен</title>
<style>
body{font-family:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;background:#0f172a;color:#e2e8f0;
display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px}
main{max-width:34rem;text-align:center}
.badge{display:inline-block;font-size:12px;letter-spacing:.06em;text-transform:uppercase;
color:#fbbf24;border:1px solid #78350f;background:#451a03;border-radius:999px;padding:3px 12px;margin:0 0 14px}
h1{font-size:1.5rem;margin:0 0 .75rem;line-height:1.3}
p{margin:0;line-height:1.55;color:#cbd5e1}
.name{font-weight:600;color:#e2e8f0}
</style>
</head>
<body><main>
<p class="badge">Временно недоступно</p>
<h1>Сервис временно выключен владельцем</h1>
<p>Сервис <span class="name">{{product}}</span> остановлен владельцем. Мы вернём его в ближайшее время — попробуйте зайти позже.</p>
</main></body>
</html>
`

// RenderOwnerDisabledPage собирает страницу-заглушку продукта: владельческий HTML (после
// санитизации), если он задан, иначе встроенный шаблон. {{product}} экранируется.
func RenderOwnerDisabledPage(product, customHTML string) string {
	name := html.EscapeString(product)
	if clean := strings.TrimSpace(SanitizePageHTML(customHTML)); clean != "" {
		return `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + name + ` — сервис временно выключен</title>
<style>
body{font-family:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;background:#0f172a;color:#e2e8f0;
display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px}
main{max-width:36rem;line-height:1.55}
h1{font-size:1.5rem;line-height:1.3;margin:0 0 .75rem}
a{color:#93c5fd}
</style>
</head>
<body><main>
` + clean + `
</main></body>
</html>
`
	}
	return strings.ReplaceAll(OwnerDisabledHTML, "{{product}}", name)
}

// FlagPath — путь файла-флага продукта (flags/<product>.on) на хосте/в томе данных.
func (m *Manager) FlagPath(product string) string {
	return filepath.Join(m.FlagsDir(), product+".on")
}

// HasFlag — для продукта выставлен флаг (выключен владельцем / техработы).
func (m *Manager) HasFlag(product string) bool {
	_, err := os.Stat(m.FlagPath(product))
	return err == nil
}

// SetFlag ставит или снимает флаг продукта. Файл читается Ensure и доставляется в Caddy.
func (m *Manager) SetFlag(product string, on bool) error {
	if err := os.MkdirAll(m.FlagsDir(), 0o755); err != nil {
		return err
	}
	p := m.FlagPath(product)
	if on {
		return os.WriteFile(p, []byte("1\n"), 0o644)
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// CustomPagePath — путь владельческой страницы-заглушки (санитизированный HTML).
func (m *Manager) CustomPagePath(product string) string {
	return filepath.Join(m.PagesDir(), product, "custom.html")
}

// CustomPage читает владельческую страницу-заглушку продукта (если задана).
func (m *Manager) CustomPage(product string) (string, bool) {
	raw, err := os.ReadFile(m.CustomPagePath(product))
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// SetCustomPage сохраняет владельческую страницу-заглушку (HTML санитизируется; пустая
// строка возвращает встроенную страницу «выключен владельцем»). Страница для Caddy
// (pages/<product>/maintenance.html) обновляется сразу.
func (m *Manager) SetCustomPage(product, raw string) error {
	clean := SanitizePageHTML(raw)
	dir := filepath.Join(m.PagesDir(), product)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if strings.TrimSpace(clean) == "" {
		if err := os.Remove(m.CustomPagePath(product)); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else if err := os.WriteFile(m.CustomPagePath(product), []byte(clean), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "maintenance.html"), []byte(RenderOwnerDisabledPage(product, clean)), 0o644)
}
