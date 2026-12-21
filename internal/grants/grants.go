// Package grants — административные гранты (таблица grants в ledger): домены продуктов
// и сетевые зависимости между продуктами (IQD-NET-007, IQD-MAN-007).
package grants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

const (
	KindDomain  = "domain"
	KindPort    = "port"
	KindConsume = "consume" // сетевая зависимость consumer -> provider:port
)

var (
	hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	nameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// Grant — строка таблицы grants.
type Grant struct {
	ProductID string `json:"product_id"`
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	GrantedBy string `json:"granted_by"`
	CreatedAt string `json:"created_at"`
}

// NormalizeKind переводит CLI-имя вида гранта в значение CHECK-ограничения ledger.
func NormalizeKind(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindDomain:
		return KindDomain, nil
	case "network", KindConsume:
		return KindConsume, nil
	case KindPort:
		return KindPort, nil
	default:
		return "", fmt.Errorf("grants: неизвестный вид %q (domain | network | port)", kind)
	}
}

// ParseNetworkValue разбирает "<consumer>><provider>:<port>" (допускается один '>').
func ParseNetworkValue(v string) (consumer, provider string, port int, err error) {
	v = strings.TrimSpace(v)
	var rest string
	var ok bool
	if strings.Contains(v, ">>") {
		consumer, rest, ok = strings.Cut(v, ">>")
	} else {
		consumer, rest, ok = strings.Cut(v, ">")
	}
	if !ok {
		return "", "", 0, fmt.Errorf("grants: network value должен быть <consumer>><provider>:<port>")
	}
	provider, portStr, ok := strings.Cut(rest, ":")
	if !ok {
		return "", "", 0, fmt.Errorf("grants: network value должен быть <consumer>><provider>:<port>")
	}
	port, err = strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", "", 0, fmt.Errorf("grants: некорректный порт %q", portStr)
	}
	if !nameRe.MatchString(consumer) || !nameRe.MatchString(provider) {
		return "", "", 0, fmt.Errorf("grants: некорректный product в network value")
	}
	return consumer, provider, port, nil
}

// NetworkValue — каноническое значение в таблице для сетевого гранта.
func NetworkValue(provider string, port int) string {
	return fmt.Sprintf("%s:%d", provider, port)
}

// Add добавляет грант (идемпотентно по ключу product/kind/value). Домен уникален на узле:
// попытка выдать его второму продукту возвращает ошибку unique_public_resource.
func Add(ctx context.Context, l *ledger.Ledger, product, kind, value, by string) error {
	product = strings.TrimSpace(product)
	value = strings.TrimSpace(value)
	k, err := NormalizeKind(kind)
	if err != nil {
		return err
	}
	if product == "" {
		return errors.New("grants: нужен product_id (для domain — продукт-владелец домена)")
	}
	if !nameRe.MatchString(product) {
		return fmt.Errorf("grants: некорректный product_id %q", product)
	}
	if value == "" {
		return errors.New("grants: пустое value")
	}
	switch k {
	case KindDomain:
		if len(value) > 253 || !hostRe.MatchString(value) {
			return fmt.Errorf("grants: некорректный hostname %q", value)
		}
	case KindConsume:
		provider, portStr, ok := strings.Cut(value, ":")
		if !ok || !nameRe.MatchString(provider) {
			return fmt.Errorf("grants: некорректное network value %q", value)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("grants: некорректный порт %q", portStr)
		}
	case KindPort:
		if value == "" {
			return errors.New("grants: пустое value")
		}
	}
	if by == "" {
		by = "admin"
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	var exists int
	err = l.DB().QueryRowContext(ctx, `SELECT count(*) FROM products WHERE product_id=?`, product).Scan(&exists)
	if err != nil {
		return err
	}
	if exists == 0 {
		return fmt.Errorf("grants: продукт %q не создан", product)
	}
	_, err = l.DB().ExecContext(ctx, `INSERT INTO grants(product_id,kind,value,granted_by,created_at)
		VALUES(?,?,?,?,?) ON CONFLICT(product_id,kind,value) DO UPDATE SET granted_by=excluded.granted_by`,
		product, k, value, by, ts)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("grants: ресурс %s %q уже выдан другому продукту", k, value)
		}
		return err
	}
	return nil
}

// List возвращает гранты (фильтры пустые = все).
func List(ctx context.Context, l *ledger.Ledger, product, kind string) ([]Grant, error) {
	q := `SELECT product_id,kind,value,granted_by,created_at FROM grants WHERE 1=1`
	var args []any
	if product != "" {
		q += ` AND product_id=?`
		args = append(args, product)
	}
	if kind != "" {
		k, err := NormalizeKind(kind)
		if err != nil {
			return nil, err
		}
		q += ` AND kind=?`
		args = append(args, k)
	}
	q += ` ORDER BY product_id,kind,value`
	rows, err := l.DB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.ProductID, &g.Kind, &g.Value, &g.GrantedBy, &g.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func has(ctx context.Context, l *ledger.Ledger, product, kind, value string) (bool, error) {
	var one int
	err := l.DB().QueryRowContext(ctx, `SELECT 1 FROM grants WHERE product_id=? AND kind=? AND value=?`,
		product, kind, value).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Missing проверяет гранты для манифеста: каждый домен и каждая зависимость должны быть
// выданы администратором. Возвращает человекочитаемые описания отсутствующих грантов.
func Missing(ctx context.Context, l *ledger.Ledger, m manifest.Manifest) ([]string, error) {
	var missing []string
	for _, d := range m.Network.Domains {
		ok, err := has(ctx, l, m.ProductID, KindDomain, d)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, fmt.Sprintf("domain %s (продукт %s)", d, m.ProductID))
		}
	}
	for _, dep := range m.Network.DependsOn {
		val := NetworkValue(dep.Product, dep.Port)
		ok, err := has(ctx, l, m.ProductID, KindConsume, val)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, fmt.Sprintf("network %s>>%s", m.ProductID, val))
		}
	}
	return missing, nil
}
