package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// ErrOperationInProgress — на продукт/окружение уже есть активная операция (IQD-DEP-004).
var ErrOperationInProgress = errors.New("OPERATION_IN_PROGRESS")

// ErrIdempotencyConflict — тот же ключ идемпотентности с другим телом (IQD-DEP-004).
var ErrIdempotencyConflict = errors.New("IDEMPOTENCY_CONFLICT")

// Operation — операция.
type Operation struct {
	ID        string          `json:"operation_id"`
	Product   string          `json:"product_id"`
	Env       string          `json:"environment"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	Step      string          `json:"step,omitempty"`
	Error     json.RawMessage `json:"error,omitempty"`
	StartedAt string          `json:"started_at"`
	UpdatedAt string          `json:"updated_at"`
}

// CreateOperation регистрирует операцию. Возвращает существующую при повторе с тем же хэшем.
func (e *Engine) CreateOperation(ctx context.Context, product, env, kind, actor, idemKey, reqHash string) (Operation, bool, error) {
	var (
		id, hash, status string
	)
	err := e.L.DB().QueryRowContext(ctx, `SELECT operation_id,request_hash,status FROM operations
		WHERE actor_id=? AND idempotency_key=?`, actor, idemKey).Scan(&id, &hash, &status)
	if err == nil {
		if hash != reqHash {
			return Operation{}, false, ErrIdempotencyConflict
		}
		op, err := e.GetOperation(ctx, id)
		return op, true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Operation{}, false, err
	}
	// Deep link: operation_id → idempotency_key, чтобы фоновая задача могла повторно вызвать Deploy
	// (Deploy сам вернёт существующую операцию вместо создания второй).
	opID := idemKey
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	if ok, why := e.canOperate(ctx, product, env, actor); !ok {
		return Operation{}, false, why
	}
	_, err = e.L.DB().ExecContext(ctx, `INSERT INTO operations(operation_id,product_id,environment,plan_id,kind,
		status,actor_id,idempotency_key,request_hash,started_at,updated_at)
		VALUES(?,?,?,?,?,'QUEUED',?,?,?,?,?)`, opID, product, env, nil, kind, actor, idemKey, reqHash, ts, ts)
	if err != nil {
		// Уникальный индекс one_active_operation или UNIQUE(actor,idem).
		return Operation{}, false, ErrOperationInProgress
	}
	return Operation{ID: opID, Product: product, Env: env, Kind: kind, Status: "QUEUED",
		StartedAt: ts, UpdatedAt: ts}, false, nil
}

// canOperate — проверки перед созданием операции: продукт известен, не заморожен, нет другой активной.
func (e *Engine) canOperate(ctx context.Context, product, env, actor string) (bool, error) {
	var frozen int
	var policy string
	err := e.L.DB().QueryRowContext(ctx, `SELECT frozen,deploy_policy FROM products WHERE product_id=?`, product).
		Scan(&frozen, &policy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrProductNotFound
	}
	if err != nil {
		return false, err
	}
	if frozen == 1 {
		return false, ErrFrozen
	}
	var active string
	err = e.L.DB().QueryRowContext(ctx, `SELECT operation_id FROM operations
		WHERE product_id=? AND environment=? AND status IN ('QUEUED','RUNNING','NEEDS_HUMAN')
		AND NOT (actor_id=? AND idempotency_key=?) LIMIT 1`, product, env, actor, "").Scan(&active)
	if err == nil {
		return false, fmt.Errorf("%w: %s", ErrOperationInProgress, active)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return true, nil
}

// ErrProductNotFound — продукт не создан (NOT_FOUND для агента).
var ErrProductNotFound = errors.New("NOT_FOUND: продукт не создан")

// ErrFrozen — продукт заморожен.
var ErrFrozen = errors.New("FROZEN: продукт заморожен")

// SetOperation обновляет статус и шаг.
func (e *Engine) SetOperation(ctx context.Context, opID, status, step string, errPayload any) error {
	var raw []byte
	if errPayload != nil {
		raw, _ = json.Marshal(errPayload)
	}
	_, err := e.L.DB().ExecContext(ctx, `UPDATE operations SET status=?, step=?, error_json=?, updated_at=?
		WHERE operation_id=?`, status, step, raw, time.Now().UTC().Format(time.RFC3339Nano), opID)
	return err
}

// GetOperation читает операцию и последние шаги журнала.
func (e *Engine) GetOperation(ctx context.Context, opID string) (Operation, error) {
	var op Operation
	var errJSON []byte
	err := e.L.DB().QueryRowContext(ctx, `SELECT operation_id,product_id,environment,kind,status,
		coalesce(step,''),error_json,started_at,updated_at FROM operations WHERE operation_id=?`, opID).
		Scan(&op.ID, &op.Product, &op.Env, &op.Kind, &op.Status, &op.Step, &errJSON, &op.StartedAt, &op.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return op, ledger.ErrNotFound
	}
	if len(errJSON) > 0 {
		op.Error = errJSON
	}
	return op, err
}

// JournalEntry — шаг операции.
type JournalEntry struct {
	Step   string          `json:"step"`
	Phase  string          `json:"phase"`
	At     string          `json:"at"`
	Detail json.RawMessage `json:"detail,omitempty"`
}

// JournalOf возвращает журнал операции.
func (e *Engine) JournalOf(ctx context.Context, opID string) ([]JournalEntry, error) {
	rows, err := e.L.DB().QueryContext(ctx, `SELECT step,phase,detail_json,at FROM operation_journal
		WHERE operation_id=? ORDER BY id`, opID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JournalEntry
	for rows.Next() {
		var j JournalEntry
		var detail []byte
		if err := rows.Scan(&j.Step, &j.Phase, &detail, &j.At); err != nil {
			return nil, err
		}
		if len(detail) > 0 {
			j.Detail = detail
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
