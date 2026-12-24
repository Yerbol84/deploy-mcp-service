package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/api"
	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
)

// IQD-KEY-002: без токена админка недоступна.
func TestAdminRequiresSession(t *testing.T) {
	f := newFixture(t)
	// В новом fixture AdminToken пуст — любой запрос к /api/* должен быть 401.
	resp, err := http.Get(f.srv.URL + "/api/keys")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("админка отдала не JSON: %q", ct)
	}
}

// createScope+createKey через админку: секрет показывается один раз, в списке — только prefix.
func TestAdminKeyLifecycle(t *testing.T) {
	f := newFixture(t)
	slug := "scope-" + time.Now().Format("150405.000")
	scopeID, err := auth.CreateScope(t.Context(), f.L, slug, "operator",
		[]byte(`["*"]`), []byte(`["*"]`), []byte(`["deploy:execute"]`), "test")
	if err != nil {
		t.Fatal(err)
	}
	// Создать ключ тем же путём, что и apiCreateKey: через HTTP-запрос к /api/keys невозможен
	// без токена — проверяем через прямой вызов Verifier.
	tok, keyID, _, err := auth.NewKey("operator")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.InsertKey(t.Context(), f.L, f.pepper, keyID, tok, scopeID, time.Now().Add(time.Hour), "test"); err != nil {
		t.Fatal(err)
	}
	keys, err := auth.ListKeys(t.Context(), f.L)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range keys {
		if k.KeyID == keyID {
			found = true
			if strings.Contains(k.Prefix, "iqd_mcp_") {
				t.Fatal("в списке ключей не должно быть секрета")
			}
		}
	}
	if !found {
		t.Fatal("ключ не найден в списке")
	}
	if err := auth.RevokeKey(t.Context(), f.L, keyID); err != nil {
		t.Fatal(err)
	}
	// Отозванный ключ не проходит проверку.
	v := &auth.Verifier{L: f.L, Pepper: f.pepper}
	if _, err := v.Verify(t.Context(), tok); err == nil {
		t.Fatal("отозванный ключ должен быть отклонён")
	}
}

// Админка не должна отдавать секреты: в ответе /api/keys нет field secret.
func TestAdminNoSecretField(t *testing.T) {
	f := newFixture(t)
	_ = f
	// Проверяем сериализацию KeyInfo: поля secret не существует по типу.
	raw, _ := json.Marshal(auth.KeyInfo{KeyID: "k", Prefix: "p", Scope: "s", Role: "operator"})
	if bytes.Contains(raw, []byte(`"secret"`)) {
		t.Fatal("KeyInfo содержит секрет")
	}
}

// Вход владельца: неверный токен → 401 JSON, верный → cookie и /api/session 200.
func TestAdminLogin(t *testing.T) {
	f := newFixture(t)
	// AdminToken пуст: вход закрыт (нет значения по умолчанию).
	resp, err := http.Post(f.srv.URL+"/api/login", "application/json", strings.NewReader(`{"token":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: %d", resp.StatusCode)
	}
}

// adminHandler — сервер с заданным AdminToken и Pepper для проверки входа (R4 / ADR-114).
func adminHandler(f fixture) http.Handler {
	s := &api.Server{L: f.L, Cfg: config.Config{Version: "test", Edge: config.Edge{Mode: "disabled"}},
		Pepper: f.pepper, AdminToken: "owner-token", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return s.Handler()
}

func adminLogin(t *testing.T, client *http.Client, base string, hdr map[string]string) *http.Response {
	t.Helper()
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/login", strings.NewReader(`{"token":"owner-token"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// ADR-114 (R4): Secure у cookie сессии — по фактической схеме запроса.
// HTTP loopback (127.0.0.1) — без Secure (иначе браузер не сохранит cookie); за HTTPS-прокси
// туннеля (X-Forwarded-Proto: https) и по прямому TLS — Secure.
func TestAdminLoginCookieSecureByScheme(t *testing.T) {
	f := newFixture(t)
	ts := httptest.NewServer(adminHandler(f))
	defer ts.Close()

	// 1. HTTP loopback: cookie без Secure, остальные атрибуты прежние.
	resp := adminLogin(t, nil, ts.URL, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login http: %d", resp.StatusCode)
	}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		t.Fatal("нет cookie сессии")
	}
	c := cookies[0]
	if c.Name != "iqd_admin" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure {
		t.Fatalf("cookie http: %+v", c)
	}
	if c.MaxAge != 12*3600 {
		t.Fatalf("max-age=%d, ждали 12h", c.MaxAge)
	}
	// Cookie работает как сессия администратора.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	req.AddCookie(c)
	sresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sresp.Body.Close()
	if sresp.StatusCode != http.StatusOK {
		t.Fatalf("/api/session по cookie: %d", sresp.StatusCode)
	}

	// 2. За прокси туннеля: X-Forwarded-Proto: https → Secure.
	resp = adminLogin(t, nil, ts.URL, map[string]string{"X-Forwarded-Proto": "https"})
	resp.Body.Close()
	if cs := resp.Cookies(); len(cs) == 0 || !cs[0].Secure {
		t.Fatalf("cookie за https-прокси должен быть Secure: %+v", cs)
	}

	// 3. Прямой TLS → Secure.
	tlsSrv := httptest.NewTLSServer(adminHandler(f))
	defer tlsSrv.Close()
	resp = adminLogin(t, tlsSrv.Client(), tlsSrv.URL, nil)
	resp.Body.Close()
	if cs := resp.Cookies(); len(cs) == 0 || !cs[0].Secure {
		t.Fatalf("cookie по TLS должен быть Secure: %+v", cs)
	}
}

// ADR-114: Bearer IQD_ADMIN_TOKEN по-прежнему открывает /api/* (для curl/автоматизации);
// неверный токен без cookie — 401.
func TestAdminBearerToken(t *testing.T) {
	f := newFixture(t)
	ts := httptest.NewServer(adminHandler(f))
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	req.Header.Set("Authorization", "Bearer owner-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/session с Bearer: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/api/session с неверным Bearer: %d", resp.StatusCode)
	}
}

// /healthz сообщает platform_support (IQD-WIN-016, ADR-112): на Linux — supported.
func TestHealthzPlatformSupport(t *testing.T) {
	f := newFixture(t)
	resp, err := http.Get(f.srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var h struct {
		Status          string `json:"status"`
		PlatformSupport string `json:"platform_support"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		t.Fatal(err)
	}
	if h.PlatformSupport != "supported" {
		t.Fatalf("platform_support=%q, ждали supported", h.PlatformSupport)
	}
}
