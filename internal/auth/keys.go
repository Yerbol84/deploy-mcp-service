// Package auth — проверка ключей агентов в serve. Ключ: показ один раз, в ledger только HMAC-SHA-256
// под pepper вне БД (IQD-KEY-002). Формат: iqd_mcp_<role>_<prefix>_<secret> (AQ-MCP-010, ADR-108/Q1).
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

const (
	RoleMonitor  = "monitor"
	RoleOperator = "operator"

	// PrefixMCP — класс ключа: management/agent (AQ-MCP-010).
	PrefixMCP = "iqd_mcp_"
	// PrefixRuntime — server-to-server ключ продукта (резерв, ворк 006).
	PrefixRuntime = "iqd_sk_"
)

var (
	ErrUnauthorized = errors.New("unauthorized")
	ErrRevoked      = errors.New("revoked")
	ErrExpired      = errors.New("expired")
	ErrForbidden    = errors.New("forbidden")
)

// Key — разрешённые права ключа во время одного вызова. Ничего из этого не берётся из тела запроса.
type Key struct {
	KeyID        string
	ScopeID      string
	Name         string
	Role         string
	Products     []string // ["*"] — все
	Environments []string
	Caps         []string
	ExpiresAt    time.Time
}

// AllowsProduct проверяет scope по продукту (IQD-KEY-006: чужой продукт = NOT_FOUND, не 403).
func (k Key) AllowsProduct(product string) bool {
	for _, p := range k.Products {
		if p == "*" || p == product {
			return true
		}
	}
	return false
}

// AllowsEnv — проверка окружения.
func (k Key) AllowsEnv(env string) bool {
	for _, e := range k.Environments {
		if e == "*" || e == env {
			return true
		}
	}
	return false
}

// Has — capability есть в scope.
func (k Key) Has(cap string) bool {
	for _, c := range k.Caps {
		if c == cap {
			return true
		}
	}
	return false
}

// Verifier проверяет Bearer-ключи.
type Verifier struct {
	L      *ledger.Ledger
	Pepper []byte
}

// hash — HMAC-SHA-256(pepper, key_id || ":" || secret).
func (v *Verifier) hash(keyID, secret string) []byte {
	m := hmac.New(sha256.New, v.Pepper)
	m.Write([]byte(keyID))
	m.Write([]byte(":"))
	m.Write([]byte(secret))
	return m.Sum(nil)
}

// Verify разбирает токен и сверяет с ledger. Пустой/битый/неизвестный — ErrUnauthorized.
func (v *Verifier) Verify(ctx context.Context, token string) (Key, error) {
	prefix, secret, err := ParseKey(token)
	if err != nil {
		return Key{}, ErrUnauthorized
	}
	keyID, err := v.LookupByPrefix(ctx, prefix)
	if err != nil {
		return Key{}, ErrUnauthorized
	}
	var (
		scopeID, name, role  string
		products, envs, caps []byte
		expiresAt            string
		revokedAt            sql.NullString
		storedHMAC           []byte
	)
	err = v.L.DB().QueryRowContext(ctx, `SELECT k.scope_id, s.name, s.role, s.products_json,
		s.environments_json, s.capabilities_json, k.expires_at, k.revoked_at, k.hmac
		FROM api_keys k JOIN scopes s ON s.scope_id=k.scope_id WHERE k.key_id=?`, keyID).
		Scan(&scopeID, &name, &role, &products, &envs, &caps, &expiresAt, &revokedAt, &storedHMAC)
	if errors.Is(err, sql.ErrNoRows) {
		return Key{}, ErrUnauthorized
	}
	if err != nil {
		return Key{}, err
	}
	if !hmac.Equal(v.hash(keyID, secret), storedHMAC) {
		return Key{}, ErrUnauthorized
	}
	if revokedAt.Valid {
		return Key{}, ErrRevoked
	}
	exp, err := time.Parse(time.RFC3339Nano, expiresAt)
	if err != nil || time.Now().After(exp) {
		return Key{}, ErrExpired
	}
	k := Key{KeyID: keyID, ScopeID: scopeID, Name: name, Role: role, ExpiresAt: exp}
	if err := json.Unmarshal(products, &k.Products); err != nil {
		return Key{}, err
	}
	if err := json.Unmarshal(envs, &k.Environments); err != nil {
		return Key{}, err
	}
	if err := json.Unmarshal(caps, &k.Caps); err != nil {
		return Key{}, err
	}
	return k, nil
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewKey генерирует ключ и его публичную часть. Возвращает токен (показать один раз), key_id, prefix.
func NewKey(role string) (token, keyID, prefix string, err error) {
	if role != RoleMonitor && role != RoleOperator {
		return "", "", "", fmt.Errorf("auth: неизвестная роль %q", role)
	}
	raw := make([]byte, 20) // 160 бит; вместе с секретом ≥256 бит энтропии (IQD-KEY-002)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", err
	}
	keyPrefix := strings.ToLower(b32.EncodeToString(raw))[:10]
	sec := make([]byte, 32)
	if _, err := rand.Read(sec); err != nil {
		return "", "", "", err
	}
	secret := hex.EncodeToString(sec)
	keyID = keyPrefix
	token = PrefixMCP + role + "_" + keyPrefix + "_" + secret
	return token, keyID, keyPrefix, nil
}

// ParseKey разбирает iqd_mcp_<role>_<prefix>_<secret> и возвращает публичный prefix.
// Класс ключа проверяется явно: runtime-ключ (iqd_sk_) на /mcp не принимается (AQ-KEY-006).
func ParseKey(token string) (prefix, secret string, err error) {
	if !strings.HasPrefix(token, PrefixMCP) {
		return "", "", ErrUnauthorized
	}
	rest := strings.TrimPrefix(token, PrefixMCP)
	parts := strings.Split(rest, "_")
	if len(parts) != 3 || (parts[0] != RoleMonitor && parts[0] != RoleOperator) {
		return "", "", ErrUnauthorized
	}
	if len(parts[2]) != 64 || len(parts[1]) != 10 {
		return "", "", ErrUnauthorized
	}
	// key_id в ledger = публичный prefix = 50 бит энтропии; секрет — 256 бит.
	return parts[1], parts[2], nil
}

// LookupByPrefix находит key_id по публичному prefix (для ParseKey-пути от prefix к записи).
func (v *Verifier) LookupByPrefix(ctx context.Context, prefix string) (keyID string, err error) {
	err = v.L.DB().QueryRowContext(ctx, `SELECT key_id FROM api_keys WHERE prefix=?`, prefix).Scan(&keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	return keyID, err
}
