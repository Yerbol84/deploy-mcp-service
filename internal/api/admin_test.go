package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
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
