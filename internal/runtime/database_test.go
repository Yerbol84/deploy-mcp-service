package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// Ворк 014: миграции запускаются только при объявленной migrate_command и подходящем
// профиле/режиме БД; GRANT_REQUIRED классифицируется как NEEDS_HUMAN/authorize.
func TestShouldMigrateAndClassify(t *testing.T) {
	base := manifest.Manifest{Profile: "stateful_with_bundled_db",
		DB: &manifest.DB{Mode: "bundled", Engine: "postgres", MigrateCommand: []string{"migrate"}}}
	if !shouldMigrate(base) {
		t.Fatal("bundled stateful с migrate_command должен мигрировать")
	}
	noCmd := base
	dbCopy := *base.DB
	dbCopy.MigrateCommand = nil
	noCmd.DB = &dbCopy
	if shouldMigrate(noCmd) {
		t.Fatal("без migrate_command миграции пропускаются")
	}
	ext := manifest.Manifest{Profile: "stateless_with_external_db",
		DB: &manifest.DB{Mode: "external", Engine: "postgres", MigrateCommand: []string{"migrate"}}}
	if !shouldMigrate(ext) {
		t.Fatal("внешняя БД с migrate_command должна мигрировать")
	}
	noDB := manifest.Manifest{Profile: "stateless_with_bundled_db"}
	if shouldMigrate(noDB) {
		t.Fatal("без db миграции не выполняются")
	}
	if st, step := classify(&GrantRequiredError{Missing: []string{"domain api.example.com"}}); st != "NEEDS_HUMAN" || step != "authorize" {
		t.Fatalf("classify(GRANT_REQUIRED) = %s/%s", st, step)
	}
	if st, step := classify(ErrGrantRequired); st != "NEEDS_HUMAN" || step != "authorize" {
		t.Fatalf("classify(ErrGrantRequired) = %s/%s", st, step)
	}
}

// Идентификаторы БД валидны для PostgreSQL, URL экранирует пароль, init SQL не содержит
// пароль в тексте и выдаёт приложению только DML-права.
func TestPostgresIdentifiersURLAndInitSQL(t *testing.T) {
	dbName, appRole, migratorRole := dbIdentifiers("My-Product")
	if dbName != "iqd_my_product" || appRole != "iqd_my_product_app" || migratorRole != "iqd_my_product_migrator" {
		t.Fatalf("идентификаторы: %s %s %s", dbName, appRole, migratorRole)
	}
	u := postgresURL(appRole, "p@ss/w:rd", "iqd-my-product-production-db", 5432, dbName)
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "postgresql" || parsed.Host != "iqd-my-product-production-db:5432" || parsed.Path != "/iqd_my_product" {
		t.Fatalf("URL: %s", u)
	}
	if parsed.Query().Get("sslmode") != "disable" {
		t.Fatalf("bundled URL must disable TLS (postgres without TLS): %s", u)
	}
	if pw, _ := parsed.User.Password(); pw != "p@ss/w:rd" {
		t.Fatalf("пароль в URL искажён: %s", u)
	}
	sqlText := buildInitSQL(dbName, appRole, migratorRole)
	for _, want := range []string{
		"current_setting('iqd.app_password')",
		"CREATE ROLE %I LOGIN PASSWORD %L",
		"GRANT CONNECT ON DATABASE %I TO %I",
		"REVOKE CREATE ON SCHEMA public FROM %I",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO %I",
		"ALTER DEFAULT PRIVILEGES FOR ROLE %I IN SCHEMA public",
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("init SQL не содержит %q:\n%s", want, sqlText)
		}
	}
}

// Ворк 014: bundled postgres — пароли генерируются один раз и хранятся в secrets,
// URL собираются для app и migrator; external — из <product>/db_url с учётом пина версии.
func TestDBURLsBundledAndExternal(t *testing.T) {
	ctx := context.Background()
	e, _, s := engineForTest(t)

	m := manifest.Manifest{ProductID: "p", DB: &manifest.DB{Mode: "bundled", Engine: "postgres", URLEnv: "DATABASE_URL"}}
	dbe, err := e.dbURLs(ctx, "p", "production", m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dbe.AppURL, "postgresql://iqd_p_app:") ||
		!strings.Contains(dbe.AppURL, "@iqd-p-production-db:5432/iqd_p") {
		t.Fatalf("app URL: %s", dbe.AppURL)
	}
	if !strings.HasPrefix(dbe.MigratorURL, "postgresql://iqd_p_migrator:") {
		t.Fatalf("migrator URL: %s", dbe.MigratorURL)
	}
	appV, err := s.Latest(ctx, "p/db_app_password")
	if err != nil || appV != 1 {
		t.Fatalf("db_app_password: v=%d err=%v", appV, err)
	}
	migV, err := s.Latest(ctx, "p/db_migrator_password")
	if err != nil || migV != 1 {
		t.Fatalf("db_migrator_password: v=%d err=%v", migV, err)
	}
	appPW, _ := s.Get(ctx, "p/db_app_password", 1)
	migPW, _ := s.Get(ctx, "p/db_migrator_password", 1)
	if appPW == migPW || len(appPW) < 32 {
		t.Fatal("пароли ролей должны быть разными и достаточной длины")
	}
	// Повторный вызов не создаёт новых версий секретов.
	if _, err := e.dbURLs(ctx, "p", "production", m, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Latest(ctx, "p/db_app_password"); v != 1 {
		t.Fatalf("повторный вызов создал версию %d", v)
	}

	ext := manifest.Manifest{ProductID: "p", DB: &manifest.DB{Mode: "external", Engine: "postgres"}}
	if _, err := e.dbURLs(ctx, "p", "production", ext, nil); err == nil || !strings.Contains(err.Error(), "SECRET_MISSING") {
		t.Fatalf("без db_url ожидалась SECRET_MISSING: %v", err)
	}
	v1, err := s.Set(ctx, "p/db_url", "postgresql://u:p@db.example.com:5432/app")
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.Set(ctx, "p/db_url", "postgresql://u:p@db2.example.com:5432/app")
	if err != nil {
		t.Fatal(err)
	}
	dbe, err = e.dbURLs(ctx, "p", "production", ext, map[string]int{"p/db_url": v1})
	if err != nil {
		t.Fatal(err)
	}
	if dbe.AppURL != "postgresql://u:p@db.example.com:5432/app" || dbe.MigratorURL != dbe.AppURL {
		t.Fatalf("external pinned URL: %+v", dbe)
	}
	dbe, err = e.dbURLs(ctx, "p", "production", ext, map[string]int{"p/db_url": v2})
	if err != nil || dbe.AppURL != "postgresql://u:p@db2.example.com:5432/app" {
		t.Fatalf("external v2 URL: %+v %v", dbe, err)
	}
	refs := secretRefsOf(ext)
	if len(refs) != 1 || refs[0] != "p/db_url" {
		t.Fatalf("secretRefsOf(external) = %v", refs)
	}
}

// Work 013: host-network продукт не находится в int-сети и не резолвит DNS-имя
// контейнера БД; URL получает IP контейнера БД (bundledDBHost).
func TestBundledDBHostForHostNetwork(t *testing.T) {
	ctx := context.Background()
	e, _, _ := engineForTest(t)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/containers/iqd-p-production-db/json" {
			_, _ = w.Write([]byte(`{"Id":"db1","State":{"Running":true},"NetworkSettings":{"Networks":{"iqd_p_int":{"IPAddress":"192.168.96.7"}}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"no such container"}`))
	}))
	defer ts.Close()
	e.D = docker.NewHTTP(ts.URL)
	host, err := e.bundledDBHost(ctx, "p", "production")
	if err != nil || host != "192.168.96.7" {
		t.Fatalf("bundledDBHost: %q %v", host, err)
	}
	m := manifest.Manifest{ProductID: "p", Network: manifest.Network{Host: true},
		DB: &manifest.DB{Mode: "bundled", Engine: "postgres", URLEnv: "DATABASE_URL"}}
	dbe, err := e.dbURLsForHost(ctx, "p", "production", m, nil, host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dbe.AppURL, "@192.168.96.7:5432/iqd_p") ||
		!strings.Contains(dbe.MigratorURL, "@192.168.96.7:5432/iqd_p") {
		t.Fatalf("URL host-network должен использовать IP БД: %s / %s", dbe.AppURL, dbe.MigratorURL)
	}
}

type dockerCapture struct {
	mu          sync.Mutex
	createBody  map[string]any
	createQuery url.Values
	execCreate  []map[string]any
	execIDs     int
}

func (c *dockerCapture) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasPrefix(p, "/images/"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case strings.HasPrefix(p, "/containers/create"):
			c.mu.Lock()
			c.createQuery = r.URL.Query()
			_ = json.Unmarshal(body, &c.createBody)
			c.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"dbid"}`))
		case strings.HasSuffix(p, "/start") && strings.HasPrefix(p, "/containers/"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(p, "/exec"):
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			c.mu.Lock()
			c.execCreate = append(c.execCreate, m)
			c.execIDs++
			id := "ex" + string(rune('0'+c.execIDs))
			c.mu.Unlock()
			_, _ = w.Write([]byte(`{"Id":"` + id + `"}`))
		case strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/start"):
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/json"):
			_, _ = w.Write([]byte(`{"ExitCode":0,"Running":false}`))
		case strings.HasPrefix(p, "/containers/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"no such container"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// Ворк 014: контейнер встроенной БД создаётся с правильными именем, образом, env,
// метками, сетью int, томом, ресурсами и restart-политикой; готовность и init SQL
// выполняются через docker exec, пароли не попадают в argv.
func TestBundledPostgresContainerSpec(t *testing.T) {
	ctx := context.Background()
	e, _, s := engineForTest(t)
	cap := &dockerCapture{}
	ts := httptest.NewServer(cap.handler())
	defer ts.Close()
	e.D = docker.NewHTTP(ts.URL)

	m := manifest.Manifest{ProductID: "p", DB: &manifest.DB{
		Mode: "bundled", Engine: "postgres",
		Resources: &manifest.Resource{CPUs: 0.25, MemoryLimit: "128M", MemoryRes: "64M", PidsLimit: 64},
	}}
	if err := e.ensureBundledPostgres(ctx, "p", "production", m); err != nil {
		t.Fatal(err)
	}
	if got := cap.createQuery.Get("name"); got != "iqd-p-production-db" {
		t.Fatalf("имя контейнера БД: %q", got)
	}
	if cap.createBody["Image"] != DefaultPostgresImage {
		t.Fatalf("образ БД: %v", cap.createBody["Image"])
	}
	labels, _ := cap.createBody["Labels"].(map[string]any)
	if labels["iqd.managed"] != "true" || labels["iqd.product"] != "p" || labels["iqd.role"] != "db" {
		t.Fatalf("метки БД: %v", labels)
	}
	envList, _ := cap.createBody["Env"].([]any)
	envMap := map[string]string{}
	for _, x := range envList {
		k, v, _ := strings.Cut(x.(string), "=")
		envMap[k] = v
	}
	if envMap["POSTGRES_USER"] != "iqd_p_migrator" || envMap["POSTGRES_DB"] != "iqd_p" {
		t.Fatalf("env БД: %v", envMap)
	}
	migPW, _ := s.Get(ctx, "p/db_migrator_password", 1)
	if envMap["POSTGRES_PASSWORD"] != migPW {
		t.Fatal("POSTGRES_PASSWORD не совпадает с секретом мигратора")
	}
	hc, _ := cap.createBody["HostConfig"].(map[string]any)
	if hc["Memory"].(float64) != 128<<20 || hc["MemoryReservation"].(float64) != 64<<20 {
		t.Fatalf("memory: %v/%v", hc["Memory"], hc["MemoryReservation"])
	}
	if hc["PidsLimit"].(float64) != 64 || hc["NanoCpus"].(float64) != 250000000 {
		t.Fatalf("cpu/pids: %v/%v", hc["NanoCpus"], hc["PidsLimit"])
	}
	rp, _ := hc["RestartPolicy"].(map[string]any)
	if rp["Name"] != "unless-stopped" {
		t.Fatalf("restart policy: %v", rp)
	}
	binds, _ := hc["Binds"].([]any)
	if len(binds) != 1 || binds[0] != "iqd_p_production_db:/var/lib/postgresql/data:rw" {
		t.Fatalf("том БД: %v", binds)
	}
	nc, _ := cap.createBody["NetworkingConfig"].(map[string]any)
	ep, _ := nc["EndpointsConfig"].(map[string]any)
	if _, ok := ep["iqd_p_int"]; !ok || len(ep) != 1 {
		t.Fatalf("БД должна быть только в int-сети: %v", ep)
	}
	if len(cap.execCreate) != 2 {
		t.Fatalf("ожидались 2 exec (pg_isready + psql): %d", len(cap.execCreate))
	}
	readyCmd, _ := cap.execCreate[0]["Cmd"].([]any)
	if len(readyCmd) == 0 || readyCmd[0] != "pg_isready" {
		t.Fatalf("первый exec: %v", readyCmd)
	}
	readyJoined := ""
	for _, x := range readyCmd {
		readyJoined += " " + x.(string)
	}
	if !strings.Contains(readyJoined, "-h 127.0.0.1") {
		t.Fatalf("pg_isready должен проверять TCP (не временный initdb-сокет): %v", readyCmd)
	}
	initEnv, _ := cap.execCreate[1]["Env"].([]any)
	joined := ""
	for _, x := range initEnv {
		joined += x.(string) + "\n"
	}
	appPW, _ := s.Get(ctx, "p/db_app_password", 1)
	if !strings.Contains(joined, "PGPASSWORD="+migPW) || !strings.Contains(joined, "PGOPTIONS=-c iqd.app_password="+appPW) {
		t.Fatalf("env psql: %s", joined)
	}
	initCmd, _ := cap.execCreate[1]["Cmd"].([]any)
	sqlArg := initCmd[len(initCmd)-1].(string)
	if strings.Contains(sqlArg, appPW) || strings.Contains(sqlArg, migPW) {
		t.Fatal("пароль не должен передаваться в argv psql")
	}
}

// Ворк 013: потребитель подключается к edge-сети провайдера (создаётся при отсутствии),
// имена сетей — iqd_<provider>_edge.
func TestConnectDependencyNetworks(t *testing.T) {
	ctx := context.Background()
	e, _, _ := engineForTest(t)
	var (
		mu       sync.Mutex
		created  []string
		connects []string
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		case r.Method == http.MethodPost && p == "/networks/create":
			var b struct {
				Name string `json:"Name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			created = append(created, b.Name)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"net"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/connect"):
			var b struct {
				Container string `json:"Container"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			connects = append(connects, strings.TrimSuffix(strings.TrimPrefix(p, "/networks/"), "/connect")+"->"+b.Container)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	e.D = docker.NewHTTP(ts.URL)

	m := manifest.Manifest{ProductID: "consumer", Network: manifest.Network{
		DependsOn: []manifest.Dependency{{Product: "provider", Port: 8080}},
	}}
	if err := e.connectDependencyNetworks(ctx, "cid-consumer", m); err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 || created[0] != "iqd_provider_edge" {
		t.Fatalf("созданные сети: %v", created)
	}
	if len(connects) != 1 || connects[0] != "iqd_provider_edge->cid-consumer" {
		t.Fatalf("подключения: %v", connects)
	}
}

// Ворк 013: CheckGrants на выкладке требует гранты domain и network (IQD-NET-007).
func TestCheckGrantsAtDeploy(t *testing.T) {
	ctx := context.Background()
	e, l, _ := engineForTest(t)
	if _, err := l.DB().Exec(`INSERT INTO products(product_id,profile,deploy_policy,created_at)
		VALUES('consumer','stateless_web_api','signed','t')`); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{ProductID: "consumer", Network: manifest.Network{
		Domains:   []string{"api.example.com"},
		DependsOn: []manifest.Dependency{{Product: "provider", Port: 8080}},
	}}
	err := e.CheckGrants(ctx, m)
	var gr *GrantRequiredError
	if !errors.As(err, &gr) || len(gr.Missing) != 2 {
		t.Fatalf("ожидался GrantRequiredError с 2 грантами: %v", err)
	}
	if _, err := l.DB().Exec(`INSERT INTO grants(product_id,kind,value,granted_by,created_at)
		VALUES('consumer','domain','api.example.com','admin','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB().Exec(`INSERT INTO grants(product_id,kind,value,granted_by,created_at)
		VALUES('consumer','consume','provider:8080','admin','t')`); err != nil {
		t.Fatal(err)
	}
	if err := e.CheckGrants(ctx, m); err != nil {
		t.Fatalf("с грантами должно проходить: %v", err)
	}
}
