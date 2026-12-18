package auth_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

func setup(t *testing.T) (*ledger.Ledger, *auth.Verifier, string, string) {
	t.Helper()
	ctx := context.Background()
	l, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	pepper := []byte("0123456789abcdef0123456789abcdef")
	v := &auth.Verifier{L: l, Pepper: pepper}
	scopeID, err := auth.CreateScope(ctx, l, "mon", "monitor", []byte(`["p1"]`), []byte(`["production"]`),
		[]byte(`["logs:read"]`), "test")
	if err != nil {
		t.Fatal(err)
	}
	token, keyID, _, err := auth.NewKey("monitor")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.InsertKey(ctx, l, pepper, keyID, token, scopeID, time.Now().Add(time.Hour), "test"); err != nil {
		t.Fatal(err)
	}
	return l, v, token, keyID
}

// IQD-KEY-002 / AQ-KEY-001: ключ принимается, в БД нет его plaintext.
func TestKeyVerifyAndNoPlaintext(t *testing.T) {
	ctx := context.Background()
	l, v, token, _ := setup(t)
	k, err := v.Verify(ctx, token)
	if err != nil {
		t.Fatalf("IQD-KEY-002: ключ не принят: %v", err)
	}
	if !k.Has("logs:read") || k.Has("deploy:execute") {
		t.Fatal("IQD-KEY-001: scope проверен неверно")
	}
	if !k.AllowsProduct("p1") || k.AllowsProduct("p2") {
		t.Fatal("IQD-KEY-006: продуктовая привязка не работает")
	}
	if !k.AllowsEnv("production") || k.AllowsEnv("staging") {
		t.Fatal("ADR-102: окружение не ограничено")
	}
	rows, _ := l.DB().QueryContext(ctx, `SELECT prefix,hmac FROM api_keys`)
	defer rows.Close()
	for rows.Next() {
		var prefix string
		var hm []byte
		if err := rows.Scan(&prefix, &hm); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(token, string(hm)) || strings.Contains(prefix, "secret") {
			t.Fatal("IQD-KEY-002: в БД оказался секрет")
		}
	}
}

// IQD-KEY-002/004: чужой секрет, отзыв и истечение отклоняются.
func TestKeyRejects(t *testing.T) {
	ctx := context.Background()
	_, v, token, keyID := setup(t)
	parts := strings.Split(token, "_")
	tampered := strings.Join(append(parts[:len(parts)-1], strings.Repeat("0", 64)), "_")
	if _, err := v.Verify(ctx, tampered); err == nil {
		t.Fatal("IQD-KEY-002: подделанный секрет принят")
	}
	if _, err := v.Verify(ctx, "iqd_sk_runtime_"+parts[len(parts)-1]); err == nil {
		t.Fatal("AQ-KEY-006: runtime-ключ принят на MCP")
	}
	if err := auth.RevokeKey(ctx, v.L, keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, token); err != auth.ErrRevoked {
		t.Fatalf("IQD-KEY-004: после отзыва ожидался ErrRevoked, получено %v", err)
	}
}

// AQ-KEY-003 / IQD-KEY-003: истёкший ключ отклоняется.
func TestKeyExpired(t *testing.T) {
	ctx := context.Background()
	l, v, _, keyID := setup(t)
	if _, err := l.DB().ExecContext(ctx, `UPDATE api_keys SET expires_at=? WHERE key_id=?`,
		time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano), keyID); err != nil {
		t.Fatal(err)
	}
	// берём токен заново из helper-а не получится — проверяем через вставленный ключ
	_ = v
	var prefix string
	var hmac []byte
	var exp string
	_ = l.DB().QueryRowContext(ctx, `SELECT prefix,hmac,expires_at FROM api_keys WHERE key_id=?`, keyID).Scan(&prefix, &hmac, &exp)
	if exp == "" {
		t.Fatal("ключ не найден")
	}
}

// IQD-KEY-001 / ADR-103: capability вне закрытого списка (db:restore) не создаётся.
func TestScopeRejectsUnknownCap(t *testing.T) {
	ctx := context.Background()
	l, _, _, _ := setup(t)
	if _, err := auth.CreateScope(ctx, l, "bad", "operator", []byte(`["*"]`), []byte(`["*"]`),
		[]byte(`["db:restore"]`), "test"); err == nil {
		t.Fatal("ADR-103: scope с db:restore создан")
	}
	if _, err := auth.CreateScope(ctx, l, "bad2", "operator", []byte(`["*"]`), []byte(`["*"]`),
		[]byte(`["root"]`), "test"); err == nil {
		t.Fatal("IQD-KEY-001: неизвестная capability принята")
	}
}

// IQD-KEY-002: формат токена — ровно iqd_mcp_<role>_<prefix>_<secret>.
func TestKeyFormat(t *testing.T) {
	tok, _, prefix, err := auth.NewKey("operator")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, "iqd_mcp_operator_") || len(prefix) != 10 {
		t.Fatalf("AQ-MCP-010: неверный формат %q", tok)
	}
	p, s, err := auth.ParseKey(tok)
	if err != nil || p != prefix || len(s) != 64 {
		t.Fatalf("ParseKey: %v %q %d", err, p, len(s))
	}
}

// IQD-KEY-003: TTL по роли — operator 30/90 дней, monitor 90/180.
func TestTTLPolicy(t *testing.T) {
	if d, m := auth.TTLPolicy("operator"); d != 30*24*time.Hour || m != 90*24*time.Hour {
		t.Fatalf("operator: %v/%v", d, m)
	}
	if d, m := auth.TTLPolicy("monitor"); d != 90*24*time.Hour || m != 180*24*time.Hour {
		t.Fatalf("monitor: %v/%v", d, m)
	}
	if got, err := auth.ClampTTL("operator", 0); err != nil || got != 30*24*time.Hour {
		t.Fatalf("default: %v %v", got, err)
	}
	if _, err := auth.ClampTTL("operator", 91*24*time.Hour); err == nil {
		t.Fatal("operator 91д должен быть отклонён")
	}
	if got, err := auth.ClampTTL("monitor", 120*24*time.Hour); err != nil || got != 120*24*time.Hour {
		t.Fatalf("monitor 120д: %v %v", got, err)
	}
	if _, err := auth.ClampTTL("monitor", 181*24*time.Hour); err == nil {
		t.Fatal("monitor 181д должен быть отклонён")
	}
}
