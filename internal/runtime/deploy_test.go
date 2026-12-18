package runtime

import (
	"context"
	"encoding/hex"
	"os"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	"github.com/aqplatform/iqdeploymcp/internal/secrets"
)

// IQD-VOL-002: приложение и мигратор по умолчанию работают под uid 65534.
func TestAppUserDefault(t *testing.T) {
	m := manifest.Manifest{}
	if got := m.AppUser(); got != "65534:65534" {
		t.Fatalf("AppUser по умолчанию: %q", got)
	}
	m.User = "1000:1000"
	if got := m.AppUser(); got != "1000:1000" {
		t.Fatalf("AppUser из манифеста: %q", got)
	}
}

// volumeNames включает объявленные тома и том встроенной БД.
func TestVolumeNames(t *testing.T) {
	m := manifest.Manifest{
		Volumes: []manifest.Volume{{Name: "data", Target: "/data"}},
		DB:      &manifest.DB{Mode: "bundled", Engine: "sqlite"},
	}
	got := volumeNames(m)
	if len(got) != 2 || got[0] != "data" || got[1] != "db" {
		t.Fatalf("volumeNames: %v", got)
	}
}

func engineForTest(t *testing.T) (*Engine, *ledger.Ledger, *secrets.Store) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, dir+"/ledger.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	keyPath := dir + "/master.key"
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	s, err := secrets.Open(l, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	return &Engine{L: l, S: s, DataDir: dir}, l, s
}

// IQD-SEC-010: BuildEnvPinned использует зафиксированную версию, а не последнюю.
func TestBuildEnvPinned(t *testing.T) {
	ctx := context.Background()
	e, _, s := engineForTest(t)
	v1, err := s.Set(ctx, "p/tok", "value-one-1234567890")
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.Set(ctx, "p/tok", "value-two-1234567890")
	if err != nil || v2 != v1+1 {
		t.Fatalf("versions: %d %d %v", v1, v2, err)
	}
	m := manifest.Manifest{ProductID: "p", Env: []manifest.EnvVar{{Name: "TOK", SecretRef: "p/tok"}}}
	env, err := e.BuildEnvPinned(ctx, m, nil, map[string]int{"p/tok": v1})
	if err != nil {
		t.Fatal(err)
	}
	if !contains(env, "TOK=value-one-1234567890") {
		t.Fatalf("pinned v1 не использована: %v", env)
	}
	env, err = e.BuildEnv(ctx, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(env, "TOK=value-two-1234567890") {
		t.Fatalf("latest не v2: %v", env)
	}
}

// IQD-SEC-010: pinSecrets фиксирует версию на операцию и не меняет её при повторе.
func TestPinSecretsIdempotent(t *testing.T) {
	ctx := context.Background()
	e, l, s := engineForTest(t)
	if _, err := s.Set(ctx, "p/tok", "value-one-1234567890"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
		VALUES('p','stateless_web_api','open','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO operations(operation_id,product_id,environment,kind,status,actor_id,
		idempotency_key,request_hash,started_at,updated_at) VALUES('op1','p','production','deploy','QUEUED','a','k','h','t','t')`); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{ProductID: "p", Env: []manifest.EnvVar{{Name: "TOK", SecretRef: "p/tok"}}}
	pins, err := e.pinSecrets(ctx, "op1", m)
	if err != nil || pins["p/tok"] != 1 {
		t.Fatalf("pin1: %v %v", pins, err)
	}
	if _, err := s.Set(ctx, "p/tok", "value-two-1234567890"); err != nil {
		t.Fatal(err)
	}
	pins, err = e.pinSecrets(ctx, "op1", m)
	if err != nil || pins["p/tok"] != 1 {
		t.Fatalf("повторный pin должен остаться 1: %v %v", pins, err)
	}
	var n int
	_ = l.DB().QueryRowContext(ctx, `SELECT count(*) FROM operation_secrets WHERE operation_id='op1'`).Scan(&n)
	if n != 1 {
		t.Fatalf("operation_secrets: %d", n)
	}
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// IQD-SEC-010: после ротации секрета повторный deploy того же релиза не «already-active»,
// а перевыкладка; без ротации — идемпотентный no-op.
func TestSecretRotated(t *testing.T) {
	ctx := context.Background()
	e, l, s := engineForTest(t)
	if _, err := s.Set(ctx, "p/tok", "value-one-1234567890"); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{ProductID: "p", Env: []manifest.EnvVar{{Name: "TOK", SecretRef: "p/tok"}}}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
		VALUES('p','stateless_web_api','open','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO operations(operation_id,product_id,environment,kind,status,actor_id,
		idempotency_key,request_hash,started_at,updated_at) VALUES('op1','p','production','deploy','SUCCEEDED','a','k1','h','t','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO operation_secrets(operation_id,ref,version) VALUES('op1','p/tok',1)`); err != nil {
		t.Fatal(err)
	}
	rot, err := e.secretRotated(ctx, "p", "production", m)
	if err != nil || rot {
		t.Fatalf("без ротации: %v %v", rot, err)
	}
	if _, err := s.Set(ctx, "p/tok", "value-two-1234567890"); err != nil {
		t.Fatal(err)
	}
	rot, err = e.secretRotated(ctx, "p", "production", m)
	if err != nil || !rot {
		t.Fatalf("после ротации: %v %v", rot, err)
	}
	// Повторная выкладка зафиксировала v2 → снова no-op.
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO operations(operation_id,product_id,environment,kind,status,actor_id,
		idempotency_key,request_hash,started_at,updated_at) VALUES('op2','p','production','deploy','SUCCEEDED','a','k2','h','t','t9')`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO operation_secrets(operation_id,ref,version) VALUES('op2','p/tok',2)`); err != nil {
		t.Fatal(err)
	}
	rot, err = e.secretRotated(ctx, "p", "production", m)
	if err != nil || rot {
		t.Fatalf("после перевыкладки v2: %v %v", rot, err)
	}
}
