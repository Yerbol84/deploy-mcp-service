package ingress

import (
	"os"
	"strings"
	"testing"
)

// IQD-DASH-005: санитайзер заглушки оставляет только безопасное подмножество HTML.
func TestSanitizePageHTML(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
		deny []string
	}{
		{
			name: "скрипты и стили вырезаются",
			in:   `<h1>Заголовок</h1><script>alert(1)</script><style>body{color:red}</style><p>Текст</p>`,
			want: []string{"<h1>Заголовок</h1>", "<p>Текст</p>"},
			deny: []string{"script", "alert", "style", "color:red"},
		},
		{
			name: "атрибуты и обработчики удаляются",
			in:   `<div class="x" onclick="evil()" id="y">Привет</div><img src=x onerror=alert(1)>`,
			want: []string{"<div>Привет</div>"},
			deny: []string{"onclick", "onerror", "class=", "img", "alert"},
		},
		{
			name: "ссылки: только http(s)/mailto, javascript отклоняется",
			in:   `<a href="https://example.com/a?b=1&amp;c=2">сайт</a><a href="javascript:alert(1)">клик</a><a href="mailto:help@example.com">почта</a>`,
			want: []string{`<a href="https://example.com/a?b=1&amp;c=2" rel="noopener noreferrer">сайт</a>`, `<a href="mailto:help@example.com" rel="noopener noreferrer">почта</a>`},
			deny: []string{"javascript:", "alert", "клик</a>"},
		},
		{
			name: "незакрытые теги балансируются",
			in:   `<div><p>один<p>два`,
			want: []string{"<div><p>один</p><p>два</p></div>"},
		},
		{
			name: "комментарии и doctype вырезаются",
			in:   `<!-- <script>x</script> --><!DOCTYPE html><p>ok</p>`,
			want: []string{"<p>ok</p>"},
			deny: []string{"<!--", "DOCTYPE", "x"},
		},
		{
			name: "вложенность закрывается в правильном порядке",
			in:   `<div><strong>жирный</div>`,
			want: []string{"<div><strong>жирный</strong></div>"},
		},
	}
	for _, c := range cases {
		got := SanitizePageHTML(c.in)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: нет %q в %q", c.name, w, got)
			}
		}
		for _, d := range c.deny {
			if strings.Contains(strings.ToLower(got), strings.ToLower(d)) {
				t.Errorf("%s: запрещённое %q осталось в %q", c.name, d, got)
			}
		}
	}
}

// IQD-DASH-005: встроенная страница «выключен владельцем» и владельческая страница.
func TestRenderOwnerDisabledPage(t *testing.T) {
	page := RenderOwnerDisabledPage("demo-api", "")
	if !strings.Contains(string(page), "Сервис временно выключен владельцем") {
		t.Fatalf("нет заголовка владельца: %s", page)
	}
	if !strings.Contains(page, "demo-api") {
		t.Fatalf("нет имени продукта: %s", page)
	}
	if strings.Contains(page, "{{product}}") {
		t.Fatal("плейсхолдер не заменён")
	}
	// Имя продукта экранируется.
	esc := RenderOwnerDisabledPage(`<b>x`, "")
	if strings.Contains(esc, "<b>x") {
		t.Fatal("имя продукта не экранировано")
	}
	// Владельческий HTML санитизируется и подменяет шаблон.
	custom := RenderOwnerDisabledPage("demo-api", `<h2>Идут работы</h2><script>alert(1)</script><p>Вернёмся в 12:00</p>`)
	if !strings.Contains(custom, "<h2>Идут работы</h2>") || !strings.Contains(custom, "Вернёмся в 12:00") {
		t.Fatalf("владельческая страница не применена: %s", custom)
	}
	if strings.Contains(custom, "script") || strings.Contains(custom, "alert") {
		t.Fatalf("скрипт остался в странице: %s", custom)
	}
	if strings.Contains(custom, "Сервис временно выключен владельцем") {
		t.Fatal("при заданной странице встроенный шаблон не должен использоваться")
	}
}

// IQD-DASH-004/005: флаги и владельческая страница в runtimeFiles/EnsurePage.
func TestFlagsAndCustomPage(t *testing.T) {
	m := &Manager{DataDir: t.TempDir()}
	files := m.runtimeFiles("Caddyfile", "site", map[string][]byte{"demo": []byte("<html>page</html>")}, []string{"demo"})
	if string(files["srv/iqd/flags/demo.on"]) != "1\n" {
		t.Fatalf("флаг не попал в runtimeFiles: %v", files)
	}
	if string(files["srv/iqd/pages/demo/maintenance.html"]) != "<html>page</html>" {
		t.Fatalf("страница не попала в runtimeFiles: %v", files)
	}
	if _, ok := files["srv/iqd/flags/"]; !ok {
		t.Fatal("каталог flags не объявлен")
	}

	if m.HasFlag("demo") {
		t.Fatal("флаг не должен существовать до установки")
	}
	if err := m.SetFlag("demo", true); err != nil {
		t.Fatal(err)
	}
	if !m.HasFlag("demo") {
		t.Fatal("флаг не установлен")
	}
	if err := m.SetFlag("demo", false); err != nil {
		t.Fatal(err)
	}
	if m.HasFlag("demo") {
		t.Fatal("флаг не снят")
	}

	if err := m.SetCustomPage("demo", `<p>Техработы</p><script>x</script>`); err != nil {
		t.Fatal(err)
	}
	custom, ok := m.CustomPage("demo")
	if !ok || !strings.Contains(custom, "<p>Техработы</p>") || strings.Contains(custom, "script") {
		t.Fatalf("custom page: %q ok=%v", custom, ok)
	}
	// EnsurePage отдаёт приоритет владельческой странице перед fallback.
	if err := m.EnsurePage(t.Context(), "demo", "", ""); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(m.PagesDir() + "/demo/maintenance.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "Техработы") {
		t.Fatalf("EnsurePage не использовал владельческую страницу: %s", page)
	}
	// Пустая строка возвращает встроенный шаблон.
	if err := m.SetCustomPage("demo", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.CustomPage("demo"); ok {
		t.Fatal("custom.html должен быть удалён")
	}
	page, _ = os.ReadFile(m.PagesDir() + "/demo/maintenance.html")
	if !strings.Contains(string(page), "Сервис временно выключен владельцем") {
		t.Fatalf("не вернулся встроенный шаблон: %s", page)
	}
}
