package ledger_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

func open(t *testing.T) *ledger.Ledger {
	t.Helper()
	l, err := ledger.Open(context.Background(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// TST-002 / IQD-AUD-002: аудит append-only, правки и удаления запрещены триггером.
func TestAuditAppendOnly(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	if err := l.Audit(ctx, ledger.AuditEntry{ActorID: "k1", ActorType: "agent_key", KeyRole: "operator",
		Via: "mcp", ToolName: "get_node_health", Result: "ok", TraceID: "t1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `UPDATE audit_log SET result='tampered'`); err == nil {
		t.Fatal("IQD-AUD-002: UPDATE audit_log прошёл")
	}
	if _, err := l.DB().ExecContext(ctx, `DELETE FROM audit_log`); err == nil {
		t.Fatal("IQD-AUD-002: DELETE audit_log прошёл")
	}
}

// TST-002 / IQD-AUD-002: hash-chain связывает записи, prev_hash второй = hash первой.
func TestAuditHashChain(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	for i := 0; i < 3; i++ {
		if err := l.Audit(ctx, ledger.AuditEntry{ActorID: "k1", ActorType: "agent_key", KeyRole: "monitor",
			Via: "mcp", ToolName: "ping", Result: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := l.DB().QueryContext(ctx, `SELECT prev_hash, hash FROM audit_log ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var prev []byte
	n := 0
	for rows.Next() {
		var p, h []byte
		if err := rows.Scan(&p, &h); err != nil {
			t.Fatal(err)
		}
		if n > 0 && string(p) != string(prev) {
			t.Fatalf("IQD-AUD-002: разрыв цепочки на записи %d", n)
		}
		prev = h
		n++
	}
	if n != 3 {
		t.Fatalf("ожидалось 3 записи, получено %d", n)
	}
}

// TST-002: одна активная операция на продукт, включая NEEDS_HUMAN.
func TestOneActiveOperation(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	mustExec(t, l, `INSERT INTO products(product_id,profile,deploy_policy,created_at) VALUES('p1','stateless_web_api','signed',?)`,
		time.Now().UTC().Format(time.RFC3339Nano))
	q := `INSERT INTO operations(operation_id,product_id,environment,kind,status,actor_id,idempotency_key,
		request_hash,started_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	mustExec(t, l, q, "o1", "p1", "production", "deploy", "NEEDS_HUMAN", "a", "k1", "h", ts, ts)
	if _, err := l.DB().ExecContext(ctx, q, "o2", "p1", "production", "deploy", "QUEUED", "a", "k2", "h", ts, ts); err == nil {
		t.Fatal("IQD-DEP-004: вторая активная операция прошла при NEEDS_HUMAN")
	}
	// Другое окружение — разрешено.
	mustExec(t, l, q, "o3", "p1", "staging", "deploy", "QUEUED", "a", "k3", "h", ts, ts)
}

// TST-001/IQD-MAN-002: релиз неизменяем.
func TestReleaseImmutable(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	mustExec(t, l, `INSERT INTO products(product_id,profile,deploy_policy,created_at) VALUES('p1','stateless_web_api','signed',?)`,
		time.Now().UTC().Format(time.RFC3339Nano))
	mustExec(t, l, `INSERT INTO releases(release_id,product_id,version,image_digest,manifest_hash,manifest_json,created_at)
		VALUES('r1','p1','1.0.0','sha256:abc','h','{}',?)`, time.Now().UTC().Format(time.RFC3339Nano))
	if _, err := l.DB().ExecContext(ctx, `UPDATE releases SET version='2.0.0' WHERE release_id='r1'`); err == nil {
		t.Fatal("IQD-MAN-002: релиз изменён")
	}
}

// IQD-DB-013: ledger открывается в WAL и synchronous=FULL.
func TestLedgerPragmas(t *testing.T) {
	ctx := context.Background()
	l := open(t)
	var mode string
	if err := l.DB().QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("IQD-DB-013: journal_mode=%q, ожидался wal", mode)
	}
	var sync int
	if err := l.DB().QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&sync); err != nil {
		t.Fatal(err)
	}
	if sync != 2 {
		t.Fatalf("IQD-DB-013: synchronous=%d, ожидался 2 (FULL)", sync)
	}
}

const auditSQL = `INSERT INTO audit_log(actor_id,key_role,tool_name,result,timestamp,trace_id,prev_hash,hash)
	VALUES('a','monitor','t','ok','n','x',x'00',x'01')`

func mustExec(t *testing.T, l *ledger.Ledger, q string, args ...any) {
	t.Helper()
	if _, err := l.DB().ExecContext(context.Background(), q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}
