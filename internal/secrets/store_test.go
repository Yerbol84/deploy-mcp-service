package secrets

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

func newStore(t *testing.T) (*Store, *ledger.Ledger) {
	t.Helper()
	dir := t.TempDir()
	l, err := ledger.Open(context.Background(), filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	keyPath := filepath.Join(dir, "master.key")
	if err := writeFile(keyPath, strings.Repeat("ab", 32)); err != nil {
		t.Fatal(err)
	}
	s, err := Open(l, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	return s, l
}

// IQD-SEC-009: значение шифруется в БД, расшифровывается только с мастер-ключом.
func TestRoundTripEncryptedAtRest(t *testing.T) {
	s, l := newStore(t)
	ctx := context.Background()
	v, err := s.Set(ctx, "demo/db-password", "correct horse battery staple")
	if err != nil || v != 1 {
		t.Fatalf("set: %v %d", err, v)
	}
	var ct []byte
	if err := l.DB().QueryRow(`SELECT ciphertext FROM secrets WHERE ref='demo/db-password'`).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), "battery") {
		t.Fatal("секрет хранится в открытом виде")
	}
	got, err := s.Get(ctx, "demo/db-password", 1)
	if err != nil || got != "correct horse battery staple" {
		t.Fatalf("get: %v %q", err, got)
	}
}

// Другая ссылка (AAD) не расшифруется.
func TestAADBindsRef(t *testing.T) {
	s, l := newStore(t)
	ctx := context.Background()
	if _, err := s.Set(ctx, "demo/a", "value-123456"); err != nil {
		t.Fatal(err)
	}
	// Подменяем ссылку в БД — значение не должно расшифроваться.
	if _, err := l.DB().Exec(`UPDATE secrets SET ref='demo/b' WHERE ref='demo/a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "demo/b", 1); err == nil {
		t.Fatal("AAD должен защищать от подмены ссылки")
	}
}

// IQD-SEC-010: отозванная версия не читается.
func TestRevokedVersionNotReadable(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	_, _ = s.Set(ctx, "demo/a", "value-123456")
	if err := s.Revoke(ctx, "demo/a", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "demo/a", 1); err == nil {
		t.Fatal("отозванная версия должна быть недоступна")
	}
}

// Версии монотонны; Latest — максимальная действующая.
func TestVersioning(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	_, _ = s.Set(ctx, "demo/a", "one")
	v2, _ := s.Set(ctx, "demo/a", "two")
	if v2 != 2 {
		t.Fatalf("ожидали версию 2, получили %d", v2)
	}
	latest, err := s.Latest(ctx, "demo/a")
	if err != nil || latest != 2 {
		t.Fatalf("latest=%d err=%v", latest, err)
	}
	_ = s.Revoke(ctx, "demo/a", 2)
	latest, _ = s.Latest(ctx, "demo/a")
	if latest != 1 {
		t.Fatalf("после отзыва ожидали 1, получили %d", latest)
	}
}

func TestBadRefRejected(t *testing.T) {
	s, _ := newStore(t)
	for _, ref := range []string{"noslash", "demo/", "../evil/x", "Demo/Upper", "demo/a b"} {
		if _, err := s.Set(context.Background(), ref, "v"); err == nil {
			t.Errorf("ref %q должен быть отклонён", ref)
		}
	}
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
