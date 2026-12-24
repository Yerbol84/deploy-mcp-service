package edge

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// failingResolver — резолвер, который всегда падает (детерминированный «DNS недоступен»
// без выхода в сеть).
func failingResolver() *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return nil, errors.New("no such host")
		},
	}
}

// IQD-WIN-018 / ADR-113: доступный адрес (GET /healthz → 200) — Reachable=true.
func TestVerifyPublicURLOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	ok, reason := VerifyPublicURL(context.Background(), srv.URL, PublicCheck{Timeout: 2 * time.Second, Interval: 20 * time.Millisecond})
	if !ok || reason != "" {
		t.Fatalf("ожидали Reachable=true, получили ok=%v reason=%q", ok, reason)
	}
}

// Ответ не 200 — причина "HTTP <code>", повторные попытки до таймаута.
func TestVerifyPublicURLHTTPStatus(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	start := time.Now()
	ok, reason := VerifyPublicURL(context.Background(), srv.URL, PublicCheck{Timeout: 120 * time.Millisecond, Interval: 20 * time.Millisecond})
	if ok {
		t.Fatal("502 не должен считаться доступностью")
	}
	if !strings.Contains(reason, "HTTP 502") {
		t.Fatalf("причина=%q, ждали HTTP 502", reason)
	}
	if hits.Load() < 2 {
		t.Fatalf("ожидались ретраи, попыток=%d", hits.Load())
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("проверка не уложилась в таймаут: %v", time.Since(start))
	}
}

// Первые попытки отвечают 503, затем 200 — итог Reachable=true (ретраи работают).
func TestVerifyPublicURLRetryUntilOK(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ok, reason := VerifyPublicURL(context.Background(), srv.URL, PublicCheck{Timeout: 2 * time.Second, Interval: 15 * time.Millisecond})
	if !ok {
		t.Fatalf("после ретраев ожидали успех, причина=%q, попыток=%d", reason, hits.Load())
	}
	if hits.Load() < 3 {
		t.Fatalf("попыток=%d, ждали минимум 3", hits.Load())
	}
}

// DNS-ошибка — причина с префиксом "DNS:"; HTTP-запрос не выполняется.
func TestVerifyPublicURLDNSFailure(t *testing.T) {
	ok, reason := VerifyPublicURL(context.Background(), "https://nonexistent.invalid", PublicCheck{
		Resolver: failingResolver(), Timeout: 80 * time.Millisecond, Interval: 15 * time.Millisecond,
	})
	if ok {
		t.Fatal("DNS-ошибка не должна давать Reachable=true")
	}
	if !strings.HasPrefix(reason, "DNS:") {
		t.Fatalf("причина=%q, ждали префикс DNS:", reason)
	}
}

// Сетевая ошибка (сервер закрыт) — Reachable=false с текстом ошибки соединения.
func TestVerifyPublicURLConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	ok, reason := VerifyPublicURL(context.Background(), url, PublicCheck{Timeout: 100 * time.Millisecond, Interval: 15 * time.Millisecond})
	if ok || reason == "" {
		t.Fatalf("ожидали ошибку соединения: ok=%v reason=%q", ok, reason)
	}
}

// Пустой/битый URL — причина "URL: ...", без паники.
func TestVerifyPublicURLBadURL(t *testing.T) {
	ok, reason := VerifyPublicURL(context.Background(), "https://", PublicCheck{Timeout: 0, Interval: 10 * time.Millisecond})
	if ok || !strings.HasPrefix(reason, "URL:") {
		t.Fatalf("ok=%v reason=%q", ok, reason)
	}
}

// Отмена контекста прерывает ретраи.
func TestVerifyPublicURLCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	ok, _ := VerifyPublicURL(ctx, srv.URL, PublicCheck{Timeout: 5 * time.Second, Interval: 30 * time.Millisecond})
	if ok {
		t.Fatal("отменённый контекст не должен давать успех")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("отмена контекста не прервала проверку: %v", time.Since(start))
	}
}

// SetupQuick сохраняет итог проверки в edge_state; LoadStatus его отдаёт.
func TestSaveQuickStateAndStatus(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	checked := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	r := &Runner{DataDir: dir}
	saveQuickState(ctx, l, r, QuickResult{URL: "https://demo-abc.trycloudflare.com", Reachable: true, CheckedAt: checked})
	st := LoadStatus(ctx, l)
	if st.Mode != "quick-tunnel" || st.URL != "https://demo-abc.trycloudflare.com" || st.Host != "demo-abc.trycloudflare.com" {
		t.Fatalf("status: %+v", st)
	}
	if !st.Reachable {
		t.Fatal("reachable=true не сохранён")
	}
	if st.CheckedAt != checked.Format(time.RFC3339) {
		t.Fatalf("checked_at=%q", st.CheckedAt)
	}
	// Недоступный туннель: reachable=false, причина не теряется в состоянии (только в результате).
	saveQuickState(ctx, l, r, QuickResult{URL: "https://demo-def.trycloudflare.com", Reachable: false,
		Reason: "DNS: no such host", CheckedAt: checked})
	st = LoadStatus(ctx, l)
	if st.Reachable {
		t.Fatal("reachable=false перезаписан неверно")
	}
	if st.URL != "https://demo-def.trycloudflare.com" {
		t.Fatalf("url=%q", st.URL)
	}
}
