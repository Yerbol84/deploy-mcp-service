package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-116: one-shot статистика контейнера — CPU% и память без кэша страниц.
func TestStats(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(`{
			"memory_stats":{"usage":104857600,"limit":536870912,"stats":{"cache":20971520}},
			"cpu_stats":{"cpu_usage":{"total_usage":300000000,"percpu_usage":[1,2]},"system_cpu_usage":1000000000,"online_cpus":2},
			"precpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":500000000}
		}`))
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL)
	st, err := c.Stats(context.Background(), "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/containers/abc123/stats" || gotQuery != "stream=false" {
		t.Fatalf("запрос: %s?%s", gotPath, gotQuery)
	}
	// cpuDelta=100M, sysDelta=500M, online=2 → 0.2*2*100 = 40%
	if st.CPUPercent < 39.9 || st.CPUPercent > 40.1 {
		t.Fatalf("CPU%% = %v", st.CPUPercent)
	}
	if st.MemoryUsage != 83886080 {
		t.Fatalf("MemoryUsage = %d (кэш не вычтен)", st.MemoryUsage)
	}
	if st.MemoryLimit != 536870912 {
		t.Fatalf("MemoryLimit = %d", st.MemoryLimit)
	}
}

func TestStatsErrorAndZeroDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"No such container"}`))
			return
		}
		w.Write([]byte(`{"memory_stats":{"usage":1024,"limit":2048},"cpu_stats":{"cpu_usage":{"total_usage":10},"system_cpu_usage":100},"precpu_stats":{"cpu_usage":{"total_usage":10},"system_cpu_usage":100}}`))
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL)
	if _, err := c.Stats(context.Background(), "missing"); err == nil {
		t.Fatal("ожидалась ошибка для отсутствующего контейнера")
	}
	st, err := c.Stats(context.Background(), "idle")
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUPercent != 0 || st.MemoryUsage != 1024 {
		t.Fatalf("нулевые дельты: %+v", st)
	}
}

// ADR-116: Info отдаёт версию Engine и число контейнеров.
func TestInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/info" {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"ServerVersion":"20.10.17","Containers":7,"ContainersRunning":5}`))
	}))
	defer srv.Close()
	info, err := NewHTTP(srv.URL).Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.ServerVersion != "20.10.17" || info.Containers != 7 || info.Running != 5 {
		t.Fatalf("info: %+v", info)
	}
}

// ADR-116: Inspect разбирает StartedAt/RestartCount/Health.
func TestInspectRuntimeFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Id":"cid","Name":"/iqd-demo-production-a","State":{"Status":"running","Running":true,
			"StartedAt":"2026-12-24T10:00:00.123456789Z","RestartCount":2,"Health":{"Status":"healthy"}},
			"Config":{"Image":"repo/demo@sha256:abc","Labels":{"iqd.product":"demo","iqd.role":"app"}}}`))
	}))
	defer srv.Close()
	ct, err := NewHTTP(srv.URL).Inspect(context.Background(), "cid")
	if err != nil {
		t.Fatal(err)
	}
	if ct.State.StartedAt == "" || ct.State.RestartCount != 2 || ct.State.Health == nil || ct.State.Health.Status != "healthy" {
		t.Fatalf("runtime-поля не разобраны: %+v", ct.State)
	}
	if ct.Config.Labels["iqd.role"] != "app" {
		t.Fatalf("labels: %v", ct.Config.Labels)
	}
}
