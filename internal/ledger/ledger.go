// Package ledger — единственный хранитель состояния IQD: SQLite в режиме WAL, synchronous=FULL,
// append-only аудит с hash-chain (IQD-DB-013, IQD-AUD-002).
package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaFS embed.FS

// Ledger — открытая база. Писатель один (executor), читателей сколько угодно.
type Ledger struct {
	db *sql.DB
	mu sync.Mutex // сериализует записи аудита и state-таблицу
}

var (
	// ErrNotFound — неизвестный или чужой объект. Никогда не различаем «нет» и «чужой» (IQD-KEY-006).
	ErrNotFound = errors.New("not found")
)

// Open открывает (или создаёт) ledger по пути. Каталог должен существовать.
func Open(ctx context.Context, path string) (*Ledger, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("ledger: mkdir: %w", err)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("ledger: open: %w", err)
	}
	// Один писатель: SQLite не любит конкурентные записи, а IQD их и не порождает.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("ledger: wal: %w", err)
	}
	l := &Ledger{db: db}
	if err := l.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return l, nil
}

// migrate применяет схему один раз; версия и хэш файла хранятся в user_version/meta.
func (l *Ledger) migrate(ctx context.Context) error {
	schema, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return err
	}
	sum := sha256.Sum256(schema)
	want := hex.EncodeToString(sum[:])
	var have string
	_ = l.db.QueryRowContext(ctx, `SELECT value FROM setup_state WHERE name='schema_sha256'`).Scan(&have)
	if have == want {
		return nil
	}
	if have != "" {
		// Схема уже есть, но файл изменился. CREATE IF NOT EXISTS молча пропустит
		// недостающие колонки — запрещаем: меняет схему только мигратор IQD.
		return fmt.Errorf("ledger: schema changed (have %s, want %s); отказ без мигратора", have, want)
	}
	var existing int
	if err := l.db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&existing); err != nil {
		return err
	}
	if existing != 0 {
		return fmt.Errorf("ledger: база содержит %d таблиц, но не создана IQD; отказ", existing)
	}
	if _, err := l.db.ExecContext(ctx, string(schema)); err != nil {
		return fmt.Errorf("ledger: migrate: %w", err)
	}
	_, err = l.db.ExecContext(ctx, `INSERT INTO setup_state(name,value,updated_at) VALUES('schema_sha256',?,?)
		ON CONFLICT(name) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, want, now())
	return err
}

// Close закрывает базу.
func (l *Ledger) Close() error { return l.db.Close() }

// DB — доступ для пакетов того же продукта (только executor имеет право писать).
func (l *Ledger) DB() *sql.DB { return l.db }

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// Ping проверяет, что база жива.
func (l *Ledger) Ping(ctx context.Context) error { return l.db.PingContext(ctx) }

// GetState возвращает значение служебной пары (setup_state).
func (l *Ledger) GetState(ctx context.Context, name string) (string, error) {
	var v string
	err := l.db.QueryRowContext(ctx, `SELECT value FROM setup_state WHERE name=?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// SetState пишет служебную пару (идемпотентно).
func (l *Ledger) SetState(ctx context.Context, name, value string) error {
	_, err := l.db.ExecContext(ctx, `INSERT INTO setup_state(name,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(name) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, name, value, now())
	return err
}

// AuditEntry — одна запись журнала. Поля по IQD-AUD-001 + AQ-MCP-006.
type AuditEntry struct {
	ActorID        string
	ActorType      string // agent_key | operator | human | service
	KeyRole        string
	Via            string // mcp | dashboard | cli | rpc
	ToolName       string
	Target         string
	ReleaseVersion string
	ManifestHash   string
	Result         string
	TraceID        string
}

// Audit пишет запись и продолжает hash-chain: hash = SHA256(prev_hash || канонический_Текст).
// Вызывается до мутации (IQD-AUD-004): нет записи — нет действия.
func (l *Ledger) Audit(ctx context.Context, e AuditEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.ActorType == "" {
		e.ActorType = "unknown"
	}
	if e.Via == "" {
		e.Via = "unknown"
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var prev []byte
	err = tx.QueryRowContext(ctx, `SELECT hash FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if prev == nil {
		prev = make([]byte, 32)
	}
	ts := now()
	trace := e.TraceID
	if trace == "" {
		trace = NewTraceID()
	}
	h := sha256.New()
	h.Write(prev)
	fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s",
		e.ActorID, e.ActorType, e.KeyRole, e.Via, e.ToolName, e.Target,
		e.ReleaseVersion, e.ManifestHash, e.Result, ts, trace, hex.EncodeToString(prev))
	sum := h.Sum(nil)
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_id,actor_type,key_role,via,tool_name,target,
		release_version,manifest_hash,result,timestamp,trace_id,prev_hash,hash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ActorID, e.ActorType, e.KeyRole, e.Via, e.ToolName, e.Target,
		e.ReleaseVersion, e.ManifestHash, e.Result, ts, trace, prev, sum)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// AuditCount — число записей (для /healthz, без содержимого).
func (l *Ledger) AuditCount(ctx context.Context) (int64, error) {
	var n int64
	err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log`).Scan(&n)
	return n, err
}
