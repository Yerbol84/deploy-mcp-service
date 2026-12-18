package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// Capabilities — закрытый список (IQD-KEY-001, ADR-103). `db:restore` намеренно отсутствует:
// восстановление БД не выдаётся ни одному ключу (IQD-DB-015).
var Capabilities = []string{
	"logs:read",
	"deploy:execute",
	"deploy:rollback",
	"db:migrate",
	"db:backup",
	"maintenance",
	"actions:run",
	"release:register",
	"secret:write",
}

// CapSet — быстрый поиск.
var CapSet = func() map[string]bool {
	m := make(map[string]bool, len(Capabilities))
	for _, c := range Capabilities {
		m[c] = true
	}
	return m
}()

// CreateScope создаёт scope. products/environments/capabilities — уже JSON-массивы строк.
func CreateScope(ctx context.Context, l *ledger.Ledger, name, role string, products, envs, caps []byte, by string) (string, error) {
	if role != RoleMonitor && role != RoleOperator {
		return "", fmt.Errorf("auth: роль %q недопустима", role)
	}
	if err := validateList(products, "products", true); err != nil {
		return "", err
	}
	if err := validateList(envs, "environments", true); err != nil {
		return "", err
	}
	if err := validateCaps(caps); err != nil {
		return "", err
	}
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := "sc_" + hex.EncodeToString(raw)
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := l.DB().ExecContext(ctx, `INSERT INTO scopes(scope_id,name,role,products_json,environments_json,
		capabilities_json,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, name, role, string(products), string(envs), string(caps), by, ts, ts)
	if err != nil {
		return "", fmt.Errorf("auth: scope %q: %w", name, err)
	}
	return id, nil
}

func validateList(raw []byte, field string, allowStar bool) error {
	var v []string
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("auth: %s должен быть JSON-массивом строк", field)
	}
	if len(v) == 0 {
		return fmt.Errorf("auth: %s пуст", field)
	}
	for _, s := range v {
		if s == "*" {
			if !allowStar {
				return fmt.Errorf("auth: wildcard в %s запрещён", field)
			}
			continue
		}
		if s == "" || len(s) > 128 {
			return fmt.Errorf("auth: некорректное значение %q в %s", s, field)
		}
	}
	return nil
}

func validateCaps(raw []byte) error {
	var v []string
	if err := json.Unmarshal(raw, &v); err != nil {
		return errors.New("auth: capabilities должен быть JSON-массивом")
	}
	for _, c := range v {
		if !CapSet[c] {
			return fmt.Errorf("auth: capability %q не входит в закрытый список", c)
		}
	}
	return nil
}

// ScopeByName возвращает id и роль scope.
func ScopeByName(ctx context.Context, l *ledger.Ledger, name string) (id, role string, err error) {
	err = l.DB().QueryRowContext(ctx, `SELECT scope_id, role FROM scopes WHERE name=?`, name).Scan(&id, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("scope %q не найден", name)
	}
	return id, role, err
}

// InsertKey сохраняет HMAC ключа. Токен в БД не попадает никогда (IQD-KEY-002).
func InsertKey(ctx context.Context, l *ledger.Ledger, pepper []byte, keyID, token, scopeID string, expires time.Time, by string) error {
	prefix, secret, err := ParseKey(token)
	if err != nil {
		return fmt.Errorf("auth: некорректный токен: %w", err)
	}
	if prefix != keyID {
		return errors.New("auth: keyID не совпадает с префиксом токена")
	}
	v := &Verifier{Pepper: pepper}
	hm := v.hash(keyID, secret)
	_, err = l.DB().ExecContext(ctx, `INSERT INTO api_keys(key_id,prefix,hmac,scope_id,expires_at,created_by,created_at)
		VALUES(?,?,?,?,?,?,?)`, keyID, prefix, hm, scopeID, expires.UTC().Format(time.RFC3339Nano), by,
		time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("auth: вставка ключа: %w", err)
	}
	return nil
}

// KeyInfo — строка списка ключей (без секрета, только prefix).
type KeyInfo struct {
	KeyID     string    `json:"key_id"`
	Prefix    string    `json:"prefix"`
	Scope     string    `json:"scope"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
	Revoked   bool      `json:"revoked"`
	CreatedAt time.Time `json:"created_at"`
}

// ListKeys — все ключи (для дашборда; вызывается после проверки сессии администратора).
func ListKeys(ctx context.Context, l *ledger.Ledger) ([]KeyInfo, error) {
	rows, err := l.DB().QueryContext(ctx, `SELECT k.key_id,k.prefix,s.name,s.role,k.expires_at,
		CASE WHEN k.revoked_at IS NULL THEN 0 ELSE 1 END,k.created_at
		FROM api_keys k JOIN scopes s ON s.scope_id=k.scope_id ORDER BY k.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KeyInfo
	for rows.Next() {
		var k KeyInfo
		var exp, created string
		var revoked int
		if err := rows.Scan(&k.KeyID, &k.Prefix, &k.Scope, &k.Role, &exp, &revoked, &created); err != nil {
			return nil, err
		}
		k.ExpiresAt, _ = time.Parse(time.RFC3339Nano, exp)
		k.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		k.Revoked = revoked == 1
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeKey отзывает ключ; действует со следующего вызова (IQD-KEY-004).
func RevokeKey(ctx context.Context, l *ledger.Ledger, keyID string) error {
	res, err := l.DB().ExecContext(ctx, `UPDATE api_keys SET revoked_at=? WHERE key_id=? AND revoked_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339Nano), keyID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ledger.ErrNotFound
	}
	return nil
}

// TTLPolicy — пределы жизни ключа по роли (IQD-KEY-003): operator 30 дней (макс 90),
// monitor 90 (макс 180). Возвращает TTL по умолчанию и максимум.
func TTLPolicy(role string) (def, max time.Duration) {
	if role == RoleMonitor {
		return 90 * 24 * time.Hour, 180 * 24 * time.Hour
	}
	return 30 * 24 * time.Hour, 90 * 24 * time.Hour
}

// ClampTTL применяет политику IQD-KEY-003: пустой TTL → значение по умолчанию;
// слишком большой → ошибка.
func ClampTTL(role string, ttl time.Duration) (time.Duration, error) {
	def, max := TTLPolicy(role)
	if ttl <= 0 {
		return def, nil
	}
	if ttl > max {
		return 0, fmt.Errorf("auth: ttl %s превышает максимум %s для роли %s (IQD-KEY-003)", ttl, max, role)
	}
	return ttl, nil
}
