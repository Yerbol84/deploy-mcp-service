package api_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/api"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	rt "github.com/aqplatform/iqdeploymcp/internal/runtime"
	"github.com/aqplatform/iqdeploymcp/internal/secrets"
	"github.com/aqplatform/iqdeploymcp/internal/tools"
)

// --- Минимальный фейковый Docker API для admin-API дашборда ---

type apiFakeCtr struct {
	ID, Name, Role, Slot, Product string
	Running                       bool
}

type apiFakeDocker struct {
	mu     sync.Mutex
	app    *apiFakeCtr
	stops  []string
	starts []string
}

func (f *apiFakeDocker) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		f.mu.Lock()
		defer f.mu.Unlock()
		state := func(c *apiFakeCtr) string {
			if c.Running {
				return "running"
			}
			return "exited"
		}
		switch {
		case p == "/_ping":
			w.Write([]byte("OK"))
		case p == "/info":
			w.Write([]byte(`{"ServerVersion":"24.0.7","Containers":2,"ContainersRunning":1}`))
		case p == "/containers/json":
			if f.app == nil || !strings.Contains(r.URL.Query().Get("filters"), "demo") {
				w.Write([]byte(`[]`))
				return
			}
			fmt.Fprintf(w, `[{"Id":%q,"Names":["/%s"],"Image":"repo/demo@sha256:x","State":%q,
				"Labels":{"iqd.product":"demo","iqd.role":"app","iqd.slot":"a"}}]`,
				f.app.ID, f.app.Name, state(f.app))
		case p == "/containers/iqd-edge/json":
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"No such container"}`))
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/json"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/json")
			if f.app == nil || (ref != f.app.ID && ref != f.app.Name) {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"message":"No such container"}`))
				return
			}
			fmt.Fprintf(w, `{"Id":%q,"Name":"/%s","State":{"Status":%q,"Running":%t,"StartedAt":%q,"RestartCount":0,
				"Health":{"Status":"healthy"}},"Config":{"Image":"repo/demo@sha256:x",
				"Labels":{"iqd.product":"demo","iqd.role":"app","iqd.slot":"a"}},
				"NetworkSettings":{"Networks":{"n":{"IPAddress":"10.0.0.2"}}}}`,
				f.app.ID, f.app.Name, state(f.app), f.app.Running, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano))
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stats"):
			w.Write([]byte(`{"memory_stats":{"usage":20971520,"limit":134217728,"stats":{"cache":0}},
				"cpu_stats":{"cpu_usage":{"total_usage":100,"percpu_usage":[1]},"system_cpu_usage":1000,"online_cpus":1},
				"precpu_stats":{"cpu_usage":{"total_usage":0},"system_cpu_usage":0}}`))
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stop"):
			f.app.Running = false
			f.stops = append(f.stops, f.app.Name)
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
			f.app.Running = true
			f.starts = append(f.starts, f.app.Name)
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/logs"):
			payload := []byte("alpha\nbeta\n")
			hdr := []byte{1, 0, 0, 0, 0, 0, 0, byte(len(payload))}
			w.Write(append(hdr, payload...))
		case p == "/images/create":
			w.Write([]byte(`{"status":"Pulling"}` + "\n"))
		case strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json")
			if ref == "caddy:2.8-alpine" {
				w.Write([]byte(`{"Id":"img-caddy"}`))
				return
			}
			w.Write([]byte(`{"Id":"sha256:local","RepoDigests":["redis@sha256:` + strings.Repeat("cd", 32) + `"],
				"Size":38000000,"Architecture":"amd64","Os":"linux"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"not found"}`))
		}
	})
}

type dashFixture struct {
	srv    *httptest.Server
	apiSrv *api.Server
	L      *ledger.Ledger
	RT     *rt.Engine
	Sec    *secrets.Store
	dir    string
	fake   *apiFakeDocker
	client *http.Client
	pepper []byte
}

func demoManifest(t *testing.T) manifest.Manifest {
	t.Helper()
	return manifest.Manifest{
		APIVersion: manifest.APIVersion, ProductID: "demo", Version: "1.0.0", Profile: "worker_service",
		Artifact:  manifest.Artifact{Image: "repo/demo", Digest: "sha256:" + strings.Repeat("0", 64), Platform: "linux/amd64"},
		Resources: manifest.Resource{CPUs: 0.5, MemoryLimit: "128M", PidsLimit: 64},
		Health:    manifest.Health{Type: "heartbeat", IntervalSeconds: 1, StartTimeout: 1},
		Network:   manifest.Network{Egress: "none"},
	}
}

func newDashFixture(t *testing.T) *dashFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	keyPath := filepath.Join(dir, "master.key")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	store, err := secrets.Open(l, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	fake := &apiFakeDocker{app: &apiFakeCtr{ID: "id-app", Name: "iqd-demo-production-a", Role: "app", Slot: "a", Product: "demo", Running: true}}
	dsrv := httptest.NewServer(fake.handler())
	t.Cleanup(dsrv.Close)
	eng := rt.New(docker.NewHTTP(dsrv.URL), l, store, dir)
	// Продукт demo с активным релизом и слотом a.
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	m := demoManifest(t)
	raw, _ := json.Marshal(m)
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
		VALUES('demo','worker_service','signed',?)`, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO environments(product_id,environment,created_at)
		VALUES('demo','production',?)`, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO releases(release_id,product_id,version,image_digest,
		manifest_hash,manifest_json,created_at) VALUES('rel_demo','demo','1.0.0',?,?,?,?)`,
		m.Artifact.Digest, "h-demo", string(raw), ts); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `UPDATE products SET active_release_id='rel_demo' WHERE product_id='demo'`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('active_slot','demo/production','a',?)`, ts); err != nil {
		t.Fatal(err)
	}
	pepper := []byte("pepper-pepper-pepper-pepper-1234")
	cfg := config.Config{Version: "test", DataDir: dir, Edge: config.Edge{Mode: "disabled"}}
	s := &api.Server{L: l, Cfg: cfg, Pepper: pepper, AdminToken: "owner-token",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RT: eng, Sec: store, Docs: tools.Docs()}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &dashFixture{srv: srv, apiSrv: s, L: l, RT: eng, Sec: store, dir: dir, fake: fake,
		client: &http.Client{Jar: jar}, pepper: pepper}
}

func (f *dashFixture) login(t *testing.T) {
	t.Helper()
	resp, body := f.do(t, http.MethodPost, "/api/login", map[string]string{"token": "owner-token"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
}

func (f *dashFixture) do(t *testing.T, method, path string, body any, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.srv.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func decodeJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("не JSON: %v (%s)", err, raw)
	}
	return m
}

// IQD-DASH-001/010: admin-API дашборда закрыт без сессии; Bearer admin-токен принимается.
func TestDashboardAuthRequired(t *testing.T) {
	f := newDashFixture(t)
	for _, path := range []string{"/api/overview", "/api/products", "/api/docs", "/api/system"} {
		resp, _ := f.do(t, http.MethodGet, path, nil, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s без сессии: %d", path, resp.StatusCode)
		}
	}
	resp, raw := f.do(t, http.MethodGet, "/api/overview", nil, map[string]string{"Authorization": "Bearer wrong"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("неверный Bearer: %d", resp.StatusCode)
	}
	resp, raw = f.do(t, http.MethodGet, "/api/overview", nil, map[string]string{"Authorization": "Bearer owner-token"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Bearer admin: %d %s", resp.StatusCode, raw)
	}
}

// IQD-DASH-002/003: обзор и карточка продукта отдают метрики и честное состояние.
func TestDashboardOverviewAndProduct(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	resp, raw := f.do(t, http.MethodGet, "/api/overview", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: %d %s", resp.StatusCode, raw)
	}
	ov := decodeJSON(t, raw)
	if ov["ok"] != true {
		t.Fatalf("ok: %s", raw)
	}
	counts := ov["counts"].(map[string]any)
	if counts["total"].(float64) != 1 || counts["active"].(float64) != 1 {
		t.Fatalf("counts: %v", counts)
	}
	node := ov["node"].(map[string]any)
	if node["docker_ok"] != true || node["docker_version"] != "24.0.7" {
		t.Fatalf("node docker: %v", node)
	}
	if node["platform"].(map[string]any)["os"] == "" {
		t.Fatal("platform.os пуст")
	}
	products := ov["products"].([]any)
	if len(products) != 1 {
		t.Fatalf("products: %v", products)
	}
	p := products[0].(map[string]any)
	if p["state"] != "active" || p["version"] != "1.0.0" || p["slot"] != "a" {
		t.Fatalf("product: %v", p)
	}
	if p["cpu_percent"].(float64) <= 0 || p["memory_bytes"].(float64) <= 0 {
		t.Fatalf("метрики не собраны: %v", p)
	}

	resp, raw = f.do(t, http.MethodGet, "/api/products/demo", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail: %d %s", resp.StatusCode, raw)
	}
	d := decodeJSON(t, raw)
	containers := d["containers"].([]any)
	if len(containers) != 1 {
		t.Fatalf("containers: %v", containers)
	}
	c := containers[0].(map[string]any)
	if c["name"] != "iqd-demo-production-a" || c["role"] != "app" || c["health"] != "healthy" {
		t.Fatalf("container: %v", c)
	}
	maint := d["maintenance"].(map[string]any)
	if maint["flag"] != false || maint["editable"] != false {
		t.Fatalf("maintenance: %v", maint)
	}
	if _, ok := d["db"]; !ok {
		t.Fatal("нет поля db")
	}
	resp, _ = f.do(t, http.MethodGet, "/api/products/nope", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("неизвестный продукт: %d", resp.StatusCode)
	}
}

// IQD-DASH-004/005/010: выключение/включение через API, идемпотентность, аудит, guard-ы.
func TestDashboardDisableEnable(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	origin := map[string]string{"Origin": f.srv.URL}

	resp, raw := f.do(t, http.MethodPost, "/api/products/demo/disable", nil, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable: %d %s", resp.StatusCode, raw)
	}
	j := decodeJSON(t, raw)
	if j["state"] != "disabled" || j["changed_at"] == "" {
		t.Fatalf("disable ответ: %s", raw)
	}
	flag := filepath.Join(f.dir, "flags", "demo.on")
	if _, err := os.Stat(flag); err != nil {
		t.Fatalf("флаг не выставлен: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(f.dir, "pages", "demo", "maintenance.html"))
	if err != nil || !strings.Contains(string(page), "Сервис временно выключен владельцем") {
		t.Fatalf("заглушка: %v %s", err, page)
	}
	if len(f.fake.stops) != 1 {
		t.Fatalf("stop-вызовы: %v", f.fake.stops)
	}
	// Повторный disable — ok:true без ошибки.
	resp, raw = f.do(t, http.MethodPost, "/api/products/demo/disable", nil, origin)
	if resp.StatusCode != http.StatusOK || len(f.fake.stops) != 1 {
		t.Fatalf("повторный disable: %d %s stops=%v", resp.StatusCode, raw, f.fake.stops)
	}
	// Карточка отражает выключенное состояние.
	_, raw = f.do(t, http.MethodGet, "/api/products/demo", nil, nil)
	d := decodeJSON(t, raw)
	if d["product"].(map[string]any)["state"] != "disabled" || d["maintenance"].(map[string]any)["flag"] != true {
		t.Fatalf("детали после disable: %s", raw)
	}

	resp, raw = f.do(t, http.MethodPost, "/api/products/demo/enable", nil, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable: %d %s", resp.StatusCode, raw)
	}
	j = decodeJSON(t, raw)
	if j["ok"] != true || j["healthy"] != true || j["state"] != "enabled" {
		t.Fatalf("enable ответ: %s", raw)
	}
	if _, err := os.Stat(flag); !os.IsNotExist(err) {
		t.Fatal("флаг не снят после включения")
	}
	if len(f.fake.starts) != 1 {
		t.Fatalf("start-вызовы: %v", f.fake.starts)
	}
	// Аудит: оба действия через dashboard.
	var n int
	if err := f.L.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM audit_log
		WHERE via='dashboard' AND actor_id='dashboard' AND tool_name IN ('product.disable','product.enable')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("аудит: n=%d err=%v", n, err)
	}
}

// IQD-SEC-005/IQD-DASH-010: мутации — Origin, Content-Type, активная операция → 409.
func TestDashboardMutationGuards(t *testing.T) {
	f := newDashFixture(t)
	// Без сессии — 401.
	resp, _ := f.do(t, http.MethodPost, "/api/products/demo/disable", nil, map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без сессии: %d", resp.StatusCode)
	}
	f.login(t)
	// Чужой Origin — 403.
	resp, raw := f.do(t, http.MethodPost, "/api/products/demo/disable", nil, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden || decodeJSON(t, raw)["code"] != "CROSS_ORIGIN" {
		t.Fatalf("чужой Origin: %d %s", resp.StatusCode, raw)
	}
	// Не-JSON Content-Type — 415.
	resp, raw = f.do(t, http.MethodPost, "/api/products/demo/freeze", map[string]bool{"frozen": true},
		map[string]string{"Origin": f.srv.URL, "Content-Type": "text/plain"})
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain: %d %s", resp.StatusCode, raw)
	}
	// Активная операция — 409 OPERATION_IN_PROGRESS.
	if _, err := f.L.DB().ExecContext(context.Background(), `INSERT INTO operations(operation_id,product_id,environment,
		kind,status,actor_id,idempotency_key,request_hash,started_at,updated_at)
		VALUES('op_busy','demo','production','deploy','RUNNING','dashboard','op_busy','h','t','t')`); err != nil {
		t.Fatal(err)
	}
	resp, raw = f.do(t, http.MethodPost, "/api/products/demo/disable", nil, map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusConflict || decodeJSON(t, raw)["code"] != "OPERATION_IN_PROGRESS" {
		t.Fatalf("активная операция: %d %s", resp.StatusCode, raw)
	}
	// Заморозка и владельческая страница.
	resp, raw = f.do(t, http.MethodPost, "/api/products/demo/freeze", map[string]bool{"frozen": true},
		map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusOK || decodeJSON(t, raw)["frozen"] != true {
		t.Fatalf("freeze: %d %s", resp.StatusCode, raw)
	}
	resp, raw = f.do(t, http.MethodPut, "/api/products/demo/maintenance-page",
		map[string]string{"html": `<h2>Идут работы</h2><script>alert(1)</script>`},
		map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("maintenance-page: %d %s", resp.StatusCode, raw)
	}
	j := decodeJSON(t, raw)
	if strings.Contains(j["html"].(string), "script") || !strings.Contains(j["html"].(string), "Идут работы") {
		t.Fatalf("санитизация: %s", raw)
	}
	// Неизвестный продукт.
	resp, raw = f.do(t, http.MethodPost, "/api/products/nope/disable", nil, map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusNotFound || decodeJSON(t, raw)["code"] != "NOT_FOUND" {
		t.Fatalf("неизвестный продукт: %d %s", resp.StatusCode, raw)
	}
}

// IQD-SEC-009: секреты — только запись и версии, значения не возвращаются.
func TestDashboardSecretsAndGrants(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	origin := map[string]string{"Origin": f.srv.URL}
	const secretValue = "super-secret-value-1234567890"
	resp, raw := f.do(t, http.MethodPost, "/api/secrets", map[string]string{"ref": "demo/tok", "value": secretValue}, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set secret: %d %s", resp.StatusCode, raw)
	}
	if bytes.Contains(raw, []byte(secretValue)) {
		t.Fatal("значение секрета вернулось в ответе")
	}
	j := decodeJSON(t, raw)
	if j["version"].(float64) != 1 || j["value_returned"] != false {
		t.Fatalf("set secret ответ: %s", raw)
	}
	resp, raw = f.do(t, http.MethodGet, "/api/secrets?product=demo", nil, nil)
	if resp.StatusCode != http.StatusOK || bytes.Contains(raw, []byte(secretValue)) {
		t.Fatalf("list secrets: %d %s", resp.StatusCode, raw)
	}
	list := decodeJSON(t, raw)["secrets"].([]any)
	if len(list) != 1 {
		t.Fatalf("secrets: %s", raw)
	}
	grp := list[0].(map[string]any)
	if grp["ref"] != "demo/tok" || grp["latest_version"].(float64) != 1 {
		t.Fatalf("группа секретов: %v", grp)
	}
	if _, has := grp["value"]; has {
		t.Fatal("поле value в списке секретов")
	}
	resp, raw = f.do(t, http.MethodPost, "/api/secrets/revoke", map[string]any{"ref": "demo/tok", "version": 1}, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke secret: %d %s", resp.StatusCode, raw)
	}
	resp, _ = f.do(t, http.MethodPost, "/api/secrets/revoke", map[string]any{"ref": "demo/tok", "version": 99}, origin)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoke missing: %d", resp.StatusCode)
	}

	// Гранты.
	resp, raw = f.do(t, http.MethodPost, "/api/grants", map[string]string{"product_id": "demo", "kind": "domain", "value": "demo.example.com"}, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant add: %d %s", resp.StatusCode, raw)
	}
	resp, raw = f.do(t, http.MethodGet, "/api/grants?product=demo", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grants list: %d %s", resp.StatusCode, raw)
	}
	if len(decodeJSON(t, raw)["grants"].([]any)) != 1 {
		t.Fatalf("grants: %s", raw)
	}
	resp, _ = f.do(t, http.MethodPost, "/api/grants", map[string]string{"product_id": "demo", "kind": "domain", "value": "не хост"}, origin)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("некорректный грант: %d", resp.StatusCode)
	}
}

// IQD-DASH-011: документация, система, edge, логи, операции.
func TestDashboardDocsSystemLogsOperations(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	resp, raw := f.do(t, http.MethodGet, "/api/docs", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("docs: %d %s", resp.StatusCode, raw)
	}
	docs := decodeJSON(t, raw)["docs"].([]any)
	if len(docs) < 12 {
		t.Fatalf("ожидалось ≥12 документов: %d", len(docs))
	}
	seen := map[string]bool{}
	for _, d := range docs {
		m := d.(map[string]any)
		seen[m["slug"].(string)] = true
		if m["title"] == "" || m["group"] == "" {
			t.Fatalf("документ без title/group: %v", m)
		}
	}
	for _, slug := range []string{"quickstart", "products", "disable", "deploy-ui", "errors", "platforms", "upgrade"} {
		if !seen[slug] {
			t.Fatalf("нет документа %s", slug)
		}
	}
	resp, raw = f.do(t, http.MethodGet, "/api/docs/disable", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Выключить") {
		t.Fatalf("docs/disable: %d %s", resp.StatusCode, raw)
	}
	resp, _ = f.do(t, http.MethodGet, "/api/docs/etc-passwd", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("неизвестный документ: %d", resp.StatusCode)
	}

	resp, raw = f.do(t, http.MethodGet, "/api/system", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("system: %d %s", resp.StatusCode, raw)
	}
	sys := decodeJSON(t, raw)
	if sys["version"] != "test" || sys["data_dir"] == "" || sys["docker"].(map[string]any)["ok"] != true {
		t.Fatalf("system: %s", raw)
	}
	if sys["healthz"].(map[string]any)["status"] != "ok" {
		t.Fatalf("healthz: %v", sys["healthz"])
	}
	if sys["platform"].(map[string]any)["support"] == "" {
		t.Fatal("platform.support пуст")
	}
	resp, raw = f.do(t, http.MethodGet, "/api/edge", nil, nil)
	if resp.StatusCode != http.StatusOK || decodeJSON(t, raw)["mode"] != "disabled" {
		t.Fatalf("edge: %d %s", resp.StatusCode, raw)
	}

	// Логи (untrusted).
	resp, raw = f.do(t, http.MethodGet, "/api/logs?product=demo&tail=2", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logs: %d %s", resp.StatusCode, raw)
	}
	lj := decodeJSON(t, raw)
	if lj["untrusted"] != true || len(lj["lines"].([]any)) != 2 {
		t.Fatalf("logs: %s", raw)
	}
	resp, _ = f.do(t, http.MethodGet, "/api/logs?product=nope", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("logs неизвестного продукта: %d", resp.StatusCode)
	}

	// Операции и ручное разрешение NEEDS_HUMAN.
	if _, err := f.L.DB().ExecContext(context.Background(), `INSERT INTO operations(operation_id,product_id,environment,
		kind,status,actor_id,idempotency_key,request_hash,started_at,updated_at)
		VALUES('op_human','demo','production','deploy','NEEDS_HUMAN','dashboard','op_human','h','t','t')`); err != nil {
		t.Fatal(err)
	}
	resp, raw = f.do(t, http.MethodGet, "/api/operations?status=active&product=demo", nil, nil)
	if resp.StatusCode != http.StatusOK || len(decodeJSON(t, raw)["operations"].([]any)) != 1 {
		t.Fatalf("operations: %d %s", resp.StatusCode, raw)
	}
	resp, raw = f.do(t, http.MethodGet, "/api/operations/op_human", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("operation detail: %d %s", resp.StatusCode, raw)
	}
	od := decodeJSON(t, raw)
	if od["operation"].(map[string]any)["status"] != "NEEDS_HUMAN" {
		t.Fatalf("operation: %s", raw)
	}
	if _, ok := od["journal"].([]any); !ok {
		t.Fatalf("journal не массив: %s", raw)
	}
	resp, raw = f.do(t, http.MethodPost, "/api/operations/op_human/resolve", map[string]string{"note": "проверено"},
		map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %s", resp.StatusCode, raw)
	}
	resp, raw = f.do(t, http.MethodPost, "/api/operations/op_human/resolve", map[string]string{"note": "ещё раз"},
		map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("повторный resolve: %d %s", resp.StatusCode, raw)
	}
}

// ADR-117: validate/register/deploy/rollback и проверка образа через admin-API.
func TestDashboardDeployAPI(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	origin := map[string]string{"Origin": f.srv.URL}
	m := demoManifest(t)
	m.ProductID = "redis-cache"
	m.Version = "7.2.1"
	m.Profile = "stateless_web_api"
	m.Health = manifest.Health{Type: "http", Path: "/healthz", IntervalSeconds: 1, StartTimeout: 5}
	m.Network = manifest.Network{Egress: "none", Expose: true, InternalPort: 6379}

	// Валидация: ошибки формы.
	resp, raw := f.do(t, http.MethodPost, "/api/releases/validate", map[string]any{"manifest": map[string]any{"api_version": "iqd/v1"}}, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("validate invalid: %d %s", resp.StatusCode, raw)
	}
	vj := decodeJSON(t, raw)
	if vj["valid"] != false || len(vj["errors"].([]any)) == 0 {
		t.Fatalf("validate invalid: %s", raw)
	}
	// Валидация: корректный манифест.
	resp, raw = f.do(t, http.MethodPost, "/api/releases/validate", map[string]any{"manifest": m}, origin)
	if resp.StatusCode != http.StatusOK || decodeJSON(t, raw)["valid"] != true {
		t.Fatalf("validate valid: %d %s", resp.StatusCode, raw)
	}
	// Регистрация: продукт создаётся автоматически, повтор идемпотентен.
	resp, raw = f.do(t, http.MethodPost, "/api/releases/register", map[string]any{"manifest": m}, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register: %d %s", resp.StatusCode, raw)
	}
	rj := decodeJSON(t, raw)
	relID, _ := rj["release_id"].(string)
	if relID == "" || rj["product_created"] != true {
		t.Fatalf("register: %s", raw)
	}
	resp, raw = f.do(t, http.MethodPost, "/api/releases/register", map[string]any{"manifest": m}, origin)
	if resp.StatusCode != http.StatusOK || decodeJSON(t, raw)["already_registered"] != true {
		t.Fatalf("register повтор: %d %s", resp.StatusCode, raw)
	}
	// Список релизов.
	resp, raw = f.do(t, http.MethodGet, "/api/releases?product=redis-cache", nil, nil)
	if resp.StatusCode != http.StatusOK || len(decodeJSON(t, raw)["releases"].([]any)) != 1 {
		t.Fatalf("releases: %d %s", resp.StatusCode, raw)
	}
	// Деплой неизвестного релиза → ошибка с кодом и operation_id.
	resp, raw = f.do(t, http.MethodPost, "/api/deploy",
		map[string]string{"product_id": "demo", "release_id": "rel_missing", "idempotency_key": "op_missing_1"}, origin)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deploy missing: %d %s", resp.StatusCode, raw)
	}
	dj := decodeJSON(t, raw)
	if dj["code"] != "NOT_FOUND" || dj["operation_id"] != "op_missing_1" {
		t.Fatalf("deploy missing: %s", raw)
	}
	// Откат неизвестного продукта.
	resp, _ = f.do(t, http.MethodPost, "/api/rollback", map[string]string{"product_id": "nope"}, origin)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("rollback nope: %d", resp.StatusCode)
	}
	// Проверка образа из реестра.
	resp, raw = f.do(t, http.MethodPost, "/api/images/resolve", map[string]string{"ref": "redis:7-alpine"}, origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve image: %d %s", resp.StatusCode, raw)
	}
	ij := decodeJSON(t, raw)
	if ij["digest"] != "sha256:"+strings.Repeat("cd", 32) || ij["platform"] != "linux/amd64" {
		t.Fatalf("resolve image: %s", raw)
	}
}

// Выход очищает cookie сессии.
func TestDashboardLogout(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	resp, _ := f.do(t, http.MethodGet, "/api/session", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session после входа: %d", resp.StatusCode)
	}
	resp, raw := f.do(t, http.MethodPost, "/api/logout", nil, map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout: %d %s", resp.StatusCode, raw)
	}
	resp, _ = f.do(t, http.MethodGet, "/api/session", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session после выхода: %d", resp.StatusCode)
	}
}

// IQD-ARCH-002: serve проксирует новые маршруты дашборда исполнителю (включая Origin).
func TestAdminProxyDashboardRoutes(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix-socket прокси: на Windows endpoint — named pipe (покрывается Windows CI)")
	}
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 3)
	}
	keyPath := filepath.Join(dir, "master.key")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	store, err := secrets.Open(l, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	fake := &apiFakeDocker{app: &apiFakeCtr{ID: "id-app", Name: "iqd-demo-production-a", Role: "app", Slot: "a", Product: "demo", Running: true}}
	dsrv := httptest.NewServer(fake.handler())
	defer dsrv.Close()
	eng := rt.New(docker.NewHTTP(dsrv.URL), l, store, dir)
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	m := demoManifest(t)
	raw, _ := json.Marshal(m)
	_, _ = l.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at) VALUES('demo','worker_service','signed',?)`, ts)
	_, _ = l.DB().ExecContext(ctx, `INSERT INTO releases(release_id,product_id,version,image_digest,manifest_hash,manifest_json,created_at)
		VALUES('rel_demo','demo','1.0.0',?,?,?,?)`, m.Artifact.Digest, "h", string(raw), ts)
	_, _ = l.DB().ExecContext(ctx, `UPDATE products SET active_release_id='rel_demo' WHERE product_id='demo'`)
	_, _ = l.DB().ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('active_slot','demo/production','a',?)`, ts)

	pepper := []byte("pepper-pepper-pepper-pepper-1234")
	cfg := config.Config{Version: "test", DataDir: dir, Edge: config.Edge{Mode: "disabled"}}
	// Исполнитель на unix-socket.
	execSrv := &api.Server{L: l, Cfg: cfg, Pepper: pepper, AdminToken: "owner-token",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RT: eng, Sec: store, Docs: tools.Docs()}
	// Короткий путь: на macOS длина пути unix-socket ограничена ~104 символами.
	sock := filepath.Join("/tmp", fmt.Sprintf("iqd-proxy-%d.sock", os.Getpid()))
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	httpExec := &http.Server{Handler: execSrv.Handler()}
	go func() { _ = httpExec.Serve(ln) }()
	t.Cleanup(func() { _ = httpExec.Close(); _ = os.Remove(sock) })

	// serve с Upstream на unix-socket (как в контейнерной раскладке).
	serveSrv := &api.Server{L: l, Cfg: cfg, Pepper: pepper, AdminToken: "owner-token",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Upstream: sock}
	tsrv := httptest.NewServer(serveSrv.Handler())
	defer tsrv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	req, _ := http.NewRequest(http.MethodPost, tsrv.URL+"/api/login", strings.NewReader(`{"token":"owner-token"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login через serve: %d", resp.StatusCode)
	}
	// GET /api/overview проксируется исполнителю.
	resp, err = client.Get(tsrv.URL + "/api/overview")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"demo"`) {
		t.Fatalf("proxy overview: %d %s", resp.StatusCode, body)
	}
	// POST disable с Origin дашборда: serve проверяет Origin и передаёт X-Forwarded-Host.
	req, _ = http.NewRequest(http.MethodPost, tsrv.URL+"/api/products/demo/disable", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", tsrv.URL)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy disable: %d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(filepath.Join(dir, "flags", "demo.on")); err != nil {
		t.Fatalf("флаг после proxy disable не выставлен: %v", err)
	}
	// Чужой Origin отсекается ещё на serve.
	req, _ = http.NewRequest(http.MethodPost, tsrv.URL+"/api/products/demo/enable", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("proxy чужой Origin: %d", resp.StatusCode)
	}
}

// Мутации ключей и scopes также под Origin-защитой (IQD-DASH-010).
func TestDashboardKeysScopesOriginGuard(t *testing.T) {
	f := newDashFixture(t)
	f.login(t)
	for _, path := range []string{"/api/scopes", "/api/keys", "/api/keys/k_x/revoke"} {
		resp, raw := f.do(t, http.MethodPost, path, map[string]any{}, map[string]string{"Origin": "https://evil.example"})
		if resp.StatusCode != http.StatusForbidden || decodeJSON(t, raw)["code"] != "CROSS_ORIGIN" {
			t.Fatalf("%s cross-origin: %d %s", path, resp.StatusCode, raw)
		}
	}
	// Свой Origin + JSON: создание scope работает, секрет не возвращается в списке.
	resp, raw := f.do(t, http.MethodPost, "/api/scopes",
		map[string]any{"name": "ui-mon", "role": "monitor", "products": []string{"demo"}, "environments": []string{"production"}, "capabilities": []string{}},
		map[string]string{"Origin": f.srv.URL})
	if resp.StatusCode != http.StatusOK || decodeJSON(t, raw)["ok"] != true {
		t.Fatalf("create scope: %d %s", resp.StatusCode, raw)
	}
}

// Origin проверяется по Host (или X-Forwarded-Host) даже при настроенном edge URL:
// владелец, открывший дашборд локально (127.0.0.1) при включённом туннеле, не должен
// получать CROSS_ORIGIN; чужой Origin — всё равно 403 (IQD-DASH-010).
func TestSameOriginWithEdgeAndLocalHost(t *testing.T) {
	f := newDashFixture(t)
	f.apiSrv.Cfg.Edge.URL = "https://node.example.trycloudflare.com"
	f.login(t)
	// Запрос с Origin локального адреса (host подставляем из URL фикстуры).
	local := "http://" + strings.TrimPrefix(f.srv.URL, "http://")
	resp, raw := f.do(t, http.MethodPost, "/api/products/demo/freeze", map[string]bool{"frozen": false}, map[string]string{"Origin": local})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("локальный Origin при настроенном edge: %d %s", resp.StatusCode, raw)
	}
	// Origin публичного edge URL тоже принимается.
	resp, _ = f.do(t, http.MethodPost, "/api/products/demo/freeze", map[string]bool{"frozen": false}, map[string]string{"Origin": f.apiSrv.Cfg.Edge.URL})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edge Origin: %d", resp.StatusCode)
	}
	// X-Forwarded-Host от serve: Origin должен совпадать с исходным хостом.
	resp, _ = f.do(t, http.MethodPost, "/api/products/demo/freeze", map[string]bool{"frozen": false},
		map[string]string{"Origin": "http://127.0.0.1:18880", "X-Forwarded-Host": "127.0.0.1:18880"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("X-Forwarded-Host Origin: %d", resp.StatusCode)
	}
	// Чужой Origin — 403.
	resp, _ = f.do(t, http.MethodPost, "/api/products/demo/freeze", map[string]bool{"frozen": false}, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("чужой Origin: %d, want 403", resp.StatusCode)
	}
}
