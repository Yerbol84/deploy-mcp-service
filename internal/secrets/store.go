// Package secrets — AEAD-хранилище секретов. Мастер-ключ 0400 вне БД (IQD-SEC-009).
// Значения версионируются; чтения значения через API/MCP нет — только инъекция в контейнер.
package secrets

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// Store — хранилище секретов.
type Store struct {
	L   *ledger.Ledger
	key []byte
}

// Open читает мастер-ключ (hex, 32 байта) из файла.
func Open(l *ledger.Ledger, keyPath string) (*Store, error) {
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("secrets: мастер-ключ: %w", err)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != chacha20poly1305.KeySize {
		return nil, errors.New("secrets: мастер-ключ должен быть 32 байта в hex")
	}
	return &Store{L: l, key: key}, nil
}

func (s *Store) aead() (cipher.AEAD, error) {
	return chacha20poly1305.NewX(s.key)
}

// Set добавляет новую версию секрета и возвращает её номер.
func (s *Store) Set(ctx context.Context, ref, value string) (int, error) {
	if !validRef(ref) {
		return 0, fmt.Errorf("secrets: некорректная ссылка %q", ref)
	}
	if value == "" {
		return 0, errors.New("secrets: пустое значение запрещено")
	}
	var next int
	err := s.L.DB().QueryRowContext(ctx, `SELECT coalesce(max(version),0)+1 FROM secrets WHERE ref=?`, ref).Scan(&next)
	if err != nil {
		return 0, err
	}
	aead, err := s.aead()
	if err != nil {
		return 0, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return 0, err
	}
	aad := []byte(fmt.Sprintf("%s|%d", ref, next))
	ct := aead.Seal(nonce, nonce, []byte(value), aad)
	_, err = s.L.DB().ExecContext(ctx, `INSERT INTO secrets(ref,version,ciphertext,created_at) VALUES(?,?,?,?)`,
		ref, next, ct, time.Now().UTC().Format(time.RFC3339Nano))
	return next, err
}

// Get расшифровывает конкретную версию. Вызывается только исполнителем при сборке env.
func (s *Store) Get(ctx context.Context, ref string, version int) (string, error) {
	var ct []byte
	err := s.L.DB().QueryRowContext(ctx, `SELECT ciphertext FROM secrets WHERE ref=? AND version=? AND revoked_at IS NULL`,
		ref, version).Scan(&ct)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ledger.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	aead, err := s.aead()
	if err != nil {
		return "", err
	}
	if len(ct) < aead.NonceSize() {
		return "", errors.New("secrets: повреждённый шифротекст")
	}
	aad := []byte(fmt.Sprintf("%s|%d", ref, version))
	pt, err := aead.Open(nil, ct[:aead.NonceSize()], ct[aead.NonceSize():], aad)
	if err != nil {
		return "", errors.New("secrets: не расшифровывается (ключ или данные изменены)")
	}
	return string(pt), nil
}

// Latest возвращает последнюю действующую версию.
func (s *Store) Latest(ctx context.Context, ref string) (int, error) {
	var v int
	err := s.L.DB().QueryRowContext(ctx, `SELECT max(version) FROM secrets WHERE ref=? AND revoked_at IS NULL`, ref).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) || v == 0 {
		return 0, ledger.ErrNotFound
	}
	return v, err
}

// Version — метаданные версии (без значения).
type Version struct {
	Ref       string `json:"ref"`
	Version   int    `json:"version"`
	CreatedAt string `json:"created_at"`
	Revoked   bool   `json:"revoked"`
}

// List возвращает версии по префиксу (для дашборда; значения не отдаются).
func (s *Store) List(ctx context.Context, productPrefix string) ([]Version, error) {
	rows, err := s.L.DB().QueryContext(ctx, `SELECT ref,version,created_at,revoked_at IS NOT NULL
		FROM secrets WHERE ref LIKE ? ORDER BY ref,version`, productPrefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var revoked bool
		if err := rows.Scan(&v.Ref, &v.Version, &v.CreatedAt, &revoked); err != nil {
			return nil, err
		}
		v.Revoked = revoked
		out = append(out, v)
	}
	return out, rows.Err()
}

// Revoke отзывает версию: откат на неё запрещён (IQD-SEC-010).
func (s *Store) Revoke(ctx context.Context, ref string, version int) error {
	res, err := s.L.DB().ExecContext(ctx, `UPDATE secrets SET revoked_at=? WHERE ref=? AND version=? AND revoked_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339Nano), ref, version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ledger.ErrNotFound
	}
	return nil
}

func validRef(ref string) bool {
	if len(ref) < 3 || len(ref) > 128 || strings.Contains(ref, "..") {
		return false
	}
	for _, r := range ref {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '/' || r == '_' || r == '-') {
			return false
		}
	}
	product, name, ok := strings.Cut(ref, "/")
	return ok && product != "" && name != "" && !strings.Contains(name, "/")
}
