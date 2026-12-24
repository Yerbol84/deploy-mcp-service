package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// IQD-WIN-007: при включённом ожидании Docker (Windows/автозапуск) — ограниченный retry.
func TestWaitDockerRetries(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			if atomic.AddInt32(&calls, 1) < 2 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	t.Setenv("IQD_WAIT_DOCKER", "1")
	t.Setenv("IQD_WAIT_DOCKER_SECONDS", "5")
	if err := waitDocker(context.Background(), docker.NewHTTP(srv.URL), "test"); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&calls) < 2 {
		t.Fatalf("ожидался retry, вызовов %d", calls)
	}
}

// IQD-WIN-007/010: на Linux без IQD_WAIT_DOCKER поведение fail-fast (как раньше).
func TestWaitDockerFailFast(t *testing.T) {
	if platform.WaitForDockerOnStart() {
		t.Skip("на Windows ожидание включено по умолчанию")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("IQD_WAIT_DOCKER", "")
	start := time.Now()
	if err := waitDocker(context.Background(), docker.NewHTTP(srv.URL), "test"); err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("fail-fast нарушен: %v", d)
	}
}
