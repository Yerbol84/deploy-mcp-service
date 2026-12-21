package ingress

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// IQD-MNT-001/002: Caddyfile строится из сайтов — hosts, слот/upstream, несколько доменов,
// заглушка 503 с Retry-After/no-store и путями флагов/страниц.
func TestGenerateCaddyfile(t *testing.T) {
	sites := []Site{
		{Host: "billing.example.com", Product: "billing", Upstream: "iqd-billing-production-a:8080", RetryAfter: 45},
		{Host: "billing2.example.com", Product: "billing", Upstream: "iqd-billing-production-a:8080", RetryAfter: 45},
		{Host: "api.example.com", Product: "api", Upstream: "iqd-api-production-b:9000", RetryAfter: 30},
	}
	got := GenerateCaddyfile(sites)
	for _, want := range []string{
		"http://billing.example.com {", "http://billing2.example.com {", "http://api.example.com {",
		"reverse_proxy iqd-billing-production-a:8080", "reverse_proxy iqd-api-production-b:9000",
		"header_up X-Forwarded-Proto https",
		"Retry-After \"45\"", "Retry-After \"30\"", "Cache-Control \"no-store\"",
		"root /srv/iqd/flags", "try_files /billing.on", "root * /srv/iqd/pages/billing",
		"rewrite * /maintenance.html", "handle_errors 503", "admin unix//run/caddy/admin.sock",
		"http_port 8080",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Caddyfile не содержит %q:\n%s", want, got)
		}
	}
	// Детерминированный порядок: billing раньше api? сортировка по host.
	if strings.Index(got, "http://api.example.com") > strings.Index(got, "http://billing.example.com") {
		t.Fatalf("сайты должны сортироваться по host:\n%s", got)
	}
	// Удалённый/выключенный продукт не попадает в конфиг.
	if strings.Contains(got, "removed.example.com") || strings.Contains(got, "disabled.example.com") {
		t.Fatalf("в конфиге лишний продукт:\n%s", got)
	}
}

func testLedgerWithProducts(t *testing.T) *ledger.Ledger {
	t.Helper()
	ctx := context.Background()
	l, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	add := func(product, releaseID, version, slot, upstream string, domains []string, edgeEnabled int) {
		m := manifest.Manifest{
			APIVersion: "iqd/v1", ProductID: product, Version: version, Profile: "stateless_web_api",
			Artifact:   manifest.Artifact{Image: "img", Digest: "sha256:" + strings.Repeat("a", 64), Platform: "linux/amd64"},
			Resources:  manifest.Resource{CPUs: 0.5, MemoryLimit: "128M", PidsLimit: 64},
			Health:     manifest.Health{Type: "http", Path: "/healthz"},
			Network:    manifest.Network{InternalPort: 8080, Expose: true, Egress: "internet", Domains: domains},
			RetryAfter: 42,
		}
		raw, _ := json.Marshal(m)
		if _, err := l.DB().Exec(`INSERT INTO products(product_id,profile,deploy_policy,created_at)
			VALUES(?,'stateless_web_api','signed','t')`, product); err != nil {
			t.Fatal(err)
		}
		if releaseID != "" {
			if _, err := l.DB().Exec(`INSERT INTO releases(release_id,product_id,version,image_digest,manifest_hash,
				manifest_json,created_at) VALUES(?,?,?,?,?,?,'t')`, releaseID, product, version, m.Artifact.Digest, releaseID, string(raw)); err != nil {
				t.Fatal(err)
			}
			if _, err := l.DB().Exec(`UPDATE products SET active_release_id=? WHERE product_id=?`, releaseID, product); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := l.DB().Exec(`INSERT INTO environments(product_id,environment,domain,edge_enabled,created_at)
			VALUES(?,'production',?,?, 't')`, product, nullableHost(domains), edgeEnabled); err != nil {
			t.Fatal(err)
		}
		if slot != "" {
			if _, err := l.DB().Exec(`INSERT INTO edge_state(kind,key,value,updated_at) VALUES('active_slot',?,?,'t')`,
				product+"/production", slot); err != nil {
				t.Fatal(err)
			}
		}
		if upstream != "" {
			if _, err := l.DB().Exec(`INSERT INTO edge_state(kind,key,value,updated_at) VALUES('upstream',?,?,'t')`,
				product+"/production", upstream); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("active", "rel-active", "1.0.0", "b", "iqd-active-production-b:8080",
		[]string{"active.example.com", "www.active.example.com"}, 1)
	add("disabled", "rel-disabled", "1.0.0", "a", "iqd-disabled-production-a:8080",
		[]string{"disabled.example.com"}, 0)
	add("noactive", "", "1.0.0", "a", "", []string{"removed.example.com"}, 1)
	add("noslot", "rel-noslot", "1.0.0", "", "", []string{"noslot.example.com"}, 1)
	return l
}

func nullableHost(domains []string) any {
	if len(domains) == 0 {
		return nil
	}
	return domains[0]
}

// Ворк 012: LoadSites берёт только активные продукты с доменами и слотом/upstream.
func TestLoadSitesFromLedger(t *testing.T) {
	l := testLedgerWithProducts(t)
	sites, err := LoadSites(context.Background(), l)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 2 {
		t.Fatalf("ожидалось 2 сайта (два домена active): %+v", sites)
	}
	hosts := map[string]Site{}
	for _, s := range sites {
		hosts[s.Host] = s
	}
	s, ok := hosts["active.example.com"]
	if !ok || s.Product != "active" || s.Upstream != "iqd-active-production-b:8080" || s.RetryAfter != 42 {
		t.Fatalf("active site: %+v", s)
	}
	if _, ok := hosts["www.active.example.com"]; !ok {
		t.Fatalf("второй домен продукта потерян: %+v", sites)
	}
	for _, bad := range []string{"disabled.example.com", "removed.example.com", "noslot.example.com"} {
		if _, ok := hosts[bad]; ok {
			t.Fatalf("выключенный/удалённый/без слота продукт попал в маршруты: %s", bad)
		}
	}
}

// IQD-MNT-003: fallback-страница самодостаточна (без скриптов и внешних ресурсов).
func TestEnsurePageFallback(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{DataDir: dir}
	if err := m.EnsurePage(context.Background(), "demo", "", ""); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "pages", "demo", "maintenance.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	if !strings.Contains(page, "Service temporarily unavailable") {
		t.Fatalf("fallback page: %s", page)
	}
	for _, bad := range []string{"<script", "http://", "https://"} {
		if strings.Contains(page, bad) {
			t.Fatalf("страница не самодостаточна, содержит %q", bad)
		}
	}
}

// Ворк 012: без записи upstream в edge_state адрес строится из active_slot:
// iqd-<product>-production-<slot>:<internal_port>.
func TestLoadSitesUsesActiveSlot(t *testing.T) {
	ctx := context.Background()
	l, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	m := manifest.Manifest{
		APIVersion: "iqd/v1", ProductID: "demo", Version: "1.0.0", Profile: "stateless_web_api",
		Artifact:   manifest.Artifact{Image: "img", Digest: "sha256:" + strings.Repeat("a", 64), Platform: "linux/amd64"},
		Resources:  manifest.Resource{CPUs: 0.5, MemoryLimit: "128M", PidsLimit: 64},
		Health:     manifest.Health{Type: "http", Path: "/healthz"},
		Network:    manifest.Network{InternalPort: 9090, Expose: true, Egress: "internet", Domains: []string{"demo.example.com"}},
		RetryAfter: 30,
	}
	raw, _ := json.Marshal(m)
	mustExec := func(q string, args ...any) {
		if _, err := l.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO products(product_id,profile,deploy_policy,created_at) VALUES('demo','stateless_web_api','signed','t')`)
	mustExec(`INSERT INTO releases(release_id,product_id,version,image_digest,manifest_hash,manifest_json,created_at)
		VALUES('rel-demo','demo','1.0.0',?,'h',?,'t')`, m.Artifact.Digest, string(raw))
	mustExec(`UPDATE products SET active_release_id='rel-demo' WHERE product_id='demo'`)
	mustExec(`INSERT INTO environments(product_id,environment,domain,edge_enabled,created_at)
		VALUES('demo','production','demo.example.com',1,'t')`)
	mustExec(`INSERT INTO edge_state(kind,key,value,updated_at) VALUES('active_slot','demo/production','b','t')`)
	sites, err := LoadSites(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 || sites[0].Host != "demo.example.com" ||
		sites[0].Upstream != "iqd-demo-production-b:9090" || sites[0].RetryAfter != 30 {
		t.Fatalf("сайты по active_slot: %+v", sites)
	}
}

// Ворк 012: `edge caddy off` (caddy_enabled=0) отключает сверку Caddy при старте/деплое.
func TestEnsureRespectsDisabled(t *testing.T) {
	l := testLedgerWithProducts(t)
	ctx := context.Background()
	if _, err := l.DB().Exec(`INSERT INTO edge_state(kind,key,value,updated_at)
		VALUES('edge','caddy_enabled','0','t')`); err != nil {
		t.Fatal(err)
	}
	m := &Manager{L: l, DataDir: t.TempDir()}
	if !m.Disabled(ctx) {
		t.Fatal("Disabled должен видеть caddy_enabled=0")
	}
	if err := m.Ensure(ctx); err != nil {
		t.Fatalf("при выключенном Caddy Ensure — no-op: %v", err)
	}
}

// Ворк 012: Ensure создаёт iqd-edge без bind-путей хоста, копирует Caddyfile/страницы
// архивом, публикует 127.0.0.1:18080 и подключает Caddy к edge-сети продукта.
func TestEnsureCreatesCaddyContainer(t *testing.T) {
	l := testLedgerWithProducts(t)
	var (
		mu         sync.Mutex
		createBody map[string]any
		files      map[string]string
		connects   []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/containers/iqd-edge/json":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"no such container"}`))
		case r.Method == http.MethodGet && p == "/containers/iqd-caddy-validate/json":
			_, _ = w.Write([]byte(`{"Id":"v1","State":{"Status":"exited","Running":false,"ExitCode":0}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/images/"):
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/containers/"):
			w.WriteHeader(204)
		case r.Method == http.MethodPost && p == "/containers/create":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			name := r.URL.Query().Get("name")
			id := "c1"
			if name == "iqd-caddy-validate" {
				id = "v1"
			} else {
				mu.Lock()
				createBody = body
				mu.Unlock()
			}
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"Id":"` + id + `"}`))
		case r.Method == http.MethodPut && strings.HasSuffix(p, "/archive"):
			if strings.Contains(p, "/c1/") {
				got := map[string]string{}
				tr := tar.NewReader(r.Body)
				for {
					h, err := tr.Next()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatalf("tar: %v", err)
					}
					b, _ := io.ReadAll(tr)
					got[h.Name] = string(b)
				}
				mu.Lock()
				files = got
				mu.Unlock()
			}
			w.WriteHeader(200)
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/start"):
			w.WriteHeader(204)
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/"):
			_, _ = w.Write([]byte(`{"Id":"net"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/connect"):
			var b struct {
				Container string `json:"Container"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			connects = append(connects, p+"->"+b.Container)
			mu.Unlock()
			w.WriteHeader(200)
		default:
			t.Errorf("неожиданный вызов %s %s", r.Method, p)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	m := NewManager(docker.NewHTTP(srv.URL), l, t.TempDir())
	if err := m.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if createBody["Image"] != DefaultCaddyImage {
		t.Fatalf("образ: %v", createBody["Image"])
	}
	hc := createBody["HostConfig"].(map[string]any)
	if b, ok := hc["Binds"]; ok && b != nil {
		if arr, _ := b.([]any); len(arr) != 0 {
			t.Fatalf("Caddy не должен монтировать пути хоста: %v", b)
		}
	}
	pb := hc["PortBindings"].(map[string]any)["8080/tcp"].([]any)
	b0 := pb[0].(map[string]any)
	if b0["HostIp"] != "127.0.0.1" || b0["HostPort"] != "18080" {
		t.Fatalf("публикация: %v", b0)
	}
	if !strings.Contains(files["etc/caddy/Caddyfile"], "http://active.example.com") {
		t.Fatalf("Caddyfile не доставлен: %v", files)
	}
	if !strings.Contains(files["srv/iqd/pages/active/maintenance.html"], "Service temporarily unavailable") {
		t.Fatalf("страница техработ не доставлена: %v", files)
	}
	if len(connects) != 1 || connects[0] != "/networks/iqd_active_edge/connect->iqd-edge" {
		t.Fatalf("подключение к edge-сети: %v", connects)
	}
}
