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
