package runtime

import (
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// IQD-VOL-002: приложение и мигратор по умолчанию работают под uid 65534.
func TestAppUserDefault(t *testing.T) {
	m := manifest.Manifest{}
	if got := m.AppUser(); got != "65534:65534" {
		t.Fatalf("AppUser по умолчанию: %q", got)
	}
	m.User = "1000:1000"
	if got := m.AppUser(); got != "1000:1000" {
		t.Fatalf("AppUser из манифеста: %q", got)
	}
}

// volumeNames включает объявленные тома и том встроенной БД.
func TestVolumeNames(t *testing.T) {
	m := manifest.Manifest{
		Volumes: []manifest.Volume{{Name: "data", Target: "/data"}},
		DB:      &manifest.DB{Mode: "bundled", Engine: "sqlite"},
	}
	got := volumeNames(m)
	if len(got) != 2 || got[0] != "data" || got[1] != "db" {
		t.Fatalf("volumeNames: %v", got)
	}
}
