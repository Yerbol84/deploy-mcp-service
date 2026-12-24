package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ingress"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// --- Фейковый Docker API для тестов дашборда (ADR-116) ---

type fakeCtr struct {
	ID, Name, Role, Slot, Product, Image string
	Status, Health, StartedAt            string
	Running                              bool
	Restarts                             int
	StayDown                             bool // start не поднимает контейнер (проверка unhealthy)
}

type fakeDocker struct {
	mu         sync.Mutex
	ctrs       map[string]*fakeCtr // по id и по имени
	byID       map[string]*fakeCtr
	stops      []string
	starts     []string
	statsCalls int
	logs       map[string]string
	repoDigest string
	digestErr  bool
}

func newFakeDocker() *fakeDocker {
	return &fakeDocker{ctrs: map[string]*fakeCtr{}, byID: map[string]*fakeCtr{},
		logs: map[string]string{}, repoDigest: "sha256:" + strings.Repeat("ab", 32)}
}

func (f *fakeDocker) add(c *fakeCtr) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctrs[c.Name] = c
	f.ctrs[c.ID] = c
	f.byID[c.ID] = c
}

func (f *fakeDocker) lookup(ref string) *fakeCtr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ctrs[ref]
}

func (f *fakeDocker) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/_ping":
			w.Write([]byte("OK"))
		case p == "/info":
			w.Write([]byte(`{"ServerVersion":"24.0.7","Containers":3,"ContainersRunning":2}`))
		case p == "/containers/json":
			f.list(w, r)
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/json"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/json")
			c := f.lookup(ref)
			if c == nil {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"message":"No such container"}`))
				return
			}
			f.mu.Lock()
			health := ""
			if c.Health != "" {
				health = fmt.Sprintf(`,"Health":{"Status":%q}`, c.Health)
			}
			body := fmt.Sprintf(`{"Id":%q,"Name":"/%s","State":{"Status":%q,"Running":%t,"ExitCode":0,
				"StartedAt":%q,"RestartCount":%d%s},
				"Config":{"Image":%q,"Labels":{"iqd.product":%q,"iqd.role":%q,"iqd.slot":%q}},
				"NetworkSettings":{"Networks":{"iqd_net":{"IPAddress":"10.0.0.2"}}}}`,
				c.ID, c.Name, c.Status, c.Running, c.StartedAt, c.Restarts, health, c.Image, c.Product, c.Role, c.Slot)
			f.mu.Unlock()
			w.Write([]byte(body))
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stats"):
			f.mu.Lock()
			f.statsCalls++
			f.mu.Unlock()
			w.Write([]byte(`{"memory_stats":{"usage":10485760,"limit":134217728,"stats":{"cache":1048576}},
				"cpu_stats":{"cpu_usage":{"total_usage":300000000,"percpu_usage":[1]},"system_cpu_usage":1000000000,"online_cpus":1},
				"precpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":500000000}}`))
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stop"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/stop")
			c := f.lookup(ref)
			if c == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			f.mu.Lock()
			c.Running = false
			c.Status = "exited"
			f.stops = append(f.stops, c.Name)
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/start")
			c := f.lookup(ref)
			if c == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			f.mu.Lock()
			f.starts = append(f.starts, c.Name)
			if !c.StayDown {
				c.Running = true
				c.Status = "running"
			}
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/logs"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/logs")
			f.mu.Lock()
			text := f.logs[ref]
			f.mu.Unlock()
			if text == "" {
				text = "line1\nline2\n"
			}
			// Docker multiplexed stream: 8-байтовый заголовок + payload.
			payload := []byte(text)
			hdr := []byte{1, 0, 0, 0, byte(len(payload) >> 24), byte(len(payload) >> 16), byte(len(payload) >> 8), byte(len(payload))}
			w.Write(append(hdr, payload...))
		case p == "/images/create":
			w.Write([]byte(`{"status":"Pulling"}` + "\n" + `{"status":"Downloaded"}` + "\n"))
		case strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json")
			if ref == ingress.DefaultCaddyImage {
				w.Write([]byte(`{"Id":"img-caddy"}`))
				return
			}
			if f.digestErr {
				w.Write([]byte(`{"Id":"sha256:local","RepoDigests":[],"Size":10,"Architecture":"amd64","Os":"linux"}`))
				return
			}
			w.Write([]byte(fmt.Sprintf(`{"Id":"sha256:local","RepoDigests":["redis@%s"],"Size":38000000,"Architecture":"amd64","Os":"linux"}`, f.repoDigest)))
		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"not found"}`))
		}
	})
}

func (f *fakeDocker) list(w http.ResponseWriter, r *http.Request) {
	product := ""
	if raw := r.URL.Query().Get("filters"); raw != "" {
		var filters map[string]map[string]bool
		_ = json.Unmarshal([]byte(raw), &filters)
		for k := range filters["label"] {
			if v, ok := strings.CutPrefix(k, "iqd.product="); ok {
				product = v
			}
		}
	}
	f.mu.Lock()
	out := []map[string]any{}
	for _, c := range f.byID {
		if c.Product != product {
			continue
		}
		state := "exited"
		if c.Running {
			state = "running"
		}
		out = append(out, map[string]any{
			"Id": c.ID, "Names": []string{"/" + c.Name}, "Image": c.Image, "State": state,
			"Labels": map[string]string{"iqd.product": c.Product, "iqd.role": c.Role, "iqd.slot": c.Slot},
		})
	}
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(out)
}

// dashboardEnv — движок с фейковым Docker и продуктом demo (релиз 1.0.0, слот a).
type dashboardEnv struct {
	e    *Engine
	l    *ledger.Ledger
	fake *fakeDocker
	dir  string
}

func newDashboardEnv(t *testing.T) *dashboardEnv {
	t.Helper()
	e, l, _ := engineForTest(t)
	fake := newFakeDocker()
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	e.D = docker.NewHTTP(srv.URL)
	e.DataDir = t.TempDir()
	e.SelfContainer = ""
	env := &dashboardEnv{e: e, l: l, fake: fake, dir: e.DataDir}
	return env
}

func testManifest(t *testing.T, product, version string, heartbeat bool) manifest.Manifest {
	t.Helper()
	h := manifest.Health{Type: "http", Path: "/healthz", IntervalSeconds: 1, StartTimeout: 5}
	if heartbeat {
		h = manifest.Health{Type: "heartbeat", IntervalSeconds: 1, StartTimeout: 1}
	}
	profile := "stateless_web_api"
	if heartbeat {
		profile = "worker_service"
	}
	return manifest.Manifest{
		APIVersion: manifest.APIVersion, ProductID: product, Version: version, Profile: profile,
		Artifact:  manifest.Artifact{Image: "repo/" + product, Digest: "sha256:" + strings.Repeat("0", 64), Platform: "linux/amd64"},
		Resources: manifest.Resource{CPUs: 0.5, MemoryLimit: "128M", PidsLimit: 64},
		Health:    h,
		Network:   manifest.Network{Egress: "none"},
	}
}

func (env *dashboardEnv) seedProduct(t *testing.T, product, version string, heartbeat bool, slot string) manifest.Manifest {
	t.Helper()
	ctx := context.Background()
	m := testManifest(t, product, version, heartbeat)
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
		VALUES(?,?,?,?)`, product, m.Profile, "signed", ts); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	relID := "rel_test_" + product
	if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO releases(release_id,product_id,version,image_digest,
		manifest_hash,manifest_json,created_at) VALUES(?,?,?,?,?,?,?)`,
		relID, product, version, m.Artifact.Digest, "hash_"+product, string(raw), ts); err != nil {
		t.Fatal(err)
	}
	if _, err := env.l.DB().ExecContext(ctx, `UPDATE products SET active_release_id=? WHERE product_id=?`, relID, product); err != nil {
		t.Fatal(err)
	}
	if slot != "" {
		if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('active_slot',?,?,?)`,
			product+"/production", slot, ts); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func (env *dashboardEnv) addApp(product, slot string, running bool) *fakeCtr {
	c := &fakeCtr{ID: "id-" + product + "-app", Name: fmt.Sprintf("iqd-%s-production-%s", product, slot),
		Role: "app", Slot: slot, Product: product, Image: "repo/" + product + "@sha256:x",
		Status: "running", Health: "healthy", StartedAt: time.Now().Add(-90 * time.Second).UTC().Format(time.RFC3339Nano),
		Running: running}
	if !running {
		c.Status = "exited"
		c.Health = ""
	}
	env.fake.add(c)
	return c
}

func (env *dashboardEnv) addDB(product string) *fakeCtr {
	c := &fakeCtr{ID: "id-" + product + "-db", Name: "iqd-" + product + "-production-db",
		Role: "db", Slot: "", Product: product, Image: "postgres:16-alpine", Status: "running", Health: "healthy",
		StartedAt: time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339Nano), Running: true}
	env.fake.add(c)
	return c
}

// IQD-DASH-003: приоритет состояний продукта фиксируется тестом.
func TestDeriveState(t *testing.T) {
	up := []ContainerInfo{{Role: "app", Running: true, Health: "healthy"}}
	cases := []struct {
		name             string
		disabled, frozen bool
		active           string
		containers       []ContainerInfo
		lastOp           string
		want             string
	}{
		{"disabled важнее всего", true, true, "rel", up, "FAILED_SAFE", StateDisabled},
		{"frozen важнее failed", false, true, "", nil, "", StateFrozen},
		{"нет активного релиза → failed", false, false, "", up, "", StateFailed},
		{"контейнер не запущен → degraded", false, false, "rel", []ContainerInfo{{Role: "app", Running: false}}, "", StateDegraded},
		{"unhealthy → degraded", false, false, "rel", []ContainerInfo{{Role: "app", Running: true, Health: "unhealthy"}}, "", StateDegraded},
		{"нет контейнеров → degraded", false, false, "rel", nil, "", StateDegraded},
		{"последняя операция FAILED_SAFE → degraded", false, false, "rel", up, "FAILED_SAFE", StateDegraded},
		{"последняя операция NEEDS_HUMAN → degraded", false, false, "rel", up, "NEEDS_HUMAN", StateDegraded},
		{"всё в порядке → active", false, false, "rel", up, "SUCCEEDED", StateActive},
		{"БД и page не считаются app-контейнерами", false, false, "rel", []ContainerInfo{
			{Role: "app", Running: true, Health: "healthy"}, {Role: "db", Running: true, Health: "healthy"},
			{Role: "page", Running: false}}, "SUCCEEDED", StateActive},
	}
	for _, c := range cases {
		if got := deriveState(c.disabled, c.frozen, c.active, c.containers, c.lastOp); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// IQD-DASH-003/004/005: обзор, карточка продукта, выключение и включение.
func TestDisableEnableFlow(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	env.seedProduct(t, "demo", "1.0.0", true, "a")
	app := env.addApp("demo", "a", true)
	db := env.addDB("demo")

	// Обзор видит продукт работающим.
	ov, err := env.e.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ov.Counts["total"] != 1 || ov.Counts["active"] != 1 {
		t.Fatalf("counts до выключения: %v", ov.Counts)
	}
	if len(ov.Products) != 1 || ov.Products[0].Containers.Total != 2 || ov.Products[0].Containers.Running != 2 {
		t.Fatalf("сводка продукта: %+v", ov.Products)
	}
	if ov.Products[0].CPUPercent <= 0 || ov.Products[0].MemoryBytes <= 0 {
		t.Fatalf("метрики не собраны: %+v", ov.Products[0])
	}

	detail, err := env.e.ProductDetail(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Product.State != StateActive || len(detail.Containers) != 2 || len(detail.Releases) != 1 {
		t.Fatalf("детали продукта: %+v", detail)
	}

	// Выключение: состояние, флаг, заглушка, остановка app, БД остаётся.
	at, err := env.e.DisableProduct(ctx, "demo")
	if err != nil || at == "" {
		t.Fatalf("DisableProduct: %v", err)
	}
	if env.fake.lookup(app.Name).Running || !env.fake.lookup(db.Name).Running {
		t.Fatal("app должен быть остановлен, БД — остаться запущенной")
	}
	if len(env.fake.stops) != 1 || env.fake.stops[0] != app.Name {
		t.Fatalf("stop-вызовы: %v", env.fake.stops)
	}
	mgr := ingress.NewManager(env.e.D, env.l, env.e.DataDir)
	if !mgr.HasFlag("demo") {
		t.Fatal("флаг flags/demo.on не выставлен")
	}
	page, err := os.ReadFile(mgr.PagesDir() + "/demo/maintenance.html")
	if err != nil || !strings.Contains(string(page), "Сервис временно выключен владельцем") {
		t.Fatalf("заглушка не записана: %v %s", err, page)
	}
	// Повторное выключение идемпотентно: новых stop-вызовов нет.
	if at2, err := env.e.DisableProduct(ctx, "demo"); err != nil || at2 != at {
		t.Fatalf("повторный disable: at=%q err=%v", at2, err)
	}
	if len(env.fake.stops) != 1 {
		t.Fatalf("повторный disable остановил контейнеры ещё раз: %v", env.fake.stops)
	}
	detail, _ = env.e.ProductDetail(ctx, "demo")
	if detail.Product.State != StateDisabled || !detail.Maintenance.Flag {
		t.Fatalf("состояние после выключения: %+v maint=%+v", detail.Product, detail.Maintenance)
	}
	// Аудит: product.disable с via=dashboard.
	var n int
	if err := env.l.DB().QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tool_name='product.disable'
		AND target='demo' AND via='dashboard' AND result='ok'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("аудит product.disable: n=%d err=%v", n, err)
	}

	// Включение: флаг снят, app запущен, health пройден.
	healthy, err := env.e.EnableProduct(ctx, "demo")
	if err != nil || !healthy {
		t.Fatalf("EnableProduct: healthy=%v err=%v", healthy, err)
	}
	if mgr.HasFlag("demo") {
		t.Fatal("флаг не снят после включения")
	}
	if !env.fake.lookup(app.Name).Running {
		t.Fatal("app не запущен")
	}
	if len(env.fake.starts) != 1 || env.fake.starts[0] != app.Name {
		t.Fatalf("start-вызовы: %v", env.fake.starts)
	}
	detail, _ = env.e.ProductDetail(ctx, "demo")
	if detail.Product.State != StateActive {
		t.Fatalf("состояние после включения: %s", detail.Product.State)
	}
	var en int
	if err := env.l.DB().QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tool_name='product.enable'
		AND target='demo' AND result='ok'`).Scan(&en); err != nil || en != 1 {
		t.Fatalf("аудит product.enable: n=%d err=%v", en, err)
	}
}

// IQD-DASH-004: ручные действия запрещены при активной операции (OPERATION_IN_PROGRESS).
func TestDisableBlockedByActiveOperation(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	env.seedProduct(t, "demo", "1.0.0", true, "a")
	env.addApp("demo", "a", true)
	if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO operations(operation_id,product_id,environment,kind,status,
		actor_id,idempotency_key,request_hash,started_at,updated_at)
		VALUES('op_busy','demo','production','deploy','RUNNING','dashboard','op_busy','h','t','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.DisableProduct(ctx, "demo"); err == nil || !strings.Contains(err.Error(), "OPERATION_IN_PROGRESS") {
		t.Fatalf("ожидался OPERATION_IN_PROGRESS: %v", err)
	}
	if _, err := env.e.EnableProduct(ctx, "demo"); err == nil || !strings.Contains(err.Error(), "OPERATION_IN_PROGRESS") {
		t.Fatalf("enable: ожидался OPERATION_IN_PROGRESS: %v", err)
	}
	if len(env.fake.stops) != 0 {
		t.Fatalf("при активной операции контейнеры не должны останавливаться: %v", env.fake.stops)
	}
}

// Включение при неудачном health: состояние enabled, healthy=false, ошибка с причиной.
func TestEnableUnhealthy(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	env.seedProduct(t, "demo", "1.0.0", true, "a")
	app := env.addApp("demo", "a", false)
	app.StayDown = true
	if _, err := env.e.DisableProduct(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	healthy, err := env.e.EnableProduct(ctx, "demo")
	if healthy || err == nil || !strings.Contains(err.Error(), "контейнер завершился") {
		t.Fatalf("ожидался unhealthy: healthy=%v err=%v", healthy, err)
	}
	var n int
	_ = env.l.DB().QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tool_name='product.enable'
		AND target='demo' AND result='unhealthy'`).Scan(&n)
	if n != 1 {
		t.Fatalf("аудит product.enable/unhealthy: %d", n)
	}
}

// Заморозка и владельческая страница-заглушка.
func TestFreezeAndMaintenancePage(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	env.seedProduct(t, "demo", "1.0.0", true, "a")
	env.addApp("demo", "a", true)
	if err := env.e.SetFreeze(ctx, "demo", true); err != nil {
		t.Fatal(err)
	}
	detail, _ := env.e.ProductDetail(ctx, "demo")
	if detail.Product.State != StateFrozen || !detail.Product.Frozen {
		t.Fatalf("после заморозки: %+v", detail.Product)
	}
	if err := env.e.SetFreeze(ctx, "demo", false); err != nil {
		t.Fatal(err)
	}
	clean, err := env.e.SetMaintenancePage(ctx, "demo", `<h2>Идут работы</h2><script>x()</script>`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(clean, "script") || !strings.Contains(clean, "Идут работы") {
		t.Fatalf("санитизация страницы: %q", clean)
	}
	detail, _ = env.e.ProductDetail(ctx, "demo")
	if !detail.Maintenance.Custom || !strings.Contains(detail.Maintenance.Page, "Идут работы") {
		t.Fatalf("владельческая страница не видна в деталях: %+v", detail.Maintenance)
	}
	if _, err := env.e.SetMaintenancePage(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	detail, _ = env.e.ProductDetail(ctx, "demo")
	if detail.Maintenance.Custom {
		t.Fatal("пустая страница должна возвращать встроенный шаблон")
	}
}

// IQD-DASH-009/011: регистрация релиза из дашборда и проверка манифеста.
func TestRegisterReleaseFromDashboard(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	m := testManifest(t, "redis-cache", "7.2.1", false)
	raw, _ := json.Marshal(m)
	if _, issues := env.e.ValidateManifest(ctx, raw); len(issues) != 0 {
		t.Fatalf("валидный манифест отклонён: %+v", issues)
	}
	res, issues, err := env.e.RegisterRelease(ctx, raw, "dashboard")
	if err != nil || len(issues) != 0 {
		t.Fatalf("RegisterRelease: %v %+v", err, issues)
	}
	if res.ReleaseID == "" || !res.ProductCreated || res.Version != "7.2.1" {
		t.Fatalf("результат регистрации: %+v", res)
	}
	// Продукт, окружение и scope созданы.
	var products, envs, scopes int
	_ = env.l.DB().QueryRowContext(ctx, `SELECT count(*) FROM products WHERE product_id='redis-cache'`).Scan(&products)
	_ = env.l.DB().QueryRowContext(ctx, `SELECT count(*) FROM environments WHERE product_id='redis-cache' AND environment='production'`).Scan(&envs)
	_ = env.l.DB().QueryRowContext(ctx, `SELECT count(*) FROM scopes WHERE name='product:redis-cache'`).Scan(&scopes)
	if products != 1 || envs != 1 || scopes != 1 {
		t.Fatalf("продукт/окружение/scope: %d %d %d", products, envs, scopes)
	}
	// Повторная регистрация идемпотентна.
	res2, issues2, err := env.e.RegisterRelease(ctx, raw, "dashboard")
	if err != nil || len(issues2) != 0 || !res2.AlreadyRegistered || res2.ReleaseID != res.ReleaseID {
		t.Fatalf("повторная регистрация: %+v %+v %v", res2, issues2, err)
	}
	// Другая версия того же продукта — новый релиз без повторного создания продукта.
	m.Version = "7.2.2"
	raw2, _ := json.Marshal(m)
	res3, issues3, err := env.e.RegisterRelease(ctx, raw2, "dashboard")
	if err != nil || len(issues3) != 0 || res3.ProductCreated || res3.ReleaseID == res.ReleaseID {
		t.Fatalf("второй релиз: %+v %+v %v", res3, issues3, err)
	}
	// Некорректный манифест — список ошибок, без записи.
	bad := []byte(`{"api_version":"iqd/v1","product_id":"BAD ID","version":"1","profile":"nope"}`)
	if _, issues := env.e.ValidateManifest(ctx, bad); len(issues) == 0 {
		t.Fatal("некорректный манифест должен возвращать ошибки")
	}
	// Грант требуется для домена.
	md := testManifest(t, "shop-web", "1.0.0", false)
	md.Network.Domains = []string{"shop.example.com"}
	rawD, _ := json.Marshal(md)
	_, issues = env.e.ValidateManifest(ctx, rawD)
	if len(issues) == 0 || issues[0].Code != "GRANT_REQUIRED" {
		t.Fatalf("ожидался GRANT_REQUIRED: %+v", issues)
	}
}

// ADR-117: проверка образа из реестра закрепляет digest.
func TestResolveImage(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	info, err := env.e.ResolveImage(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatal(err)
	}
	if info.Digest != env.fake.repoDigest || info.Image != "redis" || info.SizeBytes == 0 || info.Platform != "linux/amd64" {
		t.Fatalf("ResolveImage: %+v", info)
	}
	// Закреплённая ссылка сохраняет свой digest.
	pinned := "redis@" + env.fake.repoDigest
	info, err = env.e.ResolveImage(ctx, pinned)
	if err != nil || info.Digest != env.fake.repoDigest {
		t.Fatalf("pinned: %+v %v", info, err)
	}
	// Образ без RepoDigest (локальный) не принимается.
	env.fake.digestErr = true
	if _, err := env.e.ResolveImage(ctx, "local/build:latest"); err == nil {
		t.Fatal("образ без digest должен отклоняться")
	}
	// Пустая ссылка.
	if _, err := env.e.ResolveImage(ctx, "  "); err == nil {
		t.Fatal("пустая ссылка должна отклоняться")
	}
}

// Выкладка из дашборда: ошибки предусловий и идемпотентность операции.
func TestDashboardDeployPreconditions(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	if _, _, err := env.e.DashboardDeploy(ctx, "nope", "rel_x", "op_key_1"); err == nil || !strings.Contains(err.Error(), "NOT_FOUND") {
		t.Fatalf("неизвестный продукт: %v", err)
	}
	env.seedProduct(t, "demo", "1.0.0", true, "a")
	// Релиз не принадлежит продукту → операция FAILED_SAFE, ошибка NOT_FOUND.
	res, _, err := env.e.DashboardDeploy(ctx, "demo", "rel_other", "op_key_2")
	if err == nil || res.OperationID != "op_key_2" {
		t.Fatalf("чужой релиз: res=%+v err=%v", res, err)
	}
	if code, status := DeployErrorCode(err); code != "NOT_FOUND" || status != 404 {
		t.Fatalf("код ошибки: %s %d", code, status)
	}
	// Некорректный ключ идемпотентности.
	if _, _, err := env.e.DashboardDeploy(ctx, "demo", "rel_test_demo", "bad key!"); err == nil {
		t.Fatal("ключ с пробелом должен отклоняться")
	}
	// Замороженный продукт.
	if err := env.e.SetFreeze(ctx, "demo", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.e.DashboardDeploy(ctx, "demo", "rel_test_demo", "op_key_3"); err == nil || DeployErrorCodeMust(err, "FROZEN", 409) == false {
		t.Fatalf("заморозка: %v", err)
	}
}

func DeployErrorCodeMust(err error, wantCode string, wantStatus int) bool {
	c, s := DeployErrorCode(err)
	return c == wantCode && s == wantStatus
}

// Резолв операции NEEDS_HUMAN и список операций с фильтрами.
func TestOperationsResolve(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	env.seedProduct(t, "demo", "1.0.0", true, "a")
	if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO operations(operation_id,product_id,environment,kind,status,
		actor_id,idempotency_key,request_hash,started_at,updated_at)
		VALUES('op_human','demo','production','deploy','NEEDS_HUMAN','dashboard','op_human','h','t','t')`); err != nil {
		t.Fatal(err)
	}
	ops, err := env.e.Operations(ctx, "active", "demo", 10)
	if err != nil || len(ops) != 1 || ops[0].ID != "op_human" {
		t.Fatalf("активные операции: %+v %v", ops, err)
	}
	if err := env.e.ResolveOperation(ctx, "op_human", "проверено вручную"); err != nil {
		t.Fatal(err)
	}
	op, err := env.e.GetOperation(ctx, "op_human")
	if err != nil || op.Status != "RESOLVED" {
		t.Fatalf("после resolve: %+v %v", op, err)
	}
	if err := env.e.ResolveOperation(ctx, "op_human", "повтор"); err == nil {
		t.Fatal("повторный resolve должен отклоняться")
	}
	// Операции продукта попадают в карточку.
	detail, _ := env.e.ProductDetail(ctx, "demo")
	if len(detail.Operations) != 1 {
		t.Fatalf("операции в карточке: %+v", detail.Operations)
	}
}

// Секреты продукта и гранты видны через ledger.
func TestProductDetailDBAndDomains(t *testing.T) {
	env := newDashboardEnv(t)
	ctx := context.Background()
	m := testManifest(t, "shop", "1.0.0", true)
	m.DB = &manifest.DB{Mode: "bundled", Engine: "postgres", TargetVersion: 2, MinCompatibleVersion: 1, BackwardCompatible: true, URLEnv: "DATABASE_URL"}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
		VALUES('shop','worker_service','signed',?)`, ts); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	if _, err := env.l.DB().ExecContext(ctx, `INSERT INTO releases(release_id,product_id,version,image_digest,
		manifest_hash,manifest_json,schema_version,created_at) VALUES('rel_shop','shop','1.0.0',?,?,?,2,?)`,
		m.Artifact.Digest, "h", string(raw), ts); err != nil {
		t.Fatal(err)
	}
	if _, err := env.l.DB().ExecContext(ctx, `UPDATE products SET active_release_id='rel_shop' WHERE product_id='shop'`); err != nil {
		t.Fatal(err)
	}
	env.addApp("shop", "a", true)
	env.addDB("shop")
	detail, err := env.e.ProductDetail(ctx, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if detail.DB == nil || detail.DB["mode"] != "bundled" || detail.DB["engine"] != "postgres" {
		t.Fatalf("db в деталях: %+v", detail.DB)
	}
	if len(detail.Domains) != 0 {
		t.Fatalf("домены: %v", detail.Domains)
	}
}
