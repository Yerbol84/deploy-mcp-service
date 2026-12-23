package manifest

import (
	"encoding/json"
	"strings"
	"testing"
)

func valid() Manifest {
	val := "0.1.0"
	return Manifest{
		APIVersion: "iqd/v1", ProductID: "demo-api", Version: "0.1.0", Profile: "stateless_web_api",
		Artifact:  Artifact{Image: "ghcr.io/example/demo-api", Digest: "sha256:" + strings.Repeat("a", 64), Platform: "linux/amd64"},
		Resources: Resource{CPUs: 0.5, MemoryLimit: "256M", MemoryRes: "64M", PidsLimit: 128},
		Env:       []EnvVar{{Name: "APP_VERSION", Value: &val}},
		Health:    Health{Type: "http", Path: "/healthz", ExpectedStatus: 200},
		Network:   Network{InternalPort: 8080, Expose: true, Egress: "none"},
	}
}

func TestValidManifest(t *testing.T) {
	m := valid()
	m.Version = "0.1.0"
	if errs := Validate(m); len(errs) != 0 {
		t.Fatalf("ожидался валидный манифест, получено %+v", errs)
	}
}

// TST-003 / IQD-MAN-003: образ без digest запрещён.
func TestDigestRequired(t *testing.T) {
	m := valid()
	m.Artifact.Digest = "ghcr.io/example/demo-api:latest"
	errs := Validate(m)
	if len(errs) == 0 || errs[0].Code != "IMAGE_NOT_PINNED" {
		t.Fatalf("ждали IMAGE_NOT_PINNED, получили %+v", errs)
	}
}

// IQD-MAN-005: секрет и значение одновременно нельзя.
func TestSecretAndValueExclusive(t *testing.T) {
	m := valid()
	v := "x"
	m.Env = append(m.Env, EnvVar{Name: "DB_PASSWORD", Value: &v, SecretRef: "demo-api/db-password"})
	errs := Validate(m)
	if len(errs) == 0 || errs[0].Code != "MANIFEST_INVALID" {
		t.Fatalf("ждали MANIFEST_INVALID, получили %+v", errs)
	}
}

// IQD-MAN-005: секрет чужого продукта запрещён.
func TestSecretRefForeignProduct(t *testing.T) {
	m := valid()
	m.Env = append(m.Env, EnvVar{Name: "DB_PASSWORD", SecretRef: "other/db-password"})
	errs := Validate(m)
	if len(errs) == 0 || !strings.Contains(errs[0].Reason, "вне пространства") {
		t.Fatalf("ждали отказ по secret_ref, получили %+v", errs)
	}
}

// IQD-MAN-005: значение, похожее на секрет, отклоняется.
func TestValueLooksLikeSecret(t *testing.T) {
	m := valid()
	s := "sk_" + strings.Repeat("0", 32)
	m.Env = append(m.Env, EnvVar{Name: "STRIPE_KEY", Value: &s})
	errs := Validate(m)
	if len(errs) == 0 || errs[0].Code != "MANIFEST_INVALID" {
		t.Fatalf("ждали MANIFEST_INVALID, получили %+v", errs)
	}
}

// IQD-RES-001: ресурсы обязательны.
func TestResourcesRequired(t *testing.T) {
	m := valid()
	m.Resources = Resource{}
	errs := Validate(m)
	if len(errs) < 3 {
		t.Fatalf("ждали минимум 3 нарушения ресурсов, получили %+v", errs)
	}
}

// IQD-APP-003: stateless не может иметь volumes и БД.
func TestStatelessNoVolumes(t *testing.T) {
	m := valid()
	m.Volumes = []Volume{{Name: "data", Target: "/data", Mode: "rw"}}
	errs := Validate(m)
	if len(errs) == 0 || errs[0].Code != "FORBIDDEN_OPTION" {
		t.Fatalf("ждали FORBIDDEN_OPTION, получили %+v", errs)
	}
}

// IQD-MAN-001: неизвестные поля запрещены.
func TestDisallowUnknownFields(t *testing.T) {
	m := valid()
	raw, _ := json.Marshal(m)
	raw = []byte(strings.TrimSuffix(string(raw), "}") + `,"privileged":true}`)
	if _, errs := Parse(raw); len(errs) == 0 {
		t.Fatal("неизвестное поле должно отклоняться")
	}
}

// IQD-MAN-002: хэш стабилен и меняется при изменении версии.
func TestHashStable(t *testing.T) {
	m := valid()
	h1, _ := Hash(m)
	h2, _ := Hash(m)
	if h1 != h2 {
		t.Fatal("хэш нестабилен")
	}
	m.Version = "0.1.1"
	h3, _ := Hash(m)
	if h3 == h1 {
		t.Fatal("хэш не зависит от версии")
	}
}

// IQD-ERR-003: валидатор возвращает все нарушения сразу.
func TestAllErrorsAtOnce(t *testing.T) {
	m := valid()
	m.Version = ""
	m.Artifact.Digest = ""
	m.Resources.CPUs = 0
	errs := Validate(m)
	if len(errs) < 3 {
		t.Fatalf("ждали все нарушения сразу, получили %d", len(errs))
	}
}

// Ворк 014: lifecycle=app не требует runner_image (миграции в образе приложения).
func TestLifecycleAppNoRunnerImage(t *testing.T) {
	m := valid()
	m.Profile = "stateful_with_bundled_db"
	m.DB = &DB{
		Mode: "bundled", Engine: "postgres", Lifecycle: "app", MigrationsDir: "migrations",
		URLEnv: "DATABASE_URL", TargetVersion: 2, MinCompatibleVersion: 1,
		MigrateCommand: []string{"./app", "migrate"}, StatusCommand: []string{"./app", "status"},
	}
	errs := Validate(m)
	for _, e := range errs {
		if e.Field == "db.runner_image" {
			t.Fatalf("lifecycle=app не должен требовать runner_image: %+v", errs)
		}
	}
	if len(errs) != 0 {
		t.Fatalf("ожидался валидный манифест с lifecycle=app, получено %+v", errs)
	}
}

// Ворк 014: внешняя БД может объявлять url_env, но он не должен пересекаться с env.
func TestExternalDBURLLEnv(t *testing.T) {
	m := valid()
	m.Profile = "stateless_with_external_db"
	m.DB = &DB{
		Mode: "external", Engine: "postgres", URLEnv: "DATABASE_URL",
		TargetVersion: 1, BackwardCompatible: true, StatusCommand: []string{"./app", "status"},
	}
	if errs := Validate(m); len(errs) != 0 {
		t.Fatalf("external db.url_env должен приниматься: %+v", errs)
	}
	v := "postgres://x"
	m.Env = append(m.Env, EnvVar{Name: "DATABASE_URL", Value: &v})
	errs := Validate(m)
	found := false
	for _, e := range errs {
		if e.Field == "db.url_env" && e.Code == "MANIFEST_INVALID" {
			found = true
		}
	}
	if !found {
		t.Fatalf("url_env, пересекающийся с env, должен отклоняться: %+v", errs)
	}
}

// app_role=migrator: приложение bundled PG получает migrator-URL (владелец БД, CREATEROLE).
func TestDBAppRoleValidation(t *testing.T) {
	m := valid()
	m.Profile = "stateful_with_bundled_db"
	m.DB = &DB{
		Mode: "bundled", Engine: "postgres", URLEnv: "DERQ_DB_DSN", AppRole: "migrator",
		TargetVersion: 1, BackwardCompatible: true, StatusCommand: []string{"./app", "status"},
	}
	if errs := Validate(m); len(errs) != 0 {
		t.Fatalf("app_role=migrator с bundled должен приниматься: %+v", errs)
	}
	m.DB.AppRole = "root"
	if errs := Validate(m); len(errs) == 0 {
		t.Fatal("недопустимый app_role должен отклоняться")
	}
	m.DB.AppRole = "migrator"
	m.DB.Mode = "external"
	m.Profile = "stateless_with_external_db"
	if errs := Validate(m); len(errs) == 0 {
		t.Fatal("app_role=migrator с external должен отклоняться")
	}
}

// Ворк 013: depends_on и published_ports разбираются, самозависимость запрещена.
func TestDependsOnParsing(t *testing.T) {
	m := valid()
	raw, _ := json.Marshal(m)
	raw = []byte(strings.TrimSuffix(string(raw), "}") +
		`,"network":{"internal_port":8080,"expose":true,"egress":"none","domains":["api.example.com"],` +
		`"depends_on":[{"product":"provider","port":8080}]}}`)
	got, errs := Parse(raw)
	if len(errs) != 0 {
		t.Fatalf("depends_on должен разбираться: %+v", errs)
	}
	if len(got.Network.DependsOn) != 1 || got.Network.DependsOn[0].Product != "provider" || got.Network.DependsOn[0].Port != 8080 {
		t.Fatalf("depends_on=%+v", got.Network.DependsOn)
	}
	got.Network.DependsOn = []Dependency{{Product: got.ProductID, Port: 8080}}
	if errs := Validate(got); len(errs) == 0 {
		t.Fatal("зависимость от самого себя должна отклоняться")
	}
}

// IQD-NET-006 (Work 013): network.host=true валиден для internet-egress без
// зависимостей и port-mapping'ов.
func TestHostNetworkValid(t *testing.T) {
	m := valid()
	m.Network.Egress = "internet"
	m.Network.Host = true
	if errs := Validate(m); len(errs) != 0 {
		t.Fatalf("host-манифест должен быть валиден: %+v", errs)
	}
}

func TestHostNetworkRequiresInternetEgress(t *testing.T) {
	m := valid()
	m.Network.Host = true // egress остаётся "none"
	errs := Validate(m)
	if !errorsIncludeField(errs, "network.host") {
		t.Fatalf("ожидалась ошибка network.host (egress != internet): %+v", errs)
	}
}

func TestHostNetworkForbidsDependsOn(t *testing.T) {
	m := valid()
	m.Network.Egress = "internet"
	m.Network.Host = true
	m.Network.DependsOn = []Dependency{{Product: "other", Port: 8080}}
	if errs := Validate(m); !errorsIncludeField(errs, "network.host") {
		t.Fatalf("ожидалась ошибка network.host + depends_on: %+v", errs)
	}
}

func TestHostNetworkForbidsPublishedPorts(t *testing.T) {
	m := valid()
	m.Network.Egress = "internet"
	m.Network.Host = true
	m.Network.PublishedPorts = []PublishedPort{{Port: 8080, Protocol: "tcp"}}
	if errs := Validate(m); !errorsIncludeField(errs, "network.host") {
		t.Fatalf("ожидалась ошибка network.host + published_ports: %+v", errs)
	}
}

func errorsIncludeField(errs []Error, field string) bool {
	for _, e := range errs {
		if e.Field == field {
			return true
		}
	}
	return false
}
